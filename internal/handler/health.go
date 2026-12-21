package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/redis/go-redis/v9"
)

type ConnStatus interface {
	IsClosed() bool
}

type HealthChecker struct {
	db   *sqlx.DB
	rdb  *redis.Client
	amqp ConnStatus
}

func NewHealthChecker(db *sqlx.DB, rdb *redis.Client, conn ConnStatus) *HealthChecker {
	return &HealthChecker{db: db, rdb: rdb, amqp: conn}
}

func (h *HealthChecker) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.Health)
}

func (h *HealthChecker) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	status := map[string]string{
		"mysql":    "ok",
		"redis":    "ok",
		"rabbitmq": "ok",
	}
	healthy := true

	if err := h.db.PingContext(ctx); err != nil {
		status["mysql"] = "down"
		healthy = false
	}
	if err := h.rdb.Ping(ctx).Err(); err != nil {
		status["redis"] = "down"
		healthy = false
	}
	if h.amqp.IsClosed() {
		status["rabbitmq"] = "down"
		healthy = false
	}

	code := http.StatusOK
	if !healthy {
		code = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(status)
}
