package postgres

import (
	"context"
	"database/sql"
	"errors"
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

func (r *OrderRepository) GetByID(ctx context.Context, id int64) (order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	tx, err := r.db.BeginTxx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return order.Order{}, fmt.Errorf("begin read transaction: %w", err)
	}
	defer tx.Rollback()

	var ord order.Order

	const getOrder = `
        SELECT id, total_price AS totalprice, status, created_at AS createdat
        FROM orders
        WHERE id = $1`

	err = tx.GetContext(ctx, &ord, getOrder, id)
	if errors.Is(err, sql.ErrNoRows) {
		return order.Order{}, order.ErrOrderNotFound
	}

	if err != nil {
		return order.Order{}, fmt.Errorf("get order: %w", err)
	}

	// Получаем товары
	const getItems = `
        SELECT name, quantity, price
        FROM order_items
        WHERE order_id = $1
        ORDER BY id`

	if err := tx.SelectContext(ctx, &ord.Items, getItems, id); err != nil {
		return order.Order{}, fmt.Errorf("get items: %w", err)
	}

	const getHistory = `
        SELECT status, changed_at AS changedat
        FROM order_status_history
        WHERE order_id = $1
        ORDER BY id`

	if err := tx.SelectContext(ctx, &ord.History, getHistory, id); err != nil {
		return order.Order{}, fmt.Errorf("get history: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return order.Order{}, fmt.Errorf("commit read transaction: %w", err)
	}

	return ord, nil
}

func (r *OrderRepository) List(ctx context.Context) ([]order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	var ids []int64 // все айдишники

	err := r.db.SelectContext(ctx, &ids, "SELECT id FROM orders ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list order IDs: %w", err)
	}

	orders := make([]order.Order, 0, len(ids))

	for _, id := range ids {
		ord, err := r.GetByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("get order %d: %w", id, err)
		}

		orders = append(orders, ord)
	}

	return orders, nil
}

func (r *OrderRepository) Update(ctx context.Context, value order.Order) (order.Order, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return order.Order{}, fmt.Errorf("begin update: %w", err)
	}
	defer tx.Rollback()

	//получаю актуальный статус и блокирую строку
	var current order.Status

	const lockOrder = `
        SELECT status
        FROM orders
        WHERE id = $1
        FOR UPDATE`

	err = tx.GetContext(ctx, &current, lockOrder, value.ID)

	if errors.Is(err, sql.ErrNoRows) {
		return order.Order{}, order.ErrOrderNotFound
	}

	if err != nil {
		return order.Order{}, fmt.Errorf("lock order: %w", err)
	}

	//проверяю актуальность истории
	n := len(value.History)

	if n < 2 || value.History[n-1].Status != value.Status {
		return order.Order{}, order.ErrInvalidOrder
	}

	if value.History[n-2].Status != current {
		return order.Order{}, order.ErrInvalidStatusTransition
	}

	//проверяю допустимость перехода внутри транзакции
	var allowed bool

	switch value.Status {
	case order.StatusProcessing:
		allowed = (current == order.StatusNew)

	case order.StatusCompleted:
		allowed = (current == order.StatusProcessing)

	case order.StatusCancelled:
		allowed = (current == order.StatusNew || current == order.StatusProcessing)

	case order.StatusNew:
		return order.Order{}, order.ErrInvalidStatusTransition

	default:
		return order.Order{}, order.ErrInvalidStatus
	}

	if !allowed {
		return order.Order{}, order.ErrInvalidStatusTransition
	}

	//обновляю статус заказа
	const updateStatus = `
        UPDATE orders
        SET status = $1
        WHERE id = $2`

	_, err = tx.ExecContext(ctx, updateStatus, value.Status, value.ID)
	if err != nil {
		return order.Order{}, fmt.Errorf("update status: %w", err)
	}

	//добавляю последнюю запись в историю
	change := value.History[n-1]

	const insertHistory = `
        INSERT INTO order_status_history (order_id, status, changed_at)
        VALUES ($1, $2, $3)`

	_, err = tx.ExecContext(ctx, insertHistory,
		value.ID, change.Status, change.ChangedAt,
	)

	if err != nil {
		return order.Order{}, fmt.Errorf("insert history: %w", err)
	}

	// Фиксируем изменения
	if err := tx.Commit(); err != nil {
		return order.Order{}, fmt.Errorf("commit update: %w", err)
	}

	return value, nil
}
