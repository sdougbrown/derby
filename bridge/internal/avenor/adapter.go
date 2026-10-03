package avenor

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/runconfig"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
)

const defaultRawEventLimit = 20 << 20

type AdapterOptions struct {
	AvenorBinary     string
	Logger           *slog.Logger
	MaxStdoutBytes   int
	MaxStderrBytes   int
	MaxRawEventBytes int
	SocketWait       time.Duration
	PollInterval     time.Duration
	WarmSessionTTL   time.Duration
	MaxWarmSessions  int
	Now              func() time.Time
}

type Adapter struct {
	binary        string
	binarySHA256  string
	logger        *slog.Logger
	stdoutLimit   int
	stderrLimit   int
	rawEventLimit int64
	socketWait    time.Duration
	pollInterval  time.Duration
	now           func() time.Time
	mu            sync.Mutex
	runs          map[string]*agentRun
	sessions      map[string]*sessionHost
	warmTTL       time.Duration
	maxSessions   int
}

func NewAdapter(options AdapterOptions) (*Adapter, error) {
	if options.AvenorBinary == "" {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "Avenor binary is required"}
	}
	binary, err := filepath.Abs(options.AvenorBinary)
	if err != nil {
		return nil, err
	}
	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "resolve Avenor binary", Err: err}
	}
	info, err := os.Stat(binary)
	if err != nil {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "stat Avenor binary", Err: err}
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "Avenor binary is not an executable regular file"}
	}
	digest, err := hashFile(binary)
	if err != nil {
		return nil, err
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	if options.MaxStdoutBytes <= 0 {
		options.MaxStdoutBytes = 5 << 20
	}
	if options.MaxStderrBytes <= 0 {
		options.MaxStderrBytes = 5 << 20
	}
	if options.MaxRawEventBytes <= 0 {
		options.MaxRawEventBytes = defaultRawEventLimit
	}
	if options.SocketWait <= 0 {
		options.SocketWait = 5 * time.Second
	}
	if options.PollInterval <= 0 {
		options.PollInterval = 100 * time.Millisecond
	}
	if options.Now == nil {
		options.Now = func() time.Time { return time.Now().UTC() }
	}
	if options.WarmSessionTTL <= 0 {
		options.WarmSessionTTL = 10 * time.Minute
	}
	if options.MaxWarmSessions <= 0 {
		options.MaxWarmSessions = 8
	}
	adapter := &Adapter{binary: binary, binarySHA256: digest, logger: options.Logger, stdoutLimit: options.MaxStdoutBytes, stderrLimit: options.MaxStderrBytes, rawEventLimit: int64(options.MaxRawEventBytes), socketWait: options.SocketWait, pollInterval: options.PollInterval, now: options.Now, runs: make(map[string]*agentRun), sessions: make(map[string]*sessionHost), warmTTL: options.WarmSessionTTL, maxSessions: options.MaxWarmSessions}
	go adapter.reapSessions()
	return adapter, nil
}

// reapSessions tears down warm sessions idle beyond the retention TTL. Busy
// sessions keep running; their turn finishes first.
func (a *Adapter) reapSessions() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		a.mu.Lock()
		var expired []*sessionHost
		for _, host := range a.sessions {
			if host.idle() && a.now().Sub(host.lastUsed) > a.warmTTL {
				expired = append(expired, host)
			}
		}
		a.mu.Unlock()
		for _, host := range expired {
			host.teardown()
		}
	}
}

func (a *Adapter) lookupSession(conversationID string) *sessionHost {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[conversationID]
}

func (a *Adapter) registerSession(host *sessionHost) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if existing, ok := a.sessions[host.conversationID]; ok && existing != host {
		// A superseded session for the same conversation is not promptable.
		go existing.teardown()
	}
	for len(a.sessions) >= a.maxSessions {
		var oldest *sessionHost
		for _, candidate := range a.sessions {
			if oldest == nil || candidate.lastUsed.Before(oldest.lastUsed) {
				oldest = candidate
			}
		}
		if oldest == nil {
			break
		}
		delete(a.sessions, oldest.conversationID)
		go oldest.teardown()
	}
	a.sessions[host.conversationID] = host
	host.lastUsed = a.now()
}

func (a *Adapter) removeSession(conversationID string, host *sessionHost) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions[conversationID] == host {
		delete(a.sessions, conversationID)
	}
}

