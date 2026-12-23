//go:build integration

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/service"
)

func TestNotificationAfterCommit(t *testing.T) { //тест успешного commit
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	//первое подключение для создания заказа
	db := openTestDB(t)
	repo := NewOrderRepository(db, 3*time.Second)

	// Второе подключение для проверки сохранения
	reader := NewOrderRepository(openTestDB(t), 3*time.Second)

	var ids []int64
	var saved order.Order
	var readErr error

	//создаём сервис с тестовым callback
	svc := service.NewOrderServiceWithNotifications(repo, func(id int64) {
		ids = append(ids, id)
		saved, readErr = reader.GetByID(ctx, id)
	})

	// Создаём заказ
	created, err := svc.Create(ctx, order.CreateOrderInput{
		Items: []order.Item{
			{Name: "Чай", Quantity: 2, Price: 300},
		},
	})
	require.NoError(t, err)

	// Удаляем тестовый заказ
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

	// Проверяем результаты
	require.Equal(t, []int64{created.ID}, ids)
	require.NoError(t, readErr)
	require.Equal(t, created, saved)
}

func TestNoNotificationOnRollback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db := openRollbackDB(t, ctx)
	repo := NewOrderRepository(db, 3*time.Second)

	_, err := db.ExecContext(ctx, `
        ALTER TABLE pg_temp.order_status_history
        ADD CONSTRAINT fail_new
        CHECK (status <> 'new')
    `)
	require.NoError(t, err)

	calls := 0

	svc := service.NewOrderServiceWithNotifications(repo, func(id int64) {
		calls++
	})

	_, err = svc.Create(ctx, order.CreateOrderInput{
		Items: []order.Item{
			{Name: "Чай", Quantity: 2, Price: 300},
		},
	})

	var pgErr *pgconn.PgError

	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "fail_new", pgErr.ConstraintName)
	require.Zero(t, calls)

	var count int

	err = db.GetContext(ctx, &count,
		"SELECT count(*) FROM pg_temp.orders",
	)

	require.NoError(t, err)
	require.Zero(t, count)
}
