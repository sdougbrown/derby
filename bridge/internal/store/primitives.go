package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
)

var (
	ErrLockHeld      = errors.New("state root lock already held")
	ErrNDJSONCorrupt = errors.New("ndjson file is corrupt")
)

type pathMutexEntry struct {
	mu   sync.Mutex
	refs int
}

var pathMutexes = struct {
	sync.Mutex
	entries map[string]*pathMutexEntry
}{entries: make(map[string]*pathMutexEntry)}

type StateRootLock struct {
	path string
	file *os.File
}

type ModeMismatchError struct {
	Path string
	Want os.FileMode
	Got  os.FileMode
}

func (e ModeMismatchError) Error() string {
	return fmt.Sprintf("%s mode %04o, want %04o", e.Path, e.Got, e.Want)
}

type StartupCatalogPaths struct {
	Version       string
	Backends      string
	RunPresets    string
	Conversations string
	Work          string
	Projects      string
	Tasks         string
	Automations   string
	Approvals     string
}

type CatalogSpec struct {
	Name     string
	Path     string
	Validate func(string) error
}

type NDJSONResult[T any] struct {
	Records   []T
	Recovered bool
}

func AcquireStateRootLock(stateRoot string) (*StateRootLock, error) {
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		return nil, err
	}
	rootInfo, err := os.Lstat(stateRoot)
	if err != nil {
		return nil, err
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, fmt.Errorf("state root must be a non-symlink directory: %s", stateRoot)
	}
	if !platform.OwnedByCurrentUser(rootInfo) {
		return nil, fmt.Errorf("state root must be owned by the current user: %s", stateRoot)
	}
	path := filepath.Join(stateRoot, ".derby.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	closeWithError := func(err error) (*StateRootLock, error) {
		_ = file.Close()
		return nil, err
	}
	fileInfo, err := file.Stat()
	if err != nil {
		return closeWithError(err)
	}
	if !fileInfo.Mode().IsRegular() || fileInfo.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(fileInfo) {
		return closeWithError(fmt.Errorf("state root lock must be a current-user-owned private regular file: %s", path))
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return closeWithError(fmt.Errorf("%w: %v", ErrLockHeld, err))
	}
	pathInfo, err := os.Lstat(path)
	if err != nil || pathInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(fileInfo, pathInfo) {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		if err == nil {
			err = fmt.Errorf("state root lock identity changed while acquiring: %s", path)
		}
		return closeWithError(err)
	}
	return &StateRootLock{path: path, file: file}, nil
}

