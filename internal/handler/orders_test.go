package handler_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/memory"
	"example.com/order-service/internal/service"

	"github.com/stretchr/testify/require"
)

func newTestRouter() http.Handler { //тестовый роутер для тестов)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil)) // discard чтобы логи отбрасывались
	repo := memory.NewOrderRepository()
	svc := service.NewOrderService(repo)

	return handler.NewRouter(svc, logger)
}

func TestCreateOrder(t *testing.T) {
	router := newTestRouter()

	body := `{
        "items": [
            {
                "name": "Keyboard",
                "quantity": 2,
                "price": 500
            }
        ]
    }`

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/orders",
		strings.NewReader(body),
	)

	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req) //куда записать и какой запрос обработать

	require.Equal(t, http.StatusCreated, rec.Code)

	var result order.Order

	err := json.Unmarshal(rec.Body.Bytes(), &result)
	require.NoError(t, err)

	require.Positive(t, result.ID)
	require.Equal(t, int64(1000), result.TotalPrice)
	require.Equal(t, order.StatusNew, result.Status)
	require.Len(t, result.Items, 1)
	require.False(t, result.CreatedAt.IsZero())
}
