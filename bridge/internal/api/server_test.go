package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"log/slog"

	"github.com/sdougbrown/derby/bridge/internal/auth"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type echoRequest struct {
	Name string `json:"name"`
}

func TestHealthAndErrorEnvelopesIncludeRequestID(t *testing.T) {
	t.Parallel()

	server, _ := newTestServer(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("health status = %d", recorder.Code)
	}
	requestID := recorder.Header().Get("X-Request-ID")
	if requestID == "" {
		t.Fatal("missing X-Request-ID header")
	}
	var success struct {
		Data map[string]any `json:"data"`
	}
	decodeResponse(t, recorder, &success)
	if success.Data["service"] != "derby" || success.Data["version"] != "test" {
		t.Fatalf("unexpected health payload: %#v", success.Data)
	}

	authReq := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	authRecorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(authRecorder, authReq)
	if authRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", authRecorder.Code)
	}
	var failure ErrorEnvelope
	decodeResponse(t, authRecorder, &failure)
	if failure.Error.RequestID == "" || failure.Error.RequestID != authRecorder.Header().Get("X-Request-ID") {
		t.Fatalf("error request id mismatch: %#v", failure)
	}
}

func TestNewServerProtectsAPIWithoutBearer(t *testing.T) {
	t.Parallel()

	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	bindRoutes := RouteBinder(func(_ *http.ServeMux, authenticated *http.ServeMux) {
		authenticated.HandleFunc("/api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
			WriteData(w, r, http.StatusOK, map[string]string{"request_id": RequestID(r.Context())})
		})
	})
	server, err := NewServer(ServerOptions{Config: cfg, Version: "test", Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), BindRoutes: bindRoutes})
	if err != nil {
		t.Fatalf("NewServer returned error: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer fake-stage2-token")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", recorder.Code)
	}
	var envelope ErrorEnvelope
	decodeResponse(t, recorder, &envelope)
	if envelope.Error.Code != "unauthenticated" {
		t.Fatalf("error = %#v", envelope.Error)
	}
}

func TestBearerAuthRejectsMalformedHeadersAndEchoesProvidedRequestID(t *testing.T) {
	t.Parallel()

	server, _ := newTestServer(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set("Authorization", "Basic nope")
	req.Header.Set("X-Request-ID", "req_client_supplied")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", recorder.Code)
	}
	if recorder.Header().Get("X-Request-ID") != "req_client_supplied" {
		t.Fatalf("request id = %q", recorder.Header().Get("X-Request-ID"))
	}
}

func TestLongRequestIDIsReplacedWithGeneratedValue(t *testing.T) {
	t.Parallel()

	server, _ := newTestServer(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer fake-stage2-token")
	req.Header.Set("X-Request-ID", strings.Repeat("x", maxRequestIDLength+1))
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	got := recorder.Header().Get("X-Request-ID")
	if got == "" {
		t.Fatal("missing request id response header")
	}
	if len(got) > maxRequestIDLength {
		t.Fatalf("request id length = %d", len(got))
	}
	if got == strings.Repeat("x", maxRequestIDLength+1) {
		t.Fatalf("request id not regenerated")
	}
	var envelope struct {
		Data struct {
			RequestID string `json:"request_id"`
		} `json:"data"`
	}
	decodeResponse(t, recorder, &envelope)
	if envelope.Data.RequestID != got {
		t.Fatalf("request id mismatch: header=%q body=%q", got, envelope.Data.RequestID)
	}
}

func TestDecodeJSONBodyEnforcesBodyLimitsAndTruncation(t *testing.T) {
	t.Parallel()

	server, _ := newTestServer(t, nil)
	good := httptest.NewRequest(http.MethodPost, "/api/v1/echo", strings.NewReader(`{"name":"derby"}`))
	good.Header.Set("Authorization", "Bearer fake-stage2-token")
	goodRecorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(goodRecorder, good)
	if goodRecorder.Code != http.StatusOK {
		t.Fatalf("good status = %d", goodRecorder.Code)
	}

	tooLargeBody := `{"name":"` + strings.Repeat("x", 1100) + `"}`
	tooLarge := httptest.NewRequest(http.MethodPost, "/api/v1/echo", strings.NewReader(tooLargeBody))
	tooLarge.Header.Set("Authorization", "Bearer fake-stage2-token")
	tooLargeRecorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(tooLargeRecorder, tooLarge)
	if tooLargeRecorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large status = %d", tooLargeRecorder.Code)
	}
	var tooLargeEnvelope ErrorEnvelope
	decodeResponse(t, tooLargeRecorder, &tooLargeEnvelope)
	if tooLargeEnvelope.Error.Code != "request_body_too_large" {
		t.Fatalf("too large error = %#v", tooLargeEnvelope.Error)
	}

	truncated := httptest.NewRequest(http.MethodPost, "/api/v1/echo", strings.NewReader(`{"name":`))
	truncated.Header.Set("Authorization", "Bearer fake-stage2-token")
	truncatedRecorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(truncatedRecorder, truncated)
	if truncatedRecorder.Code != http.StatusBadRequest {
		t.Fatalf("truncated status = %d", truncatedRecorder.Code)
	}
	var truncatedEnvelope ErrorEnvelope
	decodeResponse(t, truncatedRecorder, &truncatedEnvelope)
	if truncatedEnvelope.Error.Message != "request body is truncated" {
		t.Fatalf("truncated error = %#v", truncatedEnvelope.Error)
	}
}