// launchWarm continues the conversation's parked session with a follow-up
// prompt. On failure the session is torn down and the cold spawn path resumes
// the same backend session.
func (a *Adapter) launchWarm(ctx context.Context, request derbyruntime.LaunchRequest, host *sessionHost) (derbyruntime.Run, string, error) {
	run := newAgentRun(a, request, derbyruntime.ProcessOwnership{}, host)
	if !host.bind(run.pump) {
		return nil, "", fmt.Errorf("warm session is busy")
	}
	if err := host.prompt(ctx, request.Prompt); err != nil {
		host.unbind()
		resumeID := host.sessionID
		host.teardown()
		return nil, resumeID, err
	}
	if host.sessionID != "" {
		run.events <- derbyruntime.Event{Kind: derbyruntime.EventSessionStarted, SessionID: host.sessionID}
	}
	a.mu.Lock()
	a.runs[request.JobID] = run
	a.mu.Unlock()
	go run.pumpEvents()
	go run.monitor()
	return run, "", nil
}

func (a *Adapter) ValidateConfig(config runconfig.ResolvedRunConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	if config.PermissionMode == "approval_required" {
		return derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeBackendUnavailable, Message: "permission relay has not been verified; refusing approval-required run"}
	}
	if config.ReasoningLevel != nil {
		return derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeCapabilityStale, Message: "installed Avenor does not expose a verified reasoning-level control"}
	}
	if config.AgentProfile != nil {
		return derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeProfileUnavailable, Message: "Avenor agent-profile mapping is unavailable"}
	}
	if config.Model != nil && *config.Model != "runtime-default" {
		return derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeModelUnsupported, Message: "installed Avenor model override is not verified"}
	}
	return nil
}

func (a *Adapter) Launch(ctx context.Context, request derbyruntime.LaunchRequest, persist derbyruntime.PersistOwnership) (derbyruntime.Run, error) {
	if persist == nil {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "ownership persistence callback is required"}
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	currentDigest, err := hashFile(a.binary)
	if err != nil || currentDigest != a.binarySHA256 {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeCapabilityStale, Message: "Avenor executable identity changed", Err: err}
	}
	if err := a.ValidateConfig(request.ResolvedConfig); err != nil {
		return nil, err
	}
	if len(request.AttachmentPaths) != 0 {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeBackendUnavailable, Message: "runtime attachment relay is not enabled"}
	}
	if host := a.lookupSession(request.ConversationID); host != nil {
		run, resumeID, warmErr := a.launchWarm(ctx, request, host)
		if warmErr == nil {
			return run, nil
		}
		if resumeID != "" {
			request.ResumeSessionID = resumeID
		}
	}
	nonce, err := randomNonce()
	if err != nil {
		return nil, err
	}
	request.ControlSocket = filepath.Join(filepath.Dir(request.ControlSocket), strings.TrimPrefix(nonce, "nonce_")+".sock")
	if len(request.ControlSocket) > 100 {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeSocketUnavailable, Message: "control socket path is too long for portable UNIX sockets"}
	}
	if err := prepareRuntimePaths(request); err != nil {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "prepare runtime paths", Err: err}
	}
	eventPipe, err := createEventPipe(request.EventPath)
	if err != nil {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "create private Avenor event pipe", Err: err}
	}
	cleanupEventPipe := func() { _ = eventPipe.Close(); _ = os.Remove(request.EventPath) }
	args := supervisorArguments(request.ControlSocket)
	cmd := exec.Command(a.binary, args...)
	cmd.Env = platform.SubprocessEnvironment(os.Environ())
	configureProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanupEventPipe()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cleanupEventPipe()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cleanupEventPipe()
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "start Avenor stable", Err: err}
	}
	processDone := make(chan error, 1)
	go func() { processDone <- cmd.Wait(); close(processDone) }()
	drains := make(chan error, 2)
	go discardDrain(stdout, int64(a.stdoutLimit), drains)
	go discardDrain(stderr, int64(a.stderrLimit), drains)
	cleanupFailed := func(client *rpcClient) {
		if client != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.Call(shutdownCtx, "shutdown", nil, &struct {
				ShuttingDown bool `json:"shutting_down"`
			}{})
			cancel()
			_ = client.Close()
		}
		terminateProcessGroup(cmd.Process.Pid)
		select {
		case <-processDone:
		case <-time.After(time.Second):
			_ = killProcessGroup(cmd.Process.Pid)
			select {
			case <-processDone:
			case <-time.After(2 * time.Second):
			}
		}
		for range 2 {
			select {
			case <-drains:
			case <-time.After(time.Second):
			}
		}
		cleanupEventPipe()
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, a.socketWait)
	err = waitForSocket(waitCtx, request.ControlSocket)
	cancelWait()
	if err != nil {
		cleanupFailed(nil)
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeSocketUnavailable, Message: "Avenor control socket did not become ready", Err: err}
	}
	connectCtx, cancelConnect := context.WithTimeout(ctx, a.socketWait)
	client, err := newRPCClient(connectCtx, request.ControlSocket)
	cancelConnect()
	if err != nil {
		cleanupFailed(nil)
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeSocketUnavailable, Message: "connect Avenor control socket", Err: err}
	}
	var status supervisorStatus
	callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
	err = client.Call(callCtx, "status", nil, &status)
	callCancel()
	if err != nil || status.RunID == "" {
		cleanupFailed(client)
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeSocketUnavailable, Message: "verify Avenor control handshake", Err: err}
	}
	startedAt := a.now().Format(time.RFC3339)
	ownership := derbyruntime.ProcessOwnership{SchemaVersion: derbyruntime.OwnershipSchemaVersion, JobID: request.JobID, ConversationID: request.ConversationID, BackendKind: request.ResolvedConfig.BackendKind, RunNonce: nonce, PID: cmd.Process.Pid, PGID: cmd.Process.Pid, Executable: a.binary, ExecutableSHA256: a.binarySHA256, CommandSHA256: derbyruntime.HashCommand(a.binary, args), StartedAt: startedAt, ControlSocket: request.ControlSocket, SupervisorRunID: status.RunID, HandshakeAt: a.now().Format(time.RFC3339)}
	if err := persist(ownership); err != nil {
		cleanupFailed(client)
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "persist Avenor ownership before spawn", Err: err}
	}
	params, err := spawnParameters(request)
	if err != nil {
		cleanupFailed(client)
		return nil, err
	}
	var spawn spawnResult
	callCtx, callCancel = context.WithTimeout(ctx, 5*time.Second)
	err = client.Call(callCtx, "spawn", params, &spawn)
	callCancel()
	if err != nil || spawn.RuntimeID == "" || len(spawn.RuntimeID) > 128 {
		cleanupFailed(client)
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "spawn Avenor runtime", Err: err}
	}
	if len(spawn.SessionID) > 256 {
		cleanupFailed(client)
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "Avenor returned an invalid session identity"}
	}
	host := newSessionHost(a, request.ConversationID, cmd, client, eventPipe, request.EventPath, processDone, drains, request.ResolvedConfig.Model)
	host.runtimeID = spawn.RuntimeID
	host.sessionID = spawn.SessionID
	run := newAgentRun(a, request, ownership, host)
	if !host.bind(run.pump) {
		host.teardown()
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeLaunchFailed, Message: "bind session event stream"}
	}
	if spawn.SessionID != "" {
		run.events <- derbyruntime.Event{Kind: derbyruntime.EventSessionStarted, SessionID: spawn.SessionID}
	}
	a.registerSession(host)
	a.mu.Lock()
	a.runs[request.JobID] = run
	a.mu.Unlock()
	go host.serve()
	go host.watch()
	go run.pumpEvents()
	go run.monitor()
	return run, nil
}

