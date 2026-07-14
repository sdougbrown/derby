package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	SnapshotManifestSchema = "derby.snapshot-manifest.v1"
	PermissionReportSchema = "derby.permission-repair-report.v1"
)

var (
	ErrAdmissionClosed    = fmt.Errorf("state coordinator is not admitting new work")
	ErrDrainTimeout       = fmt.Errorf("timed out waiting for active work to drain")
	ErrStateActive        = fmt.Errorf("state root is active")
	ErrSymlinkEncountered = fmt.Errorf("managed state contains a symlink")
	ErrHashMismatch       = fmt.Errorf("hash verification failed")
	ErrInvalidSnapshot    = fmt.Errorf("snapshot manifest is invalid")
	ErrQuiesceInProgress  = fmt.Errorf("state coordinator quiesce already in progress")
)

type ActivityKind string

const (
	ActivityJob             ActivityKind = "job"
	ActivityUploadPUT       ActivityKind = "upload_put"
	ActivityCatalogMutation ActivityKind = "catalog_mutation"
	ActivityDrain           ActivityKind = "drain"
	ActivityArtifactWriter  ActivityKind = "artifact_writer"
)

type ActivityLease struct {
	once    sync.Once
	release func()
}

func (l *ActivityLease) Close() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		if l.release != nil {
			l.release()
		}
	})
	return nil
}

type SnapshotDirectory struct {
	Path string `json:"path"`
}

type SnapshotFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type SnapshotManifest struct {
	SchemaVersion   string              `json:"schema_version"`
	DeploymentID    string              `json:"deployment_id"`
	ActivationEpoch int                 `json:"activation_epoch"`
	Directories     []SnapshotDirectory `json:"directories,omitempty"`
	Files           []SnapshotFile      `json:"files"`
}

type SnapshotOptions struct {
	StateRoot    string
	BackupRoot   string
	SnapshotRoot string
	Timeout      time.Duration
	Flush        func() error
	Coordinator  *StateCoordinator
}

type SnapshotResult struct {
	Root         string           `json:"root"`
	ManifestPath string           `json:"manifest_path"`
	Manifest     SnapshotManifest `json:"manifest"`
}

type RestoreOptions struct {
	SnapshotRoot string
	TargetRoot   string
	Timeout      time.Duration
	Coordinator  *StateCoordinator
}

type PermissionChange struct {
	Path        string `json:"path"`
	CurrentMode string `json:"current_mode"`
	WantedMode  string `json:"wanted_mode"`
}

type PermissionReport struct {
	SchemaVersion string             `json:"schema_version"`
	StateRoot     string             `json:"state_root"`
	Applied       bool               `json:"applied"`
	SnapshotRoot  string             `json:"snapshot_root,omitempty"`
	Changes       []PermissionChange `json:"changes"`
}

type PermissionRepairOptions struct {
	StateRoot    string
	BackupRoot   string
	SnapshotRoot string
	Timeout      time.Duration
	Coordinator  *StateCoordinator
}

type StateCoordinator struct {
	admissionMu sync.Mutex
	workMu      sync.Mutex
	catalogMu   sync.Mutex
	journalMu   sync.Mutex

	stateMu   sync.Mutex
	stateCond *sync.Cond
	admitting bool
	quiescing bool
	counts    activityCounts

	lockHook func(string)
}

type activityCounts struct {
	jobs             int
	uploadPUTs       int
	catalogMutations int
	drains           int
	artifactWriters  int
}

type managedEntry struct {
	absolute string
	relative string
	mode     fs.FileMode
	isDir    bool
	snapshot bool
}

type quiesceLease struct {
	coordinator *StateCoordinator
}

func NewStateCoordinator() *StateCoordinator {
	c := &StateCoordinator{admitting: true}
	c.stateCond = sync.NewCond(&c.stateMu)
	return c
}

func (c *StateCoordinator) Begin(kind ActivityKind) (*ActivityLease, error) {
	if c == nil {
		return &ActivityLease{}, nil
	}
	c.admissionMu.Lock()
	defer c.admissionMu.Unlock()
	if !c.admitting {
		return nil, ErrAdmissionClosed
	}
	c.stateMu.Lock()
	incrementActivity(&c.counts, kind)
	c.stateMu.Unlock()
	return &ActivityLease{release: func() {
		c.stateMu.Lock()
		decrementActivity(&c.counts, kind)
		c.stateCond.Broadcast()
		c.stateMu.Unlock()
	}}, nil
}

