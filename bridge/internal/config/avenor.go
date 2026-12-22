package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const maxSupervisorEnvEntries = 32

var supervisorEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Validate checks the Avenor settings without reading a token file's contents:
// the paths stay absolute and canonical, the broker URL is an HTTP endpoint,
// and a configured token file is an owner-only regular file.
func (a AvenorConfig) Validate() error {
	for _, path := range []struct{ field, value string }{
		{"avenor.sockets_dir", a.SocketsDir},
		{"avenor.workflow_root", a.WorkflowRoot},
		{"avenor.launch_wrapper_policy", a.LaunchWrapperPolicy},
	} {
		if path.value == "" {
			continue
		}
		if err := domain.ValidateAbsolutePath(path.field, path.value); err != nil {
			return err
		}
	}
	if a.BrokerURL != "" {
		if err := validateBrokerURL(a.BrokerURL); err != nil {
			return err
		}
	}
	for _, token := range []struct{ field, value string }{
		{"avenor.observer_token_file", a.ObserverTokenFile},
		{"avenor.operator_token_file", a.OperatorTokenFile},
	} {
		if err := validateOwnerOnlyFile(token.field, token.value); err != nil {
			return err
		}
	}
	return a.validateSupervisorEnv()
}

func (a AvenorConfig) validateSupervisorEnv() error {
	if len(a.SupervisorEnv) > maxSupervisorEnvEntries {
		return domain.ValidationError{Field: "avenor.supervisor_env", Code: "invalid_value", Message: fmt.Sprintf("at most %d entries", maxSupervisorEnvEntries)}
	}
	for name, value := range a.SupervisorEnv {
		if !supervisorEnvNamePattern.MatchString(name) {
			return domain.ValidationError{Field: "avenor.supervisor_env", Code: "invalid_value", Message: fmt.Sprintf("invalid variable name %q", name)}
		}
		if name == "PATH" || name == "HOME" || name == "XDG_RUNTIME_DIR" || strings.HasPrefix(name, "AVENOR_") {
			return domain.ValidationError{Field: "avenor.supervisor_env", Code: "invalid_value", Message: fmt.Sprintf("%s is owned by derbyd", name)}
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			return domain.ValidationError{Field: "avenor.supervisor_env", Code: "invalid_value", Message: fmt.Sprintf("%s value must not contain NUL, CR or LF", name)}
		}
	}
	return nil
}

func validateBrokerURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return domain.ValidationError{Field: "avenor.broker_url", Code: "invalid_value", Message: value}
	}
	return nil
}

// validateOwnerOnlyFile applies the auth-key rule (see the tailnet gate's
// validateNodePaths and readAuthKey): absolute, a regular file reached without
// following a link, owned by this user and unreadable by group or other.
func validateOwnerOnlyFile(field, path string) error {
	if path == "" {
		return nil
	}
	if err := domain.ValidateAbsolutePath(field, path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 ||
		info.Mode().Perm()&0o400 == 0 || !platform.OwnedByCurrentUser(info) {
		return domain.ValidationError{Field: field, Code: "invalid_value", Message: "expected an owner-only regular file"}
	}
	return nil
}

// HubConfigured reports whether a broker URL is set.
func (a AvenorConfig) HubConfigured() bool {
	return strings.TrimSpace(a.BrokerURL) != ""
}

// OperatorConfigured reports whether a group-write credential is configured.
func (a AvenorConfig) OperatorConfigured() bool {
	return strings.TrimSpace(a.OperatorTokenFile) != ""
}

// WorkflowsConfigured reports whether a workflow root is set.
func (a AvenorConfig) WorkflowsConfigured() bool {
	return strings.TrimSpace(a.WorkflowRoot) != ""
}