func (l *StateRootLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

func ReadJSON[T any](path string) (T, error) {
	var value T
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := decodeExactJSON(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func WriteJSONAtomic(path string, value any) error {
	return withPathLock(path, func() error {
		return writeJSONAtomicUnlocked(path, value)
	})
}

// WriteFileAtomic durably replaces a private managed file. It writes a unique
// same-directory temporary file, fsyncs it, renames it, then fsyncs the parent.
func WriteFileAtomic(path string, data []byte) error {
	return withPathLock(path, func() error {
		return writeAtomic(path, data)
	})
}

func UpdateJSON[T any](path string, zero T, update func(*T) error) error {
	return withPathLock(path, func() error {
		current := zero
		if _, err := os.Stat(path); err == nil {
			loaded, err := ReadJSON[T](path)
			if err != nil {
				return err
			}
			current = loaded
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := update(&current); err != nil {
			return err
		}
		return writeJSONAtomicUnlocked(path, current)
	})
}

func ReadNDJSON[T any](path string) (NDJSONResult[T], error) {
	var zero NDJSONResult[T]
	data, err := os.ReadFile(path)
	if err != nil {
		return zero, err
	}
	records, recovered, err := decodeNDJSON[T](data)
	if err != nil {
		return zero, err
	}
	return NDJSONResult[T]{Records: records, Recovered: recovered}, nil
}

func RecoverNDJSON[T any](path string) (NDJSONResult[T], error) {
	var result NDJSONResult[T]
	err := withPathLock(path, func() error {
		loaded, err := ReadNDJSON[T](path)
		if err != nil {
			return err
		}
		result = loaded
		if !loaded.Recovered {
			return nil
		}
		return writeNDJSONAtomicUnlocked(path, loaded.Records)
	})
	return result, err
}

func AppendNDJSON[T any](path string, records ...T) error {
	return withPathLock(path, func() error {
		current := []T{}
		if _, err := os.Stat(path); err == nil {
			loaded, err := ReadNDJSON[T](path)
			if err != nil {
				return err
			}
			current = loaded.Records
		} else if !os.IsNotExist(err) {
			return err
		}
		current = append(current, records...)
		return writeNDJSONAtomicUnlocked(path, current)
	})
}

// AppendValidatedNDJSON appends and fsyncs records without rewriting retained
// history. The caller must first validate/recover the complete existing stream;
// this function still refuses symlinks and partial tails.
func AppendValidatedNDJSON[T any](path string, records ...T) error {
	return withPathLock(path, func() error {
		var encoded bytes.Buffer
		for _, record := range records {
			line, err := json.Marshal(record)
			if err != nil {
				return err
			}
			encoded.Write(line)
			encoded.WriteByte('\n')
		}
		if encoded.Len() == 0 {
			return nil
		}
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		dirInfo, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || !platform.OwnedByCurrentUser(dirInfo) {
			return fmt.Errorf("validated NDJSON directory is unsafe (mode=%s owner=%t)", dirInfo.Mode(), platform.OwnedByCurrentUser(dirInfo))
		}
		if dirInfo.Mode().Perm() != 0o700 {
			if err := os.Chmod(dir, 0o700); err != nil {
				return err
			}
		}
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
				return fmt.Errorf("validated NDJSON path is unsafe")
			}
			if info.Size() > 0 {
				file, err := os.Open(path)
				if err != nil {
					return err
				}
				last := []byte{0}
				_, readErr := file.ReadAt(last, info.Size()-1)
				closeErr := file.Close()
				if readErr != nil {
					return readErr
				}
				if closeErr != nil {
					return closeErr
				}
				if last[0] != '\n' {
					return fmt.Errorf("%w: validated stream has a partial tail", ErrNDJSONCorrupt)
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return err
		}
		openedInfo, err := file.Stat()
		if err != nil || !openedInfo.Mode().IsRegular() || openedInfo.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(openedInfo) {
			_ = file.Close()
			return fmt.Errorf("validated NDJSON path changed during append")
		}
		cleanup := func(result error) error {
			closeErr := file.Close()
			if result != nil {
				return result
			}
			return closeErr
		}
		if _, err := file.Write(encoded.Bytes()); err != nil {
			return cleanup(err)
		}
		if err := file.Sync(); err != nil {
			return cleanup(err)
		}
		if err := cleanup(nil); err != nil {
			return err
		}
		return platform.SyncDir(dir)
	})
}

func WriteNDJSONAtomic[T any](path string, records []T) error {
	return withPathLock(path, func() error {
		return writeNDJSONAtomicUnlocked(path, records)
	})
}

func CheckMode(path string, want os.FileMode) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	got := info.Mode().Perm()
	if got != want {
		return ModeMismatchError{Path: path, Want: want, Got: got}
	}
	return nil
}

func RepairMode(path string, want os.FileMode) error {
	if err := os.Chmod(path, want); err != nil {
		return err
	}
	return CheckMode(path, want)
}

func ValidateStartupCatalogs(paths StartupCatalogPaths) error {
	if err := ValidateCatalogs(
		CatalogSpec{Name: "version", Path: paths.Version, Validate: validateVersionCatalogFile},
		CatalogSpec{Name: "backends", Path: paths.Backends, Validate: validateBackendsCatalogFile},
		CatalogSpec{Name: "run_presets", Path: paths.RunPresets, Validate: validateRunPresetsCatalogFile},
		CatalogSpec{Name: "conversations", Path: paths.Conversations, Validate: validateConversationsCatalogFile},
		CatalogSpec{Name: "work", Path: paths.Work, Validate: validateWorkCatalogFile},
		CatalogSpec{Name: "projects", Path: paths.Projects, Validate: validateProjectsCatalogFile},
		CatalogSpec{Name: "tasks", Path: paths.Tasks, Validate: validateTasksCatalogFile},
		CatalogSpec{Name: "automations", Path: paths.Automations, Validate: validateAutomationsCatalogFile},
		CatalogSpec{Name: "approvals", Path: paths.Approvals, Validate: validateApprovalsCatalogFile},
	); err != nil {
		return err
	}
	if _, err := os.Stat(paths.Version); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	version, err := ReadJSON[VersionStore](paths.Version)
	if err != nil {
		return err
	}
	for _, catalog := range []struct{ name, path string }{
		{name: "backends", path: paths.Backends}, {name: "run_presets", path: paths.RunPresets},
		{name: "conversations", path: paths.Conversations}, {name: "work", path: paths.Work},
		{name: "projects", path: paths.Projects}, {name: "tasks", path: paths.Tasks},
		{name: "automations", path: paths.Automations}, {name: "approvals", path: paths.Approvals},
	} {
		if err := validateCatalogDeploymentIdentity(catalog.name, catalog.path, version); err != nil {
			return err
		}
	}
	return nil
}

func validateCatalogDeploymentIdentity(name, path string, version VersionStore) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	var header domain.StoreHeader
	if err := json.Unmarshal(content, &header); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if header.DeploymentID != version.DeploymentID || header.ActivationEpoch != version.ActivationEpoch {
		return fmt.Errorf("%s: deployment identity does not match version.json", name)
	}
	return nil
}

func ValidateCatalogs(specs ...CatalogSpec) error {
	for _, spec := range specs {
		if strings.TrimSpace(spec.Path) == "" || spec.Validate == nil {
			continue
		}
		if _, err := os.Stat(spec.Path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return fmt.Errorf("%s: %w", spec.Name, err)
		}
		if err := spec.Validate(spec.Path); err != nil {
			return fmt.Errorf("%s: %w", spec.Name, err)
		}
	}
	return nil
}

func validateVersionCatalogFile(path string) error {
	value, err := ReadJSON[VersionStore](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateBackendsCatalogFile(path string) error {
	value, err := ReadJSON[BackendCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateRunPresetsCatalogFile(path string) error {
	value, err := ReadJSON[RunPresetCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateConversationsCatalogFile(path string) error {
	value, err := ReadJSON[ConversationCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateWorkCatalogFile(path string) error {
	value, err := ReadJSON[WorkCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateProjectsCatalogFile(path string) error {
	value, err := ReadJSON[ProjectCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateTasksCatalogFile(path string) error {
	value, err := ReadJSON[TaskCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateAutomationsCatalogFile(path string) error {
	value, err := ReadJSON[AutomationCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func validateApprovalsCatalogFile(path string) error {
	value, err := ReadJSON[ApprovalCatalog](path)
	if err != nil {
		return err
	}
	return value.Validate()
}

func withPathLock(path string, fn func() error) error {
	pathMutexes.Lock()
	entry := pathMutexes.entries[path]
	if entry == nil {
		entry = &pathMutexEntry{}
		pathMutexes.entries[path] = entry
	}
	entry.refs++
	pathMutexes.Unlock()

	entry.mu.Lock()
	defer func() {
		entry.mu.Unlock()
		pathMutexes.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(pathMutexes.entries, path)
		}
		pathMutexes.Unlock()
	}()
	return fn()
}

func writeJSONAtomicUnlocked(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(path, data)
}

func writeNDJSONAtomicUnlocked[T any](path string, records []T) error {
	var buf bytes.Buffer
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return writeAtomic(path, buf.Bytes())
}

func writeAtomic(path string, data []byte) error {
	return writeAtomicWithRename(path, data, os.Rename)
}

func writeAtomicWithRename(path string, data []byte, rename func(string, string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	cleanup := func(closeErr error) error {
		_ = file.Close()
		_ = os.Remove(tempPath)
		return closeErr
	}
	if err := file.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	if _, err := file.Write(data); err != nil {
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		return cleanup(err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return platform.SyncDir(dir)
}

func decodeExactJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fmt.Errorf("json must contain a single value")
		}
		return err
	}
	return nil
}

func decodeNDJSON[T any](data []byte) ([]T, bool, error) {
	if len(data) == 0 {
		return nil, false, nil
	}
	segments := bytes.Split(data, []byte{'\n'})
	hasTrailingNewline := len(data) > 0 && data[len(data)-1] == '\n'
	records := make([]T, 0, len(segments))
	recovered := false
	for index, segment := range segments {
		if len(segment) == 0 {
			if hasTrailingNewline && index == len(segments)-1 {
				continue
			}
			return nil, false, fmt.Errorf("%w: blank line %d", ErrNDJSONCorrupt, index+1)
		}
		line := bytes.TrimSuffix(segment, []byte{'\r'})
		var record T
		if err := decodeExactJSON(line, &record); err != nil {
			isLastPartial := !hasTrailingNewline && index == len(segments)-1 && isPartialJSON(err)
			if isLastPartial {
				recovered = true
				break
			}
			return nil, false, fmt.Errorf("%w at line %d: %v", ErrNDJSONCorrupt, index+1, err)
		}
		records = append(records, record)
	}
	return records, recovered, nil
}

func isPartialJSON(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "unexpected EOF")
}