func (c *StateCoordinator) Admitting() bool {
	if c == nil {
		return true
	}
	c.admissionMu.Lock()
	defer c.admissionMu.Unlock()
	return c.admitting
}

func (m SnapshotManifest) Validate() error {
	if m.SchemaVersion != SnapshotManifestSchema {
		return fmt.Errorf("%w: schema_version %q", ErrInvalidSnapshot, m.SchemaVersion)
	}
	if strings.TrimSpace(m.DeploymentID) == "" {
		return fmt.Errorf("%w: deployment_id is required", ErrInvalidSnapshot)
	}
	if m.ActivationEpoch <= 0 {
		return fmt.Errorf("%w: activation_epoch must be positive", ErrInvalidSnapshot)
	}
	if !sort.SliceIsSorted(m.Directories, func(i, j int) bool { return m.Directories[i].Path < m.Directories[j].Path }) {
		return fmt.Errorf("%w: directories are not sorted", ErrInvalidSnapshot)
	}
	if !sort.SliceIsSorted(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path }) {
		return fmt.Errorf("%w: files are not sorted", ErrInvalidSnapshot)
	}
	directories := map[string]struct{}{}
	files := map[string]struct{}{}
	for _, dir := range m.Directories {
		if err := validateManifestPath(dir.Path); err != nil {
			return err
		}
		if _, ok := directories[dir.Path]; ok {
			return fmt.Errorf("%w: duplicate directory %q", ErrInvalidSnapshot, dir.Path)
		}
		if _, ok := files[dir.Path]; ok {
			return fmt.Errorf("%w: overlapping path %q", ErrInvalidSnapshot, dir.Path)
		}
		directories[dir.Path] = struct{}{}
		if filePath, ok := firstFileAncestor(dir.Path, files); ok {
			return fmt.Errorf("%w: overlapping paths %q and %q", ErrInvalidSnapshot, filePath, dir.Path)
		}
	}
	for _, file := range m.Files {
		if err := validateManifestPath(file.Path); err != nil {
			return err
		}
		if len(file.SHA256) != 64 {
			return fmt.Errorf("%w: file %q hash must be 64 hex chars", ErrInvalidSnapshot, file.Path)
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil {
			return fmt.Errorf("%w: file %q hash is invalid: %v", ErrInvalidSnapshot, file.Path, err)
		}
		if _, ok := files[file.Path]; ok {
			return fmt.Errorf("%w: duplicate file %q", ErrInvalidSnapshot, file.Path)
		}
		if _, ok := directories[file.Path]; ok {
			return fmt.Errorf("%w: overlapping path %q", ErrInvalidSnapshot, file.Path)
		}
		if other, ok := firstFileAncestor(file.Path, files); ok {
			return fmt.Errorf("%w: overlapping paths %q and %q", ErrInvalidSnapshot, other, file.Path)
		}
		files[file.Path] = struct{}{}
	}
	for dir := range directories {
		if other, ok := firstFileAncestor(dir, files); ok {
			return fmt.Errorf("%w: overlapping paths %q and %q", ErrInvalidSnapshot, other, dir)
		}
	}
	if _, ok := files["version.json"]; !ok {
		return fmt.Errorf("%w: version.json is required", ErrInvalidSnapshot)
	}
	return nil
}

func InspectPermissions(stateRoot string) (PermissionReport, error) {
	root := cleanPath(stateRoot)
	if err := rejectSymlinkComponents(root, "state root"); err != nil {
		return PermissionReport{}, err
	}
	entries, err := scanManagedState(root)
	if err != nil {
		return PermissionReport{}, err
	}
	report := PermissionReport{SchemaVersion: PermissionReportSchema, StateRoot: root, Changes: []PermissionChange{}}
	for _, entry := range entries {
		want := wantedMode(entry)
		got := entry.mode.Perm()
		if got == want {
			continue
		}
		report.Changes = append(report.Changes, PermissionChange{
			Path:        entry.absolute,
			CurrentMode: formatMode(got),
			WantedMode:  formatMode(want),
		})
	}
	return report, nil
}

func (r PermissionReport) HasChanges() bool {
	return len(r.Changes) > 0
}

