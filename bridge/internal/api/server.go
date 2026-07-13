package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/auth"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type contextKey string

const requestIDKey contextKey = "request_id"

type APIError struct {
	Status  int
	Code    string
	Message string
	Details any
	Err     error
}

type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

type ErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Details   any    `json:"details,omitempty"`
	RequestID string `json:"request_id"`
}

type SuccessEnvelope struct {
	Data any `json:"data"`
}

type HealthStatus struct {
	Degraded   bool
	StoreReady bool
}

type HealthFunc func(context.Context) (HealthStatus, *APIError)

type RouteBinder func(public, authenticated *http.ServeMux)

type ServerOptions struct {
	Config          config.Config
	Version         string
	Bearer          *auth.Bearer
	Logger          *slog.Logger
	Health          HealthFunc
	BindRoutes      RouteBinder
	ShutdownTimeout time.Duration
	StateLock       *store.StateRootLock
	BeforeDrain     func()
	BeforeShutdown  func(context.Context) error
}

const maxRequestIDLength = 128

type Server struct {
	handler         http.Handler
	httpServer      *http.Server
	version         string
	logger          *slog.Logger
	health          HealthFunc
	shutdownTimeout time.Duration
	draining        atomic.Bool
	stateLock       *store.StateRootLock
	stateLockOnce   sync.Once
	beforeDrain     func()
	beforeDrainOnce sync.Once
	beforeShutdown  func(context.Context) error
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func NewServer(opts ServerOptions) (*Server, error) {
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if opts.Health == nil {
		opts.Health = func(context.Context) (HealthStatus, *APIError) {
			return HealthStatus{StoreReady: true}, nil
		}
	}
	if opts.ShutdownTimeout <= 0 {
		opts.ShutdownTimeout = time.Duration(opts.Config.Limits.HTTP.WriteTimeoutSeconds) * time.Second
	}

	server := &Server{
		version:         opts.Version,
		logger:          opts.Logger,
		health:          opts.Health,
		shutdownTimeout: opts.ShutdownTimeout,
		stateLock:       opts.StateLock,
		beforeDrain:     opts.BeforeDrain,
		beforeShutdown:  opts.BeforeShutdown,
	}

	publicMux := http.NewServeMux()
	authenticatedMux := http.NewServeMux()
	if opts.BindRoutes != nil {
		opts.BindRoutes(publicMux, authenticatedMux)
	}
	var protected http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := authenticatedMux.Handler(r)
		if pattern == "" {
			WriteError(w, r, &APIError{Status: http.StatusNotFound, Code: "not_found", Message: "resource not found"})
			return
		}
		authenticatedMux.ServeHTTP(w, r)
	})
	if opts.Bearer == nil {
		protected = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			WriteError(w, r, &APIError{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "missing or invalid bearer token", Err: auth.ErrMissingAuthorization})
		})
	} else {
		protected = opts.Bearer.Middleware(func(w http.ResponseWriter, r *http.Request, err error) {
			WriteError(w, r, &APIError{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "missing or invalid bearer token", Err: err})
		})(protected)
	}

	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/health":
			server.handleHealth(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/v1/"):
			protected.ServeHTTP(w, r)
		default:
			_, pattern := publicMux.Handler(r)
			if pattern == "" {
				WriteError(w, r, &APIError{Status: http.StatusNotFound, Code: "not_found", Message: "resource not found"})
				return
			}
			publicMux.ServeHTTP(w, r)
		}
	})

	handler := server.withRequestID(server.withLogging(server.withConcurrencyLimit(router, opts.Config.Limits.HTTP.MaxConcurrentRequests)))
	server.handler = handler
	server.httpServer = &http.Server{
		Addr:              opts.Config.Network.BindAddr,
		Handler:           handler,
		ReadTimeout:       time.Duration(opts.Config.Limits.HTTP.ReadTimeoutSeconds) * time.Second,
		ReadHeaderTimeout: time.Duration(opts.Config.Limits.HTTP.ReadTimeoutSeconds) * time.Second,
		WriteTimeout:      time.Duration(opts.Config.Limits.HTTP.WriteTimeoutSeconds) * time.Second,
		IdleTimeout:       time.Duration(opts.Config.Limits.HTTP.IdleTimeoutSeconds) * time.Second,
		MaxHeaderBytes:    opts.Config.Limits.HTTP.MaxRequestHeaderBytes,
	}
	return server, nil
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) HTTPServer() *http.Server {
	return s.httpServer
}

