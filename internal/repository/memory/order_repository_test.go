package memory

import (
	"context"
	"sync"
	"testing"

	"example.com/order-service/internal/order"
)

func TestConcurrentCreate(t *testing.T) {
	repo := NewOrderRepository()
	ctx := context.Background()

	var wg sync.WaitGroup

	for range 100 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := repo.Create(ctx, order.Order{})
			if err != nil {
				t.Error(err)
			}
		}()
	}

	wg.Wait()

	orders, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(orders) != 100 {
		t.Errorf("expected 100 orders, got %d", len(orders))
	}
}