func RepairPermissions(opts PermissionRepairOptions) (PermissionReport, error) {
	root := cleanPath(opts.StateRoot)
	report, err := InspectPermissions(root)
	if err != nil {
		return PermissionReport{}, err
	}
	if !report.HasChanges() {
		return report, nil
	}
	lock, err := AcquireStateRootLock(root)
	if err != nil {
		if errorsIsLockHeld(err) {
			return PermissionReport{}, ErrStateActive
		}
		return PermissionReport{}, err
	}
	defer lock.Close()
	result, err := snapshotStateLocked(opts.Coordinator, lock, SnapshotOptions{
		StateRoot:    root,
		BackupRoot:   opts.BackupRoot,
		SnapshotRoot: opts.SnapshotRoot,
		Timeout:      opts.Timeout,
	})
	if err != nil {
		return PermissionReport{}, err
	}
	entries, err := scanManagedState(root)
	if err != nil {
		return PermissionReport{}, err
	}
	if err := applyManagedModes(entries); err != nil {
		return PermissionReport{}, err
	}
	verified, err := InspectPermissions(root)
	if err != nil {
		return PermissionReport{}, err
	}
	if verified.HasChanges() {
		return PermissionReport{}, fmt.Errorf("permission repair did not converge")
	}
	verified.Applied = true
	verified.SnapshotRoot = result.Root
	return verified, nil
}

func SnapshotState(opts SnapshotOptions) (SnapshotResult, error) {
	root := cleanPath(opts.StateRoot)
	if err := rejectSymlinkComponents(root, "state root"); err != nil {
		return SnapshotResult{}, err
	}
	if strings.TrimSpace(opts.BackupRoot) != "" {
		if err := rejectSymlinkComponents(cleanPath(opts.BackupRoot), "backup root"); err != nil {
			return SnapshotResult{}, err
		}
	}
	if strings.TrimSpace(opts.SnapshotRoot) != "" {
		if err := rejectSymlinkComponents(cleanPath(opts.SnapshotRoot), "snapshot root"); err != nil {
			return SnapshotResult{}, err
		}
	}
	if err := ensureDirectoryOrAbsent(root, "state root"); err != nil {
		return SnapshotResult{}, err
	}
	lock, err := AcquireStateRootLock(root)
	if err != nil {
		if errorsIsLockHeld(err) {
			return SnapshotResult{}, ErrStateActive
		}
		return SnapshotResult{}, err
	}
	defer lock.Close()
	return snapshotStateLocked(opts.Coordinator, lock, opts)
}

func snapshotStateLocked(coordinator *StateCoordinator, lock *StateRootLock, opts SnapshotOptions) (SnapshotResult, error) {
	if lock == nil {
		return SnapshotResult{}, fmt.Errorf("state root lock is required")
	}
	root := cleanPath(opts.StateRoot)
	if root == "" {
		return SnapshotResult{}, fmt.Errorf("state root is required")
	}
	backupRoot := cleanPath(opts.BackupRoot)
	if strings.TrimSpace(opts.SnapshotRoot) == "" && backupRoot == "" {
		return SnapshotResult{}, fmt.Errorf("backup root is required")
	}
	lease, err := quiesceCoordinator(coordinator, opts.Timeout)
	if err != nil {
		return SnapshotResult{}, err
	}
	defer lease.Close()
	if opts.Flush != nil {
		if err := opts.Flush(); err != nil {
			return SnapshotResult{}, err
		}
	}
	entries, err := scanManagedState(root)
	if err != nil {
		return SnapshotResult{}, err
	}
	version, err := ReadJSON[VersionStore](filepath.Join(root, "version.json"))
	if err != nil {
		return SnapshotResult{}, err
	}
	if err := version.Validate(); err != nil {
		return SnapshotResult{}, err
	}
	if err := fsyncManagedState(entries); err != nil {
		return SnapshotResult{}, err
	}
	snapshotRoot, err := prepareSnapshotRoot(root, backupRoot, opts.SnapshotRoot)
	if err != nil {
		return SnapshotResult{}, err
	}
	directories := snapshotDirectories(entries)
	files := snapshotFiles(entries)
	for _, dir := range directories {
		if dir == "." {
			continue
		}
		if err := os.MkdirAll(filepath.Join(snapshotRoot, dir), 0o700); err != nil {
			return SnapshotResult{}, err
		}
	}
	manifest := SnapshotManifest{
		SchemaVersion:   SnapshotManifestSchema,
		DeploymentID:    version.DeploymentID,
		ActivationEpoch: version.ActivationEpoch,
		Directories:     make([]SnapshotDirectory, 0, len(directories)),
		Files:           make([]SnapshotFile, 0, len(files)),
	}
	for _, dir := range directories {
		if dir == "." {
			continue
		}
		manifest.Directories = append(manifest.Directories, SnapshotDirectory{Path: filepath.ToSlash(dir)})
	}
	for _, entry := range files {
		targetPath := filepath.Join(snapshotRoot, entry.relative)
		if err := copyRegularFileAtomic(entry.absolute, targetPath); err != nil {
			return SnapshotResult{}, err
		}
		hash, err := hashFile(targetPath)
		if err != nil {
			return SnapshotResult{}, err
		}
		manifest.Files = append(manifest.Files, SnapshotFile{Path: filepath.ToSlash(entry.relative), SHA256: hash})
	}
	sort.Slice(manifest.Directories, func(i, j int) bool { return manifest.Directories[i].Path < manifest.Directories[j].Path })
	sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
	manifestPath := filepath.Join(snapshotRoot, "manifest.json")
	if err := WriteJSONAtomic(manifestPath, manifest); err != nil {
		return SnapshotResult{}, err
	}
	verified, err := VerifySnapshot(snapshotRoot)
	if err != nil {
		return SnapshotResult{}, err
	}
	return SnapshotResult{Root: snapshotRoot, ManifestPath: manifestPath, Manifest: verified}, nil
}

