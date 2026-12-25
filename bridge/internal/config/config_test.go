package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

func TestServiceModes(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, err := Default(home)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "s")
	const remote = `"tailnet_hostname":"derby","owner_login":"me","auth_key_file":"/key","tsnet_state_dir":"/node"`
	local := `"local_socket":"` + path + `"`
	for _, tc := range []struct{ fields, field string }{
		{remote, ""}, {local + `,"poo_settings":"/settings"`, ""},
		{local + `,"poo_socket":"/run/poo.sock","poo_binary":"/usr/bin/poo"`, ""},
		{"", "service"}, {`"poo_settings":"/settings"`, "service"},
		{local + `,` + remote, "service.local_socket"},
		{local + `,"owner_login":"me"`, "service.local_socket"},
		{local + `,"auth_key_file":""`, "service.auth_key_file"},
		{remote + `,"local_socket":null`, "service.local_socket"},
		{`"tailnet_hostname":"derby"`, "service.owner_login"},
		{local + `,"poo_settings":"relative"`, "service.poo_settings"},
		{local + `,"poo_socket":"relative/poo.sock"`, "service.poo_socket"},
		{local + `,"poo_socket":"/run/../poo.sock"`, "service.poo_socket"},
		{local + `,"poo_binary":"relative/poo"`, "service.poo_binary"},
	} {
		data, err := json.Marshal(base)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(home, "config.json")
		if err := os.WriteFile(file, []byte(string(data[:len(data)-1])+`,"service":{`+tc.fields+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(file, home, lookupFromMap(nil))
		if tc.field == "" {
			if err != nil {
				t.Fatalf("%s: %v", tc.fields, err)
			}
			if cfg.Service == nil {
				t.Fatal("lost service config")
			}
			continue
		}
		var refusal domain.ValidationError
		if !errors.As(err, &refusal) || refusal.Field != tc.field {
			t.Errorf("%s: wanted %s, got %v", tc.fields, tc.field, err)
		}
	}
	for _, bad := range []string{"relative", "/", path + "/../s", path + "//s", path + "\n", path + "?", path + "#", path + strings.Repeat("é", 54), link + "/s", path + "/missing/s", home + "/local.json"} {
		base.Service = &ServiceConfig{LocalSocket: bad}
		var refusal domain.ValidationError
		if err := base.Validate(); !errors.As(err, &refusal) || refusal.Field != "service.local_socket" {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestDefaultPooSocket(t *testing.T) {
	t.Parallel()

	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	home := filepath.Join(t.TempDir(), "home")
	for _, tc := range []struct {
		name       string
		goos       string
		env        map[string]string
		configured string
		want       string
	}{
		{"configured wins over env", "linux", map[string]string{"POO_SERVER": "unix:///run/env.sock", "XDG_RUNTIME_DIR": runtimeDir, "HOME": home}, "/run/configured.sock", "/run/configured.sock"},
		{"env used when unconfigured", "linux", map[string]string{"POO_SERVER": "unix:///run/env.sock", "XDG_RUNTIME_DIR": runtimeDir, "HOME": home}, "", "/run/env.sock"},
		{"linux runtime dir", "linux", map[string]string{"XDG_RUNTIME_DIR": runtimeDir, "HOME": home}, "", filepath.Join(runtimeDir, "poo", "server.sock")},
		{"linux relative runtime dir", "linux", map[string]string{"XDG_RUNTIME_DIR": "runtime", "HOME": home}, "", filepath.Join(home, ".local", "state", "poo", "server.sock")},
		{"darwin home state", "darwin", map[string]string{"XDG_RUNTIME_DIR": runtimeDir, "HOME": home}, "", filepath.Join(home, ".local", "state", "poo", "server.sock")},
	} {
		got, err := defaultPooSocket(tc.goos, lookupFromMap(tc.env), tc.configured)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if _, err := DefaultPooSocket(lookupFromMap(map[string]string{"POO_SERVER": "relative/s.sock"}), ""); err == nil {
		t.Fatal("expected relative POO_SERVER to be rejected")
	}
	for _, bad := range []string{"relative", "/", "/run/../poo.sock", "/" + strings.Repeat("a", 103)} {
		if _, err := ValidatePooSocketPath(bad); err == nil {
			t.Errorf("%q: expected rejection", bad)
		}
	}
}

func TestPooSocketPathLimitCountsBytes(t *testing.T) {
	t.Parallel()

	limit := "/" + strings.Repeat("é", 51)
	if len(limit) != MaxUnixSocketPathLen || len([]rune(limit)) >= MaxUnixSocketPathLen {
		t.Fatalf("limit fixture = %d bytes / %d runes, want %d bytes and fewer runes", len(limit), len([]rune(limit)), MaxUnixSocketPathLen)
	}
	if got, err := ValidatePooSocketPath(limit); err != nil || got != limit {
		t.Fatalf("ValidatePooSocketPath(%d bytes) = %q, %v; want accepted", len(limit), got, err)
	}
	over := "/" + strings.Repeat("é", 52)
	if len(over) <= MaxUnixSocketPathLen || len([]rune(over)) > MaxUnixSocketPathLen {
		t.Fatalf("over-limit fixture = %d bytes / %d runes, want more than %d bytes within %d runes", len(over), len([]rune(over)), MaxUnixSocketPathLen, MaxUnixSocketPathLen)
	}
	if _, err := ValidatePooSocketPath(over); err == nil || !strings.Contains(err.Error(), "exceeds 103 bytes") {
		t.Fatalf("ValidatePooSocketPath(%d bytes, %d runes) = %v, want byte limit error", len(over), len([]rune(over)), err)
	}
	if _, err := DefaultPooSocket(lookupFromMap(map[string]string{"POO_SERVER": over}), ""); err == nil || !strings.Contains(err.Error(), "exceeds 103 bytes") {
		t.Fatalf("DefaultPooSocket over-limit multibyte path = %v, want byte limit error", err)
	}
	service := ServiceConfig{
		TailnetHostname: "derby",
		OwnerLogin:      "me",
		AuthKeyFile:     "/key",
		TSNetStateDir:   "/node",
		PooSocket:       over,
	}
	var refusal domain.ValidationError
	if err := service.Validate(); !errors.As(err, &refusal) || refusal.Field != "service.poo_socket" {
		t.Fatalf("service validation over-limit multibyte path = %v, want service.poo_socket refusal", err)
	}
}

func TestLoadDefaultsAndEnvOverrides(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	cfg, err := Load("", home, lookupFromMap(map[string]string{
		"DERBY_BIND_ADDR":                                "127.0.0.1:47821",
		"DERBY_STATE_ROOT":                               filepath.Join(home, "state-override"),
		"DERBY_LIMIT_JSON_BODY_BYTES":                    "2048",
		"DERBY_AUTH_MINIMUM_TOKEN_BITS":                  "512",
		"DERBY_GIT_COMMIT_MESSAGE_MAX_BYTES":             "1024",
		"DERBY_PAGINATION_DEFAULT_PAGE_SIZE":             "25",
		"DERBY_PAGINATION_MAX_PAGE_SIZE":                 "75",
		"DERBY_UI_MAX_TOTAL_JSON_BYTES":                  "131072",
		"DERBY_LIMIT_CONCURRENT_HTTP_REQUESTS":           "12",
		"DERBY_LIMIT_UNCLAIMED_UPLOAD_RETENTION_SECONDS": "600",
	}))
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Network.BindAddr != "127.0.0.1:47821" {
		t.Fatalf("bind addr = %q", cfg.Network.BindAddr)
	}
	if cfg.Roots.StateRoot != filepath.Join(home, "state-override") {
		t.Fatalf("state root = %q", cfg.Roots.StateRoot)
	}
	if cfg.Limits.HTTP.MaxJSONBodyBytes != 2048 || cfg.Validation.Auth.MinimumTokenBits != 512 {
		t.Fatalf("env overrides not applied: %#v", cfg)
	}
	if cfg.Pagination.DefaultPageSize != 25 || cfg.Pagination.MaxPageSize != 75 {
		t.Fatalf("pagination overrides not applied: %#v", cfg.Pagination)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         DefaultMust(t, home).Limits,
		"pagination":     DefaultMust(t, home).Pagination,
		"validation":     DefaultMust(t, home).Validation,
		"unexpected":     true,
	})
	if _, err := Load(path, home, lookupFromMap(nil)); err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestLoadRejectsTrailingJSONAndExplicitEmptyOverrides(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	cfg := DefaultMust(t, home)
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	trailingPath := filepath.Join(t.TempDir(), "trailing.json")
	if err := os.WriteFile(trailingPath, append(encoded, []byte("\n{}")...), 0o600); err != nil {
		t.Fatalf("write trailing config: %v", err)
	}
	if _, err := Load(trailingPath, home, lookupFromMap(nil)); err == nil {
		t.Fatal("expected trailing JSON to be rejected")
	}

	var raw map[string]any
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	raw["network"].(map[string]any)["bind_addr"] = ""
	emptyPath := filepath.Join(t.TempDir(), "empty-bind.json")
	writeJSON(t, emptyPath, raw)
	if _, err := Load(emptyPath, home, lookupFromMap(nil)); validationCode(err) != "invalid_value" {
		t.Fatalf("explicit empty bind code = %q, err = %v", validationCode(err), err)
	}
}

func TestLoadRejectsNonCanonicalLoopbackBind(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	cfg := DefaultMust(t, home)
	cfg.Network.BindAddr = "127.0.0.1:49000"
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, cfg)
	_, err := Load(path, home, lookupFromMap(nil))
	if validationCode(err) != "invalid_value" {
		t.Fatalf("code = %q, err = %v", validationCode(err), err)
	}
}

func TestLoadRejectsInvalidEnvInteger(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if _, err := Load("", home, lookupFromMap(map[string]string{"DERBY_LIMIT_JSON_BODY_BYTES": "nope"})); err == nil {
		t.Fatal("expected integer parse error")
	}
}

func TestLoadRejectsInvalidConfigRanges(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	cfg := DefaultMust(t, home)
	cfg.Pagination.DefaultPageSize = 200
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, cfg)
	_, err := Load(path, home, lookupFromMap(nil))
	if validationCode(err) != "invalid_value" {
		t.Fatalf("code = %q, err = %v", validationCode(err), err)
	}
}

func TestJournalLimitRequiresAuthoritativeSnapshotCapacity(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	cfg := DefaultMust(t, home)
	cfg.Limits.Events.MaxJournalBytes = 5 * 1024 * 1024
	if err := cfg.Validate(); err != nil {
		t.Fatalf("5 MiB journal limit rejected: %v", err)
	}
	cfg.Limits.Events.MaxJournalBytes--
	if code := validationCode(cfg.Validate()); code != "invalid_value" {
		t.Fatalf("below-minimum code = %q, want invalid_value", code)
	}
}

func DefaultMust(t *testing.T, home string) Config {
	t.Helper()
	cfg, err := Default(home)
	if err != nil {
		t.Fatalf("Default returned error: %v", err)
	}
	return cfg
}

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func lookupFromMap(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func validationCode(err error) string {
	if err == nil {
		return ""
	}
	validationErr, ok := err.(domain.ValidationError)
	if !ok {
		return ""
	}
	return validationErr.Code
}

func TestAvenorDefaults(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	cfg := DefaultMust(t, home)
	if want := filepath.Join(home, ".avenor", "sockets"); cfg.Avenor.SocketsDir != want {
		t.Errorf("sockets_dir = %q, want %q", cfg.Avenor.SocketsDir, want)
	}
	if want := filepath.Join(home, ".avenor", "workflows"); cfg.Avenor.WorkflowRoot != want {
		t.Errorf("workflow_root = %q, want %q", cfg.Avenor.WorkflowRoot, want)
	}
	if cfg.Avenor.HubConfigured() || cfg.Avenor.OperatorConfigured() {
		t.Errorf("hub or operator configured by default: %#v", cfg.Avenor)
	}
	withState := DefaultMust(t, home)
	state := filepath.Join(t.TempDir(), "state")
	loaded, err := Load("", home, lookupFromMap(map[string]string{"XDG_STATE_HOME": state}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := filepath.Join(state, "avenor", "workflows"); loaded.Avenor.WorkflowRoot != want {
		t.Errorf("xdg workflow_root = %q, want %q", loaded.Avenor.WorkflowRoot, want)
	}
	if loaded.Avenor.SocketsDir != withState.Avenor.SocketsDir {
		t.Errorf("sockets_dir moved with XDG_STATE_HOME: %q", loaded.Avenor.SocketsDir)
	}
}

func TestAvenorRejectsRelativePath(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         DefaultMust(t, home).Limits,
		"pagination":     DefaultMust(t, home).Pagination,
		"validation":     DefaultMust(t, home).Validation,
		"avenor":         map[string]any{"workflow_root": "relative/workflows"},
	})
	_, err := Load(path, home, lookupFromMap(nil))
	var refusal domain.ValidationError
	if !errors.As(err, &refusal) || refusal.Field != "avenor.workflow_root" {
		t.Fatalf("relative workflow_root: %v", err)
	}
}

func TestAvenorRejectsWorldReadableTokenFile(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	token := filepath.Join(t.TempDir(), "operator-token")
	if err := os.WriteFile(token, []byte("token\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         DefaultMust(t, home).Limits,
		"pagination":     DefaultMust(t, home).Pagination,
		"validation":     DefaultMust(t, home).Validation,
		"avenor":         map[string]any{"operator_token_file": token},
	})
	if _, err := Load(path, home, lookupFromMap(nil)); err != nil {
		t.Fatalf("owner-only token file refused: %v", err)
	}
	if err := os.Chmod(token, 0o644); err != nil {
		t.Fatalf("chmod token: %v", err)
	}
	_, err := Load(path, home, lookupFromMap(nil))
	var refusal domain.ValidationError
	if !errors.As(err, &refusal) || refusal.Field != "avenor.operator_token_file" {
		t.Fatalf("world-readable token file: %v", err)
	}
}

func TestAvenorLaunchWrapperPolicy(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	policy := filepath.Join(t.TempDir(), "launch-wrapper-policy.json")
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         DefaultMust(t, home).Limits,
		"pagination":     DefaultMust(t, home).Pagination,
		"validation":     DefaultMust(t, home).Validation,
		"avenor":         map[string]any{"launch_wrapper_policy": policy},
	})
	cfg, err := Load(path, home, lookupFromMap(nil))
	if err != nil {
		t.Fatalf("load launch_wrapper_policy: %v", err)
	}
	if cfg.Avenor.LaunchWrapperPolicy != policy {
		t.Fatalf("launch_wrapper_policy = %q, want %q", cfg.Avenor.LaunchWrapperPolicy, policy)
	}
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         DefaultMust(t, home).Limits,
		"pagination":     DefaultMust(t, home).Pagination,
		"validation":     DefaultMust(t, home).Validation,
		"avenor":         map[string]any{"launch_wrapper_policy": "relative/policy.json"},
	})
	_, err = Load(path, home, lookupFromMap(nil))
	var refusal domain.ValidationError
	if !errors.As(err, &refusal) || refusal.Field != "avenor.launch_wrapper_policy" {
		t.Fatalf("relative launch_wrapper_policy: %v", err)
	}
}

