package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/memnet"
	"tailscale.com/tailcfg"
)

const certHost = "fixture.example.ts.net"
const ownerLogin = "owner@example.net"

type whoIsFunc func(context.Context, string) (*apitype.WhoIsResponse, error)

func (f whoIsFunc) WhoIs(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
	return f(ctx, addr)
}

func peer(login string) *apitype.WhoIsResponse {
	return &apitype.WhoIsResponse{Node: &tailcfg.Node{}, UserProfile: &tailcfg.UserProfile{LoginName: login}}
}

func TestTailnetOwner(t *testing.T) {
	tagged := peer(ownerLogin)
	tagged.Node.Tags = []string{"tag:fixture"}
	for _, tt := range []struct {
		name string
		peer *apitype.WhoIsResponse
		err  error
		want refusal
	}{
		{name: "owner", peer: peer(ownerLogin)},
		{name: "wrong login and spoofed headers", peer: peer("other@example.net"), want: refuseLogin},
		{name: "case must match", peer: peer("Owner@example.net"), want: refuseLogin},
		{name: "tagged peer even with apparent owner login", peer: tagged, want: refuseTagged},
		{name: "missing login", peer: peer(""), want: refuseProfile},
		{name: "lookup error", peer: peer(ownerLogin), err: errors.New("private lookup details"), want: refuseLookup},
		{name: "missing response", want: refuseProfile},
		{name: "missing profile", peer: &apitype.WhoIsResponse{Node: &tailcfg.Node{}}, want: refuseProfile},
		{name: "missing node", peer: &apitype.WhoIsResponse{UserProfile: &tailcfg.UserProfile{LoginName: ownerLogin}}, want: refuseProfile},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			check := TailnetOwner{login: ownerLogin, host: certHost, log: slog.New(slog.NewTextHandler(&logs, nil)), peers: whoIsFunc(func(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
				if addr != "100.64.0.3:30701" {
					t.Errorf("WhoIs queried the wrong address: %q", addr)
				}
				return tt.peer, tt.err
			})}
			r := httptest.NewRequest("GET", "https://"+certHost+"/health", nil)
			r.RemoteAddr = "100.64.0.3:30701"
			r.Header.Set("X-Forwarded-For", "100.64.0.4")
			r.Header.Set("Tailscale-User-Login", ownerLogin)
			r.Header.Set("X-Test-Owner", ownerLogin)
			if check.IsOwner(r.Context(), r) != (tt.want == "") {
				t.Fatal("unexpected admission decision")
			}
			if tt.want == "" && logs.Len() != 0 || tt.want != "" && !strings.Contains(logs.String(), "reason="+string(tt.want)) {
				t.Errorf("expected reason %q, got %s", tt.want, &logs)
			}
			if strings.Contains(logs.String(), "private lookup details") {
				t.Error("logged lookup error detail")
			}
		})
	}
}

func TestTailnetOrigin(t *testing.T) {
	check := TailnetOwner{login: ownerLogin, host: certHost, peers: whoIsFunc(func(context.Context, string) (*apitype.WhoIsResponse, error) {
		return peer(ownerLogin), nil
	})}
	const origin = "https://" + certHost
	for _, tt := range []struct {
		name, method, path, host string
		origins                  []string
		want                     refusal
	}{
		{name: "native WS", method: "GET", path: "/ws"},
		{name: "same-origin WS", method: "GET", path: "/ws", origins: []string{origin}},
		{name: "foreign WS", method: "GET", path: "/ws", origins: []string{"https://other.example.net"}, want: refuseOrigin},
		{name: "null WS", method: "GET", path: "/ws", origins: []string{"null"}, want: refuseOrigin},
		{name: "empty header is not absent", method: "GET", path: "/ws", origins: []string{""}, want: refuseOrigin},
		{name: "duplicate origins", method: "POST", path: "/future", origins: []string{origin, origin}, want: refuseOrigin},
		{name: "insecure same host", method: "POST", path: "/future", origins: []string{"http://" + certHost}, want: refuseOrigin},
		{name: "same-origin mutation", method: "PUT", path: "/future", origins: []string{origin}},
		{name: "wrong Host cannot establish origin", method: "GET", path: "/ws", host: "other.example.net", origins: []string{"https://other.example.net"}, want: refuseHost},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, origin+tt.path, nil)
			if tt.host != "" {
				r.Host = tt.host
			}
			for _, value := range tt.origins {
				r.Header.Add("Origin", value)
			}
			if why := check.refusal(r.Context(), r); why != tt.want {
				t.Fatalf("reason = %q, want %q", why, tt.want)
			}
		})
	}
}