func VerifySnapshot(snapshotRoot string) (SnapshotManifest, error) {
	root := cleanPath(snapshotRoot)
	if err := verifyPrivateDirectory(root, filepath.Base(root)); err != nil {
		return SnapshotManifest{}, err
	}
	manifestPath := filepath.Join(root, "manifest.json")
	manifest, err := ReadJSON[SnapshotManifest](manifestPath)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := manifest.Validate(); err != nil {
		return SnapshotManifest{}, err
	}
	if err := verifyPrivateRegularFile(manifestPath, "manifest.json"); err != nil {
		return SnapshotManifest{}, err
	}
	allowedDirs := map[string]struct{}{}
	allowedFiles := map[string]string{"manifest.json": ""}
	for _, dir := range manifest.Directories {
		path := filepath.Join(root, filepath.FromSlash(dir.Path))
		if err := verifyPrivateDirectory(path, dir.Path); err != nil {
			return SnapshotManifest{}, err
		}
		allowedDirs[dir.Path] = struct{}{}
	}
	for _, file := range manifest.Files {
		path := filepath.Join(root, filepath.FromSlash(file.Path))
		if err := verifyPrivateRegularFile(path, file.Path); err != nil {
			return SnapshotManifest{}, err
		}
		hash, err := hashFile(path)
		if err != nil {
			return SnapshotManifest{}, err
		}
		if hash != file.SHA256 {
			return SnapshotManifest{}, fmt.Errorf("%w: %s", ErrHashMismatch, file.Path)
		}
		allowedFiles[file.Path] = file.SHA256
	}
	if err := filepath.WalkDir(root, func(current string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == root {
			return nil
		}
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEncountered, current)
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			if _, ok := allowedDirs[rel]; ok {
				return nil
			}
			return fmt.Errorf("%w: extra directory %q", ErrInvalidSnapshot, rel)
		}
		if info.Mode().IsRegular() {
			if _, ok := allowedFiles[rel]; ok {
				return nil
			}
			return fmt.Errorf("%w: extra file %q", ErrInvalidSnapshot, rel)
		}
		return fmt.Errorf("%w: unsupported entry %q", ErrInvalidSnapshot, rel)
	}); err != nil {
		return SnapshotManifest{}, err
	}
	version, err := ReadJSON[VersionStore](filepath.Join(root, "version.json"))
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := version.Validate(); err != nil {
		return SnapshotManifest{}, err
	}
	if version.DeploymentID != manifest.DeploymentID || version.ActivationEpoch != manifest.ActivationEpoch {
		return SnapshotManifest{}, fmt.Errorf("%w: manifest deployment identity does not match version.json", ErrInvalidSnapshot)
	}
	return manifest, nil
}

