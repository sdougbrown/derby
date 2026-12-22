package avenor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/placement"
)

const (
	supervisorIdleTimeout   = "0"
	supervisorParkedTimeout = "2h"
	supervisorPollInterval  = 25 * time.Millisecond
	supervisorDefaultWait   = 10 * time.Second
)

// command is one process invocation made by a Supervisor.
type command struct {
	Name    string
	Args    []string
	Env     []string
	Dir     string
	Stdout  io.Writer
	Stderr  io.Writer
	Setpgid bool
}

// process is one started supervisor process.
type process interface {
	Signal(syscall.Signal) error
	Kill() error
	Wait() error
}

// commandRunner runs the launch, reachability and stop commands a Supervisor
// needs. Tests inject a fake to assert argv and environment without launching.
type commandRunner interface {
	Output(ctx context.Context, name string, args ...string) (string, error)
	Run(ctx context.Context, cmd command) error
	Start(cmd command) (process, error)
}

// Supervisor manages the Avenor stable supervisor derbyd owns for one state
// root.
type Supervisor struct {
	StateRoot    string
	LogRoot      string
	AvenorBinary string
	DerbydBinary string
	PolicyPath   string
	// PolicyExplicit reports that PolicyPath came from Derby config or the
	// environment rather than the implicit well-known location.
	PolicyExplicit bool
	// Env supplies PATH, HOME and XDG_RUNTIME_DIR for the supervisor's
	// sanitized environment. Missing keys fall back to the current process.
	Env map[string]string
	// ExtraEnv appends explicit variables to the supervisor's sanitized
	// environment, sorted by name. Values are never logged.
	ExtraEnv map[string]string
	Logger   *slog.Logger

	runner           commandRunner
	readinessTimeout time.Duration
	forceChild       bool
	// ForceChildProcess starts the supervisor as a direct child process even
	// when a user systemd manager is available. Tests use it so the process is
	// owned by the test.
	ForceChildProcess  bool
	ensureLockWaitHook func()

	mu           sync.Mutex
	launchRunner commandRunner
	unit         string
	proc         *childProcess
}

type childProcess struct {
	proc process
	done chan struct{}
	err  error
}

func reapProcess(proc process) *childProcess {
	child := &childProcess{proc: proc, done: make(chan struct{})}
	go func() {
		child.err = proc.Wait()
		close(child.done)
	}()
	return child
}

func (c *childProcess) wait() error {
	<-c.done
	return c.err
}

func (c *childProcess) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Attach dials the supervisor already serving this state root without
// starting one. The returned generation is the owner capability_id.
func (s *Supervisor) Attach(ctx context.Context) (*Control, string, error) {
	stateRoot, err := s.absoluteStateRoot()
	if err != nil {
		return nil, "", err
	}
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
	control, err := DialOwner(ctx, socketPath)
	if err != nil {
		return nil, "", err
	}
	return control, control.CapabilityID(), nil
}

// LoadPolicy reads the effective launch-wrapper policy from this supervisor's
// configured path. It never starts or changes the supervisor.
func (s *Supervisor) LoadPolicy() (placement.Policy, error) {
	return placement.Load(s.PolicyPath, s.PolicyExplicit)
}

// RecordedPolicy returns the policy binding recorded with the supervisor
// generation this state root last started.
func (s *Supervisor) RecordedPolicy() (placement.Binding, bool) {
	stateRoot, err := s.absoluteStateRoot()
	if err != nil {
		return placement.Binding{}, false
	}
	record, exists, err := readSupervisorLaunch(filepath.Join(stateRoot, "avenor"))
	if err != nil || !exists {
		return placement.Binding{}, false
	}
	return record.Policy.Binding, record.CapabilityID != "" && record.Policy.SnapshotPath != ""
}

// PolicyForGeneration requires evidence from this specific authenticated launch.
func (s *Supervisor) PolicyForGeneration(gen string) (placement.Binding, bool) {
	dir := filepath.Join(s.StateRoot, "avenor")
	record, exists, err := readSupervisorLaunch(dir)
	p := record.Policy
	return p.Binding, err == nil && exists && gen != "" && record.CapabilityID == gen && p.SnapshotPath == filepath.Join(dir, "policy-"+p.SHA256+".json")
}

