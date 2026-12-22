package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"golang.org/x/sys/unix"
)

func invalidService(field, message string) error {
	return domain.ValidationError{Field: field, Code: "invalid_value", Message: message}
}

func (s *ServiceConfig) UnmarshalJSON(data []byte) error {
	// Explicit empty or null flags must not disappear when selecting a mode.
	var fields map[string]string
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for field, value := range fields {
		if value == "" {
			return invalidService("service."+field, "omit unused fields")
		}
	}
	type service ServiceConfig
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode((*service)(s))
}

func (s ServiceConfig) Validate() error {
	if s.PooSettings != "" && (!filepath.IsAbs(s.PooSettings) || strings.IndexFunc(s.PooSettings, unicode.IsControl) >= 0) {
		return invalidService("service.poo_settings", "expected an absolute path")
	}
	if s.PooSocket != "" {
		if _, err := ValidatePooSocketPath(s.PooSocket); err != nil {
			return invalidService("service.poo_socket", err.Error())
		}
	}
	if s.PooBinary != "" && (!filepath.IsAbs(s.PooBinary) || strings.IndexFunc(s.PooBinary, unicode.IsControl) >= 0) {
		return invalidService("service.poo_binary", "expected an absolute path")
	}
	remote := s.TailnetHostname != "" || s.OwnerLogin != "" || s.AuthKeyFile != "" || s.TSNetStateDir != ""
	if s.LocalSocket != "" {
		if remote {
			return invalidService("service.local_socket", "cannot combine local and tsnet settings")
		}
		if !ValidLocalSocketPath(s.LocalSocket) {
			return invalidService("service.local_socket", "expected a clean absolute Unix socket path within the platform byte limit")
		}
		dir := filepath.Dir(s.LocalSocket)
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			dir = filepath.Dir(dir) // Only the immediate runtime directory may be created.
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir {
			return invalidService("service.local_socket", "expected a canonical runtime directory without links")
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return invalidService("service.local_socket", "expected a runtime directory")
		}
		return nil
	}
	if !remote {
		return invalidService("service", "specify local_socket or all tsnet settings")
	}
	for _, f := range []struct{ field, value string }{
		{"tailnet_hostname", s.TailnetHostname}, {"owner_login", s.OwnerLogin},
		{"auth_key_file", s.AuthKeyFile}, {"tsnet_state_dir", s.TSNetStateDir},
	} {
		if f.value == "" {
			return invalidService("service."+f.field, "required for tsnet")
		}
	}
	return nil
}

func ValidLocalSocketPath(path string) bool {
	return filepath.IsAbs(path) && path != "/" && filepath.Clean(path) == path &&
		utf8.ValidString(path) && len(path) < len(unix.RawSockaddrUnix{}.Path) &&
		strings.IndexFunc(path, unicode.IsControl) < 0 && !strings.ContainsAny(path, "?#") &&
		filepath.Base(path) != "local.json"
}
