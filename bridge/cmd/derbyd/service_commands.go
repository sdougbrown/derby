//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	serviceOperationSchema  = "derby.service-operation.v1"
	serviceInstallRootName  = "service"
	serviceStagingRoot      = "/tmp"
	managedBinaryName       = "derbyd"
	managedConfigName       = "config.json"
	managedStdoutName       = "derby.stdout.log"
	managedStderrName       = "derby.stderr.log"
	maxServiceLogBytes      = 256 << 10
	maxServiceMetadataBytes = 4 << 20
	maxServiceBinaryBytes   = 256 << 20
	maxServiceCommandBytes  = 4 << 20
)

var resolveFixedServiceCommand = resolveAbsoluteCommand

type serviceSpec struct {
	Name            string
	Config          config.Config
	Home            string
	WorkingDir      string
	TailnetHostname string
	BindAddr        string
	InstallRoot     string
	ManagedBinary   string
	ManagedConfig   string
	RollbackBinary  string
	RollbackConfig  string
	StdoutPath      string
	StderrPath      string
	DefinitionPath  string
	AvenorBinary    string
	OpenCodeBinary  string
}

type serviceOperationResult struct {
	SchemaVersion string              `json:"schema_version"`
	Operation     string              `json:"operation"`
	Service       string              `json:"service"`
	Paths         servicePathsResult  `json:"paths"`
	Tailscale     serveStatus         `json:"tailscale"`
	Activation    activationBlocker   `json:"activation"`
	Checks        *serviceCheckResult `json:"checks,omitempty"`
}

type servicePathsResult struct {
	InstallRoot    string `json:"install_root"`
	ManagedBinary  string `json:"managed_binary"`
	ManagedConfig  string `json:"managed_config"`
	RollbackBinary string `json:"rollback_binary"`
	RollbackConfig string `json:"rollback_config"`
	DefinitionPath string `json:"definition_path"`
	StdoutPath     string `json:"stdout_path"`
	StderrPath     string `json:"stderr_path"`
}

type activationBlocker struct {
	Blocked bool   `json:"blocked"`
	Reason  string `json:"reason,omitempty"`
}

type serviceCheckResult struct {
	DefinitionMatches bool          `json:"definition_matches"`
	Listener          listenerCheck `json:"listener"`
	Manager           managerCheck  `json:"manager"`
	Unverified        []string      `json:"unverified"`
}

type managerCheck struct {
	Scope   string `json:"scope"`
	Healthy bool   `json:"healthy"`
	Detail  string `json:"detail"`
}

type listenerCheck struct {
	Healthy   bool     `json:"healthy"`
	Addresses []string `json:"addresses,omitempty"`
	Detail    string   `json:"detail"`
}

type serveStatus struct {
	Configured          bool   `json:"configured"`
	Target              string `json:"target"`
	ForwardIdentitySafe bool   `json:"forward_identity_safe"`
	Detail              string `json:"detail"`
}

type serveTransaction struct {
	path                string
	expectedTarget      string
	expectedHostname    string
	previous            serveStatus
	configuredFromEmpty bool
}

type ownershipPolicy uint8

const (
	ownerCurrentUser ownershipPolicy = iota
	ownerCurrentUserOrRoot
)

type managedFileState struct {
	Path         string
	Mode         os.FileMode
	SharedParent bool
	Exists       bool
	Data         []byte
}

type commandRunner interface {
	Run(context.Context, string, ...string) ([]byte, []byte, error)
}

type execCommandRunner struct{}

type boundedCommandBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (buffer *boundedCommandBuffer) Write(data []byte) (int, error) {
	originalLength := len(data)
	remaining := buffer.limit - buffer.Len()
	if remaining > 0 {
		if len(data) > remaining {
			data = data[:remaining]
			buffer.overflow = true
		}
		_, _ = buffer.Buffer.Write(data)
	} else if len(data) > 0 {
		buffer.overflow = true
	}
	return originalLength, nil
}

func runFixedCommand(ctx context.Context, runner commandRunner, candidates []string, args ...string) ([]byte, []byte, error) {
	path, err := resolveFixedServiceCommand(candidates)
	if err != nil {
		return nil, []byte(err.Error()), err
	}
	return runner.Run(ctx, path, args...)
}

func (execCommandRunner) Run(ctx context.Context, path string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = platform.SubprocessEnvironment(os.Environ())
	stdout := boundedCommandBuffer{limit: maxServiceCommandBytes}
	stderr := boundedCommandBuffer{limit: maxServiceCommandBytes}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if stdout.overflow || stderr.overflow {
		err = errors.Join(err, fmt.Errorf("command output exceeded %d bytes", maxServiceCommandBytes))
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

func runService(ctx context.Context, cfg config.Config, home string, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	return runServiceWithRunner(ctx, cfg, home, args, stdout, stderr, lookupEnv, execCommandRunner{})
}

func runServiceWithRunner(ctx context.Context, cfg config.Config, home string, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool), runner commandRunner) int {
	if len(args) == 0 {
		printServiceUsage(stderr)
		return 2
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	baseSpec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
		return 1
	}
	resolveRuntimeSpec := func() (serviceSpec, error) {
		return resolveServiceRuntimeSpec(baseSpec, lookupEnv)
	}
	switch args[0] {
	case "install", "update":
		fs := flag.NewFlagSet("derbyd service "+args[0], flag.ContinueOnError)
		fs.SetOutput(stderr)
		binaryPath := fs.String("binary", "", "absolute path to the derbyd binary to install")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 || strings.TrimSpace(*binaryPath) == "" {
			fmt.Fprintf(stderr, "usage: derbyd service %s --binary /absolute/path/to/derbyd\n", args[0])
			return 2
		}
		spec, err := resolveRuntimeSpec()
		if err != nil {
			fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
			return 1
		}
		result, err := installOrUpdateService(ctx, runner, spec, *binaryPath, args[0] == "update")
		if err != nil {
			fmt.Fprintf(stderr, "%s service: %v\n", args[0], err)
			return 1
		}
		return writeJSON(stdout, result)
	case "restart":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: derbyd service restart")
			return 2
		}
		spec, err := resolveRuntimeSpec()
		if err != nil {
			fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
			return 1
		}
		result, err := restartService(ctx, runner, spec)
		if err != nil {
			fmt.Fprintf(stderr, "restart service: %v\n", err)
			return 1
		}
		return writeJSON(stdout, result)
	case "logs":
		fs := flag.NewFlagSet("derbyd service logs", flag.ContinueOnError)
		fs.SetOutput(stderr)
		lines := fs.Int("lines", 100, "number of trailing lines to print")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if fs.NArg() != 0 {
			fmt.Fprintln(stderr, "usage: derbyd service logs [--lines N]")
			return 2
		}
		data, err := readServiceLogs(ctx, runner, baseSpec, *lines)
		if err != nil {
			fmt.Fprintf(stderr, "service logs: %v\n", err)
			return 1
		}
		_, _ = stdout.Write(data)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			_, _ = stdout.Write([]byte("\n"))
		}
		return 0
	case "uninstall":
		spec, err := resolveRuntimeSpec()
		if err != nil {
			fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
			return 1
		}
		result, err := uninstallService(ctx, runner, spec)
		if err != nil {
			fmt.Fprintf(stderr, "uninstall service: %v\n", err)
			return 1
		}
		return writeJSON(stdout, result)
	case "check":
		spec, err := resolveRuntimeSpec()
		if err != nil {
			fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
			return 1
		}
		result, err := checkService(ctx, runner, spec)
		if err != nil {
			fmt.Fprintf(stderr, "check service: %v\n", err)
			return 1
		}
		if code := writeJSON(stdout, result); code != 0 {
			return code
		}
		if !serviceCheckHealthy(result) {
			return 1
		}
		return 0
	default:
		printServiceUsage(stderr)
		return 2
	}
}