func (s *Server) Serve(listener net.Listener) error {
	if err := s.httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) ServeContext(ctx context.Context, listener net.Listener) error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- s.Serve(listener)
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()
		if err := s.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return <-errCh
	}
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.draining.Store(true)
	s.beforeDrainOnce.Do(func() {
		if s.beforeDrain != nil {
			s.beforeDrain()
		}
	})
	if err := s.httpServer.Shutdown(ctx); err != nil {
		return err
	}
	if s.beforeShutdown != nil {
		if err := s.beforeShutdown(ctx); err != nil {
			return err
		}
	}
	return s.releaseStateLock()
}

func (s *Server) releaseStateLock() error {
	if s == nil || s.stateLock == nil {
		return nil
	}
	var releaseErr error
	s.stateLockOnce.Do(func() {
		releaseErr = s.stateLock.Close()
		s.stateLock = nil
	})
	return releaseErr
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Code, e.Err)
	}
	return e.Code
}

func RequestID(ctx context.Context) string {
	requestID, _ := ctx.Value(requestIDKey).(string)
	return requestID
}

func DecodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) *APIError {
	if r.Body == nil {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body is required"}
	}
	body := http.MaxBytesReader(w, r.Body, maxBytes)
	defer body.Close()
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		var syntaxErr *json.SyntaxError
		switch {
		case errors.As(err, &maxErr):
			return &APIError{Status: http.StatusRequestEntityTooLarge, Code: "request_body_too_large", Message: "request body exceeds the configured limit"}
		case errors.Is(err, io.EOF):
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body is required"}
		case errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "unexpected EOF"):
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body is truncated"}
		case errors.As(err, &syntaxErr):
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body must be valid JSON"}
		default:
			return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body must match the expected schema", Err: err}
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return &APIError{Status: http.StatusBadRequest, Code: "invalid_request", Message: "request body must contain a single JSON value"}
	}
	return nil
}

func WriteData(w http.ResponseWriter, r *http.Request, status int, data any) {
	writeJSON(w, r, status, SuccessEnvelope{Data: data})
}

func WriteError(w http.ResponseWriter, r *http.Request, apiErr *APIError) {
	status := http.StatusInternalServerError
	if apiErr != nil && apiErr.Status != 0 {
		status = apiErr.Status
	}
	code := "internal_error"
	message := "internal server error"
	var details any
	if apiErr != nil {
		if apiErr.Code != "" {
			code = apiErr.Code
		}
		if apiErr.Message != "" {
			message = apiErr.Message
		}
		details = apiErr.Details
	}
	writeJSON(w, r, status, ErrorEnvelope{Error: ErrorBody{Code: code, Message: message, Details: details, RequestID: RequestID(r.Context())}})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		WriteError(w, r, &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: "service is shutting down"})
		return
	}
	status, apiErr := s.health(r.Context())
	if apiErr != nil {
		if apiErr.Status == 0 {
			apiErr.Status = http.StatusServiceUnavailable
		}
		if apiErr.Code == "" {
			apiErr.Code = "service_unavailable"
		}
		WriteError(w, r, apiErr)
		return
	}
	WriteData(w, r, http.StatusOK, map[string]any{
		"degraded":    status.Degraded,
		"service":     "derby",
		"store_ready": status.StoreReady,
		"version":     s.version,
	})
}

func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if requestID == "" || len(requestID) > maxRequestIDLength {
			requestID = newRequestID()
		}
		ctx := context.WithValue(r.Context(), requestIDKey, requestID)
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		authValue := ""
		if r.Header.Get("Authorization") != "" {
			authValue = "[REDACTED]"
		}
		s.logger.InfoContext(r.Context(), "http_request",
			slog.String("request_id", RequestID(r.Context())),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", status),
			slog.Int("response_bytes", recorder.bytes),
			slog.Int64("duration_ms", time.Since(startedAt).Milliseconds()),
			slog.String("authorization", authValue),
		)
	})
}

func (s *Server) withConcurrencyLimit(next http.Handler, limit int) http.Handler {
	if limit <= 0 {
		return next
	}
	sem := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-r.Context().Done():
			WriteError(w, r, &APIError{Status: http.StatusServiceUnavailable, Code: "service_unavailable", Message: "request cancelled before execution"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	written, err := w.ResponseWriter.Write(data)
	w.bytes += written
	return written, err
}

func (w *statusRecorder) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter {
	if w == nil {
		return nil
	}
	return w.ResponseWriter
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-ID", RequestID(r.Context()))
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func newRequestID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("req_%d", time.Now().UnixNano())
	}
	return "req_" + hex.EncodeToString(raw[:])
}
