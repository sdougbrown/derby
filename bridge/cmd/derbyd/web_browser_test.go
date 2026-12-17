//go:build derby_web

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/store"
	pooconfig "github.com/sdougbrown/poo/config"
	"github.com/sdougbrown/poo/server"
	"github.com/sdougbrown/poo/wire"
	"github.com/sdougbrown/poo/wire/conformance"
	"github.com/sdougbrown/poo/wire/protocol"
	"tailscale.com/client/tailscale/apitype"
)

func browserSettings(t *testing.T, seed bool) string {
	t.Helper()
	write := func(name string) conformance.ScriptedAnswer {
		return conformance.ScriptedAnswer{ToolCalls: []conformance.ToolCall{{
			Name: "write", Arguments: map[string]any{"path": name, "content": "fixture"},
		}}}
	}
	answers := []conformance.ScriptedAnswer{
		{Text: "fixture answer"},
		write("first.txt"), conformance.ScriptedAnswer{Text: "first turn complete"},
		write("second.txt"), conformance.ScriptedAnswer{Text: "second turn complete"},
		{Text: "received image"},
		{Text: "received files"},
		{Text: "received share"},
	}
	if seed {
		answers = append([]conformance.ScriptedAnswer{{Text: "seed answer"}}, answers...)
	}
	model := conformance.NewFakeEndpoint(answers...)
	t.Cleanup(model.Close)
	path := filepath.Join(t.TempDir(), "poo.json")
	mustReadFixture(t, model.WriteSettings(path, "fixture", 32768, map[string]any{
		"profile": "fixture",
		"profiles": map[string]any{"fixture": map[string]any{
			"base": "code", "permission": map[string]string{"unmatched": "ask"},
		}},
		"session": map[string]string{"dir": filepath.Join(filepath.Dir(path), "poo")},
		"models": map[string]any{"fixture": map[string]any{
			"endpoint": "fake", "model_id": "fixture", "api": "chat_completions", "tools_mode": "native",
			"ops": []string{"chat"}, "context_limit": 32768, "inputs": []string{"text", "image"},
		}},
	}))
	return path
}

func TestWebBrowser(t *testing.T) {
	if os.Getenv("DERBY_BROWSER") != "1" {
		t.Skip("SKIP: set DERBY_BROWSER=1 with Playwright Chromium installed")
	}
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Minute)
	defer stop()
	settings, err := pooconfig.Load(browserSettings(t, true))
	mustReadFixture(t, err)
	project := t.TempDir()
	cfg := readFixtureConfig(t, project)
	root := cfg.Roots.StateRoot
	mustReadFixture(t, store.PrepareV2Root(root))
	catalog, err := openV2Catalog(cfg, true)
	mustReadFixture(t, err)
	_, err = catalog.RegisterProject("demo", project, "Demo")
	mustReadFixture(t, err)
	srv, err := server.New(pooServerOptions(settings, pooconfig.Overrides{}, root, "test"))
	mustReadFixture(t, err)
	factory, err := newSessionFactory(srv, srv, catalog.RegisteredProjects, root, "")
	mustReadFixture(t, err)
	factory.requests = new(admissions)
	session, info, err := factory.Create(ctx, protocol.CreateParams{WorkingDir: "demo"}, wire.FactoryEnv{})
	mustReadFixture(t, err)
	run, err := session.Prompt(ctx, "seed question")
	mustReadFixture(t, err)
	_, err = session.WaitRun(ctx, run)
	mustReadFixture(t, err)
	mustReadFixture(t, errors.Join(session.Close(), info.Release()))

	// Reuse httptest's throwaway certificate. Only this test binary uses TCP.
	cert := httptest.NewTLSServer(http.NotFoundHandler())
	cert.Close()
	// Chromium's service worker loader does not inherit page-level TLS exceptions.
	key := sha256.Sum256(cert.Certificate().RawSubjectPublicKeyInfo)
	t.Setenv("DERBY_BROWSER_TEST_SPKI", base64.StdEncoding.EncodeToString(key[:]))
	ln, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: cert.TLS.Certificates})
	mustReadFixture(t, err)
	host := ln.Addr().String()
	origin := "https://" + host
	var admitted atomic.Bool
	owner := TailnetOwner{host: host, login: ownerLogin, log: slog.Default(), peers: whoIsFunc(func(context.Context, string) (*apitype.WhoIsResponse, error) {
		if admitted.Load() {
			return peer(ownerLogin), nil
		}
		return peer("other@example.net"), nil
	})}
	entry := ingress{Listener: ln, owner: owner, url: origin, web: packagedWeb(), closeNode: func() error { return nil }}
	// Simulate the peer changing between loading the bundle and upgrading.
	var refuseUpgrade atomic.Bool
	wsOwner := owner
	wsOwner.peers = whoIsFunc(func(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
		if refuseUpgrade.Load() {
			return peer("other@example.net"), nil
		}
		return owner.peers.WhoIs(ctx, addr)
	})
	done := make(chan error, 1)
	go func() {
		opts := serveOptions{checkOwner: func(OwnerCheck) OwnerCheck { return wsOwner }}
		done <- serveHTTP(ctx, opts, io.Discard, entry, factory, catalog, "test", func() error { return nil }, func() error { return nil })
	}()
	defer func() { stop(); mustReadFixture(t, <-done) }()

	client := cert.Client()
	checkBrowserRefusals(t, ctx, client, origin, origin)
	admitted.Store(true)
	checkBrowserRefusals(t, ctx, client, origin, "https://other.example.net", "null")
	// Verify every generated file over the actual mux, not just the variant
	// and fonts selected by this browser.
	assets := os.DirFS("../../../client/target/derby-web")
	mustReadFixture(t, fs.WalkDir(assets, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		want, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		r, err := http.NewRequestWithContext(ctx, "GET", origin+"/"+name, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(r)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 || !bytes.Equal(got, want) {
			return fmt.Errorf("packaged asset mismatch: %s (%s)", name, resp.Status)
		}
		return nil
	}))
	runBrowser(t, ctx, origin, "fixture")
	refuseUpgrade.Store(true)
	runBrowser(t, ctx, origin, "refused")
}

