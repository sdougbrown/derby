package lifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const instanceCatalogSchema = "derby.opencode-instances.v1"

type ProjectBinding struct {
	ProjectID string
	RootPath  string
	RootHash  string
}

func (b ProjectBinding) Validate() error {
	if err := domain.ValidateProjectID("project_id", b.ProjectID); err != nil {
		return err
	}
	if err := domain.ValidateAbsolutePath("root_path", b.RootPath); err != nil {
		return err
	}
	return domain.ValidateHex64("root_hash", b.RootHash)
}

type InstanceManagerOptions struct {
	StateRoot      string
	OpenCodeBinary string
	MaxInstances   int
	IdleTimeout    time.Duration
	VerifyTimeout  time.Duration
	MaxStdoutBytes int
	MaxStderrBytes int
	Now            func() time.Time
}

type InstanceRecord struct {
	InstanceID       string `json:"instance_id"`
	ProjectID        string `json:"project_id"`
	ProjectRoot      string `json:"project_root"`
	ProjectRootHash  string `json:"project_root_hash"`
	ServerURL        string `json:"server_url"`
	PID              int    `json:"pid"`
	PGID             int    `json:"pgid"`
	Executable       string `json:"executable"`
	ExecutableSHA256 string `json:"executable_sha256"`
	CommandSHA256    string `json:"command_sha256"`
	StartedAt        string `json:"started_at"`
	LastVerifiedAt   string `json:"last_verified_at"`
	LastUsedAt       string `json:"last_used_at"`
	State            string `json:"state"`
}

func (r InstanceRecord) Validate() error {
	if err := domain.ValidatePrefixedID("instance_id", r.InstanceID, "bki"); err != nil {
		return err
	}
	if err := domain.ValidateProjectID("project_id", r.ProjectID); err != nil {
		return err
	}
	if err := domain.ValidateAbsolutePath("project_root", r.ProjectRoot); err != nil {
		return err
	}
	if err := domain.ValidateHex64("project_root_hash", r.ProjectRootHash); err != nil {
		return err
	}
	if err := domain.ValidateLoopbackURL("server_url", r.ServerURL); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("pid", r.PID); err != nil {
		return err
	}
	if err := domain.ValidatePositiveInt("pgid", r.PGID); err != nil {
		return err
	}
	if err := domain.ValidateAbsolutePath("executable", r.Executable); err != nil {
		return err
	}
	if err := domain.ValidateHex64("executable_sha256", r.ExecutableSHA256); err != nil {
		return err
	}
	if err := domain.ValidateHex64("command_sha256", r.CommandSHA256); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("started_at", r.StartedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("last_verified_at", r.LastVerifiedAt); err != nil {
		return err
	}
	if err := domain.ValidateTimestamp("last_used_at", r.LastUsedAt); err != nil {
		return err
	}
	switch r.State {
	case "starting", "healthy", "stopped", "recovered":
		return nil
	default:
		return domain.ValidationError{Field: "state", Code: "invalid_enum", Message: r.State}
	}
}

type instanceCatalog struct {
	SchemaVersion string           `json:"schema_version"`
	Instances     []InstanceRecord `json:"instances"`
}

type managedProcess struct {
	command     *exec.Cmd
	done        chan error
	stdoutDone  chan error
	stderrDone  chan error
	projectRoot os.FileInfo
	leases      int
}
type InstanceManager struct {
	stateRoot, binary, binaryHash string
	maxInstances                  int
	idleTimeout, verifyTimeout    time.Duration
	stdoutLimit, stderrLimit      int64
	now                           func() time.Time
	client                        *http.Client
	mu                            sync.Mutex
	records                       map[string]InstanceRecord
	processes                     map[string]*managedProcess
	creating                      map[string]chan struct{}
	creatingProjects              map[string]chan struct{}
	stopping                      map[string]chan struct{}
}

type Lease struct {
	Record  InstanceRecord
	once    sync.Once
	release func()
}

func (l *Lease) Release() {
	if l != nil && l.release != nil {
		l.once.Do(l.release)
	}
}

func NewInstanceManager(options InstanceManagerOptions) (*InstanceManager, error) {
	if err := domain.ValidateAbsolutePath("state_root", options.StateRoot); err != nil {
		return nil, err
	}
	rootInfo, err := os.Lstat(options.StateRoot)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("state root is unsafe")
	}
	if options.OpenCodeBinary == "" {
		return nil, fmt.Errorf("opencode binary is required")
	}
	binary, err := filepath.Abs(options.OpenCodeBinary)
	if err != nil {
		return nil, err
	}
	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(binary)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return nil, fmt.Errorf("opencode binary is not executable")
	}
	digest, err := digestFile(binary)
	if err != nil {
		return nil, err
	}
	if options.MaxInstances <= 0 {
		options.MaxInstances = 4
	}
	if options.IdleTimeout <= 0 {
		options.IdleTimeout = 30 * time.Minute
	}
	if options.VerifyTimeout <= 0 {
		options.VerifyTimeout = 5 * time.Second
	}
	if options.MaxStdoutBytes <= 0 {
		options.MaxStdoutBytes = 5 << 20
	}
	if options.MaxStderrBytes <= 0 {
		options.MaxStderrBytes = 5 << 20
	}
	if options.Now == nil {
		options.Now = func() time.Time { return time.Now().UTC() }
	}
	path := filepath.Join(options.StateRoot, "events")
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("managed events directory is unsafe")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	manager := &InstanceManager{stateRoot: options.StateRoot, binary: binary, binaryHash: digest, maxInstances: options.MaxInstances, idleTimeout: options.IdleTimeout, verifyTimeout: options.VerifyTimeout, stdoutLimit: int64(options.MaxStdoutBytes), stderrLimit: int64(options.MaxStderrBytes), now: options.Now, client: &http.Client{Timeout: time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, records: make(map[string]InstanceRecord), processes: make(map[string]*managedProcess), creating: make(map[string]chan struct{}), creatingProjects: make(map[string]chan struct{}), stopping: make(map[string]chan struct{})}
	if err := manager.loadCatalog(); err != nil {
		return nil, err
	}
	return manager, nil
}