func spawnParameters(request derbyruntime.LaunchRequest) (map[string]any, error) {
	params := map[string]any{"backend": string(request.ResolvedConfig.BackendKind), "prompt": request.Prompt, "on_event": request.EventPath, "timeout": request.ResolvedConfig.TimeoutSeconds, "label": request.JobID}
	if request.ResolvedConfig.BackendKind == "pi" {
		params["dir"] = request.WorkingDirectory
	} else {
		params["server_url"] = request.ServerURL
	}
	if request.ResumeSessionID != "" {
		params["resume"] = request.ResumeSessionID
	}
	if request.ResolvedConfig.Model != nil && *request.ResolvedConfig.Model != "runtime-default" {
		params["model"] = *request.ResolvedConfig.Model
	}
	if request.ResolvedConfig.AgentProfile != nil {
		return nil, derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeProfileUnavailable, Message: "Avenor agent-profile mapping is unavailable"}
	}
	return params, nil
}

func (a *Adapter) Reconcile(ctx context.Context, ownership derbyruntime.ProcessOwnership) (derbyruntime.ReconcileResult, error) {
	if err := ownership.Validate(); err != nil {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, err
	}
	if ownership.Executable != a.binary || ownership.ExecutableSHA256 != a.binarySHA256 || ownership.CommandSHA256 != derbyruntime.HashCommand(a.binary, supervisorArguments(ownership.ControlSocket)) {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, nil
	}
	if !processExists(ownership.PID) {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileGone}, nil
	}
	if !verifyLiveExecutable(ownership.PID, ownership.Executable) || !processGroupMatches(ownership.PID, ownership.PGID) {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	client, err := newRPCClient(callCtx, ownership.ControlSocket)
	cancel()
	if err != nil {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, nil
	}
	defer client.Close()
	var status supervisorStatus
	callCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
	err = client.Call(callCtx, "status", nil, &status)
	cancel()
	if err != nil || status.RunID != ownership.SupervisorRunID {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, nil
	}
	var result struct {
		ShuttingDown bool `json:"shutting_down"`
	}
	callCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
	err = client.Call(callCtx, "shutdown", nil, &result)
	cancel()
	if err != nil {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, err
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	exited := waitForProcessExit(waitCtx, ownership.PID)
	waitCancel()
	if exited {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileTerminated}, nil
	}
	if !verifyLiveExecutable(ownership.PID, ownership.Executable) || !processGroupMatches(ownership.PID, ownership.PGID) {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, nil
	}
	if err := terminateProcessGroup(ownership.PGID); err != nil {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, err
	}
	waitCtx, waitCancel = context.WithTimeout(ctx, time.Second)
	exited = waitForProcessExit(waitCtx, ownership.PID)
	waitCancel()
	if exited {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileTerminated}, nil
	}
	if !verifyLiveExecutable(ownership.PID, ownership.Executable) || !processGroupMatches(ownership.PID, ownership.PGID) {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, nil
	}
	if err := killProcessGroup(ownership.PGID); err != nil {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, err
	}
	waitCtx, waitCancel = context.WithTimeout(ctx, time.Second)
	exited = waitForProcessExit(waitCtx, ownership.PID)
	waitCancel()
	if !exited {
		return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileUnverified}, fmt.Errorf("verified Avenor process survived SIGKILL")
	}
	return derbyruntime.ReconcileResult{State: derbyruntime.ReconcileTerminated}, nil
}

