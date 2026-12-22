package avenor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/avenor/avenortest"
	"github.com/sdougbrown/derby/bridge/internal/placement"
)

type recordedCommand struct {
	Name    string
	Args    []string
	Env     []string
	Setpgid bool
	Stdout  io.Writer
	Stderr  io.Writer
}

type fakeRunner struct {
	mu       sync.Mutex
	outputFn func(name string, args []string) (string, error)
	runFn    func(cmd command) error
	startFn  func(cmd command) (process, error)
	runs     []recordedCommand
	starts   []recordedCommand
}

func cloneCommand(cmd command) recordedCommand {
	var env []string
	if cmd.Env != nil {
		env = append([]string{}, cmd.Env...)
	}
	return recordedCommand{
		Name:    cmd.Name,
		Args:    append([]string(nil), cmd.Args...),
		Env:     env,
		Setpgid: cmd.Setpgid,
		Stdout:  cmd.Stdout,
		Stderr:  cmd.Stderr,
	}
}

func (f *fakeRunner) Output(_ context.Context, name string, args ...string) (string, error) {
	if f.outputFn != nil {
		return f.outputFn(name, append([]string(nil), args...))
	}
	return "", errors.New("output unavailable")
}

func (f *fakeRunner) Run(_ context.Context, cmd command) error {
	f.mu.Lock()
	f.runs = append(f.runs, cloneCommand(cmd))
	f.mu.Unlock()
	if f.runFn != nil {
		return f.runFn(cmd)
	}
	return nil
}

func (f *fakeRunner) Start(cmd command) (process, error) {
	f.mu.Lock()
	f.starts = append(f.starts, cloneCommand(cmd))
	f.mu.Unlock()
	if f.startFn != nil {
		return f.startFn(cmd)
	}
	return &fakeProcess{}, nil
}

func (f *fakeRunner) Runs() []recordedCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCommand(nil), f.runs...)
}

func (f *fakeRunner) Starts() []recordedCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCommand(nil), f.starts...)
}

type fakeProcess struct {
	mu      sync.Mutex
	signals []syscall.Signal
	kills   int
	waits   int
}

func (p *fakeProcess) Signal(sig syscall.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	p.mu.Unlock()
	return nil
}

func (p *fakeProcess) Kill() error {
	p.mu.Lock()
	p.kills++
	p.mu.Unlock()
	return nil
}

func (p *fakeProcess) Wait() error {
	p.mu.Lock()
	p.waits++
	p.mu.Unlock()
	return nil
}

func (p *fakeProcess) counts() (kills, waits int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kills, p.waits
}

type blockingProcess struct {
	exit        chan struct{}
	exitOnce    sync.Once
	waitEntered chan struct{}
	enteredOnce sync.Once
	waitErr     error

	mu      sync.Mutex
	waits   int
	kills   int
	signals []syscall.Signal
}

func newBlockingProcess(waitErr error) *blockingProcess {
	return &blockingProcess{
		exit:        make(chan struct{}),
		waitEntered: make(chan struct{}),
		waitErr:     waitErr,
	}
}

func (p *blockingProcess) Signal(sig syscall.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	p.mu.Unlock()
	return nil
}

func (p *blockingProcess) Kill() error {
	p.mu.Lock()
	p.kills++
	p.mu.Unlock()
	return nil
}

func (p *blockingProcess) Wait() error {
	p.mu.Lock()
	p.waits++
	p.mu.Unlock()
	p.enteredOnce.Do(func() { close(p.waitEntered) })
	<-p.exit
	return p.waitErr
}

func (p *blockingProcess) release() {
	p.exitOnce.Do(func() { close(p.exit) })
}

func (p *blockingProcess) counts() (kills, waits, signals int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kills, p.waits, len(p.signals)
}

func writeSupervisorPolicy(t *testing.T, path, id string) string {
	t.Helper()
	content := fmt.Sprintf(`{"launch_wrappers":[{"id":%q,"description":"Test wrapper","argv":["/usr/bin/bwrap","--"]}]}`, id)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}
	return content
}

func expectedSupervisorArgv(stateRoot, socketPath, avenorBinary, policy string) []string {
	derbyd, _ := os.Executable()
	argv := []string{derbyd, "avenor-exec", "--env-file", filepath.Join(stateRoot, "avenor", "supervisor.env"), "--",
		avenorBinary,
		"stable",
		"--control-socket", socketPath,
		"--idle-timeout", "0",
		"--parked-timeout", "2h",
		"--workflow-root", filepath.Join(stateRoot, "avenor", "workflows"),
		"--workflow-controller-dir", filepath.Join(stateRoot, "avenor", "controllers"),
		"--workflow-adapter-dir", filepath.Join(stateRoot, "avenor", "adapters"),
	}
	if policy != "" {
		argv = append(argv, "--mcp-launch-wrapper-policy", policy)
	}
	return argv
}