func (m *InstanceManager) catalogPath() string {
	return filepath.Join(m.stateRoot, "events", "opencode-instances.json")
}
func (m *InstanceManager) loadCatalog() error {
	if info, err := os.Lstat(m.catalogPath()); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("managed OpenCode catalog is a symlink")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	catalog, err := store.ReadJSON[instanceCatalog](m.catalogPath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read managed OpenCode catalog: %w", err)
	}
	if catalog.SchemaVersion != instanceCatalogSchema {
		return fmt.Errorf("unsupported managed OpenCode catalog schema %q", catalog.SchemaVersion)
	}
	seenProject := map[string]bool{}
	for _, record := range catalog.Instances {
		if err := record.Validate(); err != nil {
			return err
		}
		if _, exists := m.records[record.InstanceID]; exists || seenProject[record.ProjectID] {
			return fmt.Errorf("duplicate managed OpenCode identity")
		}
		record.State = "recovered"
		m.records[record.InstanceID] = record
		seenProject[record.ProjectID] = true
	}
	return m.saveCatalogLocked()
}
func (m *InstanceManager) saveCatalogLocked() error {
	records := make([]InstanceRecord, 0, len(m.records))
	for _, record := range m.records {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].InstanceID < records[j].InstanceID })
	return store.WriteJSONAtomic(m.catalogPath(), instanceCatalog{SchemaVersion: instanceCatalogSchema, Instances: records})
}