func supervisorArguments(controlSocket string) []string {
	return []string{"stable", "--control-socket", controlSocket, "--max-runtimes", "1", "--idle-timeout", "2s", "--shutdown-timeout", "2s"}
}

func waitForProcessExit(ctx context.Context, pid int) bool {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for processExists(pid) {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return true
}

func (a *Adapter) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	runs := make([]*agentRun, 0, len(a.runs))
	for _, run := range a.runs {
		runs = append(runs, run)
	}
	a.mu.Unlock()
	var first error
	for _, run := range runs {
		if err := run.Cancel(ctx, time.Second); err != nil && first == nil {
			first = err
		}
	}
	a.mu.Lock()
	hosts := make([]*sessionHost, 0, len(a.sessions))
	for _, host := range a.sessions {
		hosts = append(hosts, host)
	}
	a.mu.Unlock()
	for _, host := range hosts {
		host.teardown()
	}
	return first
}

func prepareRuntimePaths(request derbyruntime.LaunchRequest) error {
	for _, path := range []string{request.EventPath, request.ControlSocket} {
		parent := filepath.Dir(path)
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
		info, err := os.Lstat(parent)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !platform.OwnedByCurrentUser(info) {
			return fmt.Errorf("runtime directory is unsafe")
		}
		if err := os.Chmod(parent, 0o700); err != nil {
			return err
		}
	}
	for _, path := range []string{request.ControlSocket, request.EventPath} {
		if info, err := os.Lstat(path); err == nil {
			return fmt.Errorf("runtime path already exists (%s)", info.Mode())
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
func openPrivateExclusive(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}
func discardDrain(reader io.ReadCloser, _ int64, done chan<- error) {
	defer reader.Close()
	buffer := make([]byte, 32*1024)
	_, err := io.CopyBuffer(io.Discard, reader, buffer)
	done <- err
}

func boundedDrain(reader io.ReadCloser, file *os.File, limit int64, done chan<- error) {
	defer reader.Close()
	defer file.Close()
	buffer := make([]byte, 32*1024)
	var written int64
	var result error
	for {
		n, err := reader.Read(buffer)
		if n > 0 && written < limit {
			keep := int64(n)
			if keep > limit-written {
				keep = limit - written
			}
			if _, writeErr := file.Write(buffer[:keep]); writeErr != nil && result == nil {
				result = writeErr
			}
			written += keep
		}
		if err != nil {
			if err != io.EOF && result == nil {
				result = err
			}
			break
		}
	}
	if syncErr := file.Sync(); syncErr != nil && result == nil {
		result = syncErr
	}
	done <- result
}
func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func randomNonce() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "nonce_" + hex.EncodeToString(value), nil
}
func waitForSocket(ctx context.Context, path string) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if info, err := os.Lstat(path); err == nil {
			if info.Mode()&os.ModeSocket == 0 || !platform.OwnedByCurrentUser(info) {
				return fmt.Errorf("control path is not an owner-managed socket")
			}
			connection, err := net.DialTimeout("unix", path, 100*time.Millisecond)
			if err == nil {
				connection.Close()
				return nil
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type supervisorStatus struct {
	RunID string `json:"run_id"`
}
type spawnResult struct {
	RuntimeID string `json:"runtime_id"`
	SessionID string `json:"session_id"`
}
type listedRuntime struct {
	RuntimeID string `json:"runtime_id"`
	Status    string `json:"status"`
	ExitCode  int    `json:"exit_code"`
}

var _ derbyruntime.AgentRuntime = (*Adapter)(nil)
