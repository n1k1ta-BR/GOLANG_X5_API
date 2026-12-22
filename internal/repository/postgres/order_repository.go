package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"

	"example.com/order-service/internal/order"
)

type OrderRepository struct {
	db      *sqlx.DB
	timeout time.Duration
}

func NewOrderRepository(db *sqlx.DB, timeout time.Duration) *OrderRepository {
	return &OrderRepository{
		db:      db,
		timeout: timeout,
	}
}

func (r *OrderRepository) Create(ctx context.Context, value order.Order) (order.Order, error) {
	if len(value.Items) == 0 || value.Status != order.StatusNew {
		return order.Order{}, order.ErrInvalidOrder
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout) // таймаут на всю операцию
	defer cancel()

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return order.Order{}, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()

	const insertOrder = `
        INSERT INTO orders (total_price, status, created_at)
        VALUES ($1, $2, $3)
        RETURNING id, created_at`

	err = tx.QueryRowContext(ctx, insertOrder,
		value.TotalPrice, value.Status, value.CreatedAt,
	).Scan(&value.ID, &value.CreatedAt)

	if err != nil {
		return order.Order{}, fmt.Errorf("insert order: %w", err)
	}

	//сохраняем позиции заказа
	const insertItem = `
        INSERT INTO order_items (order_id, name, quantity, price)
        VALUES ($1, $2, $3, $4)`

	for _, item := range value.Items {
		_, err := tx.ExecContext(ctx, insertItem,
			value.ID, item.Name, item.Quantity, item.Price,
		)

		if err != nil {
			return order.Order{}, fmt.Errorf("insert item: %w", err)
		}
	}

	//сохраняем первоначальный статус
	const insertHistory = `
        INSERT INTO order_status_history (order_id, status, changed_at)
        VALUES ($1, $2, $3)`

	_, err = tx.ExecContext(ctx, insertHistory,
		value.ID, value.Status, value.CreatedAt,
	)

	if err != nil {
		return order.Order{}, fmt.Errorf("insert history: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return order.Order{}, fmt.Errorf("commit order: %w", err)
	}

	value.History = []order.StatusChange{
		{Status: value.Status, ChangedAt: value.CreatedAt},
	}

	return value, nil
}
