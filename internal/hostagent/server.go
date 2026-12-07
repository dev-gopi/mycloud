package hostagent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

const maxOperationBody = 64 << 10

type HTTPHandler struct {
	region    string
	executor  Executor
	journal   *Journal
	logger    *slog.Logger
	semaphore chan struct{}
	opTimeout time.Duration
}

type errorResponse struct {
	Error     string `json:"error"`
	Permanent bool   `json:"permanent"`
}

func NewHTTPHandler(cfg Config, executor Executor, journal *Journal, logger *slog.Logger) (*HTTPHandler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if executor == nil || journal == nil {
		return nil, ErrNotConfigured
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &HTTPHandler{region: cfg.Region, executor: executor, journal: journal, logger: logger, semaphore: make(chan struct{}, cfg.MaxConcurrency), opTimeout: cfg.OperationTimeout}, nil
}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/livez" {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "method not allowed", Permanent: true})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if r.URL.Path == "/readyz" {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "method not allowed", Permanent: true})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		return
	}

	operation := ""
	switch r.URL.Path {
	case "/v1/provision":
		operation = "provision"
	case "/v1/delete":
		operation = "delete"
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{Error: "method not allowed", Permanent: true})
		return
	}
	mediaType, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || mediaType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, errorResponse{Error: "content type must be application/json", Permanent: true})
		return
	}
	job, err := decodeJob(w, r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error(), Permanent: true})
		return
	}
	if r.Header.Get("Idempotency-Key") != job.ID {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Idempotency-Key must match job ID", Permanent: true})
		return
	}
	if job.Payload.Region != h.region {
		writeJSON(w, http.StatusUnprocessableEntity, errorResponse{Error: "job region does not match this host agent", Permanent: true})
		return
	}
	if _, err := ValidateComputeJob(job, operation); err != nil {
		writeOperationError(w, err)
		return
	}

	select {
	case h.semaphore <- struct{}{}:
		defer func() { <-h.semaphore }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.opTimeout)
	defer cancel()
	result, err := h.journal.Execute(ctx, job, func(ctx context.Context) (contract.Result, error) {
		if operation == "provision" {
			return h.executor.Provision(ctx, job)
		}
		if err := h.executor.Delete(ctx, job); err != nil {
			return contract.Result{}, err
		}
		return contract.Result{ExternalResourceID: job.Payload.ExternalResourceID}, nil
	})
	if err != nil {
		h.logger.ErrorContext(ctx, "host_agent_operation_failed", slog.String("job_id", job.ID), slog.String("resource_id", job.ResourceID), slog.String("operation", operation), slog.Any("error", err))
		writeOperationError(w, err)
		return
	}
	h.logger.InfoContext(ctx, "host_agent_operation_completed", slog.String("job_id", job.ID), slog.String("resource_id", job.ResourceID), slog.String("operation", operation), slog.String("organization_id", job.OrganizationID), slog.String("project_id", job.ProjectID))
	writeJSON(w, http.StatusOK, result)
}

func decodeJob(w http.ResponseWriter, r *http.Request) (contract.Job, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOperationBody)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var job contract.Job
	if err := decoder.Decode(&job); err != nil {
		return contract.Job{}, fmt.Errorf("decode provisioning job: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return contract.Job{}, fmt.Errorf("request must contain exactly one JSON object")
		}
		return contract.Job{}, fmt.Errorf("decode trailing request data: %w", err)
	}
	return job, nil
}

func writeOperationError(w http.ResponseWriter, err error) {
	message := strings.TrimSpace(err.Error())
	if len(message) > 512 {
		message = message[:512]
	}
	permanent := contract.IsPermanent(err)
	status := http.StatusServiceUnavailable
	if permanent {
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, errorResponse{Error: message, Permanent: permanent})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type Server struct {
	config Config
	http   *http.Server
}

func NewServer(cfg Config, handler http.Handler) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if handler == nil {
		return nil, ErrNotConfigured
	}
	tlsConfig, err := cfg.ServerTLSConfig()
	if err != nil {
		return nil, err
	}
	return &Server{config: cfg, http: &http.Server{
		Addr: cfg.ListenAddr, Handler: handler, TLSConfig: tlsConfig,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: cfg.OperationTimeout + 10*time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}}, nil
}

func (s *Server) Run(ctx context.Context) error {
	if s == nil || s.http == nil {
		return ErrNotConfigured
	}
	listener, err := net.Listen("tcp", s.config.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen for host agent requests: %w", err)
	}
	tlsListener := tls.NewListener(listener, s.http.TLSConfig)
	errCh := make(chan error, 1)
	go func() { errCh <- s.http.Serve(tlsListener) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.http.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown host agent HTTP server: %w", err)
		}
		err := <-errCh
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
