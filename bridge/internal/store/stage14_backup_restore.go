package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
)

const (
	defaultMaxFiles         = 8192
	defaultMaxBytes         = int64(512) << 20
	defaultMaxFileBytes     = int64(64) << 20
	defaultMaxManifestBytes = int64(4) << 20
	defaultMaxJSONBytes     = int64(64) << 20
)

var ErrRestoreRollback = errors.New("restore rollback failed")

var stage14NDJSONDirs = map[string]struct{}{
	"journals":      {},
	"events":        {},
	"conversations": {},
	"uploads":       {},
	"ledger":        {},
}

var (
	stage14RestoreGuardsMu sync.Mutex
	stage14RestoreHeld     = make(map[string]struct{})
)

type stage14SnapshotLimits struct {
	maxFiles         int
	maxBytes         int64
	maxFileBytes     int64
	maxManifestBytes int64
	maxJSONBytes     int64
}

type stage14OwnerCredentialRecord struct {
	SchemaVersion       string `json:"schema_version"`
	DeploymentID        string `json:"deployment_id"`
	ActivationEpoch     int    `json:"activation_epoch"`
	Generation          int    `json:"generation"`
	TokenSHA256         string `json:"token_sha256"`
	PreviousTokenSHA256 string `json:"previous_token_sha256,omitempty"`
	UpdatedAt           string `json:"updated_at"`
}

func stage14SnapshotLimitsFromOptions(maxFiles int, maxBytes, maxFileBytes, maxManifestBytes, maxJSONBytes int64) stage14SnapshotLimits {
	limits := stage14SnapshotLimits{
		maxFiles:         defaultMaxFiles,
		maxBytes:         defaultMaxBytes,
		maxFileBytes:     defaultMaxFileBytes,
		maxManifestBytes: defaultMaxManifestBytes,
		maxJSONBytes:     defaultMaxJSONBytes,
	}
	if maxFiles > 0 {
		limits.maxFiles = maxFiles
	}
	if maxBytes > 0 {
		limits.maxBytes = maxBytes
	}
	if maxFileBytes > 0 {
		limits.maxFileBytes = maxFileBytes
	}
	if maxManifestBytes > 0 {
		limits.maxManifestBytes = maxManifestBytes
	}
	if maxJSONBytes > 0 {
		limits.maxJSONBytes = maxJSONBytes
	}
	return limits
}

func stage14PlanSnapshot(opts SnapshotOptions) (SnapshotResult, error) {
	root := cleanPath(opts.StateRoot)
	backupRoot := cleanPath(opts.BackupRoot)
	snapshotRoot := cleanPath(opts.SnapshotRoot)
	if err := stage14ValidateSnapshotRoots(root, backupRoot, snapshotRoot); err != nil {
		return SnapshotResult{}, err
	}
	if err := stage14ValidateSnapshotDestination(root, backupRoot, snapshotRoot); err != nil {
		return SnapshotResult{}, err
	}
	if err := ensureDirectoryOrAbsent(root, "state root"); err != nil {
		return SnapshotResult{}, err
	}
	lock, err := acquireExistingStateRootLock(root)
	if err != nil {
		if errorsIsLockHeld(err) {
			return SnapshotResult{}, ErrStateActive
		}
		return SnapshotResult{}, err
	}
	if lock != nil {
		defer lock.Close()
	}
	limits := stage14SnapshotLimitsFromOptions(opts.MaxFiles, opts.MaxBytes, opts.MaxFileBytes, opts.MaxManifestBytes, opts.MaxJSONBytes)
	entries, err := stage14ScanManagedState(root, limits.maxFiles)
	if err != nil {
		return SnapshotResult{}, err
	}
	if err := stage14VerifyManagedModes(entries); err != nil {
		return SnapshotResult{}, err
	}
	manifest, _, err := stage14BuildSourceManifest(root, entries, limits)
	if err != nil {
		return SnapshotResult{}, err
	}
	return SnapshotResult{Manifest: manifest}, nil
}

func stage14SnapshotState(opts SnapshotOptions) (result SnapshotResult, retErr error) {
	root := cleanPath(opts.StateRoot)
	backupRoot := cleanPath(opts.BackupRoot)
	snapshotOption := cleanPath(opts.SnapshotRoot)
	if err := stage14ValidateSnapshotRoots(root, backupRoot, snapshotOption); err != nil {
		return SnapshotResult{}, err
	}
	if err := stage14ValidateSnapshotDestination(root, backupRoot, snapshotOption); err != nil {
		return SnapshotResult{}, err
	}
	if snapshotOption == "" && backupRoot == "" {
		return SnapshotResult{}, fmt.Errorf("backup root is required")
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

	lease, err := quiesceCoordinator(opts.Coordinator, opts.Timeout)
	if err != nil {
		return SnapshotResult{}, err
	}
	defer lease.Close()
	if err := stage14CallFailureInjector(opts.FailureInjector, "snapshot:quiesced"); err != nil {
		return SnapshotResult{}, err
	}
	if opts.Flush != nil {
		if err := opts.Flush(); err != nil {
			return SnapshotResult{}, err
		}
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "snapshot:flushed"); err != nil {
		return SnapshotResult{}, err
	}

	limits := stage14SnapshotLimitsFromOptions(opts.MaxFiles, opts.MaxBytes, opts.MaxFileBytes, opts.MaxManifestBytes, opts.MaxJSONBytes)
	entries, err := stage14ScanManagedState(root, limits.maxFiles)
	if err != nil {
		return SnapshotResult{}, err
	}
	if err := stage14VerifyManagedModes(entries); err != nil {
		return SnapshotResult{}, err
	}
	if err := fsyncManagedState(entries); err != nil {
		return SnapshotResult{}, err
	}
	manifest, _, err := stage14BuildSourceManifest(root, entries, limits)
	if err != nil {
		return SnapshotResult{}, err
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "snapshot:verified-source"); err != nil {
		return SnapshotResult{}, err
	}

	snapshotRoot, rootCreated, err := prepareSnapshotRootDetailed(root, backupRoot, snapshotOption)
	if err != nil {
		return SnapshotResult{}, err
	}
	result.Root = snapshotRoot
	createdTopLevel := make(map[string]struct{})
	completed := false
	defer func() {
		if completed {
			return
		}
		cleanupErr := stage14RollbackSnapshotRoot(snapshotRoot, rootCreated, createdTopLevel)
		if cleanupErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("snapshot rollback failed: %w", cleanupErr))
		}
		result.ManifestPath = ""
		result.Manifest = SnapshotManifest{}
	}()

	for _, dir := range manifest.Directories {
		rel := filepath.FromSlash(dir.Path)
		stage14RecordTopLevel(createdTopLevel, snapshotRoot, rel)
		if err := os.MkdirAll(filepath.Join(snapshotRoot, rel), 0o700); err != nil {
			return result, err
		}
	}
	for _, file := range manifest.Files {
		if err := stage14CallFailureInjector(opts.FailureInjector, "snapshot:copy:"+file.Path); err != nil {
			return result, err
		}
		rel := filepath.FromSlash(file.Path)
		stage14RecordTopLevel(createdTopLevel, snapshotRoot, rel)
		copiedHash, _, err := stage14CopyRegularFileAtomicBounded(
			filepath.Join(root, rel),
			filepath.Join(snapshotRoot, rel),
			limits.maxFileBytes,
			file.SHA256,
		)
		if err != nil {
			return result, err
		}
		if copiedHash != file.SHA256 {
			return result, fmt.Errorf("%w: %s", ErrHashMismatch, file.Path)
		}
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "snapshot:write-manifest"); err != nil {
		return result, err
	}
	manifestPath := filepath.Join(snapshotRoot, "manifest.json")
	stage14RecordTopLevel(createdTopLevel, snapshotRoot, "manifest.json")
	if err := WriteJSONAtomic(manifestPath, manifest); err != nil {
		return result, err
	}
	if err := stage14CheckFileSize(manifestPath, limits.maxManifestBytes); err != nil {
		return result, err
	}
	if err := stage14SyncTree(snapshotRoot, limits.maxFiles); err != nil {
		return result, err
	}
	verified, err := stage14VerifySnapshotWithLimits(snapshotRoot, limits)
	if err != nil {
		return result, err
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "snapshot:verified-output"); err != nil {
		return result, err
	}
	result.ManifestPath = manifestPath
	result.Manifest = verified
	completed = true
	return result, nil
}

