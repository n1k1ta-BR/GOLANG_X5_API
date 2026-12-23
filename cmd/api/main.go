package main

import (
	"log/slog"
	"net/http"
	"os"

	"context"

	"os/signal"
	"syscall"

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

	// добавил дальше в разработке shutdown: заменил server.ListenAndServe() (блокировала проход дальше, теперь - HTTP работает в отдельной горутине)

	// Создаём контекст для перехвата сигналов ОС
	signalCtx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt, //SIGINT
		syscall.SIGTERM,
	)
	defer stop()

	//канал для получения ошибки HTTP-сервера
	serverErr := make(chan error, 1)

	// Запускаем HTTP-сервер в отдельной горутине
	go func() {
		logger.Info("starting HTTP server", "address", cfg.HTTPAddr)

		serverErr <- server.ListenAndServe()
	}()

	// Ожидаем ошибку сервера или сигнал остановки
	select {
	case err := <-serverErr:
		if err == http.ErrServerClosed {
			return nil
		}
		return err

	case <-signalCtx.Done():
		stop()
		logger.Info("shutdown started")
	}

	// Создаём контекст с таймаутом остановки
	shutdownCtx, cancelShutdown := context.WithTimeout(
		context.Background(),
		cfg.ShutdownTimeout,
	)
	defer cancelShutdown()

	// Корректно останавливаем HTTP-сервер
	if err := server.Shutdown(shutdownCtx); err != nil { //server.Shutdown прекращает приём новых запросов и ожидает завершения активных
		server.Close() //close принудительно закрывает соединения HTTP
		return err
	}

	logger.Info("HTTP server stopped")

	return nil
}
