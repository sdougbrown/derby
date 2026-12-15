//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	systemctlPath  = "/usr/bin/systemctl"
	loginctlPath   = "/usr/bin/loginctl"
	journalctlPath = "/usr/bin/journalctl"
)

func serviceName() string { return "derby-v2.service" }

func serviceDefinitionKind() string { return "systemd" }

func serviceDefinitionPath(home string) string {
	return serviceDefinitionPathForConfigHome(serviceDefinitionConfigHome(home))
}

func serviceDefinitionConfigHome(home string) string {
	configHome := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if configHome == "" {
		configHome = filepath.Join(home, ".config")
	}
	return configHome
}

func serviceDefinitionPathForConfigHome(configHome string) string {
	return filepath.Join(configHome, "systemd", "user", serviceName())
}

func serviceManagerPreflight(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	if spec.localSocket() != "" {
		return nil
	}
	stdout, stderr, err := runFixedCommand(ctx, runner, []string{loginctlPath}, "show-user", strconv.Itoa(os.Getuid()), "-p", "Linger", "--value")
	if err != nil {
		return fmt.Errorf("loginctl linger check: %s", strings.TrimSpace(string(stderr)))
	}
	if strings.TrimSpace(string(stdout)) != "yes" {
		return fmt.Errorf("systemd user lingering is required")
	}
	return nil
}

func managedServiceInstalled(ctx context.Context, runner commandRunner, spec serviceSpec) (bool, error) {
	values, err := systemdShow(ctx, runner, spec.Name)
	if err != nil {
		return false, err
	}
	load := values["LoadState"]
	if load == "not-found" || load == "" {
		return false, nil
	}
	if load != "loaded" {
		return false, fmt.Errorf("systemd unit has unexpected LoadState=%s", load)
	}
	fragment, err := filepath.Abs(values["FragmentPath"])
	if err != nil || filepath.Clean(fragment) != filepath.Clean(spec.DefinitionPath) {
		return false, fmt.Errorf("systemd unit fragment path drift detected")
	}
	return true, nil
}

func stopManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) (bool, error) {
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil || !installed {
		return installed, err
	}
	if _, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "stop", spec.Name); err != nil {
		return true, fmt.Errorf("systemctl stop: %s", strings.TrimSpace(string(stderr)))
	}
	values, err := systemdShow(ctx, runner, spec.Name)
	if err != nil {
		return true, err
	}
	if values["ActiveState"] == "active" || values["ActiveState"] == "activating" {
		return true, fmt.Errorf("systemd user unit remained active after stop")
	}
	return true, nil
}

func activateManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	if err := serviceManagerPreflight(ctx, runner, spec); err != nil {
		return err
	}
	if _, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %s", strings.TrimSpace(string(stderr)))
	}
	if _, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "enable", "--now", spec.Name); err != nil {
		return fmt.Errorf("systemctl enable --now: %s", strings.TrimSpace(string(stderr)))
	}
	return nil
}

func restartManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		return err
	}
	if !installed {
		return fmt.Errorf("systemd user unit is not loaded")
	}
	if _, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "restart", spec.Name); err != nil {
		return fmt.Errorf("systemctl restart: %s", strings.TrimSpace(string(stderr)))
	}
	return nil
}

func uninstallManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil || !installed {
		return err
	}
	if _, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "disable", "--now", spec.Name); err != nil {
		return fmt.Errorf("systemctl disable --now: %s", strings.TrimSpace(string(stderr)))
	}
	values, err := systemdShow(ctx, runner, spec.Name)
	if err != nil {
		return err
	}
	if values["ActiveState"] == "active" || values["ActiveState"] == "activating" || values["UnitFileState"] == "enabled" {
		return fmt.Errorf("systemd user unit remained enabled or active after disable")
	}
	return nil
}

func reloadServiceManagerAfterRemoval(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	if _, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %s", strings.TrimSpace(string(stderr)))
	}
	values, err := systemdShow(ctx, runner, spec.Name)
	if err != nil {
		return err
	}
	if values["LoadState"] != "not-found" || (values["UnitFileState"] != "not-found" && values["UnitFileState"] != "") {
		return fmt.Errorf("systemd user unit remained loaded after definition removal")
	}
	return nil
}

func inspectManagerState(ctx context.Context, runner commandRunner, spec serviceSpec) (managerCheck, error) {
	if err := serviceManagerPreflight(ctx, runner, spec); err != nil {
		return managerCheck{}, err
	}
	values, err := systemdShow(ctx, runner, spec.Name)
	if err != nil {
		return managerCheck{}, err
	}
	detail := fmt.Sprintf("LoadState=%s UnitFileState=%s ActiveState=%s FragmentPath=%s", values["LoadState"], values["UnitFileState"], values["ActiveState"], values["FragmentPath"])
	fragment, absErr := filepath.Abs(values["FragmentPath"])
	healthy := values["LoadState"] == "loaded" && values["UnitFileState"] == "enabled" && values["ActiveState"] == "active" && absErr == nil && filepath.Clean(fragment) == filepath.Clean(spec.DefinitionPath)
	return managerCheck{Scope: "systemd --user", Healthy: healthy, Detail: detail}, nil
}

func systemdShow(ctx context.Context, runner commandRunner, name string) (map[string]string, error) {
	stdout, stderr, err := runFixedCommand(ctx, runner, []string{systemctlPath}, "--user", "show", name, "--property=LoadState,UnitFileState,ActiveState,FragmentPath", "--no-pager")
	if err != nil {
		return nil, fmt.Errorf("systemctl show: %s", strings.TrimSpace(string(stderr)))
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(stdout), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[key] = value
		}
	}
	return values, nil
}

func readServiceLogs(ctx context.Context, runner commandRunner, spec serviceSpec, lines int) ([]byte, error) {
	if lines < 1 || lines > 10000 {
		return nil, fmt.Errorf("lines must be between 1 and 10000")
	}
	stdout, stderr, err := runFixedCommand(ctx, runner, []string{journalctlPath}, "--user", "--unit", spec.Name, "--lines", strconv.Itoa(lines), "--no-pager", "--output=cat")
	if err != nil {
		return nil, fmt.Errorf("journalctl: %s", strings.TrimSpace(string(stderr)))
	}
	return capServiceLogOutput(stdout), nil
}
