package main

import (
	"log/slog"
	"net/http"
	"os"

	"example.com/order-service/internal/config"
	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/repository/memory"
	"example.com/order-service/internal/service"
)

// @title API заказов
// @version 1.0
// @description Сервис управления заказами
// @host localhost:8080
// @BasePath /
// @schemes http
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	repository := memory.NewOrderRepository()
	orderService := service.NewOrderService(repository)
	router := handler.NewRouter(orderService, logger)

	address := cfg.HTTPAddr
	logger.Info("starting HTTP server", slog.String("address", address))

	server := &http.Server{
		Addr:    address,
		Handler: router,
	}

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("HTTP server stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}