func resolveServiceSpec(cfg config.Config, home string, lookupEnv func(string) (string, bool)) (serviceSpec, error) {
	spec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		return serviceSpec{}, err
	}
	return resolveServiceRuntimeSpec(spec, lookupEnv)
}

func resolveServiceBaseSpec(cfg config.Config, home string) (serviceSpec, error) {
	if err := cfg.Validate(); err != nil {
		return serviceSpec{}, err
	}
	cleanHome := filepath.Clean(strings.TrimSpace(home))
	if cleanHome == "." || cleanHome == "" || !filepath.IsAbs(cleanHome) {
		return serviceSpec{}, fmt.Errorf("home must be an absolute path")
	}
	if cfg.Network.BindAddr != config.DefaultBindAddr {
		return serviceSpec{}, fmt.Errorf("service packaging requires bind_addr %q", config.DefaultBindAddr)
	}
	if strings.TrimSpace(cfg.Network.TailnetHostname) == "" {
		return serviceSpec{}, fmt.Errorf("service packaging requires network.tailnet_hostname")
	}
	installRoot := filepath.Join(cfg.Roots.ConfigRoot, serviceInstallRootName)
	return serviceSpec{
		Name:            serviceName(),
		Config:          cfg,
		Home:            cleanHome,
		WorkingDir:      cleanHome,
		TailnetHostname: cfg.Network.TailnetHostname,
		BindAddr:        cfg.Network.BindAddr,
		InstallRoot:     installRoot,
		ManagedBinary:   filepath.Join(installRoot, managedBinaryName),
		ManagedConfig:   filepath.Join(installRoot, managedConfigName),
		RollbackBinary:  filepath.Join(installRoot, managedBinaryName+".rollback"),
		RollbackConfig:  filepath.Join(installRoot, managedConfigName+".rollback"),
		StdoutPath:      filepath.Join(cfg.Roots.LogRoot, managedStdoutName),
		StderrPath:      filepath.Join(cfg.Roots.LogRoot, managedStderrName),
		DefinitionPath:  serviceDefinitionPathForConfigHome(serviceDefinitionConfigHome(cleanHome)),
	}, nil
}

func resolveServiceRuntimeSpec(spec serviceSpec, lookupEnv func(string) (string, bool)) (serviceSpec, error) {
	avenorBinary, err := resolveServiceExecutable(lookupEnv, "DERBY_AVENOR_BINARY", "avenor")
	if err != nil {
		return serviceSpec{}, err
	}
	opencodeBinary, err := resolveServiceExecutable(lookupEnv, "DERBY_OPENCODE_BINARY", "opencode")
	if err != nil {
		return serviceSpec{}, err
	}
	if filepath.Base(opencodeBinary) != "opencode" {
		return serviceSpec{}, fmt.Errorf("DERBY_OPENCODE_BINARY must name an opencode executable so Avenor can resolve it from the managed PATH")
	}
	spec.AvenorBinary = avenorBinary
	spec.OpenCodeBinary = opencodeBinary
	return spec, nil
}

func resolveServiceExecutable(lookupEnv func(string) (string, bool), environmentKey, name string) (string, error) {
	candidate := strings.TrimSpace(envOr(lookupEnv, environmentKey))
	configured := candidate != ""
	if !configured {
		candidate = name
	}
	path, err := exec.LookPath(candidate)
	if err != nil {
		if configured {
			return "", err
		}
		return "", fmt.Errorf("required executable %q was not found", name)
	}
	path, err = cleanAbsolutePath(path)
	if err != nil {
		return "", err
	}
	file, info, err := openVerifiedRegularFile(path, ownerCurrentUserOrRoot)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if !secureExecutableMode(info.Mode()) {
		return "", fmt.Errorf("required executable %q has unsafe mode %04o", path, info.Mode().Perm())
	}
	return path, nil
}

