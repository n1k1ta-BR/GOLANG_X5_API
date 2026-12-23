package worker

import (
	"context"
	"log/slog"
	"time"
)

func NewNotificationHandler(logger *slog.Logger, delay time.Duration) Handler {
	return func(ctx context.Context, workerID int, orderID int64) {
		timer := time.NewTimer(delay) //во время Sleep горутина не отреагирует на ctx.Done
		defer timer.Stop()

		select {
		case <-ctx.Done():
			return

		case <-timer.C: //канал с истеченным таймером
			if ctx.Err() != nil {
				return
			}

			logger.InfoContext(ctx, "order notification simulated",
				"order_id", orderID,
				"worker_id", workerID,
			)
		}
	}
}
