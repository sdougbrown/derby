//go:build derby_web

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"tailscale.com/client/tailscale/apitype"
)

func browserAnswers(seed bool) []scriptedAnswer {
	write := func(name string) scriptedAnswer {
		return scriptedAnswer{ToolCalls: []scriptedToolCall{{
			Name:      "write",
			Arguments: map[string]any{"path": name, "content": "fixture"},
		}}}
	}
	answers := []scriptedAnswer{
		{Text: "fixture answer"},
		write("first.txt"), {Text: "first turn complete"},
		write("second.txt"), {Text: "second turn complete"},
		{Text: "received image"},
		{Text: "received files"},
		{Text: "received share"},
	}
	if seed {
		answers = append([]scriptedAnswer{{Text: "seed answer"}}, answers...)
	}
	return answers
}

func browserSettings(t *testing.T, seed bool) string {
	t.Helper()
	model := newScriptedModel(browserAnswers(seed)...)
	t.Cleanup(model.Close)
	path := filepath.Join(t.TempDir(), "poo.json")
	mustReadFixture(t, scriptedModelSettings(path, model.URL(), filepath.Join(filepath.Dir(path), "poo"), true, "fixture"))
	return path
}

func startBrowserPooFixture(t *testing.T, seed bool) *pooServerFixture {
	t.Helper()
	model := newScriptedModel(browserAnswers(seed)...)
	t.Cleanup(model.Close)
	return startPooServerFixtureWith(t, func(settings string) string {
		settings = strings.Replace(settings, "http://127.0.0.1:9/v1", model.URL()+"/v1", 1)
		return strings.Replace(settings, "inputs: [text]", "inputs: [text, image]", 1)
	})
}

func TestWebBrowser(t *testing.T) {
	if os.Getenv("DERBY_BROWSER") != "1" {
		t.Skip("SKIP: set DERBY_BROWSER=1 with Playwright Chromium installed")
	}
	ctx, cancelRun := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancelRun()
	fixture := startBrowserPooFixture(t, true)
	project := t.TempDir()
	cfg := readFixtureConfig(t, project)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: fixture.socket}
	lock, err := openV2(cfg, func() error {
		catalog, err := openV2Catalog(cfg, true)
		if err != nil {
			return err
		}
		_, err = catalog.RegisterProject("demo", project, "Demo")
		return err
	})
	mustReadFixture(t, err)
	mustReadFixture(t, lock.Close())

	fixture.initialize(t)
	raw, err := fixture.call("session/create", map[string]any{"working_dir": project})
	mustReadFixture(t, err)
	var seeded struct {
		SessionID string `json:"session_id"`
	}
	mustReadFixture(t, json.Unmarshal(raw, &seeded))
	raw, err = fixture.call("run/prompt", map[string]any{"session_id": seeded.SessionID, "text": "seed question"})
	mustReadFixture(t, err)
	var seedPrompt struct {
		RunID string `json:"run_id"`
	}
	mustReadFixture(t, json.Unmarshal(raw, &seedPrompt))
	if reason := fixture.awaitSettled(t, seedPrompt.RunID); reason != "end_turn" {
		t.Fatalf("seed run settled as %s", reason)
	}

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
	serveCtx, stop := context.WithCancel(ctx)
	stdoutR, stdoutW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- serveV2(serveCtx, cfg, "test", serveOptions{
			lookupEnv:  testPooLookupForConfig(cfg),
			checkOwner: func(OwnerCheck) OwnerCheck { return wsOwner },
			listen: func(context.Context) (ingress, error) {
				return entry, nil
			},
		}, stdoutW)
		_ = stdoutW.Close()
	}()
	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil || line != "listening on "+origin+"\n" {
		t.Fatalf("serve startup: %q %v", line, err)
	}
	defer func() {
		_ = stdoutR.Close()
		stop()
		select {
		case err := <-done:
			mustReadFixture(t, err)
		case <-time.After(10 * time.Second):
			t.Error("serve did not stop")
		}
	}()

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