// Ensure returns an owner-authenticated connection to the supervisor for this
// state root, starting one when no existing supervisor authenticates. The
// returned generation is the owner capability_id.
func (s *Supervisor) Ensure(ctx context.Context) (*Control, string, error) {
	c, gen, release, err := s.EnsureForAdmission(ctx)
	if release != nil {
		release()
	}
	return c, gen, err
}

// EnsureForAdmission leases the replacement lock through the caller's outcome batch.
func (s *Supervisor) EnsureForAdmission(ctx context.Context) (*Control, string, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := s.absoluteStateRoot()
	if err != nil {
		return nil, "", nil, err
	}
	dir := filepath.Join(root, "avenor")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, "", nil, err
	}
	unlock, err := acquireEnsureLock(ctx, filepath.Join(dir, "ensure.lock"), s.ensureLockWaitHook)
	if err != nil {
		return nil, "", nil, fmt.Errorf("lock avenor ensure lock: %w", err)
	}
	c, gen, err := s.ensureLocked(ctx, root, dir)
	if err != nil {
		unlock()
		return nil, "", nil, err
	}
	return c, gen, sync.OnceFunc(unlock), nil
}

func (s *Supervisor) ensureLocked(ctx context.Context, stateRoot, avenorDir string) (*Control, string, error) {
	socketPath := filepath.Join(avenorDir, "derby.sock")
	runner := s.runner
	if runner == nil {
		runner = execRunner{}
	}
	expectedHash := extraEnvHash(s.ExtraEnv)
	policy, _ := placement.Load(s.PolicyPath, s.PolicyExplicit)
	expectedPolicy := launchPolicy{Binding: policy.Binding()}
	if policy.Loaded {
		expectedPolicy.SnapshotPath = filepath.Join(avenorDir, "policy-"+policy.SHA256+".json")
	}

	control, attachErr := DialOwner(ctx, socketPath)
	if attachErr == nil {
		record, exists, recordErr := readSupervisorLaunch(avenorDir)
		verified := recordErr == nil && exists && record.CapabilityID == control.CapabilityID()
		if verified && record.EnvHash == expectedHash && record.Policy == expectedPolicy {
			return control, control.CapabilityID(), nil
		}
		rows, listErr := control.List(ctx)
		if listErr != nil || hasLiveAvenorRun(rows) {
			envDiffers := !verified || record.EnvHash != expectedHash
			if envDiffers {
				names := strings.Join(extraEnvNames(s.ExtraEnv), ",")
				message := "avenor.supervisor_env differs from the running supervisor; keeping it because Avenor run liveness could not be checked"
				if listErr == nil {
					message = "avenor.supervisor_env differs from the running supervisor; keeping it because an Avenor run is live"
				}
				attrs := []any{"setting", "avenor.supervisor_env", "env_names", names, "state_root", stateRoot}
				if listErr != nil {
					attrs = append(attrs, "error", listErr)
				}
				s.logger().Warn(message, attrs...)
			}
			policyDiffers := !verified || record.Policy != expectedPolicy
			if policyDiffers {
				message := "avenor launch wrapper policy differs from the running supervisor; keeping it because Avenor run liveness could not be checked"
				if listErr == nil {
					message = "avenor launch wrapper policy differs from the running supervisor; keeping it because an Avenor run is live"
				}
				attrs := []any{"setting", "avenor.launch_wrapper_policy", "policy_path", expectedPolicy.Path, "state_root", stateRoot}
				if listErr != nil {
					attrs = append(attrs, "error", listErr)
				}
				s.logger().Warn(message, attrs...)
			}
			return control, control.CapabilityID(), nil
		}
		_ = control.Close()
		if err := s.stopForRelaunch(ctx, stateRoot, socketPath, runner); err != nil {
			return nil, "", err
		}
	} else if !supervisorAbsent(ctx, socketPath, attachErr) {
		return nil, "", attachErr
	}

	if err := expectedPolicy.snapshot(policy.ValidatedBytes); err != nil {
		return nil, "", fmt.Errorf("snapshot avenor policy: %w", err)
	}
	argv, err := s.launchArgv(stateRoot, socketPath, expectedPolicy.SnapshotPath)
	if err != nil {
		return nil, "", err
	}
	if names := extraEnvNames(s.ExtraEnv); len(names) > 0 {
		s.logger().Debug("starting avenor supervisor with extra environment",
			"setting", "avenor.supervisor_env", "env_names", strings.Join(names, ","), "state_root", stateRoot)
	}

	var (
		unit    string
		proc    *childProcess
		logPath string
	)
	if !s.forceChild && !s.ForceChildProcess && runtime.GOOS == "linux" && s.systemdReachable(ctx, runner) {
		unit = supervisorUnit(stateRoot)
		args := make([]string, 0, 7+len(argv))
		args = append(args, "--user", "--collect", "--unit", unit, "--property=KillMode=mixed", "--")
		args = append(args, argv...)
		if err := runner.Run(ctx, command{Name: "systemd-run", Args: args}); err != nil {
			return nil, "", fmt.Errorf("start avenor supervisor unit %s: %w", unit, err)
		}
		s.recordLaunch(runner, unit, nil)
	} else {
		logPath = filepath.Join(s.logRoot(stateRoot), "avenor-supervisor.log")
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
			return nil, "", fmt.Errorf("create avenor log directory: %w", err)
		}
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, "", fmt.Errorf("open avenor supervisor log %s: %w", logPath, err)
		}
		if err := logFile.Chmod(0o600); err != nil {
			_ = logFile.Close()
			return nil, "", fmt.Errorf("chmod avenor supervisor log %s: %w", logPath, err)
		}
		started, err := runner.Start(command{
			Name:    argv[0],
			Args:    argv[1:],
			Env:     []string{},
			Stdout:  logFile,
			Stderr:  logFile,
			Setpgid: true,
		})
		_ = logFile.Close()
		if err != nil {
			return nil, "", fmt.Errorf("start avenor supervisor (log %s): %w", logPath, err)
		}
		proc = reapProcess(started)
		s.recordLaunch(runner, "", proc)
	}

	timeout := s.readinessTimeout
	if timeout <= 0 {
		timeout = supervisorDefaultWait
	}
	deadline := time.Now().Add(timeout)
	poll := time.NewTicker(supervisorPollInterval)
	defer poll.Stop()

	var lastErr error
	for {
		attemptCtx, cancel := context.WithDeadline(ctx, deadline)
		control, err := DialOwner(attemptCtx, socketPath)
		cancel()
		if err == nil {
			if err := writeSupervisorLaunch(avenorDir, supervisorLaunchRecord{CapabilityID: control.CapabilityID(), EnvHash: expectedHash, Policy: expectedPolicy}); err != nil {
				_ = control.Close()
				return nil, "", fmt.Errorf("record avenor supervisor launch: %w", err)
			}
			if err := expectedPolicy.pruneSnapshots(avenorDir); err != nil {
				s.logger().Warn("remove unused avenor policy snapshots", "error", err)
			}
			return control, control.CapabilityID(), nil
		}
		lastErr = err
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			lastErr = ctx.Err()
			goto failed
		case <-poll.C:
		}
	}

