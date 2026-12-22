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
	"net"
	"net/http"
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
	serviceOperationSchema  = "derby.service-operation.v2"
	serviceInstallRootName  = "service-v2"
	serviceStagingRoot      = "/tmp"
	managedBinaryName       = "derbyd"
	managedConfigName       = "config.json"
	serviceEndpointName     = "derby.endpoint"
	managedStdoutName       = "derby-v2.stdout.log"
	managedStderrName       = "derby-v2.stderr.log"
	maxServiceLogBytes      = 256 << 10
	maxServiceMetadataBytes = 4 << 20
	maxServiceBinaryBytes   = 256 << 20
	maxServiceCommandBytes  = 4 << 20
)

var resolveFixedServiceCommand = resolveAbsoluteCommand

type serviceSpec struct {
	Name           string
	Config         config.Config
	Home           string
	InstallRoot    string
	ManagedBinary  string
	ManagedConfig  string
	RollbackBinary string
	RollbackConfig string
	StdoutPath     string
	StderrPath     string
	DefinitionPath string
}

func (spec serviceSpec) localSocket() string {
	if spec.Config.Service == nil {
		return ""
	}
	return spec.Config.Service.LocalSocket
}

type serviceOperationResult struct {
	SchemaVersion string              `json:"schema_version"`
	Operation     string              `json:"operation"`
	Service       string              `json:"service"`
	Paths         servicePathsResult  `json:"paths"`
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

type serviceCheckResult struct {
	DefinitionMatches bool            `json:"definition_matches"`
	Manager           managerCheck    `json:"manager"`
	Poo               *pooCheckResult `json:"poo,omitempty"`
	Endpoint          string          `json:"endpoint,omitempty"`
	Healthy           bool            `json:"healthy"`
	Detail            string          `json:"detail,omitempty"`
	HTTPStatus        int             `json:"http_status,omitempty"`
}
type managerCheck struct {
	Scope   string `json:"scope"`
	Healthy bool   `json:"healthy"`
	Detail  string `json:"detail"`
}
type pooCheckResult struct {
	Socket      string `json:"socket,omitempty"`
	Reachable   bool   `json:"reachable"`
	HandshakeOK bool   `json:"handshake_ok"`
	Version     string `json:"version,omitempty"`
	Healthy     bool   `json:"healthy"`
	Detail      string `json:"detail,omitempty"`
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

func runService(ctx context.Context, cfg config.Config, home string, args []string, stdout, stderr io.Writer, runner commandRunner) int {
	spec, err := resolveServiceBaseSpec(cfg, home)
	if err != nil {
		fmt.Fprintf(stderr, "resolve service spec: %v\n", err)
		return 1
	}
	return runServiceCommand(ctx, spec, args, stdout, stderr, runner)
}

func runServiceCommand(ctx context.Context, spec serviceSpec, args []string, stdout, stderr io.Writer, runner commandRunner) int {
	if len(args) == 0 {
		printServiceUsage(stderr)
		return 2
	}
	if (args[0] == "check" || args[0] == "restart" || args[0] == "uninstall") && len(args) != 1 {
		fmt.Fprintf(stderr, "usage: derbyd service %s\n", args[0])
		return 2
	}
	if args[0] == "check" || args[0] == "restart" {
		if err := validateServicePaths(spec); err != nil {
			fmt.Fprintf(stderr, "%s service: %v\n", args[0], err)
			return 1
		}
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
		if args[0] == "install" && spec.localSocket() == "" && serviceDefinitionKind() == "systemd" {
			fmt.Fprintln(stderr, `For startup at boot and after logout: loginctl enable-linger "$USER"`)
		}
		result, err := installOrUpdateService(ctx, runner, spec, *binaryPath, args[0] == "update")
		if err != nil {
			fmt.Fprintf(stderr, "%s service: %v\n", args[0], err)
			return 1
		}
		if args[0] == "install" && spec.localSocket() != "" {
			fmt.Fprintf(stderr, "Derby is running on this computer at %s\n", result.Checks.Endpoint)
		}
		return writeJSON(stdout, result)
	case "restart":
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
		data, err := readServiceLogs(ctx, runner, spec, *lines)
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
		result, err := uninstallService(ctx, runner, spec)
		if err != nil {
			fmt.Fprintf(stderr, "uninstall service: %v\n", err)
			return 1
		}
		return writeJSON(stdout, result)
	case "check":
		if err := validateManagedInstallState(spec); err != nil {
			fmt.Fprintf(stderr, "check service: %v\n", err)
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
		if !result.Checks.Healthy {
			return 1
		}
		return 0
	default:
		printServiceUsage(stderr)
		return 2
	}
}

func resolveServiceBaseSpec(cfg config.Config, home string) (serviceSpec, error) {
	if err := cfg.Validate(); err != nil {
		return serviceSpec{}, err
	}
	cleanHome := filepath.Clean(strings.TrimSpace(home))
	if cleanHome == "." || cleanHome == "" || !filepath.IsAbs(cleanHome) {
		return serviceSpec{}, fmt.Errorf("home must be an absolute path")
	}
	installRoot := filepath.Join(cfg.Roots.ConfigRoot, serviceInstallRootName)
	return serviceSpec{
		Name:           serviceName(),
		Config:         cfg,
		Home:           cleanHome,
		InstallRoot:    installRoot,
		ManagedBinary:  filepath.Join(installRoot, managedBinaryName),
		ManagedConfig:  filepath.Join(installRoot, managedConfigName),
		RollbackBinary: filepath.Join(installRoot, managedBinaryName+".rollback"),
		RollbackConfig: filepath.Join(installRoot, managedConfigName+".rollback"),
		StdoutPath:     filepath.Join(cfg.Roots.LogRoot, managedStdoutName),
		StderrPath:     filepath.Join(cfg.Roots.LogRoot, managedStderrName),
		DefinitionPath: serviceDefinitionPathForConfigHome(serviceDefinitionConfigHome(cleanHome)),
	}, nil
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
	complete := previous[0].Exists && previous[2].Exists && previous[4].Exists
	if requireExisting && !installed && !complete {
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
	if serviceDefinitionKind() == "launchd" {
		if err := ensurePrivateDir(filepath.Dir(spec.StdoutPath)); err != nil {
			return serviceOperationResult{}, err
		}
	}
	if requireExisting && !complete {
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
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	version, _, err := runner.Run(probeCtx, stagedBinary, "version")
	cancel()
	var features struct {
		PeerAPI *bool `json:"has_peer_api_server"`
	}
	if err != nil || json.Unmarshal(version, &features) != nil || features.PeerAPI == nil {
		return serviceOperationResult{}, errors.New("derbyd version did not report PeerAPI support")
	}
	if *features.PeerAPI {
		return serviceOperationResult{}, errPeerAPI
	}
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
	if requireExisting && installed {
		stopped, err := stopManagedService(ctx, runner, spec)
		if err != nil {
			if stopped {
				return serviceOperationResult{}, rollbackService(ctx, runner, spec, nil, true, err)
			}
			return serviceOperationResult{}, err
		}
		if !stopped {
			return serviceOperationResult{}, fmt.Errorf("managed service disappeared before update")
		}
	}
	rollbackPublished := func(cause error) (serviceOperationResult, error) {
		return serviceOperationResult{}, rollbackService(ctx, runner, spec, previous, installed, cause)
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
	check, err := activateAndCheck(ctx, runner, spec)
	if err != nil {
		return rollbackPublished(err)
	}
	check.Operation = map[bool]string{true: "update", false: "install"}[requireExisting]
	return check, nil
}

func rollbackService(ctx context.Context, runner commandRunner, spec serviceSpec, previous []managedFileState, installed bool, cause error) error {
	// A cancelled update must not prevent recovery of the previous bundle.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	var err error
	if installed {
		_, err = stopManagedService(ctx, runner, spec)
	} else {
		err = uninstallManagedService(ctx, runner, spec)
	}
	if err == nil {
		err = restoreManagedFileStates(previous)
	}
	if err == nil {
		if installed {
			_, err = activateAndCheck(ctx, runner, spec)
		} else {
			err = reloadServiceManagerAfterRemoval(ctx, runner, spec)
		}
	}
	if err == nil {
		return fmt.Errorf("%w; rollback completed", cause)
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stopCancel()
	_, stopErr := stopManagedService(stopCtx, runner, spec)
	if stopErr != nil {
		return fmt.Errorf("%w; ROLLBACK FAILED: %w; STOP FAILED: %w", cause, err, stopErr)
	}
	return fmt.Errorf("%w; ROLLBACK FAILED: %w; service stopped", cause, err)
}

func activateAndCheck(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	if err := activateManagedService(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	return waitForService(ctx, runner, spec)
}

func waitForService(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	// Enrollment and first certificate issuance have separate 2m and 5m bounds.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		result, err := checkService(ctx, runner, spec)
		if err != nil || result.Checks.Healthy {
			return result, err
		}
		if !result.Checks.Manager.Healthy || !result.Checks.DefinitionMatches || result.Checks.HTTPStatus != 0 {
			return result, fmt.Errorf("service startup failed: %s", result.Checks.Detail)
		}
		select {
		case <-ctx.Done():
			return result, fmt.Errorf("waiting for node health: %w: %s", ctx.Err(), result.Checks.Detail)
		case <-ticker.C:
		}
	}
}

var nodeHealthClient = &http.Client{
	Timeout:       5 * time.Second,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func probeNode(ctx context.Context, spec serviceSpec, checks *serviceCheckResult) error {
	if path := spec.localSocket(); path != "" {
		if err := validateLocalEndpoint(path); err != nil {
			return err
		}
		client := *nodeHealthClient
		client.Transport = &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", path)
		}}
		return probeHealth(ctx, &client, "http://localhost", checks)
	}
	data, err := readExpectedManagedFile(filepath.Join(spec.Config.Service.TSNetStateDir, serviceEndpointName), 0o600)
	if err != nil {
		return err
	}
	endpoint := string(data)
	host, ok := strings.CutPrefix(endpoint, "https://")
	labels := strings.Split(host, ".")
	if !ok || len(labels) != 4 || !hostnameLabel.MatchString(labels[0]) || !hostnameLabel.MatchString(labels[1]) || !strings.HasSuffix(host, ".ts.net") {
		return errors.New("invalid assigned tsnet endpoint")
	}
	checks.Endpoint = endpoint
	return probeHealth(ctx, nodeHealthClient, endpoint, checks)
}

func probeHealth(ctx context.Context, client *http.Client, endpoint string, checks *serviceCheckResult) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	checks.HTTPStatus = resp.StatusCode
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("GET %s/health: HTTP %d", endpoint, resp.StatusCode)
	}
	return nil
}

var inspectServiceManager = inspectManagerState

func checkService(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	definitionBytes, err := renderServiceDefinition(spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	definitionMatches, err := definitionMatches(spec.DefinitionPath, definitionBytes)
	if err != nil {
		return serviceOperationResult{}, err
	}
	manager, err := inspectServiceManager(ctx, runner, spec)
	if err != nil {
		return serviceOperationResult{}, err
	}
	poo := pooServiceCheck(ctx, spec)
	checks := &serviceCheckResult{DefinitionMatches: definitionMatches, Manager: manager, Poo: poo}
	if path := spec.localSocket(); path != "" {
		checks.Endpoint = "unix:" + path
	}
	if !definitionMatches {
		checks.Detail = "service definition drift"
	} else if !manager.Healthy {
		checks.Detail = manager.Detail
	} else {
		err = probeNode(ctx, spec, checks)
		if err != nil {
			checks.Detail = err.Error()
		} else if !poo.Healthy {
			checks.Detail = poo.Detail
		} else {
			checks.Healthy = true
		}
	}
	return serviceOperationResult{SchemaVersion: serviceOperationSchema, Operation: "check", Service: spec.Name, Paths: resultPaths(spec), Checks: checks}, nil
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
	if err := restartManagedService(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	result, err := waitForService(ctx, runner, spec)
	result.Operation = "restart"
	return result, err
}

func uninstallService(ctx context.Context, runner commandRunner, spec serviceSpec) (serviceOperationResult, error) {
	if err := validateManagedUninstallState(spec); err != nil {
		return serviceOperationResult{}, err
	}
	if err := uninstallManagedService(ctx, runner, spec); err != nil {
		return serviceOperationResult{}, err
	}
	if path := spec.localSocket(); path != "" {
		if err := cleanupLocalRuntime(path); err != nil {
			return serviceOperationResult{}, err
		}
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
	}, nil
}

func renderServiceDefinition(spec serviceSpec) ([]byte, error) {
	return renderServiceDefinitionFor(spec, serviceDefinitionKind())
}

func managedServiceEnvironment(spec serviceSpec) map[string]string {
	return map[string]string{"HOME": spec.Home}
}

func renderServiceDefinitionFor(spec serviceSpec, kind string) ([]byte, error) {
	c := spec.Config.Service
	if c == nil {
		return nil, errors.New("service configuration is required")
	}
	args := []string{"--home", spec.Home, "--config", spec.ManagedConfig, "serve"}
	if c.LocalSocket != "" {
		args = append(args, "--local-socket", c.LocalSocket)
	} else {
		args = append(args, "--tailnet-hostname", c.TailnetHostname,
			"--owner-login", c.OwnerLogin,
			"--auth-key-file", c.AuthKeyFile,
			"--tsnet-state-dir", c.TSNetStateDir)
	}
	if c.PooSettings != "" {
		args = append(args, "--poo-settings", c.PooSettings)
	}
	env := managedServiceEnvironment(spec)
	switch kind {
	case "launchd":
		rendered, err := platform.RenderLaunchAgent(platform.LaunchAgentConfig{
			Label:            spec.Name,
			Program:          spec.ManagedBinary,
			Arguments:        args,
			WorkingDirectory: spec.Home,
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
			ExecStartArgs:    append([]string{spec.ManagedBinary}, args...),
			WorkingDirectory: spec.Home,
			Environment:      env,
			Restart:          "on-failure",
			RestartSec:       "5s",
			KillMode:         "mixed",
			TimeoutStopSec:   "90s",
			WantedBy:         "default.target",
		})
		if err != nil {
			return nil, err
		}
		return []byte(rendered), nil
	default:
		return nil, fmt.Errorf("unsupported service definition kind %q", kind)
	}
}

func validateServicePaths(spec serviceSpec) error {
	c := spec.Config.Service
	if c == nil {
		return errors.New("service configuration is required")
	}
	if err := c.Validate(); err != nil {
		return err
	}
	legacy, err := platform.ResolveDefaultRoots(spec.Home)
	if err != nil {
		return err
	}
	if containsPath(legacy.State, spec.Config.Roots.StateRoot) || (c.LocalSocket == "" && containsPath(legacy.State, c.TSNetStateDir)) {
		return errors.New("use a separate v2 state root and node directory outside the default v1 state root")
	}
	if c.LocalSocket != "" {
		if err := validateLocalEndpoint(c.LocalSocket); err != nil {
			return err
		}
	} else if err := validateNodePaths(c, spec.Config.Roots); err != nil {
		return err
	}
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
	return nil
}

func validateLocalEndpoint(path string) error {
	exists, err := inspectLocalDir(path)
	if err != nil || !exists {
		return err
	}
	if info, err := os.Lstat(path); !os.IsNotExist(err) && (err != nil || !privateSocket(info)) {
		return errLocalUnsafe
	}
	return nil
}

func validateNodePaths(c *config.ServiceConfig, roots config.RootsConfig) error {
	if err := validateManagedDirTarget(c.TSNetStateDir); err != nil {
		return err
	}
	if !filepath.IsAbs(c.AuthKeyFile) || validateManagedParentComponents(filepath.Dir(c.AuthKeyFile)) != nil {
		return errAuthKeyFile
	}
	if info, err := os.Lstat(c.AuthKeyFile); err != nil || info.Mode() != 0o600 || !platform.OwnedByCurrentUser(info) {
		return errAuthKeyFile
	}
	node := tailnetConfig{hostname: c.TailnetHostname, login: c.OwnerLogin, keyFile: c.AuthKeyFile, dir: c.TSNetStateDir}
	if _, err := node.validate(roots); err != nil {
		return err
	}
	if info, err := os.Lstat(c.TSNetStateDir); !os.IsNotExist(err) && (err != nil || info.Mode() != os.ModeDir|0o700) {
		return errNodeDir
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