func TestStructuredLogsRedactAuthorization(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	server, _ := newTestServer(t, &serverTestOptions{logger: logger})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer fake-stage2-token")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	output := logs.String()
	if !strings.Contains(output, "[REDACTED]") {
		t.Fatalf("expected redaction in logs: %s", output)
	}
	if strings.Contains(output, "fake-stage2-token") {
		t.Fatalf("token leaked in logs: %s", output)
	}
	if !strings.Contains(output, "request_id") {
		t.Fatalf("request_id missing from logs: %s", output)
	}
}

func TestGracefulShutdownWaitsForInFlightRequest(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	server, _ := newTestServer(t, &serverTestOptions{
		bindRoutes: func(public, authenticated *http.ServeMux) {
			authenticated.HandleFunc("/api/v1/slow", func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-release
				WriteData(w, r, http.StatusOK, map[string]string{"ok": "true"})
			})
		},
	})
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go runServer()

	req, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/api/v1/slow", nil)
	if err != nil {
		t.Fatalf("NewRequest returned error: %v", err)
	}
	req.Header.Set("Authorization", "Bearer fake-stage2-token")
	responseCh := make(chan error, 1)
	go func() {
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		responseCh <- err
	}()
	<-started

	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- server.Shutdown(context.Background())
	}()
	select {
	case err := <-shutdownDone:
		t.Fatalf("Shutdown returned early: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	close(release)
	if err := <-shutdownDone; err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}
	if err := <-responseCh; err != nil {
		t.Fatalf("request returned error: %v", err)
	}
}

func TestShutdownTimeoutRetainsStateRootLock(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("AcquireStateRootLock returned error: %v", err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	server, _ := newTestServer(t, &serverTestOptions{
		stateLock: lock,
		bindRoutes: func(public, authenticated *http.ServeMux) {
			authenticated.HandleFunc("/api/v1/block-lock", func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-release
				WriteData(w, r, http.StatusOK, map[string]bool{"ok": true})
			})
		},
	})
	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go runServer()
	request, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/api/v1/block-lock", nil)
	if err != nil {
		t.Fatalf("NewRequest returned error: %v", err)
	}
	request.Header.Set("Authorization", "Bearer fake-stage2-token")
	responseDone := make(chan error, 1)
	go func() {
		resp, requestErr := client.Do(request)
		if requestErr == nil {
			resp.Body.Close()
		}
		responseDone <- requestErr
	}()
	<-started

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err == nil {
		t.Fatal("expected shutdown timeout")
	}
	if second, err := store.AcquireStateRootLock(root); err == nil {
		_ = second.Close()
		t.Fatal("state lock was released while the server still had an active request")
	}
	close(release)
	if err := <-responseDone; err != nil {
		t.Fatalf("request returned error: %v", err)
	}
	if err := server.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown returned error: %v", err)
	}
	second, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("state lock remained held after successful shutdown: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second lock: %v", err)
	}
}

func TestShutdownHookFailureRetainsLockAndCanRetry(t *testing.T) {
	root := t.TempDir()
	lock, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	server, _ := newTestServer(t, &serverTestOptions{stateLock: lock, beforeShutdown: func(context.Context) error {
		calls++
		if calls == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}})
	if err := server.Shutdown(context.Background()); err == nil {
		t.Fatal("expected shutdown hook error")
	}
	if second, err := store.AcquireStateRootLock(root); err == nil {
		_ = second.Close()
		t.Fatal("state lock released after runtime shutdown failure")
	}
	if err := server.Shutdown(context.Background()); err != nil {
		t.Fatalf("retry shutdown: %v", err)
	}
	second, err := store.AcquireStateRootLock(root)
	if err != nil {
		t.Fatalf("state lock retained after successful retry: %v", err)
	}
	_ = second.Close()
}