func stage14PlanRestoreSnapshot(opts RestoreOptions) (SnapshotManifest, error) {
	snapshotRoot, targetRoot, err := stage14ValidateRestoreRoots(opts)
	if err != nil {
		return SnapshotManifest{}, err
	}
	limits := stage14SnapshotLimitsFromOptions(opts.MaxFiles, opts.MaxBytes, opts.MaxFileBytes, opts.MaxManifestBytes, opts.MaxJSONBytes)
	manifest, err := stage14VerifyInactiveSnapshot(snapshotRoot, limits)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if manifest.ActivationEpoch == math.MaxInt {
		return SnapshotManifest{}, fmt.Errorf("%w: activation epoch overflow", ErrInvalidSnapshot)
	}
	if err := stage14CheckInactiveTarget(targetRoot); err != nil {
		return SnapshotManifest{}, err
	}
	return manifest, nil
}

func stage14RestoreSnapshotWithResult(opts RestoreOptions) (RestoreResult, error) {
	return stage14RestoreSnapshotAtomic(opts)
}

func stage14RestoreSnapshotAtomic(opts RestoreOptions) (result RestoreResult, retErr error) {
	snapshotRoot, targetRoot, err := stage14ValidateRestoreRoots(opts)
	if err != nil {
		return RestoreResult{}, err
	}
	limits := stage14SnapshotLimitsFromOptions(opts.MaxFiles, opts.MaxBytes, opts.MaxFileBytes, opts.MaxManifestBytes, opts.MaxJSONBytes)
	manifest, err := stage14VerifyInactiveSnapshot(snapshotRoot, limits)
	if err != nil {
		return RestoreResult{}, err
	}
	if manifest.ActivationEpoch == math.MaxInt {
		return RestoreResult{}, fmt.Errorf("%w: activation epoch overflow", ErrInvalidSnapshot)
	}
	if err := stage14CheckInactiveTarget(targetRoot); err != nil {
		return RestoreResult{}, err
	}
	sourceTotalBytes, err := stage14ManifestTotalBytes(snapshotRoot, manifest, limits)
	if err != nil {
		return RestoreResult{}, err
	}
	if opts.ActivationCheck != nil {
		if err := opts.ActivationCheck(); err != nil {
			return RestoreResult{}, fmt.Errorf("activation check failed: %w", err)
		}
	}
	unlockGuard, err := stage14AcquireRestoreGuard(targetRoot)
	if err != nil {
		return RestoreResult{}, err
	}
	defer unlockGuard()

	// The target must remain absent until the final directory rename. Supporting
	// a pre-existing empty directory would require removing its in-root lock and
	// creates a cross-process lock gap. Competing restores instead serialize at
	// the atomic rename: exactly one absent-target publication can succeed.
	if stage14PathExists(targetRoot) {
		return RestoreResult{}, ErrStateActive
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "hold-target-lock"); err != nil {
		return RestoreResult{}, err
	}

	targetEpoch := manifest.ActivationEpoch + 1
	stageRoot, err := os.MkdirTemp(filepath.Dir(targetRoot), ".derby-restore-")
	if err != nil {
		return RestoreResult{}, err
	}
	if err := os.Chmod(stageRoot, 0o700); err != nil {
		_ = os.RemoveAll(stageRoot)
		return RestoreResult{}, err
	}
	result = RestoreResult{
		SourceDeploymentID:    manifest.DeploymentID,
		SourceActivationEpoch: manifest.ActivationEpoch,
		TargetActivationEpoch: targetEpoch,
		DirectoryCount:        len(manifest.Directories),
		Verified:              true,
		StagingRoot:           stageRoot,
	}
	var stageLock *StateRootLock
	published := false
	succeeded := false
	defer func() {
		if succeeded {
			return
		}
		cleanupErr := stage14RollbackAtomicRestore(targetRoot, stageRoot, published, stageLock, opts.FailureInjector)
		result.RolledBack = cleanupErr == nil
		result.StagingRoot = ""
		if cleanupErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("%w: %v", ErrRestoreRollback, cleanupErr))
		}
	}()

	for _, dir := range manifest.Directories {
		if err := os.MkdirAll(filepath.Join(stageRoot, filepath.FromSlash(dir.Path)), 0o700); err != nil {
			return result, err
		}
	}
	copiedFiles := make([]SnapshotFile, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		if stage14IsProcessOwnership(file.Path) {
			result.InvalidatedOwnerships++
			continue
		}
		if err := stage14CallFailureInjector(opts.FailureInjector, "restore:stage-copy:"+file.Path); err != nil {
			return result, err
		}
		if err := stage14CallFailureInjector(opts.FailureInjector, "copy-file:"+file.Path); err != nil {
			return result, err
		}
		rel := filepath.FromSlash(file.Path)
		hash, _, err := stage14CopyRegularFileAtomicBounded(filepath.Join(snapshotRoot, rel), filepath.Join(stageRoot, rel), limits.maxFileBytes, file.SHA256)
		if err != nil {
			return result, err
		}
		copiedFiles = append(copiedFiles, SnapshotFile{Path: file.Path, SHA256: hash})
	}
	result.Staged = true

	now := time.Now().UTC()
	if opts.Now != nil {
		now = opts.Now().UTC()
	}
	for _, file := range copiedFiles {
		if err := stage14CallFailureInjector(opts.FailureInjector, "restore:activate:"+file.Path); err != nil {
			return result, err
		}
		invalidated, err := stage14RewriteForActivation(stageRoot, file.Path, manifest.DeploymentID, targetEpoch, now, limits)
		if err != nil {
			return result, err
		}
		result.InvalidatedApprovals += invalidated
	}

	targetFiles := make([]SnapshotFile, 0, len(copiedFiles))
	for _, file := range copiedFiles {
		hash, _, err := stage14HashFileBounded(filepath.Join(stageRoot, filepath.FromSlash(file.Path)), limits.maxFileBytes)
		if err != nil {
			return result, err
		}
		targetFiles = append(targetFiles, SnapshotFile{Path: file.Path, SHA256: hash})
	}
	sort.Slice(targetFiles, func(i, j int) bool { return targetFiles[i].Path < targetFiles[j].Path })
	targetManifest := SnapshotManifest{SchemaVersion: SnapshotManifestSchema, DeploymentID: manifest.DeploymentID, ActivationEpoch: targetEpoch, Directories: append([]SnapshotDirectory(nil), manifest.Directories...), Files: targetFiles}
	if err := stage14CheckManifestSize(targetManifest, limits.maxManifestBytes); err != nil {
		return result, err
	}
	stageManifestPath := filepath.Join(stageRoot, "manifest.json")
	if err := stage14CallFailureInjector(opts.FailureInjector, "restore:write-manifest"); err != nil {
		return result, err
	}
	if err := WriteJSONAtomic(stageManifestPath, targetManifest); err != nil {
		return result, err
	}
	if err := stage14SyncTree(stageRoot, limits.maxFiles); err != nil {
		return result, err
	}
	if _, err := stage14VerifySnapshotWithLimits(stageRoot, limits); err != nil {
		return result, err
	}
	if err := os.Remove(stageManifestPath); err != nil {
		return result, err
	}
	if err := platform.SyncDir(stageRoot); err != nil {
		return result, err
	}

	// Hold the staged root's lock across the directory rename. The open lock
	// follows its inode to targetRoot, so no Derby process can observe or open a
	// partially activated root.
	stageLock, err = AcquireStateRootLock(stageRoot)
	if err != nil {
		return result, err
	}
	if opts.ActivationCheck != nil {
		if err := opts.ActivationCheck(); err != nil {
			return result, fmt.Errorf("final activation check failed: %w", err)
		}
	}
	if stage14PathExists(targetRoot) {
		return result, ErrStateActive
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "restore:pre-publish"); err != nil {
		return result, err
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "rename:version.json"); err != nil {
		return result, err
	}
	if err := os.Rename(stageRoot, targetRoot); err != nil {
		return result, fmt.Errorf("atomically activate staged root: %w", err)
	}
	published = true
	if err := platform.SyncDir(filepath.Dir(targetRoot)); err != nil {
		return result, err
	}
	if err := stage14VerifyActivatedTarget(targetRoot, targetManifest, limits); err != nil {
		return result, err
	}
	if err := stage14CallFailureInjector(opts.FailureInjector, "restore:finalize"); err != nil {
		return result, err
	}

	result.StagingRoot = ""
	result.Applied = true
	result.Activated = true
	result.RolledBack = false
	result.CreatedPaths = []string{targetRoot}
	result.DirectoryCount = len(targetManifest.Directories)
	result.FileCount = len(targetManifest.Files)
	// TotalBytes reports the verified source bytes consumed by the restore so
	// dry-run and apply reports remain directly comparable even though
	// activation rewrites catalogs and removes source process ownership.
	result.TotalBytes = sourceTotalBytes
	succeeded = true
	_ = stageLock.Close()
	return result, nil
}