func (m *InstanceManager) Ensure(ctx context.Context, instanceID string, binding ProjectBinding) (*Lease, error) {
	if err := domain.ValidatePrefixedID("instance_id", instanceID, "bki"); err != nil {
		return nil, err
	}
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	canonical, err := canonicalProjectRoot(binding.RootPath)
	if err != nil {
		return nil, err
	}
ensureLoop:
	for {
		m.mu.Lock()
		if wait, ok := m.creating[instanceID]; ok {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		if wait, ok := m.stopping[instanceID]; ok {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		if wait, ok := m.creatingProjects[binding.ProjectID]; ok {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		if existing, ok := m.records[instanceID]; ok {
			if existing.ProjectID != binding.ProjectID || existing.ProjectRootHash != binding.RootHash || existing.ProjectRoot != canonical {
				m.mu.Unlock()
				return nil, fmt.Errorf("project-instance mismatch")
			}
			if existing.State == "recovered" {
				if processExists(existing.PID) {
					m.mu.Unlock()
					return nil, fmt.Errorf("recovered managed instance still has a live unverified process")
				}
				delete(m.records, instanceID)
				if err := m.saveCatalogLocked(); err != nil {
					m.records[instanceID] = existing
					m.mu.Unlock()
					return nil, err
				}
			}
		}
		for otherID, other := range m.records {
			if otherID == instanceID || other.ProjectID != binding.ProjectID {
				continue
			}
			if wait, ok := m.creating[otherID]; ok {
				m.mu.Unlock()
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-wait:
					continue ensureLoop
				}
			}
			if m.processes[otherID] != nil || (other.State == "recovered" && processExists(other.PID)) {
				m.mu.Unlock()
				return nil, fmt.Errorf("project already has a different live or unverified managed instance")
			}
			delete(m.records, otherID)
			if err := m.saveCatalogLocked(); err != nil {
				m.records[otherID] = other
				m.mu.Unlock()
				return nil, err
			}
		}
		if record, ok := m.records[instanceID]; ok && record.State == "healthy" {
			process := m.processes[instanceID]
			if process == nil {
				m.mu.Unlock()
				return nil, fmt.Errorf("managed instance has no in-process ownership")
			}
			if managedProcessExited(process) {
				m.mu.Unlock()
				_ = m.Shutdown(context.Background(), instanceID)
				continue
			}
			currentRoot, rootErr := os.Stat(canonical)
			if rootErr != nil || process.projectRoot == nil || !os.SameFile(process.projectRoot, currentRoot) {
				m.mu.Unlock()
				_ = m.Shutdown(context.Background(), instanceID)
				return nil, fmt.Errorf("managed instance project root identity changed")
			}
			if record.ProjectID != binding.ProjectID || record.ProjectRootHash != binding.RootHash || record.ProjectRoot != canonical {
				m.mu.Unlock()
				return nil, fmt.Errorf("project-instance mismatch")
			}
			m.mu.Unlock()
			if err := m.verifyHealth(ctx, record.ServerURL); err != nil {
				_ = m.Shutdown(context.Background(), instanceID)
				continue
			}
			m.mu.Lock()
			original, stillPresent := m.records[instanceID]
			if !stillPresent || m.processes[instanceID] != process {
				m.mu.Unlock()
				continue
			}
			record = original
			record.LastVerifiedAt = m.timestamp()
			record.LastUsedAt = m.timestamp()
			m.records[instanceID] = record
			process.leases++
			err = m.saveCatalogLocked()
			if err != nil {
				process.leases--
				m.records[instanceID] = original
			}
			m.mu.Unlock()
			if err != nil {
				return nil, err
			}
			return m.lease(instanceID, record), nil
		}
		active := len(m.processes) + len(m.creating)
		if active >= m.maxInstances {
			m.mu.Unlock()
			return nil, fmt.Errorf("managed OpenCode instance limit reached")
		}
		wait := make(chan struct{})
		m.creating[instanceID] = wait
		m.creatingProjects[binding.ProjectID] = wait
		m.mu.Unlock()
		lease, launchErr := m.launch(ctx, instanceID, binding, canonical)
		m.mu.Lock()
		delete(m.creating, instanceID)
		delete(m.creatingProjects, binding.ProjectID)
		close(wait)
		m.mu.Unlock()
		return lease, launchErr
	}
}

func (m *InstanceManager) launch(ctx context.Context, instanceID string, binding ProjectBinding, canonical string) (*Lease, error) {
	rootIdentity, err := os.Stat(canonical)
	if err != nil {
		return nil, err
	}
	currentDigest, err := digestFile(m.binary)
	if err != nil || currentDigest != m.binaryHash {
		return nil, fmt.Errorf("opencode executable identity changed")
	}
	port, err := allocatePort()
	if err != nil {
		return nil, err
	}
	serverURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	args := []string{"serve", "--pure", "--hostname", "127.0.0.1", "--port", fmt.Sprintf("%d", port)}
	command := exec.Command(m.binary, args...)
	command.Dir = canonical
	command.Env = platform.SubprocessEnvironment(os.Environ())
	configureProcessGroup(command)
	logDir := filepath.Join(m.stateRoot, "log", "opencode")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(logDir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("OpenCode log directory is unsafe")
	}
	logPrefix := fmt.Sprintf("%s.%d", instanceID, port)
	stdoutFile, err := os.OpenFile(filepath.Join(logDir, logPrefix+".stdout.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	stderrFile, err := os.OpenFile(filepath.Join(logDir, logPrefix+".stderr.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		stdoutFile.Close()
		return nil, err
	}
	// Wait copies the output to these writers and returns only after the copies
	// finish; WaitDelay bounds that if an escaped descendant keeps a pipe open.
	stdout := &boundedLog{file: stdoutFile, limit: m.stdoutLimit}
	stderr := &boundedLog{file: stderrFile, limit: m.stderrLimit}
	command.Stdout = stdout
	command.Stderr = stderr
	command.WaitDelay = outputDrainDelay
	if err := command.Start(); err != nil {
		stdoutFile.Close()
		stderrFile.Close()
		return nil, err
	}
	process := &managedProcess{command: command, done: make(chan error, 1), stdoutDone: make(chan error, 1), stderrDone: make(chan error, 1), projectRoot: rootIdentity, leases: 1}
	go func() {
		waitErr := command.Wait()
		process.stdoutDone <- stdout.finish()
		close(process.stdoutDone)
		process.stderrDone <- stderr.finish()
		close(process.stderrDone)
		process.done <- waitErr
		close(process.done)
	}()
	now := m.timestamp()
	record := InstanceRecord{InstanceID: instanceID, ProjectID: binding.ProjectID, ProjectRoot: canonical, ProjectRootHash: binding.RootHash, ServerURL: serverURL, PID: command.Process.Pid, PGID: command.Process.Pid, Executable: m.binary, ExecutableSHA256: m.binaryHash, CommandSHA256: hashCommand(m.binary, args), StartedAt: now, LastVerifiedAt: now, LastUsedAt: now, State: "starting"}
	m.mu.Lock()
	m.records[instanceID] = record
	if err := m.saveCatalogLocked(); err != nil {
		m.mu.Unlock()
		return nil, m.failLaunch(record, process, err)
	}
	m.mu.Unlock()
	if err := m.waitForHealth(ctx, serverURL, process.done); err != nil {
		return nil, m.failLaunch(record, process, err)
	}
	select {
	case processErr := <-process.done:
		return nil, m.failLaunch(record, process, processExitError("opencode server exited after health check", processErr))
	case <-time.After(50 * time.Millisecond):
	}
	if err := m.verifyHealth(ctx, serverURL); err != nil {
		return nil, m.failLaunch(record, process, err)
	}
	select {
	case processErr := <-process.done:
		return nil, m.failLaunch(record, process, processExitError("opencode server exited after verification", processErr))
	default:
	}
	rootAfter, rootErr := os.Stat(canonical)
	if rootErr != nil || !os.SameFile(rootIdentity, rootAfter) {
		return nil, m.failLaunch(record, process, fmt.Errorf("project root identity changed during OpenCode launch"))
	}
	record.State = "healthy"
	record.LastVerifiedAt = m.timestamp()
	m.mu.Lock()
	m.records[instanceID] = record
	m.processes[instanceID] = process
	err = m.saveCatalogLocked()
	m.mu.Unlock()
	if err != nil {
		_ = m.Shutdown(context.Background(), instanceID)
		return nil, err
	}
	return m.lease(instanceID, record), nil
}
func (m *InstanceManager) failLaunch(record InstanceRecord, process *managedProcess, cause error) error {
	stopErr := m.stopProcess(process, time.Second)
	m.mu.Lock()
	if stopErr == nil {
		delete(m.records, record.InstanceID)
	} else {
		record.State = "recovered"
		m.records[record.InstanceID] = record
	}
	saveErr := m.saveCatalogLocked()
	m.mu.Unlock()
	return errors.Join(cause, stopErr, saveErr)
}
func processExitError(message string, err error) error {
	if err == nil {
		return errors.New(message)
	}
	return fmt.Errorf("%s: %w", message, err)
}
func (m *InstanceManager) lease(id string, record InstanceRecord) *Lease {
	return &Lease{Record: record, release: func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if process := m.processes[id]; process != nil && process.leases > 0 {
			process.leases--
		}
		if current, ok := m.records[id]; ok {
			current.LastUsedAt = m.timestamp()
			m.records[id] = current
			_ = m.saveCatalogLocked()
		}
	}}
}

func (m *InstanceManager) Verify(ctx context.Context, instanceID string) (InstanceRecord, error) {
	m.mu.Lock()
	record, ok := m.records[instanceID]
	process := m.processes[instanceID]
	m.mu.Unlock()
	if !ok || process == nil || record.State != "healthy" {
		return InstanceRecord{}, fmt.Errorf("managed instance is unavailable")
	}
	if managedProcessExited(process) {
		_ = m.Shutdown(context.Background(), instanceID)
		return InstanceRecord{}, fmt.Errorf("managed instance process exited")
	}
	currentRoot, rootErr := os.Stat(record.ProjectRoot)
	if rootErr != nil || process.projectRoot == nil || !os.SameFile(process.projectRoot, currentRoot) {
		_ = m.Shutdown(context.Background(), instanceID)
		return InstanceRecord{}, fmt.Errorf("managed instance project root identity changed")
	}
	if err := m.verifyHealth(ctx, record.ServerURL); err != nil {
		return InstanceRecord{}, err
	}
	m.mu.Lock()
	record = m.records[instanceID]
	record.LastVerifiedAt = m.timestamp()
	m.records[instanceID] = record
	err := m.saveCatalogLocked()
	m.mu.Unlock()
	return record, err
}
func (m *InstanceManager) Shutdown(ctx context.Context, instanceID string) error {
	for {
		m.mu.Lock()
		if wait, ok := m.stopping[instanceID]; ok {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-wait:
				continue
			}
		}
		process := m.processes[instanceID]
		if process == nil {
			m.mu.Unlock()
			return nil
		}
		wait := make(chan struct{})
		m.stopping[instanceID] = wait
		original := m.records[instanceID]
		stopping := original
		stopping.State = "stopped"
		m.records[instanceID] = stopping
		if err := m.saveCatalogLocked(); err != nil {
			m.records[instanceID] = original
			delete(m.stopping, instanceID)
			close(wait)
			m.mu.Unlock()
			return err
		}
		m.mu.Unlock()

		stopErr := m.stopProcess(process, time.Second)
		m.mu.Lock()
		if stopErr == nil {
			delete(m.processes, instanceID)
			delete(m.records, instanceID)
		} else {
			original.State = "recovered"
			m.records[instanceID] = original
		}
		saveErr := m.saveCatalogLocked()
		delete(m.stopping, instanceID)
		close(wait)
		m.mu.Unlock()
		return errors.Join(stopErr, saveErr, ctx.Err())
	}
}
func (m *InstanceManager) ShutdownAll(ctx context.Context) error {
	m.mu.Lock()
	ids := make([]string, 0, len(m.processes))
	for id := range m.processes {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		if err := m.Shutdown(ctx, id); err != nil {
			return err
		}
	}
	m.client.CloseIdleConnections()
	return nil
}
func (m *InstanceManager) PruneIdle(ctx context.Context) (int, error) {
	now := m.now()
	m.mu.Lock()
	ids := []string{}
	for id, record := range m.records {
		process := m.processes[id]
		if process == nil || process.leases != 0 {
			continue
		}
		last, err := time.Parse(time.RFC3339, record.LastUsedAt)
		if err != nil || now.Sub(last) >= m.idleTimeout {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		if err := m.Shutdown(ctx, id); err != nil {
			return len(ids), err
		}
	}
	return len(ids), nil
}
func (m *InstanceManager) List() []InstanceRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]InstanceRecord, 0, len(m.records))
	for _, record := range m.records {
		result = append(result, record)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].InstanceID < result[j].InstanceID })
	return result
}