func TestLocalConfigPathPrefersConfigJSONThenLegacy(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	xdg := filepath.Join(t.TempDir(), "xdg")
	dir := filepath.Join(xdg, "derby")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lookup := lookupFromMap(map[string]string{"XDG_CONFIG_HOME": xdg})
	if got := LocalConfigPath(home, lookup); got != "" {
		t.Fatalf("LocalConfigPath without files = %q, want empty", got)
	}
	legacy := filepath.Join(dir, "local-service.json")
	if err := os.WriteFile(legacy, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LocalConfigPath(home, lookup); got != legacy {
		t.Fatalf("LocalConfigPath legacy = %q, want %q", got, legacy)
	}
	current := filepath.Join(dir, "config.json")
	if err := os.WriteFile(current, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LocalConfigPath(home, lookup); got != current {
		t.Fatalf("LocalConfigPath current = %q, want %q", got, current)
	}
	homeConfigDir := filepath.Join(home, ".config", "derby")
	if err := os.MkdirAll(homeConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	homeConfig := filepath.Join(homeConfigDir, "config.json")
	if err := os.WriteFile(homeConfig, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LocalConfigPath(home, lookupFromMap(map[string]string{"XDG_CONFIG_HOME": "relative"})); got != homeConfig {
		t.Fatalf("LocalConfigPath relative XDG = %q, want %q", got, homeConfig)
	}
}

func TestLoadLocalUsesDerbyV2RootsAndMinimalConfig(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"avenor": map[string]any{
			"supervisor_env": map[string]any{"SSH_CONNECTION": "derby 0 derby 0"},
		},
	})
	cfg, err := LoadLocal(path, home, lookupFromMap(nil))
	if err != nil {
		t.Fatalf("LoadLocal minimal config: %v", err)
	}
	base := filepath.Join(home, ".derby-v2")
	for field, pair := range map[string][2]string{
		"workspace_root": {cfg.Roots.WorkspaceRoot, filepath.Join(home, "Code")},
		"config_root":    {cfg.Roots.ConfigRoot, filepath.Join(base, "config")},
		"state_root":     {cfg.Roots.StateRoot, filepath.Join(base, "state")},
		"backup_root":    {cfg.Roots.BackupRoot, filepath.Join(base, "backups")},
		"cache_root":     {cfg.Roots.CacheRoot, filepath.Join(base, "cache")},
		"log_root":       {cfg.Roots.LogRoot, filepath.Join(base, "log")},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %q, want %q", field, pair[0], pair[1])
		}
	}
	if cfg.Limits.HTTP.MaxConcurrentRequests != 64 {
		t.Errorf("default limits not preserved: %#v", cfg.Limits.HTTP)
	}
	if cfg.Avenor.SupervisorEnv["SSH_CONNECTION"] != "derby 0 derby 0" {
		t.Errorf("supervisor_env = %#v", cfg.Avenor.SupervisorEnv)
	}
	override := filepath.Join(home, "state-override")
	cfg, err = LoadLocal(path, home, lookupFromMap(map[string]string{"DERBY_STATE_ROOT": override}))
	if err != nil {
		t.Fatalf("LoadLocal env override: %v", err)
	}
	if cfg.Roots.StateRoot != override || cfg.Roots.LogRoot != filepath.Join(base, "log") {
		t.Errorf("roots with env override = %#v", cfg.Roots)
	}
	if _, err := LoadLocal(filepath.Join(t.TempDir(), "missing.json"), home, lookupFromMap(nil)); err == nil {
		t.Fatal("expected missing explicit config to fail closed")
	}
}

func TestSupervisorEnvRejectsInvalidNamesAndValues(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	defaults := DefaultMust(t, home)
	tooMany := make(map[string]any, 33)
	for i := 0; i < 33; i++ {
		tooMany[fmt.Sprintf("EXTRA_%d", i)] = "value"
	}
	cases := []struct {
		name string
		env  map[string]any
	}{
		{name: "PATH", env: map[string]any{"PATH": "/tmp/bin"}},
		{name: "HOME", env: map[string]any{"HOME": "/tmp/home"}},
		{name: "XDG_RUNTIME_DIR", env: map[string]any{"XDG_RUNTIME_DIR": "/tmp/run"}},
		{name: "AVENOR prefix", env: map[string]any{"AVENOR_CUSTOM": "value"}},
		{name: "invalid name", env: map[string]any{"1BAD": "value"}},
		{name: "newline value", env: map[string]any{"GOOD": "a\nb"}},
		{name: "carriage return value", env: map[string]any{"GOOD": "a\rb"}},
		{name: "NUL value", env: map[string]any{"GOOD": "a\x00b"}},
		{name: "too many entries", env: tooMany},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			writeJSON(t, path, map[string]any{
				"schema_version": SchemaVersion,
				"limits":         defaults.Limits,
				"pagination":     defaults.Pagination,
				"validation":     defaults.Validation,
				"avenor":         map[string]any{"supervisor_env": tc.env},
			})
			_, err := Load(path, home, lookupFromMap(nil))
			var refusal domain.ValidationError
			if !errors.As(err, &refusal) || refusal.Field != "avenor.supervisor_env" {
				t.Fatalf("Load error = %v, want avenor.supervisor_env validation error", err)
			}
		})
	}

	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         defaults.Limits,
		"pagination":     defaults.Pagination,
		"validation":     defaults.Validation,
		"avenor": map[string]any{"supervisor_env": map[string]any{
			"SSH_CONNECTION": "derby 0 derby 0",
			"API_TOKEN":      "secret",
		}},
	})
	cfg, err := Load(path, home, lookupFromMap(nil))
	if err != nil {
		t.Fatalf("load valid supervisor_env: %v", err)
	}
	if len(cfg.Avenor.SupervisorEnv) != 2 || cfg.Avenor.SupervisorEnv["SSH_CONNECTION"] != "derby 0 derby 0" ||
		cfg.Avenor.SupervisorEnv["API_TOKEN"] != "secret" {
		t.Fatalf("supervisor_env = %#v", cfg.Avenor.SupervisorEnv)
	}
}

