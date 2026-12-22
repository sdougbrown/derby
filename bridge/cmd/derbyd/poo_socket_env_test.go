package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/platform"
)

// testEnvLookup builds a lookup from explicit test values. The serve path only
// reads environment through this injected lookup, so tests never inherit the
// invoking shell's POO_SERVER or PATH.
func testEnvLookup(values map[string]string) platform.LookupEnv {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func testPooLookupForConfig(cfg config.Config) platform.LookupEnv {
	values := map[string]string{}
	if cfg.Service != nil && cfg.Service.PooSocket != "" {
		values[config.PooServerEnv] = cfg.Service.PooSocket
	}
	return testEnvLookup(values)
}

func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "derby-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	return base
}

var testPlatformDefaultPooSocket string

func platformDefaultPooSocket() (string, error) {
	return config.DefaultPooSocket(func(key string) (string, bool) {
		if key == config.PooServerEnv {
			return "", false
		}
		return os.LookupEnv(key)
	}, "")
}

func runningUnderGoTest() bool {
	if flag.Lookup("test.v") != nil {
		return true
	}
	base := filepath.Base(os.Args[0])
	return base == "test" || strings.HasSuffix(base, ".test")
}

func rejectDefaultPooSocket(socket string) error {
	if !runningUnderGoTest() {
		return nil
	}
	if testPlatformDefaultPooSocket == "" {
		return fmt.Errorf("test poo socket guard has no platform default captured")
	}
	if filepath.Clean(socket) == filepath.Clean(testPlatformDefaultPooSocket) {
		return fmt.Errorf("test resolved the platform default poo socket %s; set POO_SERVER to an isolated socket", socket)
	}
	return nil
}

func TestLocalServeTestsNeverUseDefaultSocket(t *testing.T) {
	if testPlatformDefaultPooSocket == "" {
		t.Fatal("TestMain did not capture the platform default poo socket")
	}
	if err := rejectDefaultPooSocket(testPlatformDefaultPooSocket); err == nil {
		t.Fatal("socket guard accepted the platform default poo socket")
	}
	if err := rejectDefaultPooSocket(filepath.Join(t.TempDir(), "poo.sock")); err != nil {
		t.Fatalf("socket guard rejected an isolated socket: %v", err)
	}
	cfg := testServeConfig(t)
	cfg.Service = &config.ServiceConfig{LocalSocket: localPath(t), PooSocket: testPlatformDefaultPooSocket}
	err := serveV2(t.Context(), cfg, "test", serveOptions{
		localMode: true,
		lookupEnv: testEnvLookup(map[string]string{config.PooServerEnv: testPlatformDefaultPooSocket}),
		listen: func(context.Context) (ingress, error) {
			t.Fatal("serve opened a listener for the platform default poo socket")
			return ingress{}, nil
		},
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "platform default poo socket") {
		t.Fatalf("serveV2 guard error = %v, want platform default rejection", err)
	}
}
