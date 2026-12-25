package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const (
	maxHookOutput = 64 << 10
	hookWaitDelay = 2 * time.Second
)

// runPostCreateHook runs the configured executable with the main root and the
// new worktree path, bounded by its timeout and process group kill.
func runPostCreateHook(ctx context.Context, hookPath string, timeoutSeconds int, mainRoot, worktreePath string) error {
	if strings.TrimSpace(hookPath) == "" || !filepath.IsAbs(hookPath) {
		return fmt.Errorf("hook path must be absolute")
	}
	info, err := os.Lstat(hookPath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o111 == 0 || info.Mode().Perm()&0o002 != 0 {
		return fmt.Errorf("hook must be an executable regular file that is not world-writable")
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 60
	}
	hookCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(hookCtx, hookPath, mainRoot, worktreePath)
	cmd.Env = hookEnvironment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = hookWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	stdout := &hookBuffer{limit: maxHookOutput}
	stderr := &hookBuffer{limit: maxHookOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(hookCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("hook timed out after %ds", timeoutSeconds)
		}
		if msg := sanitizeHookText(stderr.String()); msg != "" {
			return fmt.Errorf("%v: %s", err, msg)
		}
		if msg := sanitizeHookText(stdout.String()); msg != "" {
			return fmt.Errorf("%v: %s", err, msg)
		}
		return err
	}
	return nil
}

func hookEnvironment() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "/nonexistent"
	}
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/bin:/bin"
	}
	return []string{"PATH=" + path, "HOME=" + home, "LANG=C", "LC_ALL=C"}
}

func sanitizeHookText(value string) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	return truncateCharacters(strings.Join(strings.Fields(value), " "), 512)
}

type hookBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *hookBuffer) Write(value []byte) (int, error) {
	original := len(value)
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.exceeded = true
		return original, nil
	}
	if len(value) > remaining {
		b.exceeded = true
		value = value[:remaining]
	}
	_, _ = b.buf.Write(value)
	return original, nil
}

func (b *hookBuffer) String() string {
	return string(bytes.ToValidUTF8(b.buf.Bytes(), []byte("\uFFFD")))
}
