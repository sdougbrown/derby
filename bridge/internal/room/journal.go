package room

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	creatingPrefix = ".creating-"
	metaFile       = "meta.json"
	journalFile    = "journal.ndjson"
)

// storedHead is the persisted head configuration written to meta.json.
// Derived runtime fields (Steer, QueuedCount) live only on wire Head views.
type storedHead struct {
	Name       string `json:"name"`
	SessionID  string `json:"session_id"`
	Harness    string `json:"harness"`
	Model      string `json:"model,omitempty"`
	Reasoning  string `json:"reasoning,omitempty"`
	Placement  string `json:"placement,omitempty"`
	Role       string `json:"role,omitempty"`
	Status     string `json:"status"`
	ActiveTool string `json:"active_tool,omitempty"`
}

func (h storedHead) toHead() Head {
	return Head{
		Name:       h.Name,
		SessionID:  h.SessionID,
		Harness:    h.Harness,
		Model:      h.Model,
		Reasoning:  h.Reasoning,
		Placement:  h.Placement,
		Role:       h.Role,
		Status:     h.Status,
		ActiveTool: h.ActiveTool,
	}
}

type roomMeta struct {
	RoomID         string            `json:"room_id"`
	Name           string            `json:"name"`
	ProjectID      string            `json:"project_id,omitempty"`
	WorkingDir     string            `json:"working_dir"`
	MaxDepth       int               `json:"max_depth"`
	MaxAuto        int               `json:"max_auto"`
	ParallelFanout bool              `json:"parallel_fanout"`
	Heads          []storedHead      `json:"heads"`
	HandoffSeeds   map[string]string `json:"handoff_seeds,omitempty"`
	CreatedAt      string            `json:"created_at"`
	UpdatedAt      string            `json:"updated_at"`
	Deleted        bool              `json:"deleted,omitempty"`
}

type roomJournal struct {
	dir  string
	path string
}

func ensureRoomDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return store.EnsurePrivateDirectory(path)
}

func createRoomDir(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	if err := store.EnsurePrivateDirectory(path); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func verifyPrivateFile(path, name string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symlink", name)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	if !platform.OwnedByCurrentUser(info) {
		return nil, fmt.Errorf("%s is not owned by the current user", name)
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("%s mode %04o, want 0600", name, info.Mode().Perm())
	}
	return info, nil
}

func readRoomMeta(dir string) (roomMeta, error) {
	var meta roomMeta
	path := filepath.Join(dir, metaFile)
	if _, err := verifyPrivateFile(path, metaFile); err != nil {
		return meta, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return meta, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&meta); err != nil {
		return meta, fmt.Errorf("%s: %w", metaFile, err)
	}
	if dec.More() {
		return meta, fmt.Errorf("%s: trailing data", metaFile)
	}
	return meta, nil
}

func writeRoomMeta(dir string, meta *roomMeta) error {
	path := filepath.Join(dir, metaFile)
	if err := verifyExistingMetaTarget(path); err != nil {
		return err
	}
	return store.WriteJSONAtomic(path, meta)
}

func verifyExistingMetaTarget(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("%s is not a private regular file", path)
	}
	return nil
}

func newRoomJournal(dir string) *roomJournal {
	return &roomJournal{dir: dir, path: filepath.Join(dir, journalFile)}
}

func openRoomJournal(dir string) (*roomJournal, []Event, map[string]int, int64, error) {
	journal := newRoomJournal(dir)
	path := journal.path
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return journal, []Event{}, map[string]int{}, 1, nil
	}
	if err != nil {
		return nil, nil, nil, 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !platform.OwnedByCurrentUser(info) || info.Mode().Perm() != 0o600 {
		return nil, nil, nil, 0, fmt.Errorf("%s is not a private regular file", journalFile)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	validSize := len(data)
	if validSize > 0 && data[validSize-1] != '\n' {
		if idx := bytes.LastIndexByte(data, '\n'); idx >= 0 {
			validSize = idx + 1
		} else {
			validSize = 0
		}
	}
	events := []Event{}
	counts := map[string]int{}
	var lastSeq int64
	if validSize > 0 {
		body := data[:validSize]
		lines := bytes.Split(body[:len(body)-1], []byte{'\n'})
		for i, line := range lines {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				return nil, nil, nil, 0, fmt.Errorf("%s line %d: empty line", journalFile, i+1)
			}
			var ev Event
			if err := json.Unmarshal(line, &ev); err != nil {
				return nil, nil, nil, 0, fmt.Errorf("%s line %d: %w", journalFile, i+1, err)
			}
			if ev.ID == "" || ev.Kind == "" {
				return nil, nil, nil, 0, fmt.Errorf("%s line %d: incomplete event", journalFile, i+1)
			}
			if ev.Seq <= lastSeq {
				return nil, nil, nil, 0, fmt.Errorf("%s line %d: seq %d is not increasing", journalFile, i+1, ev.Seq)
			}
			lastSeq = ev.Seq
			counts[authorPrefix(ev.Kind, ev.Author)]++
			events = append(events, ev)
		}
	}
	if validSize != len(data) {
		if err := truncateJournal(path, int64(validSize)); err != nil {
			return nil, nil, nil, 0, err
		}
	}
	nextSeq := lastSeq + 1
	if nextSeq < 1 {
		nextSeq = 1
	}
	return journal, events, counts, nextSeq, nil
}

func truncateJournal(path string, size int64) error {
	file, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if err := file.Truncate(size); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func (j *roomJournal) append(ev Event) error {
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if info, err := os.Lstat(j.path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !platform.OwnedByCurrentUser(info) || info.Mode().Perm() != 0o600 {
			return fmt.Errorf("%s is not a private regular file", journalFile)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	cleanup := func(result error) error {
		closeErr := file.Close()
		if result != nil {
			return result
		}
		return closeErr
	}
	info, err := file.Stat()
	if err != nil {
		return cleanup(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !platform.OwnedByCurrentUser(info) {
		return cleanup(fmt.Errorf("%s is not a private regular file", journalFile))
	}
	if _, err := file.Write(line); err != nil {
		return cleanup(err)
	}
	if err := file.Sync(); err != nil {
		return cleanup(err)
	}
	if err := cleanup(nil); err != nil {
		return err
	}
	if err := platform.SyncDir(j.dir); err != nil {
		return err
	}
	return nil
}

func authorPrefix(kind, author string) string {
	switch kind {
	case KindHumanInput:
		return "H"
	case KindGovernor:
		return "G"
	case KindSystem:
		return "S"
	default:
		return author
	}
}

func eventBodyLine(ev Event) string {
	body := strings.TrimSpace(ev.Body)
	return fmt.Sprintf("[%s | %s] %s", ev.ID, ev.Author, body)
}
