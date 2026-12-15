//go:build derby_web

package main

import (
	"bytes"
	"context"
	"crypto/tls"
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

// Refuse the reload's upgrade after admitting one real owner connection.
type browserUpgrade struct {
	owner OwnerCheck
	used  atomic.Bool
}

func (u *browserUpgrade) IsOwner(ctx context.Context, r *http.Request) bool {
	return u.owner.IsOwner(ctx, r) && !u.used.Swap(true)
}

func TestWebBrowser(t *testing.T) {
	if os.Getenv("DERBY_BROWSER") != "1" {
		t.Skip("SKIP: set DERBY_BROWSER=1 with Playwright Chromium installed")
	}
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Minute)
	defer stop()
	model := conformance.NewFakeEndpoint(conformance.ScriptedAnswer{Text: "fixture answer"}, conformance.ScriptedAnswer{Text: "received image"})
	defer model.Close()
	path := filepath.Join(t.TempDir(), "poo.json")
	mustReadFixture(t, model.WriteSettings(path, "fixture", 32768, map[string]any{
		"profile": "base",
		"session": map[string]string{"dir": filepath.Join(filepath.Dir(path), "poo")},
		"models": map[string]any{"fixture": map[string]any{
			"endpoint": "fake", "model_id": "fixture", "api": "chat_completions", "tools_mode": "native",
			"ops": []string{"chat"}, "context_limit": 32768, "inputs": []string{"text", "image"},
		}},
	}))
	settings, err := pooconfig.Load(path)
	mustReadFixture(t, err)
	project := t.TempDir()
	cfg := readFixtureConfig(t, project)
	root := cfg.Roots.StateRoot
	mustReadFixture(t, store.PrepareV2Root(root))
	catalog, err := openV2Catalog(cfg, "test", true)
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
	run, err := session.Prompt(ctx, "browser question")
	mustReadFixture(t, err)
	_, err = session.WaitRun(ctx, run)
	mustReadFixture(t, err)
	mustReadFixture(t, errors.Join(session.Close(), info.Release()))

	// Reuse httptest's throwaway certificate. Only this test binary uses TCP.
	cert := httptest.NewTLSServer(http.NotFoundHandler())
	cert.Close()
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
	done := make(chan error, 1)
	go func() {
		opts := serveOptions{checkOwner: func(owner OwnerCheck) OwnerCheck { return &browserUpgrade{owner: owner} }}
		done <- serveHTTP(ctx, opts, io.Discard, entry, factory, catalog, "test", func() error { return nil }, func() error { return nil })
	}()
	defer func() { stop(); mustReadFixture(t, <-done) }()

	client := cert.Client()
	for _, who := range []bool{false, true} {
		admitted.Store(who)
		source := origin
		if who {
			source = "https://other.example.net"
		}
		for _, path := range []string{"/", "/app_bg.wasm", "/ws", "/api/v1/uploads"} {
			r, err := http.NewRequestWithContext(ctx, "GET", origin+path, nil)
			mustReadFixture(t, err)
			r.Header.Set("Origin", source)
			if path == "/ws" {
				r.Header.Set("Connection", "Upgrade")
				r.Header.Set("Upgrade", "websocket")
				r.Header.Set("Sec-WebSocket-Version", "13")
				r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			}
			resp, err := client.Do(r)
			mustReadFixture(t, err)
			resp.Body.Close()
			if resp.StatusCode != 403 {
				t.Fatalf("%s from %s: %s", path, source, resp.Status)
			}
		}
	}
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
	shot := filepath.Join("../../../.cache", "derby-web.png")
	cmd := exec.CommandContext(ctx, "node", "../../../scripts/derby-web-smoke.cjs", origin, shot)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	mustReadFixture(t, cmd.Run())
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
