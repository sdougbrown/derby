package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	PooServerEnv         = "POO_SERVER"
	MaxUnixSocketPathLen = 103
)

// DefaultPooSocket resolves the poo server socket. An explicit
// service.poo_socket in Derby's config wins over the inherited $POO_SERVER
// environment variable; without either, it uses an absolute
// $XDG_RUNTIME_DIR/poo/server.sock on Linux, then
// $HOME/.local/state/poo/server.sock.
func DefaultPooSocket(lookup platform.LookupEnv, configured string) (string, error) {
	return defaultPooSocket(runtime.GOOS, lookup, configured)
}

func defaultPooSocket(goos string, lookup platform.LookupEnv, configured string) (string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if configured != "" {
		return ValidatePooSocketPath(configured)
	}
	if addr, _ := lookup(PooServerEnv); addr != "" {
		return ValidatePooSocketPath(addr)
	}
	if goos == "linux" {
		if dir, _ := lookup("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) {
			return ValidatePooSocketPath(filepath.Join(dir, "poo", "server.sock"))
		}
	}
	home, _ := lookup("HOME")
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	return ValidatePooSocketPath(filepath.Join(home, ".local", "state", "poo", "server.sock"))
}

// ValidatePooSocketPath accepts an absolute path with an optional unix://
// prefix and enforces the Unix socket path limits poo applies.
func ValidatePooSocketPath(raw string) (string, error) {
	path := strings.TrimPrefix(raw, "unix://")
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) || strings.Contains(path+"/", "/../") {
		return "", errors.New("expected an absolute path without NUL or .. components")
	}
	clean := filepath.Clean(path)
	if clean == "/" {
		return "", errors.New("expected a socket file path, not /")
	}
	if len(path) > MaxUnixSocketPathLen {
		return "", fmt.Errorf("socket path exceeds %d bytes", MaxUnixSocketPathLen)
	}
	return clean, nil
}
