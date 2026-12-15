//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	launchctlPath = "/bin/launchctl"
)

var (
	launchdStopTimeout      = 10 * time.Second
	launchdStopPollInterval = 100 * time.Millisecond
)

func serviceName() string { return "com.sdougbrown.derby.v2" }

func serviceDefinitionKind() string { return "launchd" }

func serviceDefinitionPath(home string) string {
	return serviceDefinitionPathForConfigHome(serviceDefinitionConfigHome(home))
}

func serviceDefinitionConfigHome(home string) string { return home }

func serviceDefinitionPathForConfigHome(home string) string {
	return home + "/Library/LaunchAgents/" + serviceName() + ".plist"
}

func serviceManagerPreflight(ctx context.Context, runner commandRunner, _ serviceSpec) error {
	_, err := validatedLaunchdDomain(ctx, runner)
	return err
}

func managedServiceInstalled(ctx context.Context, runner commandRunner, spec serviceSpec) (bool, error) {
	domain, err := validatedLaunchdDomain(ctx, runner)
	if err != nil {
		return false, err
	}
	stdout, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "print", domain+"/"+spec.Name)
	if err == nil {
		if err := validateLaunchdServiceState(stdout, spec); err != nil {
			return false, err
		}
		return true, nil
	}
	if launchdServiceAbsent(stderr) {
		return false, nil
	}
	return false, fmt.Errorf("launchctl print: %s", strings.TrimSpace(string(stderr)))
}

func stopManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) (bool, error) {
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil || !installed {
		return installed, err
	}
	domain := launchdDomain()
	if _, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "bootout", domain+"/"+spec.Name); err != nil {
		return true, fmt.Errorf("launchctl bootout: %s", strings.TrimSpace(string(stderr)))
	}
	deadline := time.Now().Add(launchdStopTimeout)
	for {
		installed, err = managedServiceInstalled(ctx, runner, spec)
		if err != nil {
			return true, err
		}
		if !installed {
			return true, nil
		}
		if !time.Now().Before(deadline) {
			return true, fmt.Errorf("launch agent remained bootstrapped after bootout")
		}
		timer := time.NewTimer(launchdStopPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return true, fmt.Errorf("waiting for launch agent bootout: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func activateManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	domain, err := validatedLaunchdDomain(ctx, runner)
	if err != nil {
		return err
	}
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		return err
	}
	if !installed {
		if _, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "bootstrap", domain, spec.DefinitionPath); err != nil {
			return fmt.Errorf("launchctl bootstrap: %s", strings.TrimSpace(string(stderr)))
		}
	}
	target := domain + "/" + spec.Name
	if _, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "enable", target); err != nil {
		return fmt.Errorf("launchctl enable: %s", strings.TrimSpace(string(stderr)))
	}
	if _, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "kickstart", "-k", target); err != nil {
		return fmt.Errorf("launchctl kickstart: %s", strings.TrimSpace(string(stderr)))
	}
	return nil
}

func restartManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		return err
	}
	if !installed {
		return fmt.Errorf("launch agent is not bootstrapped")
	}
	target := launchdDomain() + "/" + spec.Name
	if _, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "kickstart", "-k", target); err != nil {
		return fmt.Errorf("launchctl kickstart: %s", strings.TrimSpace(string(stderr)))
	}
	return nil
}

func uninstallManagedService(ctx context.Context, runner commandRunner, spec serviceSpec) error {
	_, err := stopManagedService(ctx, runner, spec)
	return err
}

func reloadServiceManagerAfterRemoval(context.Context, commandRunner, serviceSpec) error { return nil }

func inspectManagerState(ctx context.Context, runner commandRunner, spec serviceSpec) (managerCheck, error) {
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		return managerCheck{}, err
	}
	target := launchdDomain() + "/" + spec.Name
	if !installed {
		return managerCheck{Scope: target, Healthy: false, Detail: "launch agent is not bootstrapped"}, nil
	}
	return managerCheck{Scope: target, Healthy: true, Detail: "launch agent is bootstrapped"}, nil
}

func readServiceLogs(_ context.Context, _ commandRunner, spec serviceSpec, lines int) ([]byte, error) {
	if lines < 1 || lines > 10000 {
		return nil, fmt.Errorf("lines must be between 1 and 10000")
	}
	stdout, stdoutErr := tailFile(spec.StdoutPath, lines)
	if os.IsNotExist(stdoutErr) {
		stdout, stdoutErr = nil, nil
	}
	stderr, stderrErr := tailFile(spec.StderrPath, lines)
	if os.IsNotExist(stderrErr) {
		stderr, stderrErr = nil, nil
	}
	if stdoutErr != nil || stderrErr != nil {
		return nil, errors.Join(stdoutErr, stderrErr)
	}
	var output strings.Builder
	if len(stdout) > 0 {
		output.WriteString("== stdout ==\n")
		output.Write(stdout)
		if stdout[len(stdout)-1] != '\n' {
			output.WriteByte('\n')
		}
	}
	if len(stderr) > 0 {
		output.WriteString("== stderr ==\n")
		output.Write(stderr)
		if stderr[len(stderr)-1] != '\n' {
			output.WriteByte('\n')
		}
	}
	return capServiceLogOutput([]byte(output.String())), nil
}

func launchdDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func validatedLaunchdDomain(ctx context.Context, runner commandRunner) (string, error) {
	domain := launchdDomain()
	stdout, stderr, err := runFixedCommand(ctx, runner, []string{launchctlPath}, "print", domain)
	if err != nil {
		return "", fmt.Errorf("launchctl domain %s unavailable: %s", domain, strings.TrimSpace(string(stderr)))
	}
	text := string(stdout)
	if !strings.Contains(text, "type = login") && !strings.Contains(text, "type = gui") {
		return "", fmt.Errorf("launchctl domain %s is not a login GUI domain", domain)
	}
	return domain, nil
}

func validateLaunchdServiceState(output []byte, spec serviceSpec) error {
	path, pathOK := launchdPrintedValue(output, "path")
	program, programOK := launchdPrintedValue(output, "program")
	kind, kindOK := launchdPrintedValue(output, "type")
	if !pathOK || path != spec.DefinitionPath {
		return fmt.Errorf("launch agent definition path drift detected")
	}
	if !programOK || program != spec.ManagedBinary {
		return fmt.Errorf("launch agent program path drift detected")
	}
	if !kindOK || kind != "LaunchAgent" {
		return fmt.Errorf("launch agent type drift detected")
	}
	return nil
}

func launchdPrintedValue(output []byte, key string) (string, bool) {
	prefix := key + " = "
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, prefix)), true
		}
	}
	return "", false
}

func launchdServiceAbsent(stderr []byte) bool {
	text := strings.ToLower(string(stderr))
	return strings.Contains(text, "could not find service") || strings.Contains(text, "service not found")
}