func installOrUpdateService(ctx context.Context, runner commandRunner, spec serviceSpec, binaryPath string, requireExisting bool) (serviceOperationResult, error) {
	if err := validateServicePaths(spec); err != nil {
		return serviceOperationResult{}, err
	}
	if err := validateManagedInstallState(spec); err != nil {
		return serviceOperationResult{}, err
	}
	if err := serviceManagerPreflight(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	installed, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	if requireExisting && !installed {
		return serviceOperationResult{}, fmt.Errorf("managed service is not installed")
	}
	if !requireExisting && installed {
		return serviceOperationResult{}, fmt.Errorf("managed service is already installed")
	}
	configBytes, err := json.MarshalIndent(spec.Config, "", "  ")
	if err != nil {
		return serviceOperationResult{}, err
	}
	configBytes = append(configBytes, '\n')
	definitionBytes, err := renderServiceDefinition(spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	if err := rejectDefinitionDrift(spec, definitionBytes, requireExisting); err != nil {
		return serviceOperationResult{}, err
	}
	if err := ensurePrivateDir(spec.InstallRoot); err != nil {
		return serviceOperationResult{}, err
	}
	if err := ensureSharedManagedDir(filepath.Dir(spec.DefinitionPath)); err != nil {
		return serviceOperationResult{}, err
	}
	if err := ensurePrivateDir(filepath.Dir(spec.StdoutPath)); err != nil {
		return serviceOperationResult{}, err
	}
	previous, err := captureManagedFileStates(
		managedFileState{Path: spec.ManagedBinary, Mode: 0o700},
		managedFileState{Path: spec.RollbackBinary, Mode: 0o700},
		managedFileState{Path: spec.ManagedConfig, Mode: 0o600},
		managedFileState{Path: spec.RollbackConfig, Mode: 0o600},
		managedFileState{Path: spec.DefinitionPath, Mode: 0o600, SharedParent: true},
	)
	if err != nil {
		return serviceOperationResult{}, err
	}
	if requireExisting && (!previous[0].Exists || !previous[2].Exists || !previous[4].Exists) {
		return serviceOperationResult{}, fmt.Errorf("managed service files are incomplete")
	}
	if !requireExisting {
		for _, state := range previous {
			if state.Exists {
				return serviceOperationResult{}, fmt.Errorf("managed service files already exist")
			}
		}
	}
	stagedBinary, err := stageBinary(binaryPath, serviceStagingRoot)
	if err != nil {
		return serviceOperationResult{}, err
	}
	defer removeIfExists(stagedBinary)
	stagedConfig, err := stageBytes(serviceStagingRoot, "derby-service-config-", configBytes, 0o600)
	if err != nil {
		return serviceOperationResult{}, err
	}
	defer removeIfExists(stagedConfig)
	stagedDefinition, err := stageBytes(serviceStagingRoot, "derby-service-definition-", definitionBytes, 0o600)
	if err != nil {
		return serviceOperationResult{}, err
	}
	defer removeIfExists(stagedDefinition)

	serveTxn, err := beginServeTransaction(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	stoppedExisting := false
	restoreStoppedExisting := func(cause error) (serviceOperationResult, error) {
		if !stoppedExisting {
			return serviceOperationResult{}, cause
		}
		restoreErr := activateManagedService(ctx, runner, spec)
		if restoreErr == nil {
			restoreErr = waitForLocalService(ctx, runner, spec, true)
		}
		return serviceOperationResult{}, errors.Join(cause, restoreErr)
	}
	if requireExisting {
		stoppedExisting, err = stopManagedService(ctx, runner, spec)
		if err != nil {
			return restoreStoppedExisting(err)
		}
		if !stoppedExisting {
			return serviceOperationResult{}, fmt.Errorf("managed service disappeared before update")
		}
		if err := waitForLocalService(ctx, runner, spec, false); err != nil {
			return restoreStoppedExisting(err)
		}
	}
	rollbackPublished := func(cause error) (serviceOperationResult, error) {
		var managerRollbackErr error
		if installed {
			_, managerRollbackErr = stopManagedService(ctx, runner, spec)
		} else {
			managerRollbackErr = uninstallManagedService(ctx, runner, spec)
		}
		restoreErr := restoreManagedFileStates(previous)
		var reloadErr error
		if !installed && restoreErr == nil {
			reloadErr = reloadServiceManagerAfterRemoval(ctx, runner, spec)
		}
		var reactivateErr error
		if installed && restoreErr == nil {
			reactivateErr = activateManagedService(ctx, runner, spec)
			if reactivateErr == nil {
				reactivateErr = waitForLocalService(ctx, runner, spec, true)
			}
		}
		return serviceOperationResult{}, errors.Join(cause, managerRollbackErr, restoreErr, reloadErr, reactivateErr, serveTxn.rollbackToEmpty(ctx, runner))
	}
	if err := publishStagedFile(stagedBinary, spec.ManagedBinary, spec.RollbackBinary, 0o700); err != nil {
		return rollbackPublished(err)
	}
	if err := publishStagedFile(stagedConfig, spec.ManagedConfig, spec.RollbackConfig, 0o600); err != nil {
		return rollbackPublished(err)
	}
	if err := publishStagedFileWithParentPolicy(stagedDefinition, spec.DefinitionPath, "", 0o600, true); err != nil {
		return rollbackPublished(err)
	}
	if err := activateManagedService(ctx, runner, spec); err != nil {
		return rollbackPublished(err)
	}
	if err := waitForLocalService(ctx, runner, spec, true); err != nil {
		return rollbackPublished(err)
	}
	serve, err := serveTxn.ensureConfigured(ctx, runner)
	if err != nil {
		return rollbackPublished(err)
	}
	check, err := checkService(ctx, runner, spec)
	if err != nil {
		return rollbackPublished(err)
	}
	if !serviceCheckHealthy(check) {
		return rollbackPublished(fmt.Errorf("service postcondition failed"))
	}
	check.Tailscale = serve
	check.Operation = map[bool]string{true: "update", false: "install"}[requireExisting]
	return check, nil
}

func checkService(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	definitionBytes, err := renderServiceDefinition(spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	definitionMatches, err := definitionMatches(spec.DefinitionPath, definitionBytes)
	if err != nil {
		return serviceOperationResult{}, err
	}
	manager, err := inspectManagerState(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	listener, err := inspectListener(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	serve, err := inspectServe(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	return serviceOperationResult{
		SchemaVersion: serviceOperationSchema,
		Operation:     "check",
		Service:       spec.Name,
		Paths:         resultPaths(spec),
		Tailscale:     serve,
		Activation:    activationBlocker{},
		Checks: &serviceCheckResult{
			DefinitionMatches: definitionMatches,
			Listener:          listener,
			Manager:           manager,
			Unverified: []string{
				"Negative LAN reachability and unauthenticated tailnet probes are not claimed by this command; capture them separately on disposable hosts.",
				"Logout and reboot lifecycle proof is not claimed unless separately captured on a disposable host.",
			},
		},
	}, nil
}

func serviceRuntimeSearchPath(spec serviceSpec) (string, error) {
	directories := []string{filepath.Dir(spec.OpenCodeBinary), filepath.Dir(spec.AvenorBinary), "/usr/bin", "/bin"}
	seen := make(map[string]struct{}, len(directories))
	result := make([]string, 0, len(directories))
	for _, directory := range directories {
		clean, err := cleanAbsolutePath(directory)
		if err != nil {
			return "", err
		}
		if strings.Contains(clean, ":") {
			return "", fmt.Errorf("service runtime executable directory cannot contain a PATH separator: %s", clean)
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		result = append(result, clean)
	}
	return strings.Join(result, ":"), nil
}

func serviceCheckHealthy(result serviceOperationResult) bool {
	return result.Checks != nil && result.Checks.DefinitionMatches && result.Checks.Manager.Healthy && result.Checks.Listener.Healthy && result.Tailscale.Configured && result.Tailscale.ForwardIdentitySafe
}

func restartService(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	if err := validateManagedInstallState(spec); err != nil {
		return serviceOperationResult{}, err
	}
	definition, err := renderServiceDefinition(spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	if err := rejectDefinitionDrift(spec, definition, true); err != nil {
		return serviceOperationResult{}, err
	}
	if err := serviceManagerPreflight(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	serve, err := inspectServe(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	if !serve.Configured || !serve.ForwardIdentitySafe {
		return serviceOperationResult{}, fmt.Errorf("tailscale serve drift detected: %s", serve.Detail)
	}
	if err := restartManagedService(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	if err := waitForLocalService(ctx, runner, spec, true); err != nil {
		return serviceOperationResult{}, err
	}
	result, err := checkService(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	if !serviceCheckHealthy(result) {
		return serviceOperationResult{}, fmt.Errorf("service restart postcondition failed")
	}
	result.Operation = "restart"
	return result, nil
}

func waitForLocalService(ctx context.Context, runner commandRunner, spec serviceSpec, healthy bool) error {
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var lastManager managerCheck
	var lastListener listenerCheck
	for {
		manager, err := inspectManagerState(waitCtx, runner, spec)
		if err != nil {
			return err
		}
		listener, err := inspectListener(waitCtx, runner, spec)
		if err != nil {
			return err
		}
		lastManager, lastListener = manager, listener
		if healthy && manager.Healthy && listener.Healthy {
			return nil
		}
		if !healthy && !manager.Healthy && !listener.Healthy && len(listener.Addresses) == 0 {
			return nil
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("service transition timed out: manager=%s listener=%s", lastManager.Detail, lastListener.Detail)
		case <-ticker.C:
		}
	}
}

func uninstallService(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	if err := validateManagedUninstallState(spec); err != nil {
		return serviceOperationResult{}, err
	}
	servePath, err := resolveFixedServiceCommand(tailscaleCommandCandidates())
	if err != nil {
		return serviceOperationResult{}, err
	}
	if err := rejectUnexpectedServeState(ctx, runner, servePath, spec.BindAddr, spec.TailnetHostname); err != nil {
		return serviceOperationResult{}, err
	}
	wasInstalled, err := managedServiceInstalled(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	reactivate := func() error {
		if !wasInstalled {
			return nil
		}
		if err := activateManagedService(ctx, runner, spec); err != nil {
			return err
		}
		return waitForLocalService(ctx, runner, spec, true)
	}
	if err := uninstallManagedService(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, errors.Join(err, reactivate())
	}
	if err := clearManagedServe(ctx, runner, servePath, spec.BindAddr, spec.TailnetHostname); err != nil {
		return serviceOperationResult{}, errors.Join(err, reactivate())
	}
	for _, state := range []managedFileState{
		{Path: spec.DefinitionPath, Mode: 0o600},
		{Path: spec.ManagedBinary, Mode: 0o700},
		{Path: spec.RollbackBinary, Mode: 0o700},
		{Path: spec.ManagedConfig, Mode: 0o600},
		{Path: spec.RollbackConfig, Mode: 0o600},
	} {
		if err := removeManagedFileIfPresent(state.Path, state.Mode); err != nil {
			return serviceOperationResult{}, err
		}
	}
	if err := reloadServiceManagerAfterRemoval(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	if err := removeDirIfEmpty(spec.InstallRoot); err != nil {
		return serviceOperationResult{}, err
	}
	return serviceOperationResult{
		SchemaVersion: serviceOperationSchema,
		Operation:     "uninstall",
		Service:       spec.Name,
		Paths:         resultPaths(spec),
		Activation:    activationBlocker{},
	}, nil
}

func renderServiceDefinition(spec serviceSpec) ([]byte, error) {
	if strings.TrimSpace(spec.AvenorBinary) == "" || strings.TrimSpace(spec.OpenCodeBinary) == "" {
		return nil, fmt.Errorf("service runtime executables are required")
	}
	runtimePath, err := serviceRuntimeSearchPath(spec)
	if err != nil {
		return nil, err
	}
	env := map[string]string{
		"DERBY_AVENOR_BINARY":   spec.AvenorBinary,
		"DERBY_OPENCODE_BINARY": spec.OpenCodeBinary,
		"PATH":                  runtimePath,
	}
	switch serviceDefinitionKind() {
	case "launchd":
		rendered, err := platform.RenderLaunchAgent(platform.LaunchAgentConfig{
			Label:            spec.Name,
			Program:          spec.ManagedBinary,
			Arguments:        []string{"--home", spec.Home, "--config", spec.ManagedConfig, "serve"},
			WorkingDirectory: spec.WorkingDir,
			Environment:      env,
			StdoutPath:       spec.StdoutPath,
			StderrPath:       spec.StderrPath,
		})
		if err != nil {
			return nil, err
		}
		return []byte(rendered), nil
	case "systemd":
		rendered, err := platform.RenderSystemdUserUnit(platform.SystemdUnitConfig{
			Description:      "Derby bridge",
			ExecStartArgs:    []string{spec.ManagedBinary, "--home", spec.Home, "--config", spec.ManagedConfig, "serve"},
			WorkingDirectory: spec.WorkingDir,
			Environment:      env,
			Restart:          "on-failure",
			RestartSec:       "5s",
			KillMode:         "mixed",
			TimeoutStopSec:   "20s",
			WantedBy:         "default.target",
		})
		if err != nil {
			return nil, err
		}
		return []byte(rendered), nil
	default:
		return nil, fmt.Errorf("unsupported service definition kind %q", serviceDefinitionKind())
	}
}

func validateServicePaths(spec serviceSpec) error {
	for label, path := range map[string]string{
		"home":            spec.Home,
		"install root":    spec.InstallRoot,
		"managed binary":  spec.ManagedBinary,
		"managed config":  spec.ManagedConfig,
		"rollback binary": spec.RollbackBinary,
		"rollback config": spec.RollbackConfig,
		"definition":      spec.DefinitionPath,
		"stdout":          spec.StdoutPath,
		"stderr":          spec.StderrPath,
	} {
		if err := store.ValidateRootPath(path, label); err != nil {
			return err
		}
	}
	for _, root := range []string{spec.InstallRoot, filepath.Dir(spec.DefinitionPath), filepath.Dir(spec.StdoutPath)} {
		if err := store.ValidateRootPath(root, root); err != nil {
			return err
		}
		if err := validateManagedDirTarget(root); err != nil {
			return err
		}
	}
	if _, err := netip.ParseAddrPort(spec.BindAddr); err != nil {
		return err
	}
	return nil
}

func validateManagedInstallState(spec serviceSpec) error {
	for _, state := range []managedFileState{
		{Path: spec.ManagedBinary, Mode: 0o700},
		{Path: spec.RollbackBinary, Mode: 0o700},
		{Path: spec.ManagedConfig, Mode: 0o600},
		{Path: spec.RollbackConfig, Mode: 0o600},
		{Path: spec.DefinitionPath, Mode: 0o600},
	} {
		if err := validateOptionalManagedFile(state.Path, state.Mode); err != nil {
			return err
		}
	}
	return nil
}

func validateManagedUninstallState(spec serviceSpec) error {
	if err := validateManagedInstallState(spec); err != nil {
		return err
	}
	expected, err := renderServiceDefinition(spec)
	if err != nil {
		return err
	}
	return rejectDefinitionDrift(spec, expected, false)
}

func validateOptionalManagedFile(path string, mode os.FileMode) error {
	_, err := readExpectedManagedFile(path, mode)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func rejectDefinitionDrift(spec serviceSpec, expected []byte, requireExisting bool) error {
	matches, err := definitionMatches(spec.DefinitionPath, expected)
	if os.IsNotExist(err) {
		if requireExisting {
			return fmt.Errorf("service definition is not installed")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !matches {
		return fmt.Errorf("service definition drift detected at %s", spec.DefinitionPath)
	}
	return nil
}

func definitionMatches(path string, expected []byte) (bool, error) {
	data, err := readExpectedManagedFile(path, 0o600)
	if err != nil {
		return false, err
	}
	return bytes.Equal(data, expected), nil
}

func captureManagedFileStates(states ...managedFileState) ([]managedFileState, error) {
	captured := make([]managedFileState, 0, len(states))
	for _, state := range states {
		data, err := readExpectedManagedFile(state.Path, state.Mode)
		if err == nil {
			state.Exists = true
			state.Data = data
			captured = append(captured, state)
			continue
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		captured = append(captured, state)
	}
	return captured, nil
}

func restoreManagedFileStates(states []managedFileState) error {
	var result error
	for _, state := range states {
		if !state.Exists {
			result = errors.Join(result, removeManagedFileIfPresent(state.Path, state.Mode))
			continue
		}
		result = errors.Join(result, writeManagedFileAtomicWithParentPolicy(state.Path, state.Data, state.Mode, state.SharedParent))
	}
	return result
}

func stageBinary(path, stagingDir string) (string, error) {
	file, info, err := openVerifiedRegularFile(path, ownerCurrentUserOrRoot)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if !secureExecutableMode(info.Mode()) || info.Size() <= 0 || info.Size() > maxServiceBinaryBytes {
		return "", fmt.Errorf("binary path is unsafe: %s", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxServiceBinaryBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) != info.Size() {
		return "", fmt.Errorf("binary changed while staging: %s", path)
	}
	return stageBytes(stagingDir, "derby-service-binary-", data, 0o700)
}

func stageBytes(dir, prefix string, data []byte, mode os.FileMode) (string, error) {
	file, err := os.CreateTemp(dir, prefix)
	if err != nil {
		return "", err
	}
	path := file.Name()
	cleanup := func(result error) (string, error) {
		_ = file.Close()
		if result != nil {
			_ = os.Remove(path)
			return "", result
		}
		return path, nil
	}
	if _, err := file.Write(data); err != nil {
		return cleanup(err)
	}
	if err := file.Chmod(mode); err != nil {
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		return cleanup(err)
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

func publishStagedFile(stagedPath, activePath, rollbackPath string, mode os.FileMode) error {
	return publishStagedFileWithParentPolicy(stagedPath, activePath, rollbackPath, mode, false)
}

func publishStagedFileWithParentPolicy(stagedPath, activePath, rollbackPath string, mode os.FileMode, sharedParent bool) error {
	staged, err := readSafeFile(stagedPath)
	if err != nil {
		return err
	}
	if rollbackPath != "" {
		if current, err := readExpectedManagedFile(activePath, mode); err == nil {
			if err := writeManagedFileAtomic(rollbackPath, current, mode); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return writeManagedFileAtomicWithParentPolicy(activePath, staged, mode, sharedParent)
}

func ensurePrivateDir(path string) error {
	return ensureManagedDir(path, true)
}

func ensureSharedManagedDir(path string) error {
	return ensureManagedDir(path, false)
}

func ensureManagedDir(path string, private bool) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if clean == string(os.PathSeparator) {
		return fmt.Errorf("private directory is unsafe: %s", clean)
	}
	parts := strings.Split(strings.TrimPrefix(clean, string(os.PathSeparator)), string(os.PathSeparator))
	components := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			components = append(components, part)
		}
	}
	current := string(os.PathSeparator)
	for index, part := range components {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if err := os.Mkdir(current, 0o700); err != nil && !os.IsExist(err) {
				return err
			}
			info, err = os.Lstat(current)
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if index == len(components)-1 {
				return fmt.Errorf("private directory is unsafe: %s", current)
			}
			resolved, resolveErr := resolveTrustedRootOwnedDirectorySymlink(current, info)
			if resolveErr != nil {
				return fmt.Errorf("private directory is unsafe: %s", current)
			}
			current = resolved
			continue
		}
		if !info.IsDir() {
			return fmt.Errorf("private directory is unsafe: %s", current)
		}
		if index == len(components)-1 {
			if !platform.OwnedByCurrentUser(info) {
				return fmt.Errorf("managed directory is unsafe: %s", current)
			}
			if private && info.Mode().Perm() != 0o700 {
				if err := os.Chmod(current, 0o700); err != nil {
					return err
				}
			}
			if !private && info.Mode().Perm()&0o022 != 0 {
				return fmt.Errorf("shared managed directory is writable by group or other: %s", current)
			}
			continue
		}
		if !secureManagedDirectoryComponent(info) {
			return fmt.Errorf("private directory is unsafe: %s", current)
		}
	}
	return nil
}

func writeManagedFileAtomic(path string, data []byte, mode os.FileMode) error {
	return writeManagedFileAtomicWithParentPolicy(path, data, mode, false)
}

func writeManagedFileAtomicWithParentPolicy(path string, data []byte, mode os.FileMode, sharedParent bool) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if sharedParent {
		err = ensureSharedManagedDir(filepath.Dir(clean))
	} else {
		err = ensurePrivateDir(filepath.Dir(clean))
	}
	if err != nil {
		return err
	}
	if err := validateOptionalManagedFile(clean, mode); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(clean), "."+filepath.Base(clean)+".tmp-")
	if err != nil {
		return err
	}
	temporary := file.Name()
	cleanup := func(result error) error {
		closeErr := file.Close()
		removeErr := os.Remove(temporary)
		if os.IsNotExist(removeErr) {
			removeErr = nil
		}
		if result != nil {
			return errors.Join(result, closeErr, removeErr)
		}
		return errors.Join(closeErr, removeErr)
	}
	if err := file.Chmod(mode); err != nil {
		return cleanup(err)
	}
	if _, err := file.Write(data); err != nil {
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		return cleanup(err)
	}
	if err := file.Close(); err != nil {
		removeErr := os.Remove(temporary)
		return errors.Join(err, removeErr, syncParent(clean))
	}
	if err := validateOptionalManagedFile(clean, mode); err != nil {
		removeErr := os.Remove(temporary)
		return errors.Join(err, removeErr, syncParent(clean))
	}
	if err := os.Rename(temporary, clean); err != nil {
		removeErr := os.Remove(temporary)
		return errors.Join(err, removeErr, syncParent(clean))
	}
	return syncParent(clean)
}

func readSafeFile(path string) ([]byte, error) {
	return readOwnedFile(path, ownerCurrentUser)
}

func readExpectedManagedFile(path string, mode os.FileMode) ([]byte, error) {
	file, info, err := openVerifiedManagedRegularFile(path, ownerCurrentUser, mode)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	limit := int64(maxServiceMetadataBytes)
	if mode.Perm() == 0o700 {
		limit = maxServiceBinaryBytes
	}
	return readBoundedExactFile(file, info, path, limit)
}

func readOwnedFile(path string, policy ownershipPolicy) ([]byte, error) {
	file, info, err := openVerifiedRegularFile(path, policy)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readBoundedExactFile(file, info, path, maxServiceBinaryBytes)
}

func readBoundedExactFile(file *os.File, info os.FileInfo, path string, limit int64) ([]byte, error) {
	if info.Size() < 0 || info.Size() > limit {
		return nil, fmt.Errorf("file exceeds the %d-byte size limit: %s", limit, path)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != info.Size() {
		return nil, fmt.Errorf("file changed while reading: %s", path)
	}
	return data, nil
}

func cleanAbsolutePath(path string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "." || clean == "" || !filepath.IsAbs(clean) {
		return "", fmt.Errorf("path must be absolute: %s", path)
	}
	return clean, nil
}

func validateManagedDirTarget(path string) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if err := validateManagedParentComponents(filepath.Dir(clean)); err != nil {
		return err
	}
	info, err := os.Lstat(clean)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("private directory is unsafe: %s", clean)
	}
	return nil
}

func validateManagedParentComponents(path string) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if clean == string(os.PathSeparator) {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(clean, string(os.PathSeparator)), string(os.PathSeparator))
	current := string(os.PathSeparator)
	for _, part := range parts {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, resolveErr := resolveTrustedRootOwnedDirectorySymlink(current, info)
			if resolveErr != nil {
				return fmt.Errorf("managed path is unsafe: %s", current)
			}
			current = resolved
			continue
		}
		if !secureManagedDirectoryComponent(info) {
			return fmt.Errorf("managed path is unsafe: %s", current)
		}
	}
	return nil
}

func openVerifiedRegularFile(path string, policy ownershipPolicy) (*os.File, os.FileInfo, error) {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return nil, nil, err
	}
	if err := validateExecutableParentComponents(filepath.Dir(clean)); err != nil {
		return nil, nil, err
	}
	file, err := os.OpenFile(clean, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, fmt.Errorf("file is unsafe: %s", clean)
		}
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || !ownedByPolicy(info, policy) {
		_ = file.Close()
		return nil, nil, fmt.Errorf("file is unsafe: %s", clean)
	}
	return file, info, nil
}

func validateExecutableParentComponents(path string) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if clean == string(os.PathSeparator) {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(clean, string(os.PathSeparator)), string(os.PathSeparator))
	current := string(os.PathSeparator)
	for _, part := range parts {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, resolveErr := resolveTrustedRootOwnedDirectorySymlink(current, info)
			if resolveErr != nil {
				return fmt.Errorf("executable parent is unsafe: %s", current)
			}
			current = resolved
			info, err = os.Lstat(current)
			if err != nil {
				return err
			}
		}
		if !secureManagedDirectoryComponent(info) {
			return fmt.Errorf("executable parent is unsafe: %s", current)
		}
	}
	return nil
}

func openVerifiedManagedRegularFile(path string, policy ownershipPolicy, mode os.FileMode) (*os.File, os.FileInfo, error) {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return nil, nil, err
	}
	if err := validateManagedParentComponents(filepath.Dir(clean)); err != nil {
		return nil, nil, err
	}
	file, err := os.OpenFile(clean, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, fmt.Errorf("file is unsafe: %s", clean)
		}
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || !ownedByPolicy(info, policy) || info.Mode().Perm() != mode {
		_ = file.Close()
		return nil, nil, fmt.Errorf("file is unsafe: %s", clean)
	}
	return file, info, nil
}

func secureManagedDirectoryComponent(info os.FileInfo) bool {
	if !info.IsDir() || !ownedByPolicy(info, ownerCurrentUserOrRoot) {
		return false
	}
	writable := info.Mode().Perm()&0o022 != 0
	return !writable || (ownedByRoot(info) && info.Mode()&os.ModeSticky != 0)
}

func ownedByPolicy(info os.FileInfo, policy ownershipPolicy) bool {
	if platform.OwnedByCurrentUser(info) {
		return true
	}
	if policy != ownerCurrentUserOrRoot {
		return false
	}
	return ownedByRoot(info)
}

func ownedByRoot(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func resolveTrustedRootOwnedDirectorySymlink(path string, info os.FileInfo) (string, error) {
	if !ownedByRoot(info) {
		return "", fmt.Errorf("symlink is not root-owned: %s", path)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	resolved, err = cleanAbsolutePath(resolved)
	if err != nil {
		return "", err
	}
	resolvedInfo, err := os.Lstat(resolved)
	if err != nil {
		return "", err
	}
	if resolvedInfo.Mode()&os.ModeSymlink != 0 || !secureManagedDirectoryComponent(resolvedInfo) {
		return "", fmt.Errorf("symlink target is unsafe: %s", resolved)
	}
	return resolved, nil
}

func syncParent(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return err
	}
	return nil
}

func removeIfExists(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func removeManagedFileIfPresent(path string, mode os.FileMode) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if err := validateManagedParentComponents(filepath.Dir(clean)); err != nil {
		return err
	}
	info, err := os.Lstat(clean)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !ownedByPolicy(info, ownerCurrentUser) || info.Mode().Perm() != mode {
		return fmt.Errorf("file is unsafe: %s", clean)
	}
	if err := os.Remove(clean); err != nil {
		return err
	}
	return syncParent(clean)
}

func removeDirIfEmpty(path string) error {
	clean, err := cleanAbsolutePath(path)
	if err != nil {
		return err
	}
	if err := validateManagedParentComponents(filepath.Dir(clean)); err != nil {
		return err
	}
	info, err := os.Lstat(clean)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("private directory is unsafe: %s", clean)
	}
	entries, err := os.ReadDir(clean)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return nil
	}
	if err := os.Remove(clean); err != nil {
		return err
	}
	return syncParent(clean)
}

func resultPaths(spec serviceSpec) servicePathsResult {
	return servicePathsResult{
		InstallRoot:    spec.InstallRoot,
		ManagedBinary:  spec.ManagedBinary,
		ManagedConfig:  spec.ManagedConfig,
		RollbackBinary: spec.RollbackBinary,
		RollbackConfig: spec.RollbackConfig,
		DefinitionPath: spec.DefinitionPath,
		StdoutPath:     spec.StdoutPath,
		StderrPath:     spec.StderrPath,
	}
}

func inspectServe(ctx context.Context, runner commandRunner, spec serviceSpec) (serveStatus, error) {
	path, err := resolveFixedServiceCommand(tailscaleCommandCandidates())
	if err != nil {
		return serveStatus{}, err
	}
	return inspectServeWithCommand(ctx, runner, path, spec.BindAddr, spec.TailnetHostname)
}

func inspectServeWithCommand(ctx context.Context, runner commandRunner, path, expectedTarget string, expectedHostname ...string) (serveStatus, error) {
	stdout, stderr, err := runner.Run(ctx, path, "serve", "status", "--json")
	if err != nil {
		return serveStatus{}, fmt.Errorf("tailscale serve status: %s%s", strings.TrimSpace(string(stderr)), strings.TrimSpace(string(stdout)))
	}
	return evaluateServeStatus(stdout, expectedTarget, expectedHostname...)
}

func beginServeTransaction(ctx context.Context, runner commandRunner, spec serviceSpec) (serveTransaction, error) {
	path, err := resolveFixedServiceCommand(tailscaleCommandCandidates())
	if err != nil {
		return serveTransaction{}, err
	}
	previous, err := inspectServeWithCommand(ctx, runner, path, spec.BindAddr, spec.TailnetHostname)
	if err != nil {
		return serveTransaction{}, err
	}
	return serveTransaction{path: path, expectedTarget: spec.BindAddr, expectedHostname: spec.TailnetHostname, previous: previous}, nil
}

func (txn *serveTransaction) ensureConfigured(ctx context.Context, runner commandRunner) (serveStatus, error) {
	if txn.previous.Configured && txn.previous.ForwardIdentitySafe {
		return txn.previous, nil
	}
	if txn.previous.Detail != "empty serve config" {
		return serveStatus{}, fmt.Errorf("tailscale serve drift detected: %s", txn.previous.Detail)
	}
	if _, stderr, err := runner.Run(ctx, txn.path, "serve", "--bg", "--yes", txn.expectedTarget); err != nil {
		return serveStatus{}, fmt.Errorf("configure tailscale serve: %s", strings.TrimSpace(string(stderr)))
	}
	txn.configuredFromEmpty = true
	status, err := inspectServeWithCommand(ctx, runner, txn.path, txn.expectedTarget, txn.expectedHostname)
	if err != nil {
		return serveStatus{}, errors.Join(err, txn.rollbackToEmpty(ctx, runner))
	}
	if !status.Configured || !status.ForwardIdentitySafe {
		return serveStatus{}, errors.Join(fmt.Errorf("tailscale serve postcondition failed: %s", status.Detail), txn.rollbackToEmpty(ctx, runner))
	}
	return status, nil
}

func (txn *serveTransaction) rollbackToEmpty(ctx context.Context, runner commandRunner) error {
	if !txn.configuredFromEmpty {
		return nil
	}
	if err := resetServeAndVerifyEmpty(ctx, runner, txn.path, txn.expectedTarget); err != nil {
		return err
	}
	txn.configuredFromEmpty = false
	return nil
}

func rejectUnexpectedServeState(ctx context.Context, runner commandRunner, path, expectedTarget string, expectedHostname ...string) error {
	status, err := inspectServeWithCommand(ctx, runner, path, expectedTarget, expectedHostname...)
	if err != nil {
		return err
	}
	if status.Detail == "empty serve config" {
		return nil
	}
	if status.Configured && status.ForwardIdentitySafe {
		return nil
	}
	return fmt.Errorf("tailscale serve drift detected: %s", status.Detail)
}

func clearManagedServe(ctx context.Context, runner commandRunner, path, expectedTarget string, expectedHostname ...string) error {
	status, err := inspectServeWithCommand(ctx, runner, path, expectedTarget, expectedHostname...)
	if err != nil {
		return err
	}
	if status.Detail == "empty serve config" {
		return nil
	}
	if !status.Configured || !status.ForwardIdentitySafe {
		return fmt.Errorf("tailscale serve drift detected: %s", status.Detail)
	}
	return resetServeAndVerifyEmpty(ctx, runner, path, expectedTarget)
}

func resetServeAndVerifyEmpty(ctx context.Context, runner commandRunner, path, expectedTarget string) error {
	if _, stderr, err := runner.Run(ctx, path, "serve", "reset"); err != nil {
		return fmt.Errorf("tailscale serve reset: %s", strings.TrimSpace(string(stderr)))
	}
	status, err := inspectServeWithCommand(ctx, runner, path, expectedTarget)
	if err != nil {
		return err
	}
	if status.Configured || !status.ForwardIdentitySafe || status.Detail != "empty serve config" {
		return fmt.Errorf("tailscale serve reset did not restore empty state: %s", status.Detail)
	}
	return nil
}

func evaluateServeStatus(raw []byte, expectedTarget string, expectedHostname ...string) (serveStatus, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return serveStatus{}, fmt.Errorf("tailscale serve status was empty")
	}
	status := serveStatus{Target: expectedTarget, ForwardIdentitySafe: true, Detail: "tailscale serve config does not target Derby"}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return serveStatus{}, err
	}
	if len(root) == 0 {
		status.Detail = "empty serve config"
		return status, nil
	}
	if hasForbiddenServeKeysRecursive(raw) {
		status.ForwardIdentitySafe = false
		status.Detail = "tailscale serve exposes forwarding or identity capabilities"
		return status, nil
	}
	tcpRaw, ok := root["TCP"]
	if !ok {
		status.Detail = "tailscale serve has unexpected top-level mappings"
		return status, nil
	}
	var tcp map[string]json.RawMessage
	if err := json.Unmarshal(tcpRaw, &tcp); err != nil {
		return serveStatus{}, err
	}
	if len(tcp) != 1 {
		status.Detail = "tailscale serve has unexpected TCP mappings"
		return status, nil
	}
	portRaw, ok := tcp["443"]
	if !ok {
		status.Detail = "tailscale serve is not pinned to TCP/443"
		return status, nil
	}
	var port map[string]json.RawMessage
	if err := json.Unmarshal(portRaw, &port); err != nil {
		return serveStatus{}, err
	}
	if targetRaw, legacy := port["Target"]; legacy {
		if len(root) != 1 || len(port) != 1 {
			status.Detail = "tailscale serve has unexpected Derby mapping keys"
			return status, nil
		}
		return evaluateServeTarget(status, targetRaw, expectedTarget)
	}
	var https bool
	if len(port) != 1 || json.Unmarshal(port["HTTPS"], &https) != nil || !https {
		status.Detail = "tailscale serve has unexpected TCP/443 configuration"
		return status, nil
	}
	webRaw, ok := root["Web"]
	if !ok || (len(root) != 2 && len(root) != 3) {
		status.Detail = "tailscale serve has unexpected top-level mappings"
		return status, nil
	}
	var web map[string]json.RawMessage
	if err := json.Unmarshal(webRaw, &web); err != nil || len(web) != 1 {
		status.Detail = "tailscale serve has unexpected HTTPS hosts"
		return status, nil
	}
	var host string
	var hostRaw json.RawMessage
	for host, hostRaw = range web {
	}
	if !strings.HasSuffix(host, ":443") {
		status.Detail = "tailscale serve HTTPS host is not pinned to port 443"
		return status, nil
	}
	if len(expectedHostname) > 0 && strings.TrimSpace(expectedHostname[0]) != "" {
		expectedHost := strings.TrimSuffix(strings.TrimSpace(expectedHostname[0]), ".") + ":443"
		if host != expectedHost {
			status.Detail = "tailscale serve HTTPS host does not match the configured tailnet hostname"
			return status, nil
		}
	}
	funnelRaw, funnelPresent := root["AllowFunnel"]
	if len(root) == 3 && !funnelPresent {
		status.Detail = "tailscale serve has unexpected top-level mappings"
		return status, nil
	}
	if funnelPresent {
		var funnel map[string]bool
		if err := json.Unmarshal(funnelRaw, &funnel); err != nil || len(funnel) != 1 || funnel[host] {
			status.Detail = "tailscale serve has unexpected funnel configuration"
			return status, nil
		}
		if _, ok := funnel[host]; !ok {
			status.Detail = "tailscale serve funnel host does not match HTTPS host"
			return status, nil
		}
	}
	var hostConfig map[string]json.RawMessage
	if err := json.Unmarshal(hostRaw, &hostConfig); err != nil || len(hostConfig) != 1 {
		status.Detail = "tailscale serve has unexpected HTTPS host configuration"
		return status, nil
	}
	var handlers map[string]json.RawMessage
	if err := json.Unmarshal(hostConfig["Handlers"], &handlers); err != nil || len(handlers) != 1 {
		status.Detail = "tailscale serve has unexpected HTTP handlers"
		return status, nil
	}
	handlerRaw, ok := handlers["/"]
	if !ok {
		status.Detail = "tailscale serve does not proxy the root path"
		return status, nil
	}
	var handler map[string]json.RawMessage
	if err := json.Unmarshal(handlerRaw, &handler); err != nil || len(handler) != 1 {
		status.Detail = "tailscale serve has unexpected root handler"
		return status, nil
	}
	proxyRaw, ok := handler["Proxy"]
	if !ok {
		status.Detail = "tailscale serve root handler is not a proxy"
		return status, nil
	}
	return evaluateServeTarget(status, proxyRaw, expectedTarget)
}

func evaluateServeTarget(status serveStatus, raw json.RawMessage, expectedTarget string) (serveStatus, error) {
	var target string
	if err := json.Unmarshal(raw, &target); err != nil {
		return serveStatus{}, err
	}
	if target != "http://"+expectedTarget {
		status.Detail = "tailscale serve targets an unexpected loopback endpoint"
		return status, nil
	}
	status.Configured = true
	status.Detail = "tailscale serve targets Derby loopback"
	return status, nil
}

func hasForbiddenServeKeysRecursive(raw []byte) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return true
	}
	var visit func(any) bool
	visit = func(current any) bool {
		switch typed := current.(type) {
		case map[string]any:
			for key, child := range typed {
				switch normalizeServeKey(key) {
				case "acceptappcaps", "forwardidentity", "forwardidentityheader", "proxyprotocol":
					return true
				}
				if visit(child) {
					return true
				}
			}
		case []any:
			for _, child := range typed {
				if visit(child) {
					return true
				}
			}
		}
		return false
	}
	return visit(value)
}

func normalizeServeKey(key string) string {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.ReplaceAll(normalized, "_", "")
	normalized = strings.ReplaceAll(normalized, "-", "")
	return normalized
}

func resolveAbsoluteCommand(candidates []string) (string, error) {
	for _, candidate := range candidates {
		path, err := cleanAbsolutePath(candidate)
		if err != nil {
			continue
		}
		file, info, err := openVerifiedRegularFile(path, ownerCurrentUserOrRoot)
		if err != nil {
			continue
		}
		_ = file.Close()
		if secureExecutableMode(info.Mode()) {
			return path, nil
		}
	}
	return "", fmt.Errorf("required command not found in fixed locations: %s", strings.Join(candidates, ", "))
}

func secureExecutableMode(mode os.FileMode) bool {
	return mode.IsRegular() && mode.Perm()&0o111 != 0 && mode.Perm()&0o022 == 0
}

func capServiceLogOutput(data []byte) []byte {
	if len(data) <= maxServiceLogBytes {
		return data
	}
	marker := []byte("[Derby truncated service logs to the final 256 KiB]\n")
	keep := maxServiceLogBytes - len(marker)
	tail := data[len(data)-keep:]
	if index := bytes.IndexByte(tail, '\n'); index >= 0 {
		tail = tail[index+1:]
	}
	result := make([]byte, 0, len(marker)+len(tail))
	result = append(result, marker...)
	result = append(result, tail...)
	return result
}

func tailFile(path string, lines int) ([]byte, error) {
	file, info, err := openVerifiedRegularFile(path, ownerCurrentUser)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	start := int64(0)
	if info.Size() > maxServiceLogBytes {
		start = info.Size() - maxServiceLogBytes
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxServiceLogBytes))
	if err != nil {
		return nil, err
	}
	if start > 0 {
		if index := bytes.IndexByte(data, '\n'); index >= 0 {
			data = data[index+1:]
		}
	}
	if lines <= 0 {
		return data, nil
	}
	parts := bytes.Split(data, []byte{'\n'})
	if len(parts) <= lines+1 {
		return data, nil
	}
	return bytes.Join(parts[len(parts)-lines-1:], []byte{'\n'}), nil
}

func printServiceUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: derbyd service <install|update|restart|logs|uninstall|check> ...")
}
