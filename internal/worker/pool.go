package worker

import (
	"context"
	"errors"
	"sync"
)

type Handler func(ctx context.Context, workerID int, orderID int64)

type Pool struct {
	jobs chan int64
	done <-chan struct{}
	wg   sync.WaitGroup
}

func New(ctx context.Context, workers, queueSize int, handle Handler) (*Pool, error) {
	if workers <= 0 || queueSize <= 0 || handle == nil {
		return nil, errors.New("invalid worker pool configuration")
	}

	p := &Pool{
		jobs: make(chan int64, queueSize),
		done: ctx.Done(),
	}

	for id := 1; id <= workers; id++ {
		p.wg.Add(1)
		go p.run(ctx, id, handle)
	}

	return p, nil
}

func (p *Pool) run(ctx context.Context, id int, handle Handler) {
	defer p.wg.Done()

	for {
		select {
		case <-ctx.Done():
			return

		case orderID := <-p.jobs:
			if ctx.Err() != nil {
				return
			}

			handle(ctx, id, orderID)
		}
	}
}

func (p *Pool) TrySubmit(orderID int64) bool {
	select {
	case <-p.done:
		return false
	default:
	}

	select {
	case p.jobs <- orderID:
		return true
	default:
		return false
	}
}

func (p *Pool) Wait() { //для graceful shutdown
	p.wg.Wait()
}