func stage14RollbackAtomicRestore(targetRoot, stageRoot string, published bool, stageLock *StateRootLock, injector func(string) error) error {
	var cleanupErr error
	if err := stage14CallFailureInjector(injector, "restore:rollback"); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}

	// Before publication, targetRoot was never created by this operation, so
	// rollback removes only its private staging sibling and never touches a
	// competing publisher's target. After publication, stageLock follows the
	// renamed root and remains held until that complete target is removed.
	cleanupRoot := stageRoot
	if published {
		// Move the operation's published root out of the target name before
		// recursive cleanup. A competing process may create targetRoot after the
		// rename, but rollback never traverses or removes that replacement.
		cleanupRoot = stageRoot + ".published-rollback"
		if err := os.Rename(targetRoot, cleanupRoot); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			cleanupRoot = ""
		}
	}
	if cleanupRoot != "" {
		if err := os.RemoveAll(cleanupRoot); err != nil && !os.IsNotExist(err) {
			cleanupErr = errors.Join(cleanupErr, err)
		}
		if stage14PathExists(cleanupRoot) {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("restore cleanup root remained: %s", cleanupRoot))
		}
	}
	if err := platform.SyncDir(filepath.Dir(targetRoot)); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	if stageLock != nil {
		if err := stageLock.Close(); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}

