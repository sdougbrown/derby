package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	pooInstallRemediation = "install poo with `brew install sdougbrown/tap/poo` or `mise use -g github:sdougbrown/poo`"
	pooServerLogName      = "poo-server.log"
	pooReadyPollInterval  = 50 * time.Millisecond
	pooReadyAttemptBudget = time.Second
)

var pooReadyTimeout = 10 * time.Second

type pooServerError string

func (e pooServerError) Error() string { return string(e) }

const (
	errPooBinaryMissing pooServerError = "poo_binary_missing: " + pooInstallRemediation
	errPooStartFailed   pooServerError = "poo_server_start_failed: could not start poo server"
)

func effectivePooSettings(cfg config.Config, cliSettings string) string {
	if cfg.Service != nil && cfg.Service.PooSettings != "" {
		return cfg.Service.PooSettings
	}
	return cliSettings
}

func locatePooBinary(cfg config.Config, lookup platform.LookupEnv) (string, error) {
	if cfg.Service != nil && cfg.Service.PooBinary != "" {
		path := cfg.Service.PooBinary
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("%w (checked %s)", errPooBinaryMissing, path)
		}
		return path, nil
	}
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	pathValue, ok := lookup("PATH")
	if !ok {
		return "", errPooBinaryMissing
	}
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, "poo")
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			continue
		}
		return candidate, nil
	}
	return "", errPooBinaryMissing
}

func openPooServerLog(cfg config.Config) (*os.File, string, error) {
	if cfg.Roots.LogRoot == "" {
		return nil, "", errors.New("log root is not configured")
	}
	if err := os.MkdirAll(cfg.Roots.LogRoot, 0o700); err != nil {
		return nil, "", err
	}
	path := filepath.Join(cfg.Roots.LogRoot, pooServerLogName)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !platform.OwnedByCurrentUser(info) {
			return nil, "", fmt.Errorf("unsafe log file %s", path)
		}
	} else if !os.IsNotExist(err) {
		return nil, "", err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, "", err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, "", err
	}
	return file, path, nil
}

type pooCommandRunner interface {
	Output(ctx context.Context, name string, args ...string) (string, error)
	Run(ctx context.Context, name string, args ...string) error
}

type execPooCommandRunner struct{}

func (execPooCommandRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = platform.SubprocessEnvironment(os.Environ())
	out, err := cmd.Output()
	return string(out), err
}

func (execPooCommandRunner) Run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = platform.SubprocessEnvironment(os.Environ())
	return cmd.Run()
}

var (
	pooCommands     pooCommandRunner = execPooCommandRunner{}
	pooChildStarted                  = func(*os.Process) {}
)

func pooSystemdAvailable(ctx context.Context, runner pooCommandRunner) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, _ := runner.Output(checkCtx, "systemctl", "--user", "is-system-running")
	state := strings.TrimSpace(out)
	return state == "running" || state == "degraded"
}

func pooSystemdUnit(socket string) string {
	sum := sha256.Sum256([]byte(socket))
	return "derby-poo-" + hex.EncodeToString(sum[:4])
}

type pooChild struct {
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
	unit    string
	runner  pooCommandRunner
}

func (c *pooChild) exited() bool {
	if c == nil {
		return true
	}
	if c.done != nil {
		select {
		case <-c.done:
			return true
		default:
			return false
		}
	}
	if c.unit != "" && c.runner != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := c.runner.Output(ctx, "systemctl", "--user", "is-active", c.unit)
		state := strings.TrimSpace(out)
		if err != nil && state == "" {
			return false
		}
		return state != "active" && state != "activating"
	}
	return false
}

func (c *pooChild) processErr() error {
	if c == nil {
		return nil
	}
	return c.waitErr
}

func (c *pooChild) stop() {
	if c == nil {
		return
	}
	if c.unit != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if c.runner != nil {
			_ = c.runner.Run(ctx, "systemctl", "--user", "stop", c.unit)
		}
		return
	}
	if c.cmd == nil || c.cmd.Process == nil || c.exited() {
		return
	}
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	_ = c.cmd.Process.Kill()
	if c.done != nil {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-c.done:
		case <-timer.C:
		}
	}
}