func checkBrowserRefusals(t *testing.T, ctx context.Context, client *http.Client, origin string, sources ...string) {
	t.Helper()
	for _, source := range sources {
		for _, route := range []struct{ method, path string }{
			{"GET", "/"}, {"GET", "/app_bg.wasm"}, {"GET", "/ws"}, {"GET", "/health"},
			{"POST", "/api/v1/pasted-files"}, {"POST", "/api/v1/uploads"}, {"PUT", "/api/v1/uploads/test"}, {"GET", "/api/v1/media/test"},
		} {
			r, err := http.NewRequestWithContext(ctx, route.method, origin+route.path, nil)
			mustReadFixture(t, err)
			r.Header.Set("Origin", source)
			r.Header.Set("Cookie", "owner=true")
			if route.path == "/ws" {
				r.Header.Set("Connection", "Upgrade")
				r.Header.Set("Upgrade", "websocket")
				r.Header.Set("Sec-WebSocket-Version", "13")
				r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			}
			resp, err := client.Do(r)
			mustReadFixture(t, err)
			resp.Body.Close()
			if resp.StatusCode != 403 || resp.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("%s %s from %s: %s, unexpected status or CORS grant", r.Method, route.path, source, resp.Status)
			}
		}
	}
}

func runBrowser(t *testing.T, ctx context.Context, origin, mode string) {
	t.Helper()
	shot := filepath.Join("../../../.cache", "derby-web-"+mode+".png")
	cmd := exec.CommandContext(ctx, "node", "../../../scripts/derby-web-smoke.cjs", origin, shot, mode)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	mustReadFixture(t, cmd.Run())
	if mode == "forbidden" { // A plain error page, not the Rune canvas.
		return
	}
	f, err := os.Open(shot)
	mustReadFixture(t, err)
	defer f.Close()
	img, err := png.Decode(f)
	mustReadFixture(t, err)
	colors := map[uint32]bool{}
	for p := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			r, g, b, _ := img.At(x, p).RGBA()
			colors[(r>>8)<<16|(g>>8)<<8|(b>>8)] = true
		}
	}
	if len(colors) < 32 {
		t.Fatalf("blank browser capture: %d colors", len(colors))
	}
}