func TestWorktreesConfig(t *testing.T) {
	t.Parallel()

	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	base := DefaultMust(t, home)
	if base.Worktrees.PostCreateTimeoutSeconds != 60 || base.Worktrees.BaseDir != "" || base.Worktrees.PostCreateHook != "" {
		t.Fatalf("default worktrees config = %+v", base.Worktrees)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         base.Limits,
		"pagination":     base.Pagination,
		"validation":     base.Validation,
		"worktrees": map[string]any{
			"base_dir":                    "/home/me/Code/_wt",
			"post_create_hook":            "/usr/local/bin/worktree-hook",
			"post_create_timeout_seconds": 120,
		},
	})
	cfg, err := Load(path, home, lookupFromMap(nil))
	if err != nil {
		t.Fatalf("load worktrees config: %v", err)
	}
	if cfg.Worktrees.BaseDir != "/home/me/Code/_wt" || cfg.Worktrees.PostCreateHook != "/usr/local/bin/worktree-hook" || cfg.Worktrees.PostCreateTimeoutSeconds != 120 {
		t.Fatalf("worktrees config = %+v", cfg.Worktrees)
	}
	for _, tc := range []struct {
		name   string
		fields map[string]any
		field  string
	}{
		{name: "relative base_dir", fields: map[string]any{"base_dir": "relative/_wt"}, field: "worktrees.base_dir"},
		{name: "relative hook", fields: map[string]any{"post_create_hook": "hook"}, field: "worktrees.post_create_hook"},
		{name: "short timeout", fields: map[string]any{"post_create_timeout_seconds": 4}, field: "worktrees.post_create_timeout_seconds"},
		{name: "long timeout", fields: map[string]any{"post_create_timeout_seconds": 601}, field: "worktrees.post_create_timeout_seconds"},
	} {
		writeJSON(t, path, map[string]any{
			"schema_version": SchemaVersion,
			"limits":         base.Limits,
			"pagination":     base.Pagination,
			"validation":     base.Validation,
			"worktrees":      tc.fields,
		})
		_, err := Load(path, home, lookupFromMap(nil))
		var refusal domain.ValidationError
		if !errors.As(err, &refusal) || refusal.Field != tc.field {
			t.Errorf("%s: wanted %s, got %v", tc.name, tc.field, err)
		}
	}
	writeJSON(t, path, map[string]any{
		"schema_version": SchemaVersion,
		"limits":         base.Limits,
		"pagination":     base.Pagination,
		"validation":     base.Validation,
		"worktrees":      map[string]any{"base_dir": "/tmp/wt", "unknown": true},
	})
	if _, err := Load(path, home, lookupFromMap(nil)); err == nil {
		t.Fatal("unknown worktrees field accepted")
	}
}