func stage14VerifySnapshotWithLimits(root string, limits stage14SnapshotLimits) (SnapshotManifest, error) {
	if err := verifyPrivateDirectory(root, filepath.Base(root)); err != nil {
		return SnapshotManifest{}, err
	}
	manifestPath := filepath.Join(root, "manifest.json")
	if err := verifyPrivateRegularFile(manifestPath, "manifest.json"); err != nil {
		return SnapshotManifest{}, err
	}
	manifest, err := stage14ReadJSONBounded[SnapshotManifest](manifestPath, limits.maxManifestBytes)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := manifest.Validate(); err != nil {
		return SnapshotManifest{}, err
	}
	if len(manifest.Files) > limits.maxFiles || len(manifest.Directories) > limits.maxFiles {
		return SnapshotManifest{}, stage14LimitError("snapshot entry count exceeds limit")
	}
	if err := stage14CheckManifestSize(manifest, limits.maxManifestBytes); err != nil {
		return SnapshotManifest{}, err
	}

	allowedDirs := make(map[string]struct{}, len(manifest.Directories))
	allowedFiles := make(map[string]string, len(manifest.Files)+1)
	allowedFiles["manifest.json"] = ""
	for _, dir := range manifest.Directories {
		path := filepath.Join(root, filepath.FromSlash(dir.Path))
		if err := verifyPrivateDirectory(path, dir.Path); err != nil {
			return SnapshotManifest{}, err
		}
		allowedDirs[dir.Path] = struct{}{}
	}
	total := int64(0)
	for _, file := range manifest.Files {
		path := filepath.Join(root, filepath.FromSlash(file.Path))
		if err := verifyPrivateRegularFile(path, file.Path); err != nil {
			return SnapshotManifest{}, err
		}
		hash, size, err := stage14HashFileBounded(path, limits.maxFileBytes)
		if err != nil {
			return SnapshotManifest{}, err
		}
		if strings.HasSuffix(file.Path, ".json") && size > limits.maxJSONBytes {
			return SnapshotManifest{}, stage14LimitError("json file exceeds limit")
		}
		total, err = stage14AddBounded(total, size, limits.maxBytes)
		if err != nil {
			return SnapshotManifest{}, err
		}
		if hash != file.SHA256 {
			return SnapshotManifest{}, fmt.Errorf("%w: %s", ErrHashMismatch, file.Path)
		}
		if err := stage14CheckManagedNDJSON(file.Path, path, limits.maxFileBytes); err != nil {
			return SnapshotManifest{}, err
		}
		allowedFiles[file.Path] = file.SHA256
	}
	walked := 0
	if err := filepath.WalkDir(root, func(current string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == root {
			return nil
		}
		walked++
		if walked > len(allowedDirs)+len(allowedFiles) {
			return fmt.Errorf("%w: snapshot contains extra entries", ErrInvalidSnapshot)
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
	if err := stage14RejectPendingTransaction(manifest); err != nil {
		return SnapshotManifest{}, err
	}
	if err := stage14ValidateSnapshotPayloads(root, manifest, limits); err != nil {
		return SnapshotManifest{}, fmt.Errorf("%w: catalog validation: %v", ErrInvalidSnapshot, err)
	}
	return manifest, nil
}

func stage14BuildSourceManifest(root string, entries []managedEntry, limits stage14SnapshotLimits) (SnapshotManifest, int64, error) {
	files := snapshotFiles(entries)
	if len(files) > limits.maxFiles {
		return SnapshotManifest{}, 0, stage14LimitError("snapshot file count exceeds limit")
	}
	directories := snapshotDirectories(entries)
	if len(directories)-1 > limits.maxFiles {
		return SnapshotManifest{}, 0, stage14LimitError("snapshot directory count exceeds limit")
	}
	version, err := stage14ReadJSONBounded[VersionStore](filepath.Join(root, "version.json"), limits.maxJSONBytes)
	if err != nil {
		return SnapshotManifest{}, 0, err
	}
	if err := version.Validate(); err != nil {
		return SnapshotManifest{}, 0, err
	}
	manifest := SnapshotManifest{
		SchemaVersion:   SnapshotManifestSchema,
		DeploymentID:    version.DeploymentID,
		ActivationEpoch: version.ActivationEpoch,
		Directories:     make([]SnapshotDirectory, 0, len(directories)),
		Files:           make([]SnapshotFile, 0, len(files)),
	}
	for _, dir := range directories {
		if dir != "." {
			manifest.Directories = append(manifest.Directories, SnapshotDirectory{Path: filepath.ToSlash(dir)})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].relative < files[j].relative })
	total := int64(0)
	for _, entry := range files {
		if entry.relative == "catalog-transaction.json" {
			return SnapshotManifest{}, 0, fmt.Errorf("%w: %s: catalog-transaction.json", ErrInvalidSnapshot, pendingCatalogTxnErrorText)
		}
		hash, size, err := stage14HashFileBounded(entry.absolute, limits.maxFileBytes)
		if err != nil {
			return SnapshotManifest{}, 0, err
		}
		if strings.HasSuffix(entry.relative, ".json") && size > limits.maxJSONBytes {
			return SnapshotManifest{}, 0, stage14LimitError("json file exceeds limit")
		}
		total, err = stage14AddBounded(total, size, limits.maxBytes)
		if err != nil {
			return SnapshotManifest{}, 0, err
		}
		if err := stage14CheckManagedNDJSON(entry.relative, entry.absolute, limits.maxFileBytes); err != nil {
			return SnapshotManifest{}, 0, err
		}
		manifest.Files = append(manifest.Files, SnapshotFile{Path: filepath.ToSlash(entry.relative), SHA256: hash})
	}
	sort.Slice(manifest.Directories, func(i, j int) bool { return manifest.Directories[i].Path < manifest.Directories[j].Path })
	sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
	if err := manifest.Validate(); err != nil {
		return SnapshotManifest{}, 0, err
	}
	if err := stage14CheckManifestSize(manifest, limits.maxManifestBytes); err != nil {
		return SnapshotManifest{}, 0, err
	}
	if err := stage14ValidateSnapshotPayloads(root, manifest, limits); err != nil {
		return SnapshotManifest{}, 0, fmt.Errorf("%w: catalog validation: %v", ErrInvalidSnapshot, err)
	}
	return manifest, total, nil
}

func stage14ValidateSnapshotPayloads(root string, manifest SnapshotManifest, limits stage14SnapshotLimits) error {
	version, err := stage14ReadJSONBounded[VersionStore](filepath.Join(root, "version.json"), limits.maxJSONBytes)
	if err != nil {
		return err
	}
	if err := version.Validate(); err != nil {
		return err
	}
	if version.DeploymentID != manifest.DeploymentID || version.ActivationEpoch != manifest.ActivationEpoch {
		return fmt.Errorf("%w: manifest deployment identity does not match version.json", ErrInvalidSnapshot)
	}
	files := make(map[string]struct{}, len(manifest.Files))
	for _, file := range manifest.Files {
		files[file.Path] = struct{}{}
	}
	validateHeader := func(path, expectedSchema string) error {
		header, raw, err := stage14ReadHeader(filepath.Join(root, path), limits.maxJSONBytes)
		if err != nil {
			return err
		}
		if err := header.Validate(expectedSchema); err != nil {
			return err
		}
		if header.DeploymentID != version.DeploymentID || header.ActivationEpoch != version.ActivationEpoch {
			return fmt.Errorf("%w: %s deployment identity mismatch", ErrInvalidSnapshot, path)
		}
		return stage14RequireArrayPayload(path, raw)
	}
	for path := range files {
		if strings.Contains(path, "/") || !strings.HasSuffix(path, ".json") || path == "version.json" {
			continue
		}
		switch path {
		case "backends.json":
			value, err := stage14ReadJSONBounded[BackendCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "run-presets.json":
			value, err := stage14ReadJSONBounded[RunPresetCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "conversations.json":
			value, err := stage14ReadJSONBounded[ConversationCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "work.json":
			if err := stage14ValidateWorkCatalog(filepath.Join(root, path), version, limits.maxJSONBytes); err != nil {
				return err
			}
		case "projects.json":
			value, err := stage14ReadJSONBounded[ProjectCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "tasks.json":
			value, err := stage14ReadJSONBounded[TaskCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "automations.json":
			value, err := stage14ReadJSONBounded[AutomationCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "approvals.json":
			value, err := stage14ReadJSONBounded[ApprovalCatalog](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil || value.Validate() != nil {
				return stage14CatalogError(path, err, value.Validate())
			}
			if err := stage14ValidateIdentity(path, value.DeploymentID, value.ActivationEpoch, version); err != nil {
				return err
			}
		case "owner-credential.json":
			owner, err := stage14ReadJSONBounded[stage14OwnerCredentialRecord](filepath.Join(root, path), limits.maxJSONBytes)
			if err != nil {
				return err
			}
			if err := stage14ValidateOwnerCredential(owner, version); err != nil {
				return err
			}
		case "messages.json":
			if err := validateHeader(path, messagesCatalogSchema); err != nil {
				return err
			}
		case "idempotency.json":
			if err := validateHeader(path, idempotencyCatalogSchema); err != nil {
				return err
			}
		case "approval-payloads.json":
			if err := validateHeader(path, approvalPayloadSchema); err != nil {
				return err
			}
		case "catalog-transaction.json":
			return fmt.Errorf("%w: %s: catalog-transaction.json", ErrInvalidSnapshot, pendingCatalogTxnErrorText)
		default:
			return fmt.Errorf("%w: unsupported top-level JSON catalog %q", ErrInvalidSnapshot, path)
		}
	}
	if _, approvalsPresent := files["approvals.json"]; approvalsPresent {
		if _, ownerPresent := files["owner-credential.json"]; ownerPresent {
			catalog, err := stage14ReadJSONBounded[ApprovalCatalog](filepath.Join(root, "approvals.json"), limits.maxJSONBytes)
			if err != nil {
				return err
			}
			owner, err := stage14ReadJSONBounded[stage14OwnerCredentialRecord](filepath.Join(root, "owner-credential.json"), limits.maxJSONBytes)
			if err != nil {
				return err
			}
			if owner.Generation != catalog.OwnerCredentialGeneration {
				return fmt.Errorf("%w: owner credential generation mismatch", ErrInvalidSnapshot)
			}
		}
	}
	return nil
}

func stage14ValidateWorkCatalog(path string, version VersionStore, maxBytes int64) error {
	raw, err := stage14ReadRawObject(path, maxBytes)
	if err != nil {
		return err
	}
	if _, hasSchema := raw["schema_version"]; !hasSchema {
		// Compatibility for Stage 2's minimal safety fixture. The restored copy
		// is upgraded to a complete WorkCatalog during activation.
		for _, key := range []string{"jobs", "uploads"} {
			value, ok := raw[key]
			if !ok {
				return fmt.Errorf("%w: legacy work.json is missing %s", ErrInvalidSnapshot, key)
			}
			var items []json.RawMessage
			if err := json.Unmarshal(value, &items); err != nil {
				return fmt.Errorf("%w: legacy work.json %s must be an array", ErrInvalidSnapshot, key)
			}
		}
		return nil
	}
	value, err := stage14ReadJSONBounded[WorkCatalog](path, maxBytes)
	if err != nil {
		return err
	}
	if err := value.Validate(); err != nil {
		return err
	}
	return stage14ValidateIdentity("work.json", value.DeploymentID, value.ActivationEpoch, version)
}

func stage14ValidateOwnerCredential(owner stage14OwnerCredentialRecord, version VersionStore) error {
	if owner.SchemaVersion != ownerCredentialSchema || owner.DeploymentID != version.DeploymentID || owner.ActivationEpoch != version.ActivationEpoch || owner.Generation < 1 {
		return fmt.Errorf("%w: owner credential identity mismatch", ErrInvalidSnapshot)
	}
	if err := domain.ValidateHex64("token_sha256", owner.TokenSHA256); err != nil {
		return fmt.Errorf("%w: owner credential digest is invalid", ErrInvalidSnapshot)
	}
	if owner.PreviousTokenSHA256 != "" {
		if err := domain.ValidateHex64("previous_token_sha256", owner.PreviousTokenSHA256); err != nil || owner.PreviousTokenSHA256 == owner.TokenSHA256 {
			return fmt.Errorf("%w: previous owner credential digest is invalid", ErrInvalidSnapshot)
		}
	}
	if err := domain.ValidateTimestamp("updated_at", owner.UpdatedAt); err != nil {
		return err
	}
	return nil
}

func stage14RewriteForActivation(stageRoot, relative, deploymentID string, targetEpoch int, now time.Time, limits stage14SnapshotLimits) (int, error) {
	if strings.Contains(relative, "/") {
		return 0, nil
	}
	path := filepath.Join(stageRoot, filepath.FromSlash(relative))
	switch relative {
	case "version.json":
		version, err := stage14ReadJSONBounded[VersionStore](path, limits.maxJSONBytes)
		if err != nil {
			return 0, err
		}
		version.DeploymentID = deploymentID
		version.ActivationEpoch = targetEpoch
		version.ActivatedAt = stage14NextTimestamp(now, version.ActivatedAt)
		return 0, WriteJSONAtomic(path, version)
	case "approvals.json":
		catalog, err := stage14ReadJSONBounded[ApprovalCatalog](path, limits.maxJSONBytes)
		if err != nil {
			return 0, err
		}
		catalog.DeploymentID = deploymentID
		catalog.ActivationEpoch = targetEpoch
		catalog.UpdatedAt = stage14NextTimestamp(now, catalog.UpdatedAt)
		invalidated := 0
		for index := range catalog.Approvals {
			record := &catalog.Approvals[index]
			if record.State != approvals.StateRequested && record.State != approvals.StateApproved {
				continue
			}
			reason := approvals.ReasonActivationEpochMismatch
			record.State = approvals.StateInvalidated
			record.InvalidationReason = &reason
			record.UpdatedAt = stage14NextTimestamp(now, record.UpdatedAt)
			invalidated++
		}
		return invalidated, WriteJSONAtomic(path, catalog)
	case "owner-credential.json":
		owner, err := stage14ReadJSONBounded[stage14OwnerCredentialRecord](path, limits.maxJSONBytes)
		if err != nil {
			return 0, err
		}
		owner.DeploymentID = deploymentID
		owner.ActivationEpoch = targetEpoch
		owner.UpdatedAt = stage14NextTimestamp(now, owner.UpdatedAt)
		return 0, WriteJSONAtomic(path, owner)
	case "work.json":
		raw, err := stage14ReadRawObject(path, limits.maxJSONBytes)
		if err != nil {
			return 0, err
		}
		if _, ok := raw["schema_version"]; !ok {
			raw["schema_version"] = stage14RawJSON(WorkSchema)
		}
		return 0, stage14RewriteRawHeader(path, raw, deploymentID, targetEpoch, now)
	case "backends.json", "run-presets.json", "conversations.json", "projects.json", "tasks.json", "automations.json", "messages.json", "idempotency.json", "approval-payloads.json":
		raw, err := stage14ReadRawObject(path, limits.maxJSONBytes)
		if err != nil {
			return 0, err
		}
		return 0, stage14RewriteRawHeader(path, raw, deploymentID, targetEpoch, now)
	default:
		return 0, nil
	}
}

func stage14RewriteRawHeader(path string, raw map[string]json.RawMessage, deploymentID string, targetEpoch int, now time.Time) error {
	var previous string
	if value, ok := raw["updated_at"]; ok {
		_ = json.Unmarshal(value, &previous)
	}
	raw["deployment_id"] = stage14RawJSON(deploymentID)
	raw["activation_epoch"] = stage14RawJSON(targetEpoch)
	raw["updated_at"] = stage14RawJSON(stage14NextTimestamp(now, previous))
	return WriteJSONAtomic(path, raw)
}

func stage14VerifyActivatedTarget(root string, manifest SnapshotManifest, limits stage14SnapshotLimits) error {
	if err := verifyPrivateDirectory(root, "target root"); err != nil {
		return err
	}
	entries, err := stage14ScanManagedState(root, limits.maxFiles)
	if err != nil {
		return err
	}
	if err := stage14VerifyManagedModes(entries); err != nil {
		return err
	}
	expected := make(map[string]string, len(manifest.Files))
	for _, file := range manifest.Files {
		expected[file.Path] = file.SHA256
	}
	seen := 0
	for _, entry := range entries {
		if entry.isDir || !entry.snapshot {
			continue
		}
		rel := filepath.ToSlash(entry.relative)
		want, ok := expected[rel]
		if !ok {
			return fmt.Errorf("%w: unexpected restored file %q", ErrInvalidSnapshot, rel)
		}
		hash, _, err := stage14HashFileBounded(entry.absolute, limits.maxFileBytes)
		if err != nil {
			return err
		}
		if hash != want {
			return fmt.Errorf("%w: restored %s", ErrHashMismatch, rel)
		}
		seen++
	}
	if seen != len(expected) {
		return fmt.Errorf("%w: restored file set is incomplete", ErrInvalidSnapshot)
	}
	if err := stage14ValidateSnapshotPayloads(root, manifest, limits); err != nil {
		return err
	}
	if err := fsyncManagedState(entries); err != nil {
		return err
	}
	return platform.SyncDir(root)
}

func stage14VerifyInactiveSnapshot(snapshotRoot string, limits stage14SnapshotLimits) (SnapshotManifest, error) {
	lock, err := acquireExistingStateRootLock(snapshotRoot)
	if err != nil {
		if errorsIsLockHeld(err) {
			return SnapshotManifest{}, ErrStateActive
		}
		return SnapshotManifest{}, err
	}
	if lock != nil {
		defer lock.Close()
	}
	return stage14VerifySnapshotWithLimits(snapshotRoot, limits)
}

func stage14CheckInactiveTarget(targetRoot string) error {
	if info, err := os.Lstat(targetRoot); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEncountered, targetRoot)
		}
		if err := verifyPrivateDirectory(targetRoot, "target root"); err != nil {
			return err
		}
		if err := ensureRestoreTargetEmpty(targetRoot); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		return nil
	}
	lock, err := acquireExistingStateRootLock(targetRoot)
	if err != nil {
		if errorsIsLockHeld(err) {
			return ErrStateActive
		}
		return err
	}
	if lock != nil {
		defer lock.Close()
	}
	// Recheck under the target lock, then refuse even a private empty root. A
	// whole-root restore publishes only to an absent name so there is no window
	// where another process can acquire an unlinked in-root lock.
	if err := ensureRestoreTargetEmpty(targetRoot); err != nil {
		return err
	}
	return fmt.Errorf("restore target must not exist: %s", targetRoot)
}

func stage14ValidateSnapshotRoots(stateRoot, backupRoot, snapshotRoot string) error {
	if err := rejectSymlinkComponents(stateRoot, "state root"); err != nil {
		return err
	}
	if backupRoot != "" {
		if err := rejectSymlinkComponents(backupRoot, "backup root"); err != nil {
			return err
		}
	}
	if snapshotRoot != "" {
		if err := rejectSymlinkComponents(snapshotRoot, "snapshot root"); err != nil {
			return err
		}
	}
	return nil
}

func stage14ValidateSnapshotDestination(stateRoot, backupRoot, snapshotRoot string) error {
	if snapshotRoot != "" {
		if samePath(snapshotRoot, stateRoot) || (pathWithin(snapshotRoot, stateRoot) && (backupRoot == "" || !pathWithin(snapshotRoot, backupRoot))) {
			return fmt.Errorf("snapshot root inside state root must remain under the configured backup root")
		}
		if info, err := os.Lstat(snapshotRoot); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: %s", ErrSymlinkEncountered, snapshotRoot)
			}
			if err := verifyPrivateDirectory(snapshotRoot, "snapshot root"); err != nil {
				return err
			}
			entries, err := os.ReadDir(snapshotRoot)
			if err != nil {
				return err
			}
			if len(entries) != 0 {
				return fmt.Errorf("snapshot root must be empty: %s", snapshotRoot)
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if backupRoot == "" {
		return fmt.Errorf("backup root is required")
	}
	if samePath(backupRoot, stateRoot) {
		return fmt.Errorf("backup root must differ from state root")
	}
	if pathWithin(backupRoot, stateRoot) {
		rel, err := filepath.Rel(stateRoot, backupRoot)
		if err != nil || rel != "backups" {
			return fmt.Errorf("backup root inside state root must be the managed backups directory")
		}
	}
	if info, err := os.Lstat(backupRoot); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEncountered, backupRoot)
		}
		return verifyPrivateDirectory(backupRoot, "backup root")
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func stage14ValidateRestoreRoots(opts RestoreOptions) (string, string, error) {
	snapshotRoot := cleanPath(opts.SnapshotRoot)
	targetRoot := cleanPath(opts.TargetRoot)
	if snapshotRoot == "" || targetRoot == "" {
		return "", "", fmt.Errorf("snapshot_root and target_root are required")
	}
	if err := rejectSymlinkComponents(snapshotRoot, "snapshot root"); err != nil {
		return "", "", err
	}
	if err := rejectSymlinkComponents(targetRoot, "target root"); err != nil {
		return "", "", err
	}
	if samePath(snapshotRoot, targetRoot) || pathWithin(snapshotRoot, targetRoot) || pathWithin(targetRoot, snapshotRoot) {
		return "", "", fmt.Errorf("snapshot_root and target_root must not overlap")
	}
	return snapshotRoot, targetRoot, nil
}

func stage14ScanManagedState(root string, maxFiles int) ([]managedEntry, error) {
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
	fileCount := 0
	directoryCount := 0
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
			directoryCount++
			if directoryCount > maxFiles {
				return nil, stage14LimitError("managed directory count exceeds limit")
			}
			snapshot := managedRootSnapshotDir(child.Name())
			entries = append(entries, managedEntry{absolute: path, relative: child.Name(), mode: childInfo.Mode(), isDir: true, snapshot: snapshot})
			err := filepath.WalkDir(path, func(current string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if current == path {
					return nil
				}
				entryInfo, err := os.Lstat(current)
				if err != nil {
					return err
				}
				if entryInfo.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("%w: %s", ErrSymlinkEncountered, current)
				}
				rel, err := filepath.Rel(root, current)
				if err != nil {
					return err
				}
				if entryInfo.IsDir() {
					directoryCount++
					if directoryCount > maxFiles {
						return stage14LimitError("managed directory count exceeds limit")
					}
					entries = append(entries, managedEntry{absolute: current, relative: rel, mode: entryInfo.Mode(), isDir: true, snapshot: snapshot})
					return nil
				}
				if !entryInfo.Mode().IsRegular() {
					return fmt.Errorf("unsupported file type in managed directory: %s", current)
				}
				fileCount++
				if fileCount > maxFiles {
					return stage14LimitError("managed file count exceeds limit")
				}
				entries = append(entries, managedEntry{absolute: current, relative: rel, mode: entryInfo.Mode(), snapshot: snapshot})
				return nil
			})
			if err != nil {
				return nil, err
			}
		case childInfo.Mode().IsRegular():
			if !managedRootFile(child.Name()) {
				return nil, fmt.Errorf("unsupported top-level managed-state entry: %s", path)
			}
			if child.Name() != ".derby.lock" {
				fileCount++
				if fileCount > maxFiles {
					return nil, stage14LimitError("managed file count exceeds limit")
				}
			}
			entries = append(entries, managedEntry{absolute: path, relative: child.Name(), mode: childInfo.Mode(), snapshot: managedRootSnapshotFile(child.Name())})
		default:
			return nil, fmt.Errorf("unsupported top-level managed-state entry: %s", path)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].absolute < entries[j].absolute })
	return entries, nil
}

func stage14VerifyManagedModes(entries []managedEntry) error {
	for _, entry := range entries {
		if got, want := entry.mode.Perm(), wantedMode(entry); got != want {
			return ModeMismatchError{Path: entry.absolute, Want: want, Got: got}
		}
	}
	return nil
}

func stage14ReadJSONBounded[T any](path string, maxBytes int64) (T, error) {
	var value T
	data, err := stage14ReadFileBounded(path, maxBytes)
	if err != nil {
		return value, err
	}
	if err := decodeExactJSON(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func stage14ReadRawObject(path string, maxBytes int64) (map[string]json.RawMessage, error) {
	data, err := stage14ReadFileBounded(path, maxBytes)
	if err != nil {
		return nil, err
	}
	var raw map[string]json.RawMessage
	if err := decodeExactJSON(data, &raw); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("%w: %s must be a JSON object", ErrInvalidSnapshot, path)
	}
	return raw, nil
}

func stage14ReadFileBounded(path string, maxBytes int64) ([]byte, error) {
	file, before, err := openVerifiedEntry(path, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if maxBytes <= 0 || before.Size() > maxBytes {
		return nil, stage14LimitError("file exceeds configured bound")
	}
	data, err := io.ReadAll(io.LimitReader(file, stage14LimitPlusOne(maxBytes)))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, stage14LimitError("file exceeds configured bound")
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() != int64(len(data)) || before.Size() != after.Size() {
		return nil, fmt.Errorf("managed state changed while reading: %s", path)
	}
	return data, nil
}

func stage14HashFileBounded(path string, maxBytes int64) (string, int64, error) {
	file, before, err := openVerifiedEntry(path, false)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	if maxBytes <= 0 || before.Size() > maxBytes {
		return "", 0, stage14LimitError("file exceeds configured bound")
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, stage14LimitPlusOne(maxBytes)))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, stage14LimitError("file exceeds configured bound")
	}
	after, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	if before.Size() != n || after.Size() != n {
		return "", 0, fmt.Errorf("managed state changed while hashing: %s", path)
	}
	return hex.EncodeToString(hash.Sum(nil)), n, nil
}

func stage14CopyRegularFileAtomicBounded(src, dst string, maxBytes int64, expectedHash string) (string, int64, error) {
	source, before, err := openVerifiedEntry(src, false)
	if err != nil {
		return "", 0, err
	}
	defer source.Close()
	if maxBytes <= 0 || before.Size() > maxBytes {
		return "", 0, stage14LimitError("file exceeds configured bound")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	temp, err := os.CreateTemp(filepath.Dir(dst), ".derby-copy-*")
	if err != nil {
		return "", 0, err
	}
	tempName := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}()
	if err := temp.Chmod(0o600); err != nil {
		return "", 0, err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(source, stage14LimitPlusOne(maxBytes)))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, stage14LimitError("file exceeds configured bound")
	}
	after, err := source.Stat()
	if err != nil {
		return "", 0, err
	}
	if before.Size() != n || after.Size() != n {
		return "", 0, fmt.Errorf("managed state changed while copying: %s", src)
	}
	copiedHash := hex.EncodeToString(hash.Sum(nil))
	if expectedHash != "" && copiedHash != expectedHash {
		return "", 0, fmt.Errorf("%w: %s", ErrHashMismatch, src)
	}
	if err := temp.Sync(); err != nil {
		return "", 0, err
	}
	if err := temp.Close(); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tempName, dst); err != nil {
		return "", 0, err
	}
	if err := platform.SyncDir(filepath.Dir(dst)); err != nil {
		return "", 0, err
	}
	verifiedHash, verifiedSize, err := stage14HashFileBounded(dst, maxBytes)
	if err != nil {
		return "", 0, err
	}
	if verifiedHash != copiedHash || verifiedSize != n {
		return "", 0, fmt.Errorf("%w: %s", ErrHashMismatch, dst)
	}
	return copiedHash, n, nil
}