failed:
	s.failReadiness(runner, unit, proc)
	if lastErr == nil {
		lastErr = errors.New("readiness deadline reached")
	}
	return nil, "", readinessError(unit, logPath, lastErr)
}

// supervisorAbsent reports whether an owner attach failure proves no live
// supervisor owns socketPath, so Ensure may launch one.
func supervisorAbsent(ctx context.Context, socketPath string, attachErr error) bool {
	if ctx.Err() != nil {
		return false
	}
	if errors.Is(attachErr, context.Canceled) || errors.Is(attachErr, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(attachErr, ErrStaleOwnerRecord) {
		if _, err := LoadOwnerRecord(socketPath); err != nil {
			return false
		}
		_, err := os.Lstat(socketPath)
		return errors.Is(err, os.ErrNotExist)
	}
	if errors.Is(attachErr, ErrOwnerRecordMissing) {
		return socketAbsentOrDead(ctx, socketPath)
	}
	if errors.Is(attachErr, ErrNoSupervisor) {
		return errors.Is(attachErr, syscall.ECONNREFUSED) ||
			errors.Is(attachErr, syscall.ENOENT) ||
			errors.Is(attachErr, os.ErrNotExist)
	}
	return false
}

func socketAbsentOrDead(ctx context.Context, socketPath string) bool {
	info, err := os.Lstat(socketPath)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return false
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT)
}