func TestTailnetStateOutsideBackups(t *testing.T) {
	root := t.TempDir()
	state, backups := filepath.Join(root, "data"), filepath.Join(root, "backups")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(state, alias); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(root, "auth")
	if err := os.WriteFile(key, []byte("tskey-auth-fixture-example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := tailnetConfig{login: ownerLogin, hostname: "fixture", keyFile: key}
	roots := config.RootsConfig{StateRoot: state, BackupRoot: backups}
	for _, dir := range []string{root, state, filepath.Join(alias, "node"), filepath.Join(backups, "node")} {
		c.dir = dir
		if _, err := c.prepare(roots, io.Discard); !errors.Is(err, errNodeDir) {
			t.Fatalf("accepted overlapping tsnet state: %v", err)
		}
	}
	c.dir = filepath.Join(root, "node")
	if _, err := c.prepare(roots, io.Discard); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(c.dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("did not create a private tsnet state directory: %v", err)
	}
}

func TestAuthKeyFilePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth")
	if err := os.WriteFile(path, []byte("tskey-auth-fixture-example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAuthKey(path); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := readAuthKey(path); !errors.Is(err, errAuthKeyMode) {
			t.Fatalf("mode %o: expected permissions refusal", mode)
		}
	}
}

func FuzzAuthKeyErrorsNeverEcho(f *testing.F) {
	f.Add([]byte("sentinel"))
	f.Fuzz(func(t *testing.T, data []byte) {
		sentinel := "tskey-auth-fixture-" + hex.EncodeToString(data)
		path := filepath.Join(t.TempDir(), "auth")
		if err := os.WriteFile(path, []byte(sentinel+" invalid suffix"), 0o600); err != nil {
			t.Fatal("could not write fake key")
		}
		assertScrubbed := func(err error, want error) {
			t.Helper()
			if !errors.Is(err, want) || strings.Contains(err.Error(), sentinel) {
				t.Fatal("missing typed refusal or diagnostic contained key material")
			}
		}
		_, err := readAuthKey(path)
		assertScrubbed(err, errAuthKey)
		for _, node := range []*fakeTailnet{{startErr: errors.New(sentinel)}, {listenErr: errors.New(sentinel)}} {
			want := errNodeStart
			if node.listenErr != nil {
				want = errNodeListen
			}
			_, err := openTailnet(t.Context(), node, ownerLogin, nil, false)
			assertScrubbed(err, want)
		}
	})
}

type fakeTailnet struct {
	listener                     net.Listener
	listenCalls, certDomains     []string
	startErr, listenErr, certErr error
}

func (n *fakeTailnet) Up(context.Context) (*ipnstate.Status, error) {
	return &ipnstate.Status{CertDomains: []string{certHost}, CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSEnabled: true}}, n.startErr
}
func (n *fakeTailnet) LocalClient() (*local.Client, error) { return nil, nil }
func (n *fakeTailnet) ListenTLS(network, addr string) (net.Listener, error) {
	n.listenCalls = append(n.listenCalls, network+" "+addr)
	return n.listener, n.listenErr
}
func (n *fakeTailnet) CertPair(_ context.Context, domain string) error {
	n.certDomains = append(n.certDomains, domain)
	return n.certErr
}
func (n *fakeTailnet) Close() error { return nil }

func TestTailnetIngressIsReadyOnlyWithACertificate(t *testing.T) {
	ln := memnet.Listen("private node")
	node := &fakeTailnet{listener: ln, certErr: errors.New("issuance failed")}
	if _, err := openTailnet(t.Context(), node, ownerLogin, nil, false); !errors.Is(err, errNodeCert) {
		t.Fatalf("err = %v, want %v", err, errNodeCert)
	}
	if len(node.certDomains) != 1 || node.certDomains[0] != certHost {
		t.Fatalf("certificate requested for %v, want [%s]", node.certDomains, certHost)
	}
	if _, err := ln.Accept(); err == nil {
		t.Fatal("listener still accepts after the certificate failed")
	}
}

