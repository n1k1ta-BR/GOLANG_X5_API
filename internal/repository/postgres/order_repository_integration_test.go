//go:build integration

//тег интеграционных тестов

package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/service"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func openTestDB(t *testing.T) *sqlx.DB {
	t.Helper()

	url := os.Getenv("TEST_DATABASE_URL")
	require.NotEmpty(t, url, "TEST_DATABASE_URL is required")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	db, err := sqlx.ConnectContext(ctx, "pgx", url)
	require.NoError(t, err)

	t.Cleanup(func() {
		db.Close()
	})

	//проверяем, что подключились к тестовой базе
	var name string

	err = db.GetContext(ctx, &name, "SELECT current_database()")
	require.NoError(t, err)
	require.Equal(t, "orders_test", name)

	return db
}

func TestOrderAfterReconnect(t *testing.T) {
	ctx := context.Background()

	db := openTestDB(t)
	repo := NewOrderRepository(db, 3*time.Second)
	svc := service.NewOrderService(repo)

	//создаём товары
	items := []order.Item{
		{Name: "Чай", Quantity: 2, Price: 300},
		{Name: "Сок", Quantity: 1, Price: 100},
	}

	//создаём заказ
	created, err := svc.Create(ctx, order.CreateOrderInput{
		Items: items,
	})
	require.NoError(t, err)

	//удаляем тестовый заказ после завершения теста
	defer func() {
		cleanupDB := openTestDB(t)

		cleanupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()

		_, err := cleanupDB.ExecContext(cleanupCtx,
			"DELETE FROM orders WHERE id = $1", created.ID,
		)
		require.NoError(t, err)
	}()

	_, err = svc.UpdateStatus(ctx, created.ID, order.StatusProcessing)
	require.NoError(t, err)

	//закрываем старый пул соединений
	require.NoError(t, db.Close())

	// Подключаемся заново
	newDB := openTestDB(t)
	newRepo := NewOrderRepository(newDB, 3*time.Second)

	//получаем ранее созданный заказ
	got, err := newRepo.GetByID(ctx, created.ID)
	require.NoError(t, err)

	// Проверяем данные заказа
	require.Equal(t, created.ID, got.ID)
	require.Equal(t, items, got.Items)
	require.Equal(t, int64(700), got.TotalPrice)
	require.Equal(t, order.StatusProcessing, got.Status)

	// Проверяем историю
	require.Len(t, got.History, 2)
	require.Equal(t, order.StatusNew, got.History[0].Status)
	require.Equal(t, order.StatusProcessing, got.History[1].Status)
}

func openRollbackDB(t *testing.T, ctx context.Context) *sqlx.DB { //временные копии таблиц для проверки rallback
	t.Helper()

	db := openTestDB(t)
	db.SetMaxOpenConns(1)

	for _, table := range []string{
		"orders",
		"order_items",
		"order_status_history",
	} {
		query := "CREATE TEMP TABLE " + table +
			" (LIKE " + table + " INCLUDING ALL)"

		_, err := db.ExecContext(ctx, query)
		require.NoError(t, err)
	}

	return db
}

func TestCreateRollback(t *testing.T) { //при создании заказа
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openRollbackDB(t, ctx)
	repo := NewOrderRepository(db, 3*time.Second)

	//создаём заказ с некорректным вторым товаром
	_, err := repo.Create(ctx, order.Order{
		Status:     order.StatusNew,
		CreatedAt:  time.Now(),
		TotalPrice: 600,
		Items: []order.Item{
			{Name: "Чай", Quantity: 2, Price: 300},
			{Name: "Сок", Quantity: 0, Price: 100},
		},
	})

	var pgErr *pgconn.PgError

	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "23514", pgErr.Code)
	require.Equal(t, "order_items_quantity_check", pgErr.ConstraintName)

	for _, table := range []string{
		"orders",
		"order_items",
		"order_status_history",
	} {
		var count int

		err = db.GetContext(ctx, &count,
			"SELECT count(*) FROM pg_temp."+table,
		)

		require.NoError(t, err)
		require.Zero(t, count, table) //полностью ли откатилась?
	}
}

func TestUpdateRollback(t *testing.T) { //при обновлении заказа
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openRollbackDB(t, ctx)
	repo := NewOrderRepository(db, 3*time.Second)
	svc := service.NewOrderService(repo)

	created, err := svc.Create(ctx, order.CreateOrderInput{
		Items: []order.Item{
			{Name: "Чай", Quantity: 2, Price: 300},
		},
	})
	require.NoError(t, err)

	// Искусственно создаём ошибку записи истории
	_, err = db.ExecContext(ctx, `
        ALTER TABLE pg_temp.order_status_history
        ADD CONSTRAINT fail_processing 
        CHECK (status <> 'processing')
    `) //добавляем ограничение и проверяем условие перед созранением
	require.NoError(t, err)

	//пытаемся изменить статус
	_, err = svc.UpdateStatus(ctx, created.ID, order.StatusProcessing)

	var pgErr *pgconn.PgError

	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "23514", pgErr.Code)
	require.Equal(t, "fail_processing", pgErr.ConstraintName)

	// Повторно получаем заказ из БД
	got, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)

	require.Equal(t, order.StatusNew, got.Status) //проверка на rollback
	require.Equal(t, created.History, got.History)
}

func TestConcurrentUpdateStatus(t *testing.T) { //тест на конкурентное изменение статуса
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Создаём два независимых подключения
	db := openTestDB(t) //Временные таблицы PostgreSQL доступны только внутри создавшей их сессии, поэтому используем обыный openTestDB
	repo := NewOrderRepository(db, 3*time.Second)

	svc1 := service.NewOrderService(repo)
	svc2 := service.NewOrderService(
		NewOrderRepository(openTestDB(t), 3*time.Second),
	)

	// Создаём заказ
	created, err := svc1.Create(ctx, order.CreateOrderInput{
		Items: []order.Item{
			{Name: "Чай", Quantity: 2, Price: 300},
		},
	})
	require.NoError(t, err)

	// Удаляем заказ после теста
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(
			context.Background(), 3*time.Second,
		)
		defer stop()

		_, err := db.ExecContext(cleanupCtx,
			"DELETE FROM orders WHERE id = $1", created.ID,
		)
		require.NoError(t, err)
	})

	// Переводим заказ в processing
	_, err = svc1.UpdateStatus(ctx, created.ID, order.StatusProcessing)
	require.NoError(t, err)

	// Структура для хранения результата горутины
	type result struct {
		status order.Status
		err    error
	}

	// Создаём каналы
	start := make(chan struct{})
	results := make(chan result, 2)

	// Функция изменения статуса
	update := func(svc *service.OrderService, status order.Status) {
		<-start

		_, err := svc.UpdateStatus(ctx, created.ID, status)

		results <- result{
			status: status,
			err:    err,
		}
	}

	// Запускаем две горутины
	go update(svc1, order.StatusCompleted)
	go update(svc2, order.StatusCancelled)

	// Стартуем две горутины
	close(start)

	first := <-results
	second := <-results

	// Помещаем успешный результат в first
	if first.err != nil {
		first, second = second, first
	}

	require.NoError(t, first.err)
	require.ErrorIs(t, second.err, order.ErrInvalidStatusTransition)

	// Получаем итоговое состояние заказа
	got, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)

	// Проверяем статус и историю
	require.Equal(t, first.status, got.Status)
	require.Len(t, got.History, 3)
	require.Equal(t, order.StatusNew, got.History[0].Status)
	require.Equal(t, order.StatusProcessing, got.History[1].Status)
	require.Equal(t, first.status, got.History[2].Status)
}
