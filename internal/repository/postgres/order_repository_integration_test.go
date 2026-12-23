package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/service"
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

	// Удаляем тестовый заказ после завершения теста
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
