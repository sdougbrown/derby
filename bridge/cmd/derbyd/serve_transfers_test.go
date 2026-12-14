package main

import (
	"bytes"
	"encoding/json"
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
