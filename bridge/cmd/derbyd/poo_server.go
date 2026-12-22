package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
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
	if cliSettings != "" {
		return cliSettings
	}
	if cfg.Service != nil {
		return cfg.Service.PooSettings
	}
	return ""
}

func locatePooBinary(cfg config.Config) (string, error) {
	if cfg.Service != nil && cfg.Service.PooBinary != "" {
		path := cfg.Service.PooBinary
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			return "", fmt.Errorf("%w (checked %s)", errPooBinaryMissing, path)
		}
		return path, nil
	}
	path, err := exec.LookPath("poo")
	if err != nil {
		return "", errPooBinaryMissing
	}
	return path, nil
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

func stopPooChild(cmd *exec.Cmd, done <-chan error) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func spawnPooServer(ctx context.Context, cfg config.Config, socket, version, settings string) (*exec.Cmd, error) {
	binary, err := locatePooBinary(cfg)
	if err != nil {
		return nil, err
	}
	logFile, logPath, err := openPooServerLog(cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errPooStartFailed, err)
	}
	args := []string{"server", "--listen", socket}
	if settings != "" {
		args = append(args, "--settings", settings)
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = platform.SubprocessEnvironment(os.Environ())
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("%w: %v", errPooStartFailed, err)
	}
	_ = logFile.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(pooReadyTimeout)
	exited := false
	var exitErr error
	for {
		if ctx.Err() != nil {
			if !exited {
				stopPooChild(cmd, done)
			}
			return nil, ctx.Err()
		}
		attemptCtx, cancel := context.WithTimeout(ctx, pooReadyAttemptBudget)
		_, err := pooServerInfo(attemptCtx, socket, version)
		cancel()
		if err == nil {
			return cmd, nil
		}
		if !exited {
			select {
			case exitErr = <-done:
				exited = true
			default:
			}
		}
		if time.Now().After(deadline) {
			if !exited {
				stopPooChild(cmd, done)
				return nil, fmt.Errorf("%w: poo server did not become ready at %s within %s (see %s)", errPooStartFailed, socket, pooReadyTimeout, logPath)
			}
			return nil, fmt.Errorf("%w: poo server exited before becoming ready: %v (see %s)", errPooStartFailed, exitErr, logPath)
		}
		timer := time.NewTimer(pooReadyPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if !exited {
				stopPooChild(cmd, done)
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func ensurePooServer(ctx context.Context, cfg config.Config, socket, version string, localMode bool, settings string) (bool, error) {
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
	if _, err := locatePooBinary(cfg); err != nil {
		return false, err
	}
	if _, err := spawnPooServer(ctx, cfg, socket, version, settings); err != nil {
		return false, err
	}
	return true, nil
}

func pooServiceCheck(ctx context.Context, spec serviceSpec) *pooCheckResult {
	configured := ""
	if spec.Config.Service != nil {
		configured = spec.Config.Service.PooSocket
	}
	socket, err := config.DefaultPooSocket(os.LookupEnv, configured)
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
	if spec.localSocket() != "" {
		binary, binaryErr := locatePooBinary(spec.Config)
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
