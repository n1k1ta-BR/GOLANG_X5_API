package worker

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func waitForStop(t *testing.T, pool *Pool) { //если через pool.wait то может зависнуть, поэтому 2 секунды даем воркерам
	t.Helper() //вспомогательная функция теста

	done := make(chan struct{})

	go func() {
		pool.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("workers did not stop")
	}
}

func TestPoolLimitAndQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	//канал для отслеживания запущенных обработчиков
	started := make(chan int, 4)

	// Тестовый обработчик
	handle := func(ctx context.Context, workerID int, orderID int64) {
		started <- workerID
		<-ctx.Done() //блокируем до отмены контекста чтобы точно 2 воркера работали
	}

	// Два воркера и одно место в очереди
	pool, err := New(ctx, 2, 1, handle)
	require.NoError(t, err)

	var ids []int

	// Занимаем обоих воркеров
	for orderID := int64(1); orderID <= 2; orderID++ {
		require.True(t, pool.TrySubmit(orderID))

		select {
		case id := <-started:
			ids = append(ids, id)

		case <-time.After(2 * time.Second):
			t.Fatal("worker did not start")
		}
	}

	// Проверяем, что работают два разных воркера
	require.ElementsMatch(t, []int{1, 2}, ids)

	// Третья задача помещается в очередь
	require.True(t, pool.TrySubmit(3))

	// Четвёртая не помещается
	require.False(t, pool.TrySubmit(4))

	// Останавливаем пул
	cancel()
	waitForStop(t, pool)

	// Проверяем отсутствие дополнительных запущенных задач
	require.Empty(t, started)

	// Остановленный пул не принимает задачи
	require.False(t, pool.TrySubmit(5))
}

func TestIdlePoolStops(t *testing.T) { //тест остановки пустого пулла
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool, err := New(ctx, 2, 1, func(context.Context, int, int64) {})

	require.NoError(t, err)

	cancel()

	waitForStop(t, pool)

	require.False(t, pool.TrySubmit(1))
}
