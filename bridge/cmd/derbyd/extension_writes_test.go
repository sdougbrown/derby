package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixtures(t *testing.T, match func(readFixtureFrame) bool, run func(*testing.T, readFixtureFrame, readFixtureFrame)) {
	t.Helper()
	for _, label := range []string{"valid", "invalid"} {
		file, err := os.Open(filepath.Join("..", "..", "..", "contracts", "derby", "fixtures", label+".ndjson"))
		mustReadFixture(t, err)
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 4096), 2<<20)
		for scanner.Scan() {
			var request, want readFixtureFrame
			mustReadFixture(t, json.Unmarshal(scanner.Bytes(), &request))
			if request.Method == "" || len(request.ID) == 0 {
				continue
			}
			if !scanner.Scan() {
				t.Fatal("missing fixture response")
			}
			mustReadFixture(t, json.Unmarshal(scanner.Bytes(), &want))
			if !match(request) {
				continue
			}
			name := strings.Trim(string(request.ID), `"`)
			t.Run(label+"/"+name, func(t *testing.T) {
				if strings.HasSuffix(name, "/invalid_reply") || strings.HasSuffix(name, "/decoder_only") {
					t.Skip("decoder-only fixture")
				}
				run(t, request, want)
			})
		}
		mustReadFixture(t, scanner.Err())
		mustReadFixture(t, file.Close())
	}
}

func TestSourcePatchFixtures(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root, true)}
	writeFixtures(t, func(r readFixtureFrame) bool { return r.Method == "derby/source.patch" }, func(t *testing.T, r, want readFixtureFrame) {
		name := strings.Trim(string(r.ID), `"`)
		prepareReadExchange(t, cfg, ext.catalog, root, name)
		if strings.HasSuffix(name, "/execution_uncertain") {
			writeReadFixture(t, root, "README.md", "Original")
			swapReadFixture(t, filepath.Join(cfg.Roots.StateRoot, "ledger"), filepath.Join(cfg.Roots.StateRoot, "ledger.saved"))
			mustReadFixture(t, os.WriteFile(filepath.Join(cfg.Roots.StateRoot, "ledger"), nil, 0600))
			t.Cleanup(func() { mustReadFixture(t, os.Remove(filepath.Join(cfg.Roots.StateRoot, "ledger"))) })
		}
		got, rpcErr := ext.Dispatch(r.Method, r.Params, nil)
		assertReadError(t, rpcErr, want.Error)
		if want.Error == nil {
			assertReadJSON(t, writeFixtureJSON(t, got), want.Result)
		}
	})
}

const originalSHA = "88d759ea02cef4b82885c6c620473162757c75522805707c20e2be76a40a2825"

func writeFixtureJSON(t *testing.T, data any) []byte {
	t.Helper()
	body, err := json.Marshal(data)
	mustReadFixture(t, err)
	return body
}

func TestSourcePatchHTTPParityAndAuditRecovery(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root, true)
	ext := derbyExtension{catalog: catalog}
	mux := http.NewServeMux()
	catalog.BindRoutes(nil, mux)
	params := map[string]string{"path": "README.md", "original_sha256": originalSHA, "new_text": "Updated\n"}
	key := "key-patch-parity"
	httpPatch := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPatch, "/api/v1/projects/derby/source/file", bytes.NewReader(writeFixtureJSON(t, params)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	rpcPatch := func() (any, string) {
		params["project_id"], params["idempotency_key"] = "derby", key
		got, rpcErr := ext.Dispatch("derby/source.patch", writeFixtureJSON(t, params), nil)
		delete(params, "project_id")
		delete(params, "idempotency_key")
		if rpcErr != nil {
			return nil, rpcErr.Data.Code
		}
		return got, ""
	}
	lp := filepath.Join(cfg.Roots.StateRoot, "ledger")
	mustReadFixture(t, os.Rename(lp, lp+".saved"))
	mustReadFixture(t, os.WriteFile(lp, nil, 0600))
	var envelope struct {
		Data  json.RawMessage
		Error *struct{ Code string }
	}
	mustReadFixture(t, json.Unmarshal(httpPatch().Body.Bytes(), &envelope))
	if envelope.Error == nil || envelope.Error.Code != "execution_uncertain" {
		t.Fatalf("HTTP error: %+v", envelope.Error)
	}
	if _, code := rpcPatch(); code != "execution_uncertain" {
		t.Fatalf("RPC error: %s", code)
	}
	f := filepath.Join(root, "README.md")
	before, err := os.Stat(f)
	mustReadFixture(t, err)
	mustReadFixture(t, os.Remove(lp))
	mustReadFixture(t, os.Rename(lp+".saved", lp))
	got, code := rpcPatch()
	if code != "" {
		t.Fatal(code)
	}
	after, err := os.Stat(f)
	mustReadFixture(t, err)
	if !os.SameFile(before, after) {
		t.Fatal("recovery replaced the file again")
	}
	w := httpPatch()
	mustReadFixture(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	if w.Code != http.StatusOK || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("HTTP replay: %d %s", w.Code, w.Body.Bytes())
	}
	var view map[string]any
	mustReadFixture(t, json.Unmarshal(envelope.Data, &view))
	view["idempotency_replayed"] = true
	assertReadJSON(t, writeFixtureJSON(t, got), writeFixtureJSON(t, view))
	key = "key-patch-stale-parity"
	if _, code := rpcPatch(); code != "stale_content" {
		t.Fatal(code)
	}
	mustReadFixture(t, json.Unmarshal(httpPatch().Body.Bytes(), &envelope))
	if envelope.Error == nil || envelope.Error.Code != "stale_content" {
		t.Fatalf("HTTP error: %+v", envelope.Error)
	}
}