func RestoreSnapshot(opts RestoreOptions) error {
	snapshotRoot := cleanPath(opts.SnapshotRoot)
	targetRoot := cleanPath(opts.TargetRoot)
	if snapshotRoot == "" || targetRoot == "" {
		return fmt.Errorf("snapshot_root and target_root are required")
	}
	if err := rejectSymlinkComponents(snapshotRoot, "snapshot root"); err != nil {
		return err
	}
	if err := rejectSymlinkComponents(targetRoot, "target root"); err != nil {
		return err
	}
	if samePath(snapshotRoot, targetRoot) || pathWithin(snapshotRoot, targetRoot) || pathWithin(targetRoot, snapshotRoot) {
		return fmt.Errorf("snapshot_root and target_root must not overlap")
	}
	sourceLock, err := acquireExistingStateRootLock(snapshotRoot)
	if err != nil {
		if errorsIsLockHeld(err) {
			return ErrStateActive
		}
		return err
	}
	if sourceLock != nil {
		defer sourceLock.Close()
	}
	manifest, err := VerifySnapshot(snapshotRoot)
	if err != nil {
		return err
	}
	if err := ensureDirectoryOrAbsent(targetRoot, "target root"); err != nil {
		return err
	}
	targetLock, err := AcquireStateRootLock(targetRoot)
	if err != nil {
		if errorsIsLockHeld(err) {
			return ErrStateActive
		}
		return err
	}
	defer targetLock.Close()
	if err := verifyPrivateDirectory(targetRoot, "target root"); err != nil {
		return err
	}
	if err := ensureRestoreTargetEmpty(targetRoot); err != nil {
		return err
	}
	lease, err := quiesceCoordinator(opts.Coordinator, opts.Timeout)
	if err != nil {
		return err
	}
	defer lease.Close()
	for _, dir := range manifest.Directories {
		if err := os.MkdirAll(filepath.Join(targetRoot, filepath.FromSlash(dir.Path)), 0o700); err != nil {
			return err
		}
	}
	for _, file := range manifest.Files {
		if err := copyRegularFileAtomic(filepath.Join(snapshotRoot, filepath.FromSlash(file.Path)), filepath.Join(targetRoot, filepath.FromSlash(file.Path))); err != nil {
			return err
		}
	}
	entries, err := scanManagedState(targetRoot)
	if err != nil {
		return err
	}
	if err := applyManagedModes(entries); err != nil {
		return err
	}
	for _, file := range manifest.Files {
		hash, err := hashFile(filepath.Join(targetRoot, filepath.FromSlash(file.Path)))
		if err != nil {
			return err
		}
		if hash != file.SHA256 {
			return fmt.Errorf("%w: restored %s", ErrHashMismatch, file.Path)
		}
	}
	return platform.SyncDir(targetRoot)
}

