package handler_test

import (
	"context"
	"encoding/json"
	"errors"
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

func sendRequest(
	router http.Handler,
	method string,
	path string,
	body string,
) *httptest.ResponseRecorder {

	req := httptest.NewRequest(
		method,
		path,
		strings.NewReader(body),
	)

	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req) //куда записать и какой запрос обработать

	return rec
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

	rec := sendRequest(router, http.MethodPost, "/api/v1/orders", body)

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

func TestOrderErrors(t *testing.T) {
	router := newTestRouter()
	const path = "/api/v1/orders"

	t.Run("400 empty items", func(t *testing.T) {
		rec := sendRequest(
			router, http.MethodPost, path, `{"items":[]}`,
		)

		require.Equal(t, http.StatusBadRequest, rec.Code)

		require.JSONEq(t, `{
            "error": "invalid order or id",
            "code": "INVALID_ORDER"
        }`, rec.Body.String())
	})

	t.Run("404 missing order", func(t *testing.T) {
		rec := sendRequest(
			router, http.MethodGet, path+"/999", "",
		)

		require.Equal(t, http.StatusNotFound, rec.Code)

		require.JSONEq(t, `{
            "error": "order not found",
            "code": "ORDER_NOT_FOUND"
        }`, rec.Body.String())
	})

	t.Run("409 forbidden transition", func(t *testing.T) {
		body := `{
            "items": [
                {"name":"Keyboard","quantity":2,"price":500}
            ]
        }`

		created := sendRequest(
			router, http.MethodPost, path, body,
		)

		require.Equal(t, http.StatusCreated, created.Code)

		location := created.Header().Get("Location")
		require.NotEmpty(t, location)

		rec := sendRequest(
			router,
			http.MethodPatch,
			location+"/status",
			`{"status":"completed"}`,
		)

		require.Equal(t, http.StatusConflict, rec.Code)

		require.JSONEq(t, `{
            "error": "status transition is not allowed",
            "code": "INVALID_STATUS_TRANSITION"
        }`, rec.Body.String())
	})
}

// Для теста на 500  создадим новый сервис тестовый и переопределеим List

type failingService struct {
	handler.OrderService
	panicOnList bool //флаг чтобы панику возвращать
}

func (s failingService) List(ctx context.Context) ([]order.Order, error) { //переопределяем для паники

	if s.panicOnList {
		panic("test panic")
	}

	return nil, errors.New("internal database details")
}

func TestInternalError(t *testing.T) {
	logger := slog.New(
		slog.NewJSONHandler(io.Discard, nil),
	)

	tests := []struct {
		name        string
		panicOnList bool
	}{
		{"service error", false},
		{"panic", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			repo := memory.NewOrderRepository()

			svc := failingService{OrderService: service.NewOrderService(repo), panicOnList: tt.panicOnList}

			router := handler.NewRouter(svc, logger)

			rec := sendRequest(router, http.MethodGet, "/api/v1/orders", "")

			require.Equal(t, http.StatusInternalServerError, rec.Code)

			require.JSONEq(t, `{"error": "internal server error","code": "INTERNAL_ERROR"}`, rec.Body.String())
		})
	}
}

func createTestOrder(t *testing.T, router http.Handler) (string, order.Order) { //вспомогательная для теста ручек
	t.Helper()

	body := `{
        "items": [
            {"name":"Keyboard","quantity":2,"price":500}
        ]
    }`

	rec := sendRequest(router, http.MethodPost, "/api/v1/orders", body)

	require.Equal(t, http.StatusCreated, rec.Code)

	location := rec.Header().Get("Location")
	require.NotEmpty(t, location)

	var created order.Order

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	return location, created
}

func TestHealth(t *testing.T) {
	router := newTestRouter()

	rec := sendRequest(router, http.MethodGet, "/health", "")

	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"status":"ok"}`, rec.Body.String())
}

func TestGetOrder(t *testing.T) {
	router := newTestRouter()

	location, created := createTestOrder(t, router)

	rec := sendRequest(router, http.MethodGet, location, "")

	require.Equal(t, http.StatusOK, rec.Code)

	var got order.Order

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, created, got)
}

func TestListOrders(t *testing.T) {
	router := newTestRouter()

	_, created := createTestOrder(t, router)

	rec := sendRequest(router, http.MethodGet, "/api/v1/orders", "")

	require.Equal(t, http.StatusOK, rec.Code)

	var orders []order.Order

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &orders))
	require.Equal(t, []order.Order{created}, orders)
}

func TestUpdateStatus(t *testing.T) {
	router := newTestRouter()

	location, created := createTestOrder(t, router)

	rec := sendRequest(
		router,
		http.MethodPatch,
		location+"/status",
		`{"status":"processing"}`,
	)

	require.Equal(t, http.StatusOK, rec.Code)

	var updated order.Order

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &updated))

	require.Equal(t, created.ID, updated.ID)
	require.Equal(t, order.StatusProcessing, updated.Status)
}

func TestOrderHistory(t *testing.T) {
	router := newTestRouter()

	location, _ := createTestOrder(t, router)

	patch := sendRequest(
		router,
		http.MethodPatch,
		location+"/status",
		`{"status":"processing"}`,
	)

	require.Equal(t, http.StatusOK, patch.Code)

	rec := sendRequest(
		router,
		http.MethodGet,
		location+"/history",
		"",
	)

	require.Equal(t, http.StatusOK, rec.Code)

	var history []order.StatusChange

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &history))

	require.Len(t, history, 2)

	require.Equal(t, order.StatusNew, history[0].Status)
	require.Equal(t, order.StatusProcessing, history[1].Status)

	require.False(t, history[0].ChangedAt.IsZero())
	require.False(t, history[1].ChangedAt.Before(history[0].ChangedAt))
}