func stage14CheckManagedNDJSON(relative, absolute string, maxBytes int64) error {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	if len(parts) < 2 || !strings.HasSuffix(parts[len(parts)-1], ".ndjson") {
		return nil
	}
	if _, ok := stage14NDJSONDirs[parts[0]]; !ok {
		return nil
	}
	data, err := stage14ReadFileBounded(absolute, maxBytes)
	if err != nil {
		return err
	}
	_, recovered, err := decodeNDJSON[map[string]any](data)
	if err != nil {
		return fmt.Errorf("%w: invalid NDJSON in %s: %v", ErrInvalidSnapshot, relative, err)
	}
	if recovered {
		return fmt.Errorf("%w: incomplete NDJSON in %s: %v", ErrInvalidSnapshot, relative, ErrNDJSONCorrupt)
	}
	return nil
}

func stage14SyncTree(root string, maxFiles int) error {
	entries, err := stage14ScanSnapshotTree(root, maxFiles)
	if err != nil {
		return err
	}
	directories := make([]string, 0)
	for _, entry := range entries {
		if entry.isDir {
			directories = append(directories, entry.path)
			continue
		}
		file, _, err := openVerifiedEntry(entry.path, false)
		if err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
	}
	sort.Slice(directories, func(i, j int) bool {
		return strings.Count(directories[i], string(filepath.Separator)) > strings.Count(directories[j], string(filepath.Separator))
	})
	for _, directory := range directories {
		if err := platform.SyncDir(directory); err != nil {
			return err
		}
	}
	return platform.SyncDir(root)
}