func quiesceCoordinator(c *StateCoordinator, timeout time.Duration) (*quiesceLease, error) {
	if c == nil {
		return &quiesceLease{}, nil
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	c.admissionMu.Lock()
	if c.quiescing {
		c.admissionMu.Unlock()
		return nil, ErrQuiesceInProgress
	}
	c.quiescing = true
	c.admitting = false
	c.admissionMu.Unlock()
	if err := c.waitForIdle(timeout); err != nil {
		c.admissionMu.Lock()
		c.admitting = true
		c.quiescing = false
		c.admissionMu.Unlock()
		return nil, err
	}
	c.acquireOrderedLocks()
	return &quiesceLease{coordinator: c}, nil
}

func (l *quiesceLease) Close() error {
	if l == nil || l.coordinator == nil {
		return nil
	}
	c := l.coordinator
	c.journalMu.Unlock()
	c.catalogMu.Unlock()
	c.workMu.Unlock()
	c.admitting = true
	c.quiescing = false
	c.admissionMu.Unlock()
	c.stateMu.Lock()
	c.stateCond.Broadcast()
	c.stateMu.Unlock()
	l.coordinator = nil
	return nil
}

func (c *StateCoordinator) waitForIdle(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	timer := time.AfterFunc(timeout, func() {
		c.stateMu.Lock()
		c.stateCond.Broadcast()
		c.stateMu.Unlock()
	})
	defer timer.Stop()
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for c.counts.total() > 0 {
		if time.Now().After(deadline) {
			return ErrDrainTimeout
		}
		c.stateCond.Wait()
	}
	return nil
}

func (c *StateCoordinator) acquireOrderedLocks() {
	c.admissionMu.Lock()
	c.locked("admission")
	c.workMu.Lock()
	c.locked("jobs/uploads")
	c.catalogMu.Lock()
	c.locked("catalogs")
	c.journalMu.Lock()
	c.locked("journals/artifacts")
}

func (c *StateCoordinator) locked(name string) {
	if c != nil && c.lockHook != nil {
		c.lockHook(name)
	}
}

func incrementActivity(counts *activityCounts, kind ActivityKind) {
	switch kind {
	case ActivityJob:
		counts.jobs++
	case ActivityUploadPUT:
		counts.uploadPUTs++
	case ActivityCatalogMutation:
		counts.catalogMutations++
	case ActivityDrain:
		counts.drains++
	case ActivityArtifactWriter:
		counts.artifactWriters++
	default:
		counts.catalogMutations++
	}
}

func decrementActivity(counts *activityCounts, kind ActivityKind) {
	switch kind {
	case ActivityJob:
		if counts.jobs > 0 {
			counts.jobs--
		}
	case ActivityUploadPUT:
		if counts.uploadPUTs > 0 {
			counts.uploadPUTs--
		}
	case ActivityCatalogMutation:
		if counts.catalogMutations > 0 {
			counts.catalogMutations--
		}
	case ActivityDrain:
		if counts.drains > 0 {
			counts.drains--
		}
	case ActivityArtifactWriter:
		if counts.artifactWriters > 0 {
			counts.artifactWriters--
		}
	default:
		if counts.catalogMutations > 0 {
			counts.catalogMutations--
		}
	}
}

func (c activityCounts) total() int {
	return c.jobs + c.uploadPUTs + c.catalogMutations + c.drains + c.artifactWriters
}

func validateManifestPath(path string) error {
	if strings.TrimSpace(path) == "" || strings.Contains(path, `\`) {
		return fmt.Errorf("%w: invalid path %q", ErrInvalidSnapshot, path)
	}
	cleaned := pathpkg.Clean(path)
	if path == "." || strings.HasPrefix(path, "/") || strings.HasPrefix(cleaned, "../") || cleaned == ".." || cleaned != path {
		return fmt.Errorf("%w: invalid path %q", ErrInvalidSnapshot, path)
	}
	return nil
}

func ensureDirectoryOrAbsent(path, label string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlinkEncountered, path)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory: %s", label, path)
	}
	return nil
}

func prepareSnapshotRoot(stateRoot, backupRoot, snapshotRoot string) (string, error) {
	if snapshotRoot != "" {
		cleaned := filepath.Clean(snapshotRoot)
		if samePath(cleaned, stateRoot) || (pathWithin(cleaned, stateRoot) && !pathWithin(cleaned, backupRoot)) {
			return "", fmt.Errorf("snapshot root inside state root must remain under the configured backup root")
		}
		if err := ensureDirectoryOrAbsent(cleaned, "snapshot root"); err != nil {
			return "", err
		}
		if err := os.MkdirAll(cleaned, 0o700); err != nil {
			return "", err
		}
		if err := rejectSymlinkComponents(cleaned, "snapshot root"); err != nil {
			return "", err
		}
		if err := verifyPrivateDirectory(cleaned, "snapshot root"); err != nil {
			return "", err
		}
		entries, err := os.ReadDir(cleaned)
		if err != nil {
			return "", err
		}
		if len(entries) > 0 {
			return "", fmt.Errorf("snapshot root must be empty: %s", cleaned)
		}
		return cleaned, platform.SyncDir(filepath.Dir(cleaned))
	}
	if samePath(backupRoot, stateRoot) {
		return "", fmt.Errorf("backup root must differ from state root")
	}
	if pathWithin(backupRoot, stateRoot) {
		rel, err := filepath.Rel(stateRoot, backupRoot)
		if err != nil || rel != "backups" {
			return "", fmt.Errorf("backup root inside state root must be the managed backups directory")
		}
	}
	if err := ensureDirectoryOrAbsent(backupRoot, "backup root"); err != nil {
		return "", err
	}
	if err := os.MkdirAll(backupRoot, 0o700); err != nil {
		return "", err
	}
	if err := rejectSymlinkComponents(backupRoot, "backup root"); err != nil {
		return "", err
	}
	if err := verifyPrivateDirectory(backupRoot, "backup root"); err != nil {
		return "", err
	}
	root, err := os.MkdirTemp(backupRoot, "snapshot-")
	if err != nil {
		return "", err
	}
	if err := platform.SyncDir(backupRoot); err != nil {
		return "", err
	}
	return root, nil
}

func snapshotDirectories(entries []managedEntry) []string {
	seen := map[string]struct{}{}
	directories := []string{"."}
	seen["."] = struct{}{}
	for _, entry := range entries {
		if entry.relative == "." {
			continue
		}
		if entry.isDir {
			if !entry.snapshot {
				continue
			}
			if _, ok := seen[entry.relative]; !ok {
				seen[entry.relative] = struct{}{}
				directories = append(directories, entry.relative)
			}
			continue
		}
		parent := filepath.Dir(entry.relative)
		for parent != "." && parent != string(filepath.Separator) {
			if _, ok := seen[parent]; ok {
				break
			}
			seen[parent] = struct{}{}
			directories = append(directories, parent)
			parent = filepath.Dir(parent)
		}
	}
	sort.Strings(directories)
	return directories
}

func snapshotFiles(entries []managedEntry) []managedEntry {
	files := make([]managedEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.snapshot && !entry.isDir {
			files = append(files, entry)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].relative < files[j].relative })
	return files
}

func scanManagedState(stateRoot string) ([]managedEntry, error) {
	root := cleanPath(stateRoot)
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", ErrSymlinkEncountered, root)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("state root is not a directory: %s", root)
	}
	entries := []managedEntry{{absolute: root, relative: ".", mode: info.Mode(), isDir: true, snapshot: true}}
	children, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, child := range children {
		path := filepath.Join(root, child.Name())
		childInfo, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if childInfo.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s", ErrSymlinkEncountered, path)
		}
		switch {
		case childInfo.IsDir():
			if !managedRootDir(child.Name()) {
				return nil, fmt.Errorf("unsupported top-level managed-state entry: %s", path)
			}
			snapshot := managedRootSnapshotDir(child.Name())
			entries = append(entries, managedEntry{absolute: path, relative: child.Name(), mode: childInfo.Mode(), isDir: true, snapshot: snapshot})
			nested, err := scanManagedTree(root, path, snapshot)
			if err != nil {
				return nil, err
			}
			entries = append(entries, nested...)
		case childInfo.Mode().IsRegular():
			if !managedRootFile(child.Name()) {
				return nil, fmt.Errorf("unsupported top-level managed-state entry: %s", path)
			}
			entries = append(entries, managedEntry{absolute: path, relative: child.Name(), mode: childInfo.Mode(), snapshot: managedRootSnapshotFile(child.Name())})
		default:
			return nil, fmt.Errorf("unsupported top-level managed-state entry: %s", path)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].absolute < entries[j].absolute })
	return entries, nil
}

func scanManagedTree(root, path string, snapshot bool) ([]managedEntry, error) {
	entries := []managedEntry{}
	err := filepath.WalkDir(path, func(current string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == path {
			return nil
		}
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEncountered, current)
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			entries = append(entries, managedEntry{absolute: current, relative: rel, mode: info.Mode(), isDir: true, snapshot: snapshot})
		case info.Mode().IsRegular():
			entries = append(entries, managedEntry{absolute: current, relative: rel, mode: info.Mode(), snapshot: snapshot})
		default:
			return fmt.Errorf("unsupported file type in managed directory: %s", current)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func managedRootDir(name string) bool {
	switch name {
	case "catalogs", "journals", "artifacts", "events", "conversations", "uploads", "ledger", "backups", "log":
		return true
	default:
		return false
	}
}

func managedRootSnapshotDir(name string) bool {
	return name != "backups" && name != "log"
}

func managedRootFile(name string) bool {
	return name == ".derby.lock" || managedRootSnapshotFile(name)
}

func managedRootSnapshotFile(name string) bool {
	switch name {
	case "version.json", "backends.json", "run-presets.json", "conversations.json", "work.json", "projects.json", "tasks.json", "automations.json", "approvals.json", "approval-payloads.json", "owner-credential.json", "messages.json", "idempotency.json", "catalog-transaction.json":
		return true
	default:
		return false
	}
}

func wantedMode(entry managedEntry) os.FileMode {
	if entry.isDir {
		return 0o700
	}
	return 0o600
}

func formatMode(mode os.FileMode) string {
	return fmt.Sprintf("%04o", mode.Perm())
}

func applyManagedModes(entries []managedEntry) error {
	parents := map[string]struct{}{}
	for _, entry := range entries {
		want := wantedMode(entry)
		file, info, err := openVerifiedEntry(entry.absolute, entry.isDir)
		if err != nil {
			return err
		}
		if info.Mode().Perm() != want {
			if err := file.Chmod(want); err != nil {
				file.Close()
				return err
			}
			verified, err := file.Stat()
			if err != nil {
				file.Close()
				return err
			}
			if verified.Mode().Perm() != want {
				file.Close()
				return ModeMismatchError{Path: entry.absolute, Want: want, Got: verified.Mode().Perm()}
			}
		}
		if err := file.Close(); err != nil {
			return err
		}
		parents[filepath.Dir(entry.absolute)] = struct{}{}
	}
	return syncParents(parents)
}

func ensureNotSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlinkEncountered, path)
	}
	return nil
}

func openVerifiedEntry(path string, wantDirectory bool) (*os.File, fs.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if before.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%w: %s", ErrSymlinkEncountered, path)
	}
	if before.IsDir() != wantDirectory || (!wantDirectory && !before.Mode().IsRegular()) {
		return nil, nil, fmt.Errorf("managed state entry changed type: %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	after, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if !os.SameFile(before, after) || after.IsDir() != wantDirectory || (!wantDirectory && !after.Mode().IsRegular()) {
		file.Close()
		return nil, nil, fmt.Errorf("managed state entry changed while opening: %s", path)
	}
	return file, after, nil
}

func verifyPrivateDirectory(path, name string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlinkEncountered, name)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrInvalidSnapshot, name)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		return fmt.Errorf("%w: %s mode %04o, want 0700", ErrInvalidSnapshot, name, got)
	}
	return nil
}

func verifyPrivateRegularFile(path, name string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlinkEncountered, name)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrInvalidSnapshot, name)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		return fmt.Errorf("%w: %s mode %04o, want 0600", ErrInvalidSnapshot, name, got)
	}
	return nil
}

func ensureRestoreTargetEmpty(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrSymlinkEncountered, root)
	}
	if !info.IsDir() {
		return fmt.Errorf("target root is not a directory: %s", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == ".derby.lock" {
			continue
		}
		return fmt.Errorf("restore target must be empty: %s", root)
	}
	return nil
}

func firstFileAncestor(path string, files map[string]struct{}) (string, bool) {
	parent := pathpkg.Dir(path)
	for parent != "." && parent != "/" {
		if _, ok := files[parent]; ok {
			return parent, true
		}
		parent = pathpkg.Dir(parent)
	}
	return "", false
}

func fsyncManagedState(entries []managedEntry) error {
	parents := map[string]struct{}{}
	for _, entry := range entries {
		parents[filepath.Dir(entry.absolute)] = struct{}{}
		if entry.isDir {
			continue
		}
		file, _, err := openVerifiedEntry(entry.absolute, false)
		if err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	return syncParents(parents)
}

func syncParents(parents map[string]struct{}) error {
	paths := make([]string, 0, len(parents))
	for path := range parents {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := platform.SyncDir(path); err != nil {
			return err
		}
	}
	return nil
}

func copyRegularFileAtomic(src, dst string) error {
	source, _, err := openVerifiedEntry(src, false)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(dst), ".derby-copy-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}()
	if err := temp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := io.Copy(temp, source); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempName, dst); err != nil {
		return err
	}
	return platform.SyncDir(filepath.Dir(dst))
}

func hashFile(path string) (string, error) {
	file, _, err := openVerifiedEntry(path, false)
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

func acquireExistingStateRootLock(root string) (*StateRootLock, error) {
	path := filepath.Join(root, ".derby.lock")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return AcquireStateRootLock(root)
}

func samePath(left, right string) bool {
	return filepath.Clean(left) == filepath.Clean(right)
}

func pathWithin(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ValidateRootPath rejects a configured root that is itself a symlink. Parent
// components are left lexical so ordinary platform aliases such as macOS /var
// remain usable; every managed entry below the root is still scanned without
// following symlinks.
func ValidateRootPath(path, label string) error {
	return rejectSymlinkComponents(path, label)
}

func rejectSymlinkComponents(path, label string) error {
	cleaned := cleanPath(path)
	if cleaned == "" {
		return fmt.Errorf("%s is required", label)
	}
	if !filepath.IsAbs(cleaned) {
		return fmt.Errorf("%s must be absolute: %s", label, cleaned)
	}
	info, err := os.Lstat(cleaned)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w in %s: %s", ErrSymlinkEncountered, label, cleaned)
	}
	return nil
}

func cleanPath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

func errorsIsLockHeld(err error) bool {
	return errors.Is(err, ErrLockHeld) || (err != nil && strings.Contains(err.Error(), ErrLockHeld.Error()))
}
