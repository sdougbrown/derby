package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"github.com/sdougbrown/derby/bridge/internal/uploads"
)

func TestReserveUploadFixture(t *testing.T) {
	path := filepath.Join("..", "..", "..", "contracts", "derby", "fixtures", "reserve-mixed-case-media.json")
	raw, err := os.ReadFile(path)
	mustReadFixture(t, err)
	var fixture struct {
		Request struct {
			Method, Path string
			Headers      map[string]string
		}
		Body     json.RawMessage `json:"request_body"`
		Response struct {
			Status int
			Body   map[string]any
		}
	}
	mustReadFixture(t, json.Unmarshal(raw, &fixture))
	for _, mode := range []struct {
		name string
		v2   bool
	}{{"v1", false}, {"v2", true}} {
		t.Run(mode.name, func(t *testing.T) {
			cfg := readFixtureConfig(t, privateTestRoot(t))
			if !mode.v2 {
				mustReadFixture(t, store.PrepareV2Root(cfg.Roots.StateRoot))
				path := filepath.Join(cfg.Roots.StateRoot, "version.json")
				v, err := store.ReadJSON[store.VersionStore](path)
				mustReadFixture(t, err)
				v.SchemaVersion = store.VersionSchema
				mustReadFixture(t, store.WriteJSONAtomic(path, v))
				header := domain.StoreHeader{SchemaVersion: store.BackendsSchema, DeploymentID: v.DeploymentID, ActivationEpoch: v.ActivationEpoch, UpdatedAt: v.ActivatedAt}
				mustReadFixture(t, store.WriteJSONAtomic(filepath.Join(cfg.Roots.StateRoot, "backends.json"), store.BackendCatalog{StoreHeader: header, CapabilityRevision: 1}))
				header.SchemaVersion = store.RunPresetsSchema
				mustReadFixture(t, store.WriteJSONAtomic(filepath.Join(cfg.Roots.StateRoot, "run-presets.json"), store.RunPresetCatalog{StoreHeader: header}))
			}
			now, err := time.Parse(time.RFC3339, fixtureTime)
			mustReadFixture(t, err)
			catalog, err := api.NewCatalogService(api.CatalogOptions{V2: mode.v2, Config: cfg, Now: func() time.Time { return now }})
			mustReadFixture(t, err)
			mux := http.NewServeMux()
			catalog.BindUploadRoutes(mux)
			for i := 0; i < 2; i++ {
				req := httptest.NewRequest(fixture.Request.Method, fixture.Request.Path, bytes.NewReader(fixture.Body))
				for key, value := range fixture.Request.Headers {
					req.Header.Set(key, value)
				}
				w := httptest.NewRecorder()
				api.WithRequestID(mux).ServeHTTP(w, req)
				var body map[string]any
				mustReadFixture(t, json.Unmarshal(w.Body.Bytes(), &body))
				if w.Code != fixture.Response.Status || !reflect.DeepEqual(body, fixture.Response.Body) || (w.Header().Get("Idempotency-Replayed") == "true") != (i == 1) {
					t.Fatalf("reservation %d: %d %v %s", i, w.Code, w.Header(), w.Body)
				}
			}
		})
	}
}

func reserveImage(t *testing.T, exchange func(string, string, io.Reader, map[string]string) (int, []byte), key string, content []byte) string {
	t.Helper()
	status, body := exchange("POST", "/api/v1/uploads", bytes.NewBufferString(fmt.Sprintf(`{"filename":"photo.png","media_type":"image/png","size_bytes":%d}`, len(content))), map[string]string{"Idempotency-Key": key})
	if status != http.StatusCreated {
		t.Fatalf("reserve image: %d %s", status, body)
	}
	var reserved struct{ Data struct{ ID string } }
	mustReadFixture(t, json.Unmarshal(body, &reserved))
	return reserved.Data.ID
}