func TestReleaseIngressOnlyListensOnNodeTLS443(t *testing.T) {
	ln := memnet.Listen("private node")
	defer ln.Close()
	node := &fakeTailnet{listener: ln}
	entry, err := openTailnet(t.Context(), node, ownerLogin, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Listener != ln || entry.url != "https://"+certHost || strings.Join(node.listenCalls, ",") != "tcp :443" {
		t.Fatal("release ingress did not exclusively use the node's TLS listener and assigned cert domain")
	}
}

func TestTailnetOwnerGuardsHTTPAndWebSocket(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ln := memnet.Listen("private node")
	var admitted atomic.Bool
	owner := TailnetOwner{login: ownerLogin, host: certHost, log: slog.New(slog.NewTextHandler(io.Discard, nil)), peers: whoIsFunc(func(context.Context, string) (*apitype.WhoIsResponse, error) {
		if admitted.Load() {
			return peer(ownerLogin), nil
		}
		return peer("other@example.net"), nil
	})}
	entry := ingress{Listener: ln, owner: owner, url: "https://" + certHost, web: testWeb(t), closeNode: func() error { return nil }}
	cfg := readFixtureConfig(t, privateTestRoot(t))
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg})
	mustReadFixture(t, err)
	bindings, err := store.OpenBindings(filepath.Join(cfg.Roots.StateRoot, "bindings.json"))
	mustReadFixture(t, err)
	requests := new(admissions)
	gate, err := newSessionGate(bindings, catalog.RegisteredProjects, cfg.Roots.StateRoot, "", requests)
	mustReadFixture(t, err)
	p := newProxy(newFakeUpstream(), derbyExtension{bindings: bindings, requests: requests, catalog: catalog}, "test")
	p.gate = gate
	p.uploads = catalog
	runtime := serveRuntime{proxy: p, catalog: catalog, requests: requests, bindings: bindings}
	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, serveOptions{}, io.Discard, entry, runtime, func() error { return nil }, func() error { return nil })
	}()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("shutdown: %v", err)
		}
	}()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return ln.Dial(ctx, network, ln.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	for _, path := range []string{"/health", "/missing", "/ws", "/", "/app_bg.wasm", "/snippets/lib/inline.js", "*"} {
		method, url := "GET", "http://"+certHost+path
		if path == "*" {
			method, url = "OPTIONS", "http://"+certHost
		}
		r, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if path == "*" {
			r.URL.Opaque = "*"
		}
		r.Header.Set("Tailscale-User-Login", ownerLogin)
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusForbidden || bytes.Contains(body, []byte(refuseLogin)) {
			t.Errorf("%s: unexpected refusal: %d %s (%v)", path, resp.StatusCode, body, err)
		}
	}
	call := func(method, path, origin string, want int, code string) {
		r, err := http.NewRequestWithContext(ctx, method, "http://"+certHost+path, nil)
		mustReadFixture(t, err)
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "Bearer no-fallback")
		resp, err := client.Do(r)
		mustReadFixture(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		mustReadFixture(t, err)
		if resp.StatusCode != want || !bytes.Contains(body, []byte(`"code":"`+code+`"`)) || resp.Header.Get("X-Request-ID") == "" {
			t.Errorf("%s %s: status %d, body %s", method, path, resp.StatusCode, body)
		}
	}
	const artifact = "/api/v1/artifacts/art_0123456789abcdef"
	for _, route := range []struct{ method, path string }{
		{"POST", "/api/v1/pasted-files"},
		{"POST", "/api/v1/uploads"},
		{"PUT", "/api/v1/uploads/upl_0123456789abcdef"},
		{"GET", "/api/v1/uploads/upl_0123456789abcdef"},
		{"GET", "/api/v1/media/med_0123456789abcdef"},
		{"GET", artifact},
	} {
		admitted.Store(false)
		call(route.method, route.path, "https://"+certHost, 403, "unauthenticated")
		admitted.Store(true)
		call(route.method, route.path, "https://other.example.net", 403, "unauthenticated")
		call(route.method, route.path, "null", 403, "unauthenticated")
	}
	call("GET", artifact, "https://"+certHost, 404, "not_found")
	for _, path := range []string{"/", "/app_bg.wasm", "/snippets/lib/inline.js"} {
		for origin, want := range map[string]int{"https://" + certHost: 200, "null": 403, "https://other.example.net": 403} {
			r, err := http.NewRequestWithContext(ctx, "GET", "http://"+certHost+path, nil)
			mustReadFixture(t, err)
			r.Header.Set("Origin", origin)
			resp, err := client.Do(r)
			mustReadFixture(t, err)
			resp.Body.Close()
			if resp.StatusCode != want || resp.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("%s from %s: %s", path, origin, resp.Status)
			}
		}
	}
}