type stage14TreeEntry struct {
	path  string
	isDir bool
}

func stage14ScanSnapshotTree(root string, maxFiles int) ([]stage14TreeEntry, error) {
	entries := make([]stage14TreeEntry, 0)
	files := 0
	directories := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEncountered, path)
		}
		if info.IsDir() {
			directories++
			if directories > maxFiles+1 {
				return stage14LimitError("snapshot directory count exceeds limit")
			}
			entries = append(entries, stage14TreeEntry{path: path, isDir: true})
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: unsupported snapshot entry %s", ErrInvalidSnapshot, path)
		}
		files++
		if files > maxFiles+1 { // manifest.json is not a managed data file
			return stage14LimitError("snapshot file count exceeds limit")
		}
		entries = append(entries, stage14TreeEntry{path: path})
		return nil
	})
	return entries, err
}

func stage14RollbackSnapshotRoot(root string, rootCreated bool, createdTopLevel map[string]struct{}) error {
	if root == "" {
		return nil
	}
	var cleanupErr error
	if rootCreated {
		cleanupErr = os.RemoveAll(root)
	} else {
		paths := make([]string, 0, len(createdTopLevel))
		for path := range createdTopLevel {
			paths = append(paths, path)
		}
		sort.Sort(sort.Reverse(sort.StringSlice(paths)))
		for _, path := range paths {
			if err := os.RemoveAll(path); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
		if err := platform.SyncDir(root); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	if err := platform.SyncDir(filepath.Dir(root)); err != nil {
		cleanupErr = errors.Join(cleanupErr, err)
	}
	return cleanupErr
}

func stage14AcquireRestoreGuard(targetRoot string) (func(), error) {
	key := cleanPath(targetRoot)
	if parent, err := filepath.EvalSymlinks(filepath.Dir(key)); err == nil {
		key = filepath.Join(parent, filepath.Base(key))
	}
	stage14RestoreGuardsMu.Lock()
	defer stage14RestoreGuardsMu.Unlock()
	if _, ok := stage14RestoreHeld[key]; ok {
		return nil, ErrStateActive
	}
	stage14RestoreHeld[key] = struct{}{}
	released := false
	return func() {
		stage14RestoreGuardsMu.Lock()
		defer stage14RestoreGuardsMu.Unlock()
		if !released {
			released = true
			delete(stage14RestoreHeld, key)
		}
	}, nil
}

func stage14ReadHeader(path string, maxBytes int64) (domain.StoreHeader, map[string]json.RawMessage, error) {
	raw, err := stage14ReadRawObject(path, maxBytes)
	if err != nil {
		return domain.StoreHeader{}, nil, err
	}
	var header domain.StoreHeader
	for key, target := range map[string]any{
		"schema_version":   &header.SchemaVersion,
		"deployment_id":    &header.DeploymentID,
		"activation_epoch": &header.ActivationEpoch,
		"updated_at":       &header.UpdatedAt,
	} {
		value, ok := raw[key]
		if !ok {
			return domain.StoreHeader{}, nil, fmt.Errorf("%w: %s is missing %s", ErrInvalidSnapshot, path, key)
		}
		if err := json.Unmarshal(value, target); err != nil {
			return domain.StoreHeader{}, nil, fmt.Errorf("%w: %s has invalid %s", ErrInvalidSnapshot, path, key)
		}
	}
	return header, raw, nil
}

func stage14RequireArrayPayload(path string, raw map[string]json.RawMessage) error {
	keys := map[string]string{
		"messages.json":          "messages",
		"idempotency.json":       "records",
		"approval-payloads.json": "payloads",
	}
	key := keys[path]
	value, ok := raw[key]
	if !ok {
		return fmt.Errorf("%w: %s is missing %s", ErrInvalidSnapshot, path, key)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(value, &items); err != nil {
		return fmt.Errorf("%w: %s %s must be an array", ErrInvalidSnapshot, path, key)
	}
	return nil
}

func stage14ValidateIdentity(path, deploymentID string, epoch int, version VersionStore) error {
	if deploymentID != version.DeploymentID || epoch != version.ActivationEpoch {
		return fmt.Errorf("%w: %s deployment identity mismatch", ErrInvalidSnapshot, path)
	}
	return nil
}

func stage14CatalogError(path string, readErr, validationErr error) error {
	if readErr != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalidSnapshot, path, readErr)
	}
	if validationErr != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalidSnapshot, path, validationErr)
	}
	return nil
}

