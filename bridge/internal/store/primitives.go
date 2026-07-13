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

var pathMutexes sync.Map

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
	path := filepath.Join(stateRoot, ".derby.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("%w: %v", ErrLockHeld, err)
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
	muValue, _ := pathMutexes.LoadOrStore(path, &sync.Mutex{})
	mu := muValue.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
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
	if err := os.Rename(tempPath, path); err != nil {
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
