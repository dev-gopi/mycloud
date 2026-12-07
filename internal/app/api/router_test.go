package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeReadiness struct{ err error }

func (f fakeReadiness) Ping(context.Context) error { return f.err }

func TestHealthz(t *testing.T) {
	router := NewRouter(RouterDeps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: fakeReadiness{}, Version: "test"})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusOK)
	}
}

func TestReadyzUnavailableWhenDatabaseFails(t *testing.T) {
	router := NewRouter(RouterDeps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: fakeReadiness{err: errors.New("database unavailable")}, Version: "test"})
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusServiceUnavailable)
	}
}

func TestOpenAPIRoute(t *testing.T) {
	router := NewRouter(RouterDeps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: fakeReadiness{}, Version: "test"})

	req := httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if got := res.Header().Get("Content-Type"); got != "application/yaml; charset=utf-8" {
		t.Fatalf("OpenAPI content type = %q", got)
	}
	if body := res.Body.String(); len(body) < 7 || body[:7] != "openapi" {
		t.Fatalf("OpenAPI document was not served")
	}
}

func TestEmbeddedConsoleRoutes(t *testing.T) {
	router := NewRouter(RouterDeps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: fakeReadiness{}, Version: "test"})

	for _, test := range []struct {
		path        string
		contentType string
		contains    string
	}{
		{path: "/", contentType: "text/html; charset=utf-8", contains: "MyCloud Console"},
		{path: "/auth/callback", contentType: "text/html; charset=utf-8", contains: "/assets/console.js"},
		{path: "/assets/console.js", contentType: "text/javascript; charset=utf-8", contains: "authorization_endpoint"},
		{path: "/console-config.json", contentType: "application/json; charset=utf-8", contains: "mycloud-web"},
	} {
		t.Run(test.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.path, nil)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want %d; body=%s", test.path, res.Code, http.StatusOK, res.Body.String())
			}
			if got := res.Header().Get("Content-Type"); !strings.HasPrefix(got, test.contentType) {
				t.Fatalf("GET %s content type = %q, want prefix %q", test.path, got, test.contentType)
			}
			if !strings.Contains(res.Body.String(), test.contains) {
				t.Fatalf("GET %s body does not contain %q", test.path, test.contains)
			}
		})
	}
}
