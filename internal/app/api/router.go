package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"log/slog"
)

type readinessChecker interface {
	Ping(context.Context) error
}

type apiResponse struct {
	Status    string    `json:"status"`
	Service   string    `json:"service,omitempty"`
	Version   string    `json:"version,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

func NewRouter(logger *slog.Logger, db readinessChecker, version string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, apiResponse{
			Status:    "ok",
			Service:   "mycloud-api",
			Timestamp: time.Now().UTC(),
		})
	})

	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			logger.WarnContext(req.Context(), "readiness_check_failed", slog.String("dependency", "postgresql"), slog.Any("error", err))
			writeJSON(w, http.StatusServiceUnavailable, apiResponse{
				Status:    "not_ready",
				Service:   "mycloud-api",
				Timestamp: time.Now().UTC(),
			})
			return
		}
		writeJSON(w, http.StatusOK, apiResponse{
			Status:    "ready",
			Service:   "mycloud-api",
			Timestamp: time.Now().UTC(),
		})
	})

	apiInfo := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, apiResponse{
			Status:    "scaffold",
			Service:   "mycloud-api",
			Version:   version,
			Timestamp: time.Now().UTC(),
		})
	}
	r.Get("/api/v1", apiInfo)
	r.Get("/api/v1/", apiInfo)

	return r
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