func TestEnsureConcurrentLaunchesOnce(t *testing.T) {
	stateRoot := t.TempDir()
	logRoot := t.TempDir()
	home := t.TempDir()
	runtimeDir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "avenor")
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")

	firstStartEntered := make(chan struct{})
	secondStart := make(chan struct{})
	waitObserved := make(chan struct{})
	var waitOnce sync.Once
	var starts atomic.Int32
	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
		startFn: func(command) (process, error) {
			switch starts.Add(1) {
			case 1:
				close(firstStartEntered)
				select {
				case <-waitObserved:
				case <-secondStart:
				}
				avenortest.NewAt(t, socketPath)
				return &fakeProcess{}, nil
			default:
				close(secondStart)
				return &fakeProcess{}, nil
			}
		},
	}

	supA := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      logRoot,
		AvenorBinary: bin,
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		runner:     runner,
		forceChild: true,
	}
	supB := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      logRoot,
		AvenorBinary: bin,
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		runner:     runner,
		forceChild: true,
	}
	supB.ensureLockWaitHook = func() { waitOnce.Do(func() { close(waitObserved) }) }

	type ensureResult struct {
		control *Control
		err     error
	}
	doneA := make(chan ensureResult, 1)
	go func() {
		control, _, err := supA.Ensure(context.Background())
		doneA <- ensureResult{control: control, err: err}
	}()
	select {
	case <-firstStartEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first Ensure never reached Start")
	}

	doneB := make(chan ensureResult, 1)
	go func() {
		control, _, err := supB.Ensure(context.Background())
		doneB <- ensureResult{control: control, err: err}
	}()

	for name, done := range map[string]chan ensureResult{"A": doneA, "B": doneB} {
		select {
		case result := <-done:
			if result.err != nil {
				t.Fatalf("Ensure %s: %v", name, result.err)
			}
			t.Cleanup(func() { _ = result.control.Close() })
		case <-time.After(5 * time.Second):
			t.Fatalf("Ensure %s timed out", name)
		}
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("supervisor launches = %d, want 1", got)
	}
}

func TestEnsureDoesNotLaunchOnAuthFailure(t *testing.T) {
	stateRoot := t.TempDir()
	logRoot := t.TempDir()
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
	fs := avenortest.NewAt(t, socketPath)
	rewriteOwnerRecord(t, socketPath, func(record map[string]any) {
		record["secret"] = "wrong-secret"
	})

	var starts atomic.Int32
	runner := &fakeRunner{
		startFn: func(command) (process, error) {
			starts.Add(1)
			t.Error("Ensure launched a supervisor despite an owner authentication failure")
			return &fakeProcess{}, nil
		},
	}
	sup := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      logRoot,
		AvenorBinary: filepath.Join(t.TempDir(), "avenor"),
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            t.TempDir(),
			"XDG_RUNTIME_DIR": t.TempDir(),
		},
		runner:           runner,
		forceChild:       true,
		readinessTimeout: 100 * time.Millisecond,
	}

	control, _, err := sup.Ensure(context.Background())
	if control != nil {
		_ = control.Close()
		t.Fatal("Ensure returned a control despite authentication failure")
	}
	if !errors.Is(err, ErrOwnerUnauthenticated) {
		t.Fatalf("Ensure error = %v, want ErrOwnerUnauthenticated", err)
	}
	var authErr *OwnerAuthError
	if !errors.As(err, &authErr) || authErr.Code != CodeOwnerUnauthenticated {
		t.Fatalf("Ensure error = %#v, want OwnerAuthError code %d", err, CodeOwnerUnauthenticated)
	}
	if got := starts.Load(); got != 0 {
		t.Fatalf("supervisor launches = %d, want 0", got)
	}
	if calls := fs.AuthCalls(); calls != 1 {
		t.Fatalf("authenticate_owner calls = %d, want 1", calls)
	}
}

func TestEnsureDoesNotLaunchOnForeignOwnerRecord(t *testing.T) {
	type attachFailure struct {
		name  string
		setup func(t *testing.T, socketPath string, fs *avenortest.Supervisor)
		ctx   func() context.Context
		check func(t *testing.T, err error)
	}
	cases := []attachFailure{
		{
			name: "invalid record",
			setup: func(t *testing.T, socketPath string, _ *avenortest.Supervisor) {
				rewriteOwnerRecord(t, socketPath, func(record map[string]any) {
					record["socket"] = socketPath + ".foreign"
				})
			},
			ctx: context.Background,
			check: func(t *testing.T, err error) {
				if !errors.Is(err, ErrStaleOwnerRecord) {
					t.Fatalf("Ensure error = %v, want ErrStaleOwnerRecord", err)
				}
			},
		},
		{
			name: "foreign peer",
			setup: func(t *testing.T, _ string, _ *avenortest.Supervisor) {
				previous := peerUIDFunc
				peerUIDFunc = func(*net.UnixConn) (uint32, error) {
					return uint32(os.Geteuid()) + 1, nil
				}
				t.Cleanup(func() { peerUIDFunc = previous })
			},
			ctx: context.Background,
			check: func(t *testing.T, err error) {
				var foreign *ForeignPeerError
				if !errors.As(err, &foreign) {
					t.Fatalf("Ensure error = %v, want *ForeignPeerError", err)
				}
			},
		},
		{
			name:  "cancelled context",
			setup: func(*testing.T, string, *avenortest.Supervisor) {},
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			check: func(t *testing.T, err error) {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Ensure error = %v, want context.Canceled", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateRoot := t.TempDir()
			socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
			fs := avenortest.NewAt(t, socketPath)
			tc.setup(t, socketPath, fs)

			var starts atomic.Int32
			runner := &fakeRunner{
				startFn: func(command) (process, error) {
					starts.Add(1)
					return &fakeProcess{}, nil
				},
			}
			sup := &Supervisor{
				StateRoot:    stateRoot,
				LogRoot:      t.TempDir(),
				AvenorBinary: filepath.Join(t.TempDir(), "avenor"),
				Env: map[string]string{
					"PATH":            os.Getenv("PATH"),
					"HOME":            t.TempDir(),
					"XDG_RUNTIME_DIR": t.TempDir(),
				},
				runner:           runner,
				forceChild:       true,
				readinessTimeout: 100 * time.Millisecond,
			}

			control, _, err := sup.Ensure(tc.ctx())
			if control != nil {
				_ = control.Close()
				t.Fatalf("Ensure returned a control despite %s", tc.name)
			}
			if err == nil {
				t.Fatalf("Ensure succeeded despite %s", tc.name)
			}
			tc.check(t, err)
			if got := starts.Load(); got != 0 {
				t.Fatalf("supervisor launches = %d, want 0", got)
			}
		})
	}
}