func spawnPooServer(ctx context.Context, cfg config.Config, socket, version, settings string, lookup platform.LookupEnv, runner pooCommandRunner) (*pooChild, error) {
	binary, err := locatePooBinary(cfg, lookup)
	if err != nil {
		return nil, err
	}
	if runner == nil {
		runner = execPooCommandRunner{}
	}
	args := []string{"server", "--listen", socket}
	if settings != "" {
		args = append(args, "--settings", settings)
	}
	var (
		child   *pooChild
		logPath string
	)
	if runtime.GOOS == "linux" && pooSystemdAvailable(ctx, runner) {
		unit := pooSystemdUnit(socket)
		runArgs := []string{"--user", "--collect", "--unit", unit, "--", binary}
		runArgs = append(runArgs, args...)
		if err := runner.Run(ctx, "systemd-run", runArgs...); err != nil {
			return nil, fmt.Errorf("%w: start poo server unit %s: %v", errPooStartFailed, unit, err)
		}
		child = &pooChild{unit: unit, runner: runner}
	} else {
		logFile, path, err := openPooServerLog(cfg)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errPooStartFailed, err)
		}
		logPath = path
		cmd := exec.Command(binary, args...)
		cmd.Env = platform.SubprocessEnvironment(os.Environ())
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			_ = logFile.Close()
			return nil, fmt.Errorf("%w: %v", errPooStartFailed, err)
		}
		pooChildStarted(cmd.Process)
		_ = logFile.Close()
		child = &pooChild{cmd: cmd, done: make(chan struct{})}
		go func() {
			child.waitErr = cmd.Wait()
			close(child.done)
		}()
	}

	deadline := time.Now().Add(pooReadyTimeout)
	exited := false
	var exitErr error
	for {
		if ctx.Err() != nil {
			child.stop()
			return nil, ctx.Err()
		}
		attemptCtx, cancel := context.WithTimeout(ctx, pooReadyAttemptBudget)
		_, err := pooServerInfo(attemptCtx, socket, version)
		cancel()
		if err == nil {
			return child, nil
		}
		if !exited && child.exited() {
			exited = true
			exitErr = child.processErr()
		}
		if time.Now().After(deadline) {
			if !exited {
				child.stop()
				if child.unit != "" {
					return nil, fmt.Errorf("%w: poo server unit %s did not become ready at %s within %s", errPooStartFailed, child.unit, socket, pooReadyTimeout)
				}
				return nil, fmt.Errorf("%w: poo server did not become ready at %s within %s (see %s)", errPooStartFailed, socket, pooReadyTimeout, logPath)
			}
			if child.unit != "" {
				return nil, fmt.Errorf("%w: poo server unit %s exited before becoming ready at %s", errPooStartFailed, child.unit, socket)
			}
			return nil, fmt.Errorf("%w: poo server exited before becoming ready: %v (see %s)", errPooStartFailed, exitErr, logPath)
		}
		timer := time.NewTimer(pooReadyPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			child.stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func ensurePooServer(ctx context.Context, cfg config.Config, socket, version string, localMode bool, settings string, lookup platform.LookupEnv) (bool, error) {
	err := pooReachable(ctx, socket, version)
	if err == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !localMode {
		slog.Warn("poo server is unreachable", "socket", socket, "error", err)
		return false, nil
	}
	if _, err := locatePooBinary(cfg, lookup); err != nil {
		return false, err
	}
	child, err := spawnPooServer(ctx, cfg, socket, version, settings, lookup, pooCommands)
	if err != nil {
		return false, err
	}
	if child.exited() {
		return false, nil
	}
	return true, nil
}

func pooServiceCheck(ctx context.Context, spec serviceSpec) *pooCheckResult {
	configured := ""
	if spec.Config.Service != nil {
		configured = spec.Config.Service.PooSocket
	}
	env := managedServiceEnvironment(spec)
	lookup := func(key string) (string, bool) {
		if value, ok := env[key]; ok {
			return value, true
		}
		if key == "PATH" {
			return platform.AugmentPath("", spec.Home), true
		}
		return "", false
	}
	socket, err := config.DefaultPooSocket(lookup, configured)
	if err != nil {
		return &pooCheckResult{Healthy: false, Detail: err.Error()}
	}
	result := &pooCheckResult{Socket: socket}
	info, err := pooServerInfo(ctx, socket, "service-check")
	if err == nil {
		result.Reachable = true
		result.HandshakeOK = true
		result.Version = info.version()
		result.Healthy = true
		result.Detail = "poo server reachable"
		return result
	}
	if spec.localSocket() != "" && pooServerUnavailable(err) {
		binary, binaryErr := locatePooBinary(spec.Config, lookup)
		if binaryErr == nil {
			result.Healthy = true
			result.Detail = fmt.Sprintf("poo server unreachable at %s: will auto-spawn %s", socket, binary)
			return result
		}
		result.Detail = binaryErr.Error()
		return result
	}
	result.Detail = pooCheckFailure(socket, err)
	return result
}

func pooServerUnavailable(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}

func pooCheckFailure(socket string, err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOENT):
		return fmt.Sprintf("poo server socket %s is absent; start `poo server --listen %s` or set service.poo_socket (%s)", socket, socket, pooInstallRemediation)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Sprintf("poo server socket %s refused the connection (stale socket?); restart `poo server --listen %s`", socket, socket)
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES):
		return fmt.Sprintf("poo server socket %s is permission denied; check ownership and mode", socket)
	default:
		return fmt.Sprintf("poo server handshake at %s failed (incompatible or not ready): %v; restart `poo server --listen %s`", socket, err, socket)
	}
}
