package main

import (
	"log/slog"
	"net/http"
	"os"

	"context"

	"example.com/order-service/internal/config"
	"example.com/order-service/internal/database"
	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"example.com/order-service/internal/worker"
)

// @title API заказов
// @version 1.0
// @description Сервис управления заказами
// @host localhost:8080
// @BasePath /
// @schemes http
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(logger); err != nil {
		logger.Error("application stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error { //добавил чтобы defer db.close выполнился (сначала - defer, потом - os.Exit(1))
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	db, err := database.Open(context.Background(), cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	logger.Info("PostgreSQL connected")

	// poolctx
	poolCtx, cancel := context.WithCancel(context.Background())

	//cоздаём обработчик уведомлений
	notify := worker.NewNotificationHandler(
		logger,
		cfg.WorkerTaskDelay,
	)

	// Создаём и запускаем пул
	pool, err := worker.New(
		poolCtx,
		cfg.WorkerCount,
		cfg.WorkerQueueSize,
		notify,
	)

	if err != nil {
		cancel()
		return err
	}

	//останавливаем пул при выходе из run()
	defer func() {
		cancel()
		pool.Wait()
	}()

	repository := postgres.NewOrderRepository(db, cfg.QueryTimeout)

	orderService := service.NewOrderServiceWithNotifications(repository, func(id int64) {
		if !pool.TrySubmit(id) {
			logger.Warn(
				"notification skipped: queue full or pool stopped",
				"order_id", id,
			)
		}
	},
	)

	router := handler.NewRouter(orderService, logger)

	server := &http.Server{
		Addr:    cfg.HTTPAddr,
		Handler: router,
	}

	logger.Info("starting HTTP server", "address", cfg.HTTPAddr)

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}

	return nil
}