func TestServerLimitsExposeTimeoutsAndBoundConcurrency(t *testing.T) {
	t.Parallel()

	var active atomic.Int32
	startedFirst := make(chan struct{})
	allowFirst := make(chan struct{})
	secondEntered := make(chan struct{}, 1)
	server, cfg := newTestServer(t, &serverTestOptions{
		configMutator: func(cfg *config.Config) {
			cfg.Limits.HTTP.MaxConcurrentRequests = 1
			cfg.Limits.HTTP.ReadTimeoutSeconds = 7
			cfg.Limits.HTTP.WriteTimeoutSeconds = 8
			cfg.Limits.HTTP.IdleTimeoutSeconds = 9
			cfg.Limits.HTTP.MaxRequestHeaderBytes = 4096
		},
		bindRoutes: func(public, authenticated *http.ServeMux) {
			authenticated.HandleFunc("/api/v1/concurrency", func(w http.ResponseWriter, r *http.Request) {
				current := active.Add(1)
				defer active.Add(-1)
				if current > 1 {
					t.Errorf("active handlers = %d, want <= 1", current)
				}
				select {
				case startedFirst <- struct{}{}:
				default:
					secondEntered <- struct{}{}
				}
				<-allowFirst
				WriteData(w, r, http.StatusOK, map[string]bool{"ok": true})
			})
		},
	})
	if server.HTTPServer().ReadTimeout != 7*time.Second || server.HTTPServer().WriteTimeout != 8*time.Second || server.HTTPServer().IdleTimeout != 9*time.Second {
		t.Fatalf("unexpected timeouts: %#v", server.HTTPServer())
	}
	if server.HTTPServer().MaxHeaderBytes != 4096 {
		t.Fatalf("MaxHeaderBytes = %d", server.HTTPServer().MaxHeaderBytes)
	}

	listener, client, runServer := serveTestServer(t, server)
	defer listener.Close()
	go runServer()

	request := func() *http.Request {
		req, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/api/v1/concurrency", nil)
		if err != nil {
			t.Fatalf("NewRequest returned error: %v", err)
		}
		req.Header.Set("Authorization", "Bearer fake-stage2-token")
		return req
	}
	firstDone := make(chan error, 1)
	go func() {
		resp, err := client.Do(request())
		if err == nil {
			resp.Body.Close()
		}
		firstDone <- err
	}()
	<-startedFirst
	secondDone := make(chan error, 1)
	go func() {
		resp, err := client.Do(request())
		if err == nil {
			resp.Body.Close()
		}
		secondDone <- err
	}()
	select {
	case <-secondEntered:
		t.Fatal("second request entered before first finished")
	case <-time.After(75 * time.Millisecond):
	}
	allowFirst <- struct{}{}
	if err := <-firstDone; err != nil {
		t.Fatalf("first request error: %v", err)
	}
	allowFirst <- struct{}{}
	if err := <-secondDone; err != nil {
		t.Fatalf("second request error: %v", err)
	}
	_ = cfg
}

type serverTestOptions struct {
	logger         *slog.Logger
	bindRoutes     RouteBinder
	configMutator  func(*config.Config)
	stateLock      *store.StateRootLock
	beforeShutdown func(context.Context) error
}

func newTestServer(t *testing.T, opts *serverTestOptions) (*Server, config.Config) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Limits.HTTP.MaxJSONBodyBytes = 1024
	if opts != nil && opts.configMutator != nil {
		opts.configMutator(&cfg)
	}
	bearer, err := auth.NewBearer("fake-stage2-token")
	if err != nil {
		t.Fatalf("auth.NewBearer returned error: %v", err)
	}
	bindRoutes := RouteBinder(func(public, authenticated *http.ServeMux) {
		authenticated.HandleFunc("/api/v1/ping", func(w http.ResponseWriter, r *http.Request) {
			WriteData(w, r, http.StatusOK, map[string]string{"request_id": RequestID(r.Context())})
		})
		authenticated.HandleFunc("/api/v1/echo", func(w http.ResponseWriter, r *http.Request) {
			var payload echoRequest
			if apiErr := DecodeJSONBody(w, r, int64(cfg.Limits.HTTP.MaxJSONBodyBytes), &payload); apiErr != nil {
				WriteError(w, r, apiErr)
				return
			}
			WriteData(w, r, http.StatusOK, map[string]string{"name": payload.Name})
		})
		if opts != nil && opts.bindRoutes != nil {
			opts.bindRoutes(public, authenticated)
		}
	})
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if opts != nil && opts.logger != nil {
		logger = opts.logger
	}
	var stateLock *store.StateRootLock
	if opts != nil {
		stateLock = opts.stateLock
	}
	var beforeShutdown func(context.Context) error
	if opts != nil {
		beforeShutdown = opts.beforeShutdown
	}
	server, err := NewServer(ServerOptions{Config: cfg, Version: "test", Bearer: bearer, Logger: logger, BindRoutes: bindRoutes, StateLock: stateLock, BeforeShutdown: beforeShutdown})
	if err != nil {
		t.Fatalf("NewServer returned error: %v", err)
	}
	return server, cfg
}

func serveTestServer(t *testing.T, server *Server) (net.Listener, *http.Client, func() error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen returned error: %v", err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	return listener, client, func() error { return server.Serve(listener) }
}

func decodeResponse(t *testing.T, recorder *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(recorder.Body.Bytes(), dst); err != nil {
		t.Fatalf("Unmarshal returned error: %v (%s)", err, recorder.Body.String())
	}
}