func TestAttachmentResolverReadsOrderedBatch(t *testing.T) {
	cfg := readFixtureConfig(t, privateTestRoot(t))
	catalog, err := api.NewCatalogService(api.CatalogOptions{V2: true, Config: cfg})
	mustReadFixture(t, err)
	mux := http.NewServeMux()
	catalog.BindUploadRoutes(mux)
	exchange := func(method, path string, body io.Reader, headers map[string]string) (int, []byte) {
		r := httptest.NewRequest(method, path, body)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	left, right := []byte("\x89PNG\r\n\x1a\nleft"), []byte("\x89PNG\r\n\x1a\nright")
	put := func(key string, content []byte) string {
		id := reserveImage(t, exchange, key, content)
		status, body := exchange("PUT", "/api/v1/uploads/"+id, bytes.NewReader(content), map[string]string{"Content-Type": "application/octet-stream"})
		if status != http.StatusCreated {
			t.Fatalf("PUT: %d %s", status, body)
		}
		return id
	}
	a, b := put("ordered-a", left), put("ordered-b", right)
	got, err := catalog.ResolveAttachments(t.Context(), "session", []string{b, a, b})
	mustReadFixture(t, err)
	if !reflect.DeepEqual(got, [][]byte{right, left, right}) {
		t.Fatal("resolver changed the attachment order")
	}
	if got, err := catalog.ResolveAttachments(t.Context(), "session", []string{a, "upl_0000000000000000"}); err == nil || got != nil {
		t.Fatal("resolver returned part of a batch")
	}
	// The same records remain published after either resolution result.
	for _, id := range []string{a, b} {
		status, body := exchange("GET", "/api/v1/uploads/"+id, nil, nil)
		if status != http.StatusOK || !bytes.Contains(body, []byte(`"state":"published"`)) {
			t.Fatalf("status after lookup: %d %s", status, body)
		}
	}
}

func TestUploadStatusExpiresBeforeSweep(t *testing.T) {
	cfg := readFixtureConfig(t, privateTestRoot(t))
	now := readFixtureTime(t)
	catalog, err := api.NewCatalogService(api.CatalogOptions{V2: true, Config: cfg, Now: func() time.Time { return now }})
	mustReadFixture(t, err)
	mux := http.NewServeMux()
	catalog.BindUploadRoutes(mux)
	exchange := func(method, path string, body io.Reader, headers map[string]string) (int, []byte) {
		r := httptest.NewRequest(method, path, body)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	image := []byte("\x89PNG\r\n\x1a\nimage")
	put := func(key string) string {
		id := reserveImage(t, exchange, key, image)
		status, body := exchange("PUT", "/api/v1/uploads/"+id, bytes.NewReader(image), map[string]string{"Content-Type": "application/octet-stream"})
		if status != 201 {
			t.Fatalf("PUT: %d %s", status, body)
		}
		return id
	}
	id, retained := put("expiring"), put("retained-image")
	for range 2 {
		mustReadFixture(t, catalog.RetainUploads([]string{retained, retained}, uploads.Retention{SessionID: "session", SubmissionID: "sub", InputID: "input"}))
	}
	now = now.Add(time.Duration(cfg.Limits.Uploads.UnclaimedRetentionSeconds) * time.Second)
	status, body := exchange("GET", "/api/v1/uploads/"+id, nil, nil)
	if status != 200 || !bytes.Contains(body, []byte(`"state":"expired"`)) {
		t.Fatalf("expired status: %d %s", status, body)
	}
	status, _ = exchange("GET", "/api/v1/media/med_"+id[4:], nil, nil)
	if status != 404 {
		t.Fatalf("expired media status: %d", status)
	}
	if _, err := catalog.ResolveAttachments(t.Context(), "session", []string{id}); err == nil {
		t.Fatal("resolved expired bytes")
	}
	now = now.Add(2 * time.Minute)
	mustReadFixture(t, catalog.SweepExpiredUploads())
	status, body = exchange("GET", "/api/v1/uploads/"+id, nil, nil)
	if status != 200 || !bytes.Contains(body, []byte(`"state":"expired"`)) {
		t.Fatalf("swept status: %d %s", status, body)
	}
	if _, err := os.Stat(filepath.Join(cfg.Roots.StateRoot, "uploads", id+".bin")); !os.IsNotExist(err) {
		t.Fatalf("expired bytes not swept: %v", err)
	}
	status, body = exchange("GET", "/api/v1/uploads/"+retained, nil, nil)
	if status != 200 || !bytes.Contains(body, []byte(`"state":"retained"`)) || !bytes.Contains(body, []byte(`"input_id":"input"`)) {
		t.Fatalf("retained receipt: %d %s", status, body)
	}
	status, body = exchange("GET", "/api/v1/media/med_"+retained[4:], nil, nil)
	if status != 200 || !bytes.Equal(body, image) {
		t.Fatalf("retained bytes after sweep: %d", status)
	}
}
