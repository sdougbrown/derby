package main

import (
	"bufio"
	"encoding/json"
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
	ext := derbyExtension{catalog: seedReadCatalog(t, cfg, root)}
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

func TestSourcePatchReplayAndAuditRecovery(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root)
	ext := derbyExtension{catalog: catalog}
	params := map[string]string{"path": "README.md", "original_sha256": originalSHA, "new_text": "Updated\n"}
	key := "key-patch-parity"
	rpcPatch := func() (any, string) {
		params["project_id"], params["idempotency_key"] = "derby", key
		got, rpcErr := ext.Dispatch("derby/source.patch", writeFixtureJSON(t, params), nil)
		delete(params, "project_id")
		delete(params, "idempotency_key")
		if rpcErr != nil {
			return nil, rpcDataCode(rpcErr.Data)
		}
		return got, ""
	}
	lp := filepath.Join(cfg.Roots.StateRoot, "ledger")
	mustReadFixture(t, os.Rename(lp, lp+".saved"))
	mustReadFixture(t, os.WriteFile(lp, nil, 0600))
	if _, code := rpcPatch(); code != "execution_uncertain" {
		t.Fatalf("initial patch error: %s", code)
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
	replay, code := rpcPatch()
	if code != "" {
		t.Fatal(code)
	}
	var view map[string]any
	mustReadFixture(t, json.Unmarshal(writeFixtureJSON(t, replay), &view))
	if view["idempotency_replayed"] != true {
		t.Fatal("missing replay marker")
	}
	assertReadJSON(t, writeFixtureJSON(t, got), writeFixtureJSON(t, replay))
	key = "key-patch-stale-parity"
	if _, code := rpcPatch(); code != "stale_content" {
		t.Fatal(code)
	}

}

func TestProjectRegisterRpcRegistersAndRefusesDuplicates(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root)
	ext := derbyExtension{catalog: catalog}
	second := filepath.Join(filepath.Dir(root), "second")
	mustReadFixture(t, os.Mkdir(second, 0o700))
	params, err := json.Marshal(map[string]string{
		"project_id": "second",
		"root_path":  second,
		"name":       "Second",
	})
	mustReadFixture(t, err)
	got, rpcErr := ext.Dispatch("derby/projects.register", params, nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	view, ok := got.(map[string]any)
	if !ok || view["id"] != "second" || view["name"] != "Second" || view["source_path_display"] != second {
		t.Fatalf("register reply = %#v", got)
	}
	projects, err := catalog.RegisteredProjects()
	mustReadFixture(t, err)
	if len(projects) != 2 {
		t.Fatalf("registered projects = %d, want 2", len(projects))
	}
	if _, rpcErr := ext.Dispatch("derby/projects.register", params, nil); rpcErr == nil || rpcDataCode(rpcErr.Data) != "conflict" {
		t.Fatalf("duplicate register = %v, want conflict", rpcErr)
	}
	bad, err := json.Marshal(map[string]string{
		"project_id": "Bad Slug",
		"root_path":  second,
	})
	mustReadFixture(t, err)
	if _, rpcErr := ext.Dispatch("derby/projects.register", bad, nil); rpcErr == nil || rpcDataCode(rpcErr.Data) != "invalid_request" {
		t.Fatalf("bad slug register = %v, want invalid_request", rpcErr)
	}
}