func TestSupervisorLaunchUsesValidatedSnapshot(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "avenor")
	source := filepath.Join(root, "policy.json")
	original := writeSupervisorPolicy(t, source, "original")
	hash := placement.Hash([]byte(original))
	snapshot := filepath.Join(dir, "policy-"+hash+".json")
	runner := &fakeRunner{startFn: func(c command) (process, error) {
		writeSupervisorPolicy(t, source, "edited")
		i := slices.Index(c.Args, "--mcp-launch-wrapper-policy")
		if i < 0 || i+1 >= len(c.Args) {
			t.Fatal("missing policy flag")
		}
		data, err := os.ReadFile(c.Args[i+1])
		writeSupervisorPolicy(t, source, "original")
		if err != nil || string(data) != original || c.Args[i+1] != snapshot {
			t.Fatalf("supervisor read %q from %s: %v", data, c.Args[i+1], err)
		}
		avenortest.NewAt(t, filepath.Join(dir, "derby.sock"))
		return &fakeProcess{}, nil
	}}
	s := Supervisor{StateRoot: root, LogRoot: root, AvenorBinary: filepath.Join(root, "avenor-bin"), PolicyPath: source, forceChild: true, runner: runner}
	c, gen, err := s.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	info, err := os.Stat(snapshot)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot: %v %v", info, err)
	}
	var record struct {
		CapabilityID string            `json:"capability_id"`
		Policy       map[string]string `json:"policy"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "launch.json"))
	if err != nil || json.Unmarshal(data, &record) != nil || record.CapabilityID != gen || record.Policy["source_path"] != source || record.Policy["sha256"] != hash || record.Policy["snapshot_path"] != snapshot {
		t.Fatalf("launch evidence %s: %v", data, err)
	}
}

func TestSupervisorArgvAndEnv(t *testing.T) {
	t.Setenv("AVENOR_SHOULD_NOT_LEAK", "leaked")
	t.Setenv("DERBY_SHOULD_NOT_LEAK", "leaked")

	stateRoot := t.TempDir()
	logRoot := t.TempDir()
	home := t.TempDir()
	runtimeDir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "avenor")
	policy := filepath.Join(t.TempDir(), "policy.json")
	content := writeSupervisorPolicy(t, policy, "test")
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
	pathEnv := "/opt/derby/bin:/usr/bin"

	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("no systemd") },
		startFn: func(command) (process, error) {
			avenortest.NewAt(t, socketPath)
			return &fakeProcess{}, nil
		},
	}
	sup := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      logRoot,
		AvenorBinary: bin,
		PolicyPath:   policy,
		Env: map[string]string{
			"PATH":            pathEnv,
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		runner: runner,
	}

	control, generation, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	if generation == "" {
		t.Fatal("Ensure returned an empty generation")
	}

	starts := runner.Starts()
	if len(starts) != 1 {
		t.Fatalf("child starts = %d, want 1", len(starts))
	}
	if runs := runner.Runs(); len(runs) != 0 {
		t.Fatalf("systemd runs = %d, want 0", len(runs))
	}
	start := starts[0]
	want := expectedSupervisorArgv(stateRoot, socketPath, bin, filepath.Join(stateRoot, "avenor", "policy-"+placement.Hash([]byte(content))+".json"))
	if start.Name != want[0] {
		t.Fatalf("wrong executable %q", start.Name)
	}
	wantArgs := want[1:]
	if !slices.Equal(start.Args, wantArgs) {
		t.Fatalf("argv =\n  %q\nwant\n  %q", start.Args, wantArgs)
	}
	if start.Env == nil || len(start.Env) != 0 {
		t.Fatalf("child env = %#v, want an explicit empty environment", start.Env)
	}
	if !start.Setpgid {
		t.Fatal("child process was not started in its own process group")
	}
	for _, arg := range start.Args {
		if strings.Contains(arg, "AVENOR_SHOULD_NOT_LEAK") || strings.Contains(arg, "DERBY_SHOULD_NOT_LEAK") {
			t.Fatalf("argv leaked inherited environment: %q", arg)
		}
	}
	if _, err := os.Lstat(filepath.Join(stateRoot, "avenor", "client.absent")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("client.absent Lstat error = %v, want not exist", err)
	}
	logInfo, err := os.Stat(filepath.Join(logRoot, "avenor-supervisor.log"))
	if err != nil {
		t.Fatalf("stat supervisor log: %v", err)
	}
	if logInfo.Mode().Perm() != 0o600 {
		t.Fatalf("supervisor log mode = %04o, want 0600", logInfo.Mode().Perm())
	}
}

func TestSupervisorUsesSystemdRunWhenAvailable(t *testing.T) {
	for _, state := range []struct {
		name string
		out  string
		err  error
	}{
		{name: "running", out: "running\n"},
		{name: "degraded", out: "degraded\n", err: errors.New("exit status 1")},
	} {
		t.Run(state.name, func(t *testing.T) {
			stateRoot := t.TempDir()
			logRoot := t.TempDir()
			home := t.TempDir()
			runtimeDir := t.TempDir()
			bin := filepath.Join(t.TempDir(), "avenor")
			policy := filepath.Join(t.TempDir(), "policy.json")
			content := writeSupervisorPolicy(t, policy, "test")
			socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
			pathEnv := "/opt/derby/bin:/usr/bin"

			runner := &fakeRunner{
				outputFn: func(name string, args []string) (string, error) {
					if name != "systemctl" || !slices.Equal(args, []string{"--user", "is-system-running"}) {
						t.Fatalf("unexpected reachability probe: %s %q", name, args)
					}
					return state.out, state.err
				},
				runFn: func(cmd command) error {
					if cmd.Name != "systemd-run" {
						t.Fatalf("unexpected run command: %s %q", cmd.Name, cmd.Args)
					}
					avenortest.NewAt(t, socketPath)
					return nil
				},
			}
			sup := &Supervisor{
				StateRoot:    stateRoot,
				LogRoot:      logRoot,
				AvenorBinary: bin,
				PolicyPath:   policy,
				Env: map[string]string{
					"PATH":            pathEnv,
					"HOME":            home,
					"XDG_RUNTIME_DIR": runtimeDir,
				},
				runner: runner,
			}

			control, generation, err := sup.Ensure(context.Background())
			if err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			t.Cleanup(func() { _ = control.Close() })
			if generation == "" {
				t.Fatal("Ensure returned an empty generation")
			}
			if starts := runner.Starts(); len(starts) != 0 {
				t.Fatalf("child starts = %d, want 0", len(starts))
			}
			runs := runner.Runs()
			if len(runs) != 1 {
				t.Fatalf("systemd runs = %d, want 1", len(runs))
			}
			sum := sha256.Sum256([]byte(stateRoot))
			unit := "derby-avenor-" + hex.EncodeToString(sum[:4])
			envArgv := expectedSupervisorArgv(stateRoot, socketPath, bin, filepath.Join(stateRoot, "avenor", "policy-"+placement.Hash([]byte(content))+".json"))
			wantArgs := append([]string{
				"--user", "--collect", "--unit", unit, "--property=KillMode=mixed", "--",
			}, envArgv...)
			if runs[0].Name != "systemd-run" {
				t.Fatalf("run name = %q, want systemd-run", runs[0].Name)
			}
			if !slices.Equal(runs[0].Args, wantArgs) {
				t.Fatalf("systemd-run argv =\n  %q\nwant\n  %q", runs[0].Args, wantArgs)
			}
		})
	}
}

func TestSupervisorFallbackSetpgid(t *testing.T) {
	stateRoot := t.TempDir()
	logRoot := t.TempDir()
	home := t.TempDir()
	runtimeDir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "avenor")
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")

	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
		startFn: func(command) (process, error) {
			avenortest.NewAt(t, socketPath)
			return &fakeProcess{}, nil
		},
	}
	sup := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      logRoot,
		AvenorBinary: bin,
		PolicyPath:   "",
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		runner: runner,
	}

	control, _, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })
	if runs := runner.Runs(); len(runs) != 0 {
		t.Fatalf("systemd runs = %d, want 0", len(runs))
	}
	starts := runner.Starts()
	if len(starts) != 1 {
		t.Fatalf("child starts = %d, want 1", len(starts))
	}
	if !starts[0].Setpgid {
		t.Fatal("fallback child did not request Setpgid")
	}
	want := expectedSupervisorArgv(stateRoot, socketPath, bin, "")
	if !slices.Equal(starts[0].Args, want[1:]) {
		t.Fatalf("argv =\n  %q\nwant\n  %q", starts[0].Args, want[1:])
	}
}

func TestFallbackChildReaped(t *testing.T) {
	stateRoot := t.TempDir()
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
	childErr := errors.New("exit status 7")
	proc := newBlockingProcess(childErr)
	t.Cleanup(proc.release)

	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
		startFn: func(command) (process, error) {
			avenortest.NewAt(t, socketPath)
			return proc, nil
		},
	}
	sup := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      t.TempDir(),
		AvenorBinary: filepath.Join(t.TempDir(), "avenor"),
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            t.TempDir(),
			"XDG_RUNTIME_DIR": t.TempDir(),
		},
		runner:     runner,
		forceChild: true,
	}

	control, _, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() { _ = control.Close() })

	select {
	case <-proc.waitEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("fallback child was not waited on after launch")
	}

	proc.release()
	sup.mu.Lock()
	child := sup.proc
	sup.mu.Unlock()
	if child == nil {
		t.Fatal("launched child state was not recorded")
	}
	if err := child.wait(); !errors.Is(err, childErr) {
		t.Fatalf("recorded child exit = %v, want %v", err, childErr)
	}

	if err := sup.Stop(context.Background()); !errors.Is(err, childErr) {
		t.Fatalf("Stop error = %v, want recorded exit %v", err, childErr)
	}
	kills, waits, signals := proc.counts()
	if waits != 1 {
		t.Fatalf("child waits = %d, want 1", waits)
	}
	if kills != 0 || signals != 0 {
		t.Fatalf("Stop signalled an already-exited child: kills=%d signals=%d", kills, signals)
	}
}

func TestSupervisorReapsOnReadinessFailure(t *testing.T) {
	stateRoot := t.TempDir()
	logRoot := t.TempDir()
	home := t.TempDir()
	runtimeDir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "avenor")

	proc := &fakeProcess{}
	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
		startFn: func(command) (process, error) {
			return proc, nil
		},
	}
	sup := &Supervisor{
		StateRoot:    stateRoot,
		LogRoot:      logRoot,
		AvenorBinary: bin,
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		runner:           runner,
		readinessTimeout: 100 * time.Millisecond,
	}

	control, _, err := sup.Ensure(context.Background())
	if err == nil {
		_ = control.Close()
		t.Fatal("Ensure succeeded without a supervisor socket")
	}
	logPath := filepath.Join(logRoot, "avenor-supervisor.log")
	if !strings.Contains(err.Error(), logPath) {
		t.Fatalf("Ensure error = %v, want it to name the log %s", err, logPath)
	}
	kills, waits := proc.counts()
	if kills != 1 || waits != 1 {
		t.Fatalf("failed child kills/waits = %d/%d, want 1/1", kills, waits)
	}
}

func TestReplacementWaitsForAdmissionLease(t *testing.T) {
	root := t.TempDir()
	fs := avenortest.NewAt(t, filepath.Join(root, "avenor", "derby.sock"))
	if err := writeSupervisorLaunch(filepath.Join(root, "avenor"), supervisorLaunchRecord{CapabilityID: fs.CapabilityID(), EnvHash: extraEnvHash(nil)}); err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{StateRoot: root}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, gen, release, err := s.EnsureForAdmission(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer release()
	waiting := make(chan struct{})
	other := &Supervisor{StateRoot: root, ExtraEnv: map[string]string{"NEW": "value"}, ensureLockWaitHook: func() { close(waiting) }, runner: &fakeRunner{startFn: func(command) (process, error) { return nil, errors.New("unexpected replacement") }}, forceChild: true, AvenorBinary: "/missing"}
	done := make(chan error, 1)
	go func() {
		c, g, err := other.Ensure(ctx)
		if c != nil {
			c.Close()
		}
		if err == nil && g != gen {
			err = errors.New("generation changed")
		}
		done <- err
	}()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatalf("replacement raced admission: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	fs.SetRows(runRow("rt_new", "status", "running"))
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReconnectAfterRestartIsNewGeneration(t *testing.T) {
	stateRoot := t.TempDir()
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
	fs := avenortest.NewAt(t, socketPath)
	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("must not launch") },
		startFn: func(command) (process, error) {
			t.Fatal("Ensure launched a supervisor over an existing owner connection")
			return nil, errors.New("unreachable")
		},
	}
	sup := &Supervisor{StateRoot: stateRoot, runner: runner}

	fs.SetRows(runRow("rt_live", "status", "running"))
	first, generationOne, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first control: %v", err)
	}
	if generationOne != fs.CapabilityID() {
		t.Fatalf("first generation = %q, want %q", generationOne, fs.CapabilityID())
	}

	if _, ok := sup.PolicyForGeneration(generationOne); ok {
		t.Fatal("adopted existing supervisor without evidence")
	}
	fs.Restart()
	fs.SetRows(runRow("rt_live", "status", "running"))
	second, generationTwo, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if generationTwo == generationOne {
		t.Fatalf("generation after restart = %q, want a new generation", generationTwo)
	}
	if generationTwo != fs.CapabilityID() {
		t.Fatalf("second generation = %q, want %q", generationTwo, fs.CapabilityID())
	}
}

type stopSignalProcess struct {
	mu      sync.Mutex
	signals []syscall.Signal
	done    chan struct{}
	once    sync.Once
}

func newStopSignalProcess() *stopSignalProcess {
	return &stopSignalProcess{done: make(chan struct{})}
}

func (p *stopSignalProcess) Signal(sig syscall.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	p.mu.Unlock()
	if sig == syscall.SIGTERM {
		p.once.Do(func() { close(p.done) })
	}
	return nil
}

func (p *stopSignalProcess) Kill() error {
	p.once.Do(func() { close(p.done) })
	return nil
}

func (p *stopSignalProcess) Wait() error {
	<-p.done
	return nil
}

func (p *stopSignalProcess) signalled(sig syscall.Signal) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Contains(p.signals, sig)
}

func TestSupervisorReplacedWhenIdleAfterPolicyChange(t *testing.T) {
	stateRoot := t.TempDir()
	logRoot := t.TempDir()
	home := t.TempDir()
	runtimeDir := t.TempDir()
	bin := filepath.Join(t.TempDir(), "avenor")
	socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
	avenorDir := filepath.Join(stateRoot, "avenor")
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	firstContent := writeSupervisorPolicy(t, policyPath, "first")

	var mu sync.Mutex
	var supervisors []*avenortest.Supervisor
	var procs []*stopSignalProcess
	runner := &fakeRunner{
		outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
		startFn: func(command) (process, error) {
			fs := avenortest.NewAt(t, socketPath)
			proc := newStopSignalProcess()
			mu.Lock()
			supervisors = append(supervisors, fs)
			procs = append(procs, proc)
			mu.Unlock()
			return proc, nil
		},
	}
	sup := &Supervisor{
		StateRoot:      stateRoot,
		LogRoot:        logRoot,
		AvenorBinary:   bin,
		PolicyPath:     policyPath,
		PolicyExplicit: true,
		Env: map[string]string{
			"PATH":            os.Getenv("PATH"),
			"HOME":            home,
			"XDG_RUNTIME_DIR": runtimeDir,
		},
		runner:     runner,
		forceChild: true,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	first, firstGen, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	t.Cleanup(func() { _ = first.Close() })
	record, exists, err := readSupervisorLaunch(avenorDir)
	if err != nil || !exists {
		t.Fatalf("read launch record: exists=%t err=%v", exists, err)
	}
	if _, ok := sup.PolicyForGeneration(firstGen); !ok {
		t.Fatal("missing authenticated launch evidence")
	}
	if _, ok := sup.PolicyForGeneration("foreign"); ok {
		t.Fatal("accepted foreign generation")
	}
	if record.Policy.Path != policyPath || record.Policy.SHA256 != placement.Hash([]byte(firstContent)) {
		t.Fatalf("policy binding = %+v, want path %q hash %q", record.Policy, policyPath, placement.Hash([]byte(firstContent)))
	}

	mu.Lock()
	firstSupervisor := supervisors[0]
	firstProc := procs[0]
	mu.Unlock()
	firstSupervisor.SetRows(map[string]any{"runtime_id": "rt_idle", "status": "idle"})

	secondContent := writeSupervisorPolicy(t, policyPath, "second")
	second, secondGen, err := sup.Ensure(context.Background())
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if firstGen == secondGen {
		t.Fatalf("generation = %q after policy change, want a new generation", secondGen)
	}
	mu.Lock()
	if len(supervisors) != 2 {
		mu.Unlock()
		t.Fatalf("supervisor launches = %d, want 2", len(supervisors))
	}
	secondSupervisor := supervisors[1]
	mu.Unlock()
	if secondGen != secondSupervisor.CapabilityID() {
		t.Fatalf("second generation = %q, want %q", secondGen, secondSupervisor.CapabilityID())
	}
	if !firstProc.signalled(syscall.SIGTERM) {
		t.Fatal("old supervisor did not receive SIGTERM before relaunch")
	}
	starts := runner.Starts()
	if len(starts) != 2 {
		t.Fatalf("child starts = %d, want 2", len(starts))
	}
	if _, err := os.Stat(filepath.Join(avenorDir, "policy-"+placement.Hash([]byte(firstContent))+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replaced snapshot not removed: %v", err)
	}
	if !slices.Contains(starts[1].Args, filepath.Join(avenorDir, "policy-"+placement.Hash([]byte(secondContent))+".json")) || !slices.Contains(starts[1].Args, "--mcp-launch-wrapper-policy") {
		t.Fatalf("relaunched argv = %q, want the policy path", starts[1].Args)
	}
	record, exists, err = readSupervisorLaunch(avenorDir)
	if err != nil || !exists {
		t.Fatalf("read relaunched launch record: exists=%t err=%v", exists, err)
	}
	if record.Policy.Path != policyPath || record.Policy.SHA256 != placement.Hash([]byte(secondContent)) {
		t.Fatalf("relaunched policy binding = %+v, want path %q hash %q", record.Policy, policyPath, placement.Hash([]byte(secondContent)))
	}
}

func TestSupervisorEnvNeverOnArgv(t *testing.T) {
	extra := map[string]string{
		"ZETA":  "last",
		"ALPHA": "first",
		"BETA":  "second",
	}
	for _, useSystemd := range []bool{false, true} {
		name := "child"
		if useSystemd {
			name = "systemd-run"
		}
		t.Run(name, func(t *testing.T) {
			stateRoot := t.TempDir()
			logRoot := t.TempDir()
			home := t.TempDir()
			runtimeDir := t.TempDir()
			bin := filepath.Join(t.TempDir(), "avenor")
			socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
			pathEnv := "/opt/derby/bin:/usr/bin"

			runner := &fakeRunner{
				outputFn: func(string, []string) (string, error) {
					if useSystemd {
						return "running\n", nil
					}
					return "", errors.New("systemd offline")
				},
				runFn: func(cmd command) error {
					if cmd.Name != "systemd-run" {
						t.Fatalf("unexpected run command: %s %q", cmd.Name, cmd.Args)
					}
					avenortest.NewAt(t, socketPath)
					return nil
				},
				startFn: func(command) (process, error) {
					avenortest.NewAt(t, socketPath)
					return &fakeProcess{}, nil
				},
			}
			sup := &Supervisor{
				StateRoot:    stateRoot,
				LogRoot:      logRoot,
				AvenorBinary: bin,
				ExtraEnv:     extra,
				Env: map[string]string{
					"PATH":            pathEnv,
					"HOME":            home,
					"XDG_RUNTIME_DIR": runtimeDir,
				},
				runner:     runner,
				forceChild: !useSystemd,
				Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
			}

			control, _, err := sup.Ensure(context.Background())
			if err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			t.Cleanup(func() { _ = control.Close() })

			want := expectedSupervisorArgv(stateRoot, socketPath, bin, "")
			for _, cmd := range append(runner.Runs(), runner.Starts()...) {
				for _, v := range extra {
					if strings.Contains(strings.Join(cmd.Args, " "), v) {
						t.Fatal("environment value leaked into argv or unit properties")
					}
				}
			}
			envFile := filepath.Join(stateRoot, "avenor", "supervisor.env")
			info, err := os.Stat(envFile)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("missing private environment file")
			}
			data, err := os.ReadFile(envFile)
			if err != nil || string(data) != "PATH="+pathEnv+"\nHOME="+home+"\nXDG_RUNTIME_DIR="+runtimeDir+"\nAVENOR_CLIENT_CONFIG="+filepath.Join(stateRoot, "avenor", "client.absent")+"\nALPHA=first\nBETA=second\nZETA=last\n" {
				t.Fatal("incorrect supervisor environment")
			}
			var got []string
			if useSystemd {
				runs := runner.Runs()
				if len(runs) != 1 {
					t.Fatalf("systemd runs = %d, want 1", len(runs))
				}
				got = runs[0].Args[6:]
			} else {
				starts := runner.Starts()
				if len(starts) != 1 {
					t.Fatalf("child starts = %d, want 1", len(starts))
				}
				got = append([]string{starts[0].Name}, starts[0].Args...)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("argv =\n  %q\nwant\n  %q", got, want)
			}
		})
	}
}

func TestEnsureRelaunchesWhenExtraEnvChanges(t *testing.T) {
	t.Run("idle relaunches", func(t *testing.T) {
		stateRoot := t.TempDir()
		logRoot := t.TempDir()
		home := t.TempDir()
		runtimeDir := t.TempDir()
		bin := filepath.Join(t.TempDir(), "avenor")
		socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
		avenorDir := filepath.Join(stateRoot, "avenor")

		var mu sync.Mutex
		var supervisors []*avenortest.Supervisor
		var procs []*stopSignalProcess
		runner := &fakeRunner{
			outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
			startFn: func(command) (process, error) {
				fs := avenortest.NewAt(t, socketPath)
				proc := newStopSignalProcess()
				mu.Lock()
				supervisors = append(supervisors, fs)
				procs = append(procs, proc)
				mu.Unlock()
				return proc, nil
			},
		}
		sup := &Supervisor{
			StateRoot:    stateRoot,
			LogRoot:      logRoot,
			AvenorBinary: bin,
			ExtraEnv:     map[string]string{"FIRST_VAR": "old"},
			Env: map[string]string{
				"PATH":            os.Getenv("PATH"),
				"HOME":            home,
				"XDG_RUNTIME_DIR": runtimeDir,
			},
			runner:     runner,
			forceChild: true,
			Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		}

		first, firstGen, err := sup.Ensure(context.Background())
		if err != nil {
			t.Fatalf("first Ensure: %v", err)
		}
		t.Cleanup(func() { _ = first.Close() })
		record, exists, err := readSupervisorLaunch(avenorDir)
		if err != nil || !exists {
			t.Fatalf("read launch record: exists=%t err=%v", exists, err)
		}
		if record.EnvHash != extraEnvHash(sup.ExtraEnv) {
			t.Fatalf("launch env_hash = %q, want %q", record.EnvHash, extraEnvHash(sup.ExtraEnv))
		}
		info, err := os.Stat(filepath.Join(avenorDir, "launch.json"))
		if err != nil {
			t.Fatalf("stat launch.json: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("launch.json mode = %04o, want 0600", info.Mode().Perm())
		}

		sup.ExtraEnv = map[string]string{"FIRST_VAR": "old", "SECOND_VAR": "new"}
		second, secondGen, err := sup.Ensure(context.Background())
		if err != nil {
			t.Fatalf("second Ensure: %v", err)
		}
		t.Cleanup(func() { _ = second.Close() })

		mu.Lock()
		if len(supervisors) != 2 {
			mu.Unlock()
			t.Fatalf("supervisor launches = %d, want 2", len(supervisors))
		}
		firstSupervisor := supervisors[0]
		secondSupervisor := supervisors[1]
		firstProc := procs[0]
		mu.Unlock()

		if firstGen == secondGen {
			t.Fatalf("generation = %q after relaunch, want a new generation", secondGen)
		}
		if secondGen != secondSupervisor.CapabilityID() {
			t.Fatalf("second generation = %q, want %q", secondGen, secondSupervisor.CapabilityID())
		}
		if firstGen != firstSupervisor.CapabilityID() {
			t.Fatalf("first generation = %q, want %q", firstGen, firstSupervisor.CapabilityID())
		}
		if !firstProc.signalled(syscall.SIGTERM) {
			t.Fatal("old supervisor did not receive SIGTERM before relaunch")
		}
		starts := runner.Starts()
		if len(starts) != 2 {
			t.Fatalf("child starts = %d, want 2", len(starts))
		}
		data, err := os.ReadFile(filepath.Join(avenorDir, "supervisor.env"))
		if err != nil || !strings.HasSuffix(string(data), "FIRST_VAR=old\nSECOND_VAR=new\n") {
			t.Fatal("environment not refreshed")
		}
		record, exists, err = readSupervisorLaunch(avenorDir)
		if err != nil || !exists {
			t.Fatalf("read relaunched launch record: exists=%t err=%v", exists, err)
		}
		if record.EnvHash != extraEnvHash(sup.ExtraEnv) {
			t.Fatalf("relaunched env_hash = %q, want %q", record.EnvHash, extraEnvHash(sup.ExtraEnv))
		}
	})

	t.Run("live run keeps supervisor and warns", func(t *testing.T) {
		stateRoot := t.TempDir()
		logRoot := t.TempDir()
		home := t.TempDir()
		runtimeDir := t.TempDir()
		bin := filepath.Join(t.TempDir(), "avenor")
		socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
		avenorDir := filepath.Join(stateRoot, "avenor")
		if err := os.MkdirAll(avenorDir, 0o700); err != nil {
			t.Fatalf("mkdir avenor dir: %v", err)
		}

		fs := avenortest.NewAt(t, socketPath)
		fs.SetRows(runRow("rt_live", "status", "running"))
		oldEnv := map[string]string{"FIRST_VAR": "old"}
		if err := writeSupervisorLaunch(avenorDir, supervisorLaunchRecord{EnvHash: extraEnvHash(oldEnv)}); err != nil {
			t.Fatalf("write launch record: %v", err)
		}

		var logs bytes.Buffer
		runner := &fakeRunner{
			outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
			startFn: func(command) (process, error) {
				t.Error("Ensure launched a supervisor while a run was live")
				return &fakeProcess{}, nil
			},
		}
		sup := &Supervisor{
			StateRoot:    stateRoot,
			LogRoot:      logRoot,
			AvenorBinary: bin,
			ExtraEnv:     map[string]string{"SECOND_VAR": "new"},
			Env: map[string]string{
				"PATH":            os.Getenv("PATH"),
				"HOME":            home,
				"XDG_RUNTIME_DIR": runtimeDir,
			},
			runner:     runner,
			forceChild: true,
			Logger:     slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		}

		control, generation, err := sup.Ensure(context.Background())
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		t.Cleanup(func() { _ = control.Close() })
		if generation != fs.CapabilityID() {
			t.Fatalf("generation = %q, want %q", generation, fs.CapabilityID())
		}
		if starts := runner.Starts(); len(starts) != 0 {
			t.Fatalf("child starts = %d, want 0", len(starts))
		}
		if text := logs.String(); !strings.Contains(text, "level=WARN") || !strings.Contains(text, "avenor.supervisor_env") {
			t.Fatalf("warning log = %q, want WARN naming avenor.supervisor_env", text)
		}
		record, exists, err := readSupervisorLaunch(avenorDir)
		if err != nil || !exists || record.EnvHash != extraEnvHash(oldEnv) {
			t.Fatalf("launch record = %+v exists=%t err=%v, want old hash", record, exists, err)
		}
	})
}

func TestSupervisorEnvValuesNotLogged(t *testing.T) {
	t.Run("launch", func(t *testing.T) {
		stateRoot := t.TempDir()
		socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
		var logs bytes.Buffer
		runner := &fakeRunner{
			outputFn: func(string, []string) (string, error) { return "", errors.New("systemd offline") },
			startFn: func(command) (process, error) {
				avenortest.NewAt(t, socketPath)
				return &fakeProcess{}, nil
			},
		}
		sup := &Supervisor{
			StateRoot:    stateRoot,
			LogRoot:      t.TempDir(),
			AvenorBinary: filepath.Join(t.TempDir(), "avenor"),
			ExtraEnv: map[string]string{
				"API_TOKEN":      "super-secret-token",
				"SSH_CONNECTION": "derby 0 derby 0",
			},
			Env: map[string]string{
				"PATH":            os.Getenv("PATH"),
				"HOME":            t.TempDir(),
				"XDG_RUNTIME_DIR": t.TempDir(),
			},
			runner:     runner,
			forceChild: true,
			Logger:     slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		}
		control, _, err := sup.Ensure(context.Background())
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		t.Cleanup(func() { _ = control.Close() })
		text := logs.String()
		for _, name := range []string{"API_TOKEN", "SSH_CONNECTION"} {
			if !strings.Contains(text, name) {
				t.Fatalf("log = %q, want it to name %s", text, name)
			}
		}
		for _, value := range []string{"super-secret-token", "derby 0 derby 0"} {
			if strings.Contains(text, value) {
				t.Fatalf("log leaked environment value %q: %q", value, text)
			}
		}
	})

	t.Run("live warning", func(t *testing.T) {
		stateRoot := t.TempDir()
		socketPath := filepath.Join(stateRoot, "avenor", "derby.sock")
		avenorDir := filepath.Join(stateRoot, "avenor")
		if err := os.MkdirAll(avenorDir, 0o700); err != nil {
			t.Fatalf("mkdir avenor dir: %v", err)
		}
		fs := avenortest.NewAt(t, socketPath)
		fs.SetRows(runRow("rt_live", "status", "running"))
		if err := writeSupervisorLaunch(avenorDir, supervisorLaunchRecord{EnvHash: extraEnvHash(map[string]string{"OLD_TOKEN": "old-secret-token"})}); err != nil {
			t.Fatalf("write launch record: %v", err)
		}
		var logs bytes.Buffer
		sup := &Supervisor{
			StateRoot:    stateRoot,
			LogRoot:      t.TempDir(),
			AvenorBinary: filepath.Join(t.TempDir(), "avenor"),
			ExtraEnv: map[string]string{
				"API_TOKEN":      "new-secret-token",
				"SSH_CONNECTION": "derby 0 derby 0",
			},
			Env: map[string]string{
				"PATH":            os.Getenv("PATH"),
				"HOME":            t.TempDir(),
				"XDG_RUNTIME_DIR": t.TempDir(),
			},
			forceChild: true,
			Logger:     slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		}
		control, _, err := sup.Ensure(context.Background())
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		t.Cleanup(func() { _ = control.Close() })
		text := logs.String()
		for _, name := range []string{"API_TOKEN", "SSH_CONNECTION"} {
			if !strings.Contains(text, name) {
				t.Fatalf("log = %q, want it to name %s", text, name)
			}
		}
		for _, value := range []string{"new-secret-token", "derby 0 derby 0", "old-secret-token"} {
			if strings.Contains(text, value) {
				t.Fatalf("log leaked environment value %q: %q", value, text)
			}
		}
	})
}