func (m *InstanceManager) waitForHealth(ctx context.Context, url string, processDone <-chan error) error {
	deadline := time.NewTimer(m.verifyTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := m.verifyHealth(ctx, url); err == nil {
			return nil
		}
		select {
		case err := <-processDone:
			return fmt.Errorf("opencode server exited before health check: %w", err)
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("opencode health check timed out")
		case <-ticker.C:
		}
	}
}
func (m *InstanceManager) verifyHealth(ctx context.Context, url string) error {
	requestCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, url+"/global/health", nil)
	if err != nil {
		return err
	}
	response, err := m.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("health status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return err
	}
	var health struct {
		Healthy bool `json:"healthy"`
	}
	if json.Unmarshal(body, &health) != nil || !health.Healthy {
		return fmt.Errorf("unhealthy OpenCode response")
	}
	return nil
}
func managedProcessExited(process *managedProcess) bool {
	select {
	case <-process.done:
		return true
	default:
		return false
	}
}

func (m *InstanceManager) stopProcess(process *managedProcess, grace time.Duration) error {
	termErr := terminateProcessGroup(process.command.Process.Pid)
	reaped := false
	select {
	case <-process.done:
		reaped = true
	case <-time.After(grace):
		killErr := killProcessGroup(process.command.Process.Pid)
		termErr = errors.Join(termErr, killErr)
		select {
		case <-process.done:
			reaped = true
		case <-time.After(time.Second):
		}
	}
	var stdoutErr, stderrErr error
	select {
	case stdoutErr = <-process.stdoutDone:
	case <-time.After(time.Second):
		stdoutErr = fmt.Errorf("managed OpenCode stdout drain did not stop")
	}
	select {
	case stderrErr = <-process.stderrDone:
	case <-time.After(time.Second):
		stderrErr = fmt.Errorf("managed OpenCode stderr drain did not stop")
	}
	if !reaped {
		return errors.Join(termErr, stdoutErr, stderrErr, fmt.Errorf("managed OpenCode process was not reaped"))
	}
	return errors.Join(termErr, stdoutErr, stderrErr)
}
func (m *InstanceManager) timestamp() string { return m.now().UTC().Format(time.RFC3339) }
func canonicalProjectRoot(path string) (string, error) {
	original, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if original.Mode()&os.ModeSymlink != 0 || !original.IsDir() {
		return "", fmt.Errorf("project root is unsafe")
	}
	evaluated, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(evaluated)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project root is not a directory")
	}
	return filepath.Clean(absolute), nil
}
func allocatePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}
func digestFile(path string) (string, error) {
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
func hashCommand(binary string, args []string) string {
	value, _ := json.Marshal(append([]string{binary}, args...))
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// outputDrainDelay bounds how long Wait copies output after the process exits.
const outputDrainDelay = 2 * time.Second

// boundedLog keeps the first limit bytes of a process's output in file and
// discards the rest. os/exec calls Write from one goroutine per stream.
type boundedLog struct {
	file    *os.File
	limit   int64
	written int64
	err     error
}

func (l *boundedLog) Write(p []byte) (int, error) {
	if l.written < l.limit {
		keep := int64(len(p))
		if keep > l.limit-l.written {
			keep = l.limit - l.written
		}
		if _, err := l.file.Write(p[:keep]); err != nil && l.err == nil {
			l.err = err
		}
		l.written += keep
	}
	// Report the whole write as taken: truncation is the bound, not a failure
	// that should stop the copy and back-pressure the process.
	return len(p), nil
}

// finish syncs and closes the log after Wait has returned, and reports the
// first write or sync failure.
func (l *boundedLog) finish() error {
	result := l.err
	if err := l.file.Sync(); err != nil && result == nil {
		result = err
	}
	if err := l.file.Close(); err != nil && result == nil {
		result = err
	}
	return result
}