func acquireEnsureLock(ctx context.Context, path string, waitHook func()) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	fd := int(file.Fd())
	err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		if waitHook != nil {
			waitHook()
		}
		for errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(supervisorPollInterval):
				err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
			}
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

func (s *Supervisor) absoluteStateRoot() (string, error) {
	root := strings.TrimSpace(s.StateRoot)
	if root == "" {
		return "", errors.New("avenor supervisor: state root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("avenor supervisor: state root %q: %w", root, err)
	}
	return abs, nil
}

func (s *Supervisor) logRoot(stateRoot string) string {
	root := strings.TrimSpace(s.LogRoot)
	if root == "" {
		return stateRoot
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return filepath.Clean(root)
	}
	return abs
}

func (s *Supervisor) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s *Supervisor) stopForRelaunch(ctx context.Context, stateRoot, socketPath string, runner commandRunner) error {
	s.mu.Lock()
	owned := s.unit != "" || s.proc != nil
	s.mu.Unlock()
	if owned {
		if err := s.Stop(ctx); err != nil {
			return fmt.Errorf("stop avenor supervisor for relaunch: %w", err)
		}
		return nil
	}
	if runtime.GOOS == "linux" && s.systemdReachable(ctx, runner) {
		unit := supervisorUnit(stateRoot)
		if err := runner.Run(ctx, command{Name: "systemctl", Args: []string{"--user", "stop", unit}}); err != nil {
			return fmt.Errorf("stop avenor supervisor unit %s: %w", unit, err)
		}
		return nil
	}
	record, err := LoadOwnerRecord(socketPath)
	if err != nil || record.OwnerPID <= 0 || record.OwnerPID == os.Getpid() {
		return nil
	}
	if err := syscall.Kill(record.OwnerPID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("stop avenor supervisor process %d: %w", record.OwnerPID, err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(supervisorPollInterval)
	defer ticker.Stop()
	for {
		if _, err := os.Lstat(socketPath); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("waiting for avenor supervisor to stop: %w", waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func (s *Supervisor) envValue(key string) string {
	if s.Env != nil {
		if value, ok := s.Env[key]; ok {
			return value
		}
	}
	return os.Getenv(key)
}

func (s *Supervisor) avenorPath() (string, error) {
	bin := strings.TrimSpace(s.AvenorBinary)
	if bin == "" || (!filepath.IsAbs(bin) && !strings.ContainsRune(bin, os.PathSeparator)) {
		name := bin
		if name == "" {
			name = "avenor"
		}
		found, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("locate avenor binary: %w", err)
		}
		bin = found
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		return "", fmt.Errorf("resolve avenor binary %q: %w", bin, err)
	}
	return abs, nil
}

func (s *Supervisor) launchArgv(stateRoot, socketPath, snapshotPath string) ([]string, error) {
	avenorBinary, err := s.avenorPath()
	if err != nil {
		return nil, err
	}
	derbyd := s.DerbydBinary
	if derbyd == "" {
		derbyd, err = os.Executable()
		if err != nil {
			return nil, err
		}
	}
	env := []string{
		"PATH=" + s.envValue("PATH"),
		"HOME=" + s.envValue("HOME"),
		"XDG_RUNTIME_DIR=" + s.envValue("XDG_RUNTIME_DIR"),
		"AVENOR_CLIENT_CONFIG=" + filepath.Join(stateRoot, "avenor", "client.absent"),
	}
	for _, name := range extraEnvNames(s.ExtraEnv) {
		env = append(env, name+"="+s.ExtraEnv[name])
	}
	for _, entry := range env {
		if strings.ContainsAny(entry, "\x00\n") {
			return nil, errors.New("invalid supervisor environment line")
		}
	}
	dir := filepath.Join(stateRoot, "avenor")
	const file = "supervisor.env"
	if err := writeSupervisorFile(dir, file, []byte(strings.Join(env, "\n")+"\n")); err != nil {
		return nil, err
	}
	argv := []string{derbyd, "avenor-exec", "--env-file", filepath.Join(dir, file), "--",
		avenorBinary,
		"stable",
		"--control-socket", socketPath,
		"--idle-timeout", supervisorIdleTimeout,
		"--parked-timeout", supervisorParkedTimeout,
		"--workflow-root", filepath.Join(stateRoot, "avenor", "workflows"),
		"--workflow-controller-dir", filepath.Join(stateRoot, "avenor", "controllers"),
		"--workflow-adapter-dir", filepath.Join(stateRoot, "avenor", "adapters"),
	}
	if snapshotPath != "" {
		argv = append(argv, "--mcp-launch-wrapper-policy", snapshotPath)
	}
	return argv, nil
}

func supervisorUnit(stateRoot string) string {
	sum := sha256.Sum256([]byte(stateRoot))
	return "derby-avenor-" + hex.EncodeToString(sum[:4])
}

func (s *Supervisor) systemdReachable(ctx context.Context, runner commandRunner) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, _ := runner.Output(checkCtx, "systemctl", "--user", "is-system-running")
	state := strings.TrimSpace(out)
	return state == "running" || state == "degraded"
}

func (s *Supervisor) recordLaunch(runner commandRunner, unit string, proc *childProcess) {
	s.mu.Lock()
	s.launchRunner = runner
	s.unit = unit
	s.proc = proc
	s.mu.Unlock()
}

func (s *Supervisor) clearLaunch(proc *childProcess) {
	s.mu.Lock()
	if s.proc == proc {
		s.proc = nil
		s.unit = ""
		s.launchRunner = nil
	}
	s.mu.Unlock()
}

func (s *Supervisor) failReadiness(runner commandRunner, unit string, proc *childProcess) {
	if unit != "" {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = runner.Run(stopCtx, command{Name: "systemctl", Args: []string{"--user", "stop", unit}})
		cancel()
		s.mu.Lock()
		if s.unit == unit {
			s.unit = ""
			s.launchRunner = nil
		}
		s.mu.Unlock()
		return
	}
	if proc != nil {
		_ = proc.proc.Kill()
		_ = proc.wait()
		s.clearLaunch(proc)
	}
}

func readinessError(unit, logPath string, cause error) error {
	if unit != "" {
		return fmt.Errorf("avenor supervisor unit %s did not become ready: %w", unit, cause)
	}
	if logPath != "" {
		return fmt.Errorf("avenor supervisor did not become ready (log %s): %w", logPath, cause)
	}
	return fmt.Errorf("avenor supervisor did not become ready: %w", cause)
}

// Stop stops the supervisor this Supervisor launched, if any. Closing a
// Control connection never stops the supervisor; only an explicit Stop does.
func (s *Supervisor) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	s.mu.Lock()
	runner := s.launchRunner
	unit := s.unit
	proc := s.proc
	s.unit = ""
	s.proc = nil
	s.launchRunner = nil
	s.mu.Unlock()
	if runner == nil {
		runner = execRunner{}
	}
	if unit != "" {
		return runner.Run(ctx, command{Name: "systemctl", Args: []string{"--user", "stop", unit}})
	}
	if proc == nil {
		return nil
	}
	if proc.exited() {
		return proc.wait()
	}
	if err := proc.proc.Signal(syscall.SIGTERM); err != nil {
		if proc.exited() {
			return proc.wait()
		}
		_ = proc.proc.Kill()
		return proc.wait()
	}
	select {
	case <-proc.done:
		return proc.wait()
	case <-ctx.Done():
		_ = proc.proc.Kill()
		<-proc.done
		return ctx.Err()
	}
}

type execRunner struct{}

func (execRunner) Output(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	return string(out), err
}

func (execRunner) Run(ctx context.Context, spec command) error {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	cmd.Dir = spec.Dir
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	return cmd.Run()
}

func (execRunner) Start(spec command) (process, error) {
	cmd := exec.Command(spec.Name, spec.Args...)
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	cmd.Dir = spec.Dir
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	if spec.Setpgid {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	proc := &execProcess{
		cmd:     cmd,
		pgid:    cmd.Process.Pid,
		setpgid: spec.Setpgid,
	}
	return proc, nil
}

type execProcess struct {
	cmd     *exec.Cmd
	pgid    int
	setpgid bool

	waitOnce sync.Once
	waitErr  error
}

func (p *execProcess) Signal(sig syscall.Signal) error {
	if p.setpgid {
		if err := syscall.Kill(-p.pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	return p.cmd.Process.Signal(sig)
}

func (p *execProcess) Kill() error {
	return p.Signal(syscall.SIGKILL)
}

func (p *execProcess) Wait() error {
	p.waitOnce.Do(func() {
		p.waitErr = p.cmd.Wait()
	})
	return p.waitErr
}