func stage14RejectPendingTransaction(manifest SnapshotManifest) error {
	for _, file := range manifest.Files {
		if file.Path == "catalog-transaction.json" {
			return fmt.Errorf("%w: %s: catalog-transaction.json", ErrInvalidSnapshot, pendingCatalogTxnErrorText)
		}
	}
	return nil
}

func stage14CheckFileSize(path string, maxBytes int64) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return stage14LimitError("manifest exceeds max bytes")
	}
	return nil
}

func stage14CheckManifestSize(manifest SnapshotManifest, maxBytes int64) error {
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if int64(len(encoded))+1 > maxBytes {
		return stage14LimitError("manifest exceeds max bytes")
	}
	return nil
}

func stage14ManifestTotalBytes(root string, manifest SnapshotManifest, limits stage14SnapshotLimits) (int64, error) {
	total := int64(0)
	for _, file := range manifest.Files {
		_, size, err := stage14HashFileBounded(filepath.Join(root, filepath.FromSlash(file.Path)), limits.maxFileBytes)
		if err != nil {
			return 0, err
		}
		total, err = stage14AddBounded(total, size, limits.maxBytes)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func stage14AddBounded(total, size, max int64) (int64, error) {
	if size < 0 || total > max-size {
		return 0, stage14LimitError("snapshot total bytes exceed limit")
	}
	return total + size, nil
}

func stage14LimitPlusOne(limit int64) int64 {
	if limit == math.MaxInt64 {
		return limit
	}
	return limit + 1
}

func stage14LimitError(message string) error {
	return fmt.Errorf("%w: %s", ErrInvalidSnapshot, message)
}

func stage14CallFailureInjector(injector func(string) error, stage string) error {
	if injector == nil {
		return nil
	}
	return injector(stage)
}

func stage14NextTimestamp(now time.Time, previous string) string {
	next := now.UTC().Truncate(time.Second)
	if parsed, err := time.Parse(time.RFC3339, previous); err == nil && !next.After(parsed) {
		next = parsed.UTC().Add(time.Second)
	}
	return next.Format(time.RFC3339)
}

func stage14RawJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

func stage14IsProcessOwnership(path string) bool {
	path = filepath.ToSlash(path)
	return strings.HasPrefix(path, "events/") && strings.HasSuffix(path, ".ownership.json")
}

func stage14RecordTopLevel(paths map[string]struct{}, root, relative string) {
	parts := strings.Split(filepath.Clean(relative), string(filepath.Separator))
	if len(parts) > 0 && parts[0] != "." && parts[0] != "" {
		paths[filepath.Join(root, parts[0])] = struct{}{}
	}
}

func stage14PathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
