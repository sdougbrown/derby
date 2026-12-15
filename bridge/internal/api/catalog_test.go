package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func seedCatalogState(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.PrepareV2Root(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func newUploadHandler(t *testing.T, root string, now func() time.Time) (http.Handler, *CatalogService) {
	t.Helper()
	cfg, err := config.Default(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	service, err := NewCatalogService(CatalogOptions{Config: cfg, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ReconcileInterruptedUploads(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	service.BindUploadRoutes(mux)
	return WithRequestID(mux), service
}

func uploadRequest(t *testing.T, server http.Handler, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, nil)
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		request = httptest.NewRequest(method, path, bytes.NewReader(data))
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

func assertErrorRecorder(t *testing.T, recorder *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status = %d, want %d body=%s", recorder.Code, status, recorder.Body.String())
	}
	var envelope ErrorEnvelope
	decodeJSONResponse(t, recorder, &envelope)
	if envelope.Error.Code != code || envelope.Error.RequestID == "" {
		t.Fatalf("error = %+v, want code %q with request id", envelope.Error, code)
	}
}

func decodeJSONResponse(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("unmarshal %s: %v", rec.Body.String(), err)
	}
}

func mustReadJSON[T any](t *testing.T, path string) T {
	t.Helper()
	value, err := store.ReadJSON[T](path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return value
}

func mustWriteJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := store.WriteJSONAtomic(path, value); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
