package store

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"strings"
	"sync"

	"github.com/sdougbrown/derby/bridge/internal/domain"
)

var errInvalidSessionID = errors.New("the session id is not a plain name")

func validateSessionID(id string) error {
	if id == "" || id == "." || id == ".." {
		return errInvalidSessionID
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return errInvalidSessionID
	}
	return nil
}

// Binding records a Derby session's project and visibility. Sessions created
// outside Derby have no binding.
type Binding struct {
	ProjectID string `json:"project_id,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Placement string `json:"placement,omitempty"`
	Dir       string `json:"dir,omitempty"`
	RoomID    string `json:"room_id,omitempty"`
	Deleted   bool   `json:"deleted,omitempty"`
}

type Bindings struct {
	path string
	mu   sync.Mutex
	rows map[string]Binding // immutable after publication
}

func OpenBindings(path string) (*Bindings, error) {
	rows := make(map[string]Binding)
	if err := verifyPrivateRegularFile(path, "session bindings"); err == nil {
		rows, err = ReadJSON[map[string]Binding](path)
		if err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, errors.New("session bindings must be an object")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for id, row := range rows {
		if err := validateSessionID(id); err != nil {
			return nil, err
		}
		if row.ProjectID != "" {
			if err := domain.ValidateProjectID("project_id", row.ProjectID); err != nil {
				return nil, err
			}
		}
	}
	return &Bindings{path: path, rows: rows}, nil
}

// View pins one visibility snapshot for a list or batch. The returned lookup
// stays valid without holding a lock across the caller's DAO operations.
func (b *Bindings) View() func(string) (Binding, bool) {
	b.mu.Lock()
	rows := b.rows
	b.mu.Unlock()
	return func(id string) (Binding, bool) {
		row, ok := rows[id]
		return row, ok
	}
}

func (b *Bindings) Lookup(id string) (Binding, bool) { return b.View()(id) }

func (b *Bindings) Publish(id, projectID, dir string) error {
	return b.PublishWithHarness(id, projectID, dir, "")
}

// PublishWithHarness records a session binding with its harness selector.
func (b *Bindings) PublishWithHarness(id, projectID, dir, harness string) error {
	return b.PublishWithHarnessPlacement(id, projectID, dir, harness, "")
}

// PublishWithHarnessPlacement records a session binding with its harness
// selector and optional placement id.
func (b *Bindings) PublishWithHarnessPlacement(id, projectID, dir, harness, placement string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.rows[id]; ok {
		return fmt.Errorf("session %s already has a binding", id)
	}
	return b.write(id, Binding{ProjectID: projectID, Harness: harness, Placement: placement, Dir: dir})
}

// PublishForRoom records a session binding created for a room head.
func (b *Bindings) PublishForRoom(id, projectID, dir, harness, placement, roomID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.rows[id]; ok {
		return fmt.Errorf("session %s already has a binding", id)
	}
	return b.write(id, Binding{ProjectID: projectID, Harness: harness, Placement: placement, Dir: dir, RoomID: roomID})
}

// SetRoom records the room that owns an existing standalone session.
func (b *Bindings) SetRoom(id, roomID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	row, ok := b.rows[id]
	if !ok {
		return fmt.Errorf("session %s has no binding", id)
	}
	if row.Deleted || row.RoomID == roomID {
		return nil
	}
	row.RoomID = roomID
	return b.write(id, row)
}

// BackfillDir records the directory for an existing binding whose Dir is empty.
func (b *Bindings) BackfillDir(id, dir string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	row, ok := b.rows[id]
	if !ok || row.Deleted || row.Dir != "" || dir == "" {
		return nil
	}
	row.Dir = dir
	return b.write(id, row)
}

// BackfillDirs atomically records directories for all existing bindings whose
// Dir is empty, writing bindings.json at most once.
func (b *Bindings) BackfillDirs(dirs map[string]string) error {
	if len(dirs) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var next map[string]Binding
	for id, dir := range dirs {
		if dir == "" {
			continue
		}
		row, ok := b.rows[id]
		if !ok || row.Deleted || row.Dir != "" {
			continue
		}
		if next == nil {
			next = maps.Clone(b.rows)
		}
		row.Dir = dir
		next[id] = row
	}
	if next == nil {
		return nil
	}
	if err := WriteJSONAtomic(b.path, next); err != nil {
		return err
	}
	b.rows = next
	return nil
}

// Hide durably records an id as never listed, even when no binding exists.
func (b *Bindings) Hide(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	row := b.rows[id]
	if row.Deleted {
		return nil
	}
	row.Deleted = true
	return b.write(id, row)
}

// Delete changes visibility without removing the native record or the binding.
func (b *Bindings) Delete(id string) (known bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	row, known := b.rows[id]
	if !known || row.Deleted {
		return known, nil
	}
	row.Deleted = true
	return true, b.write(id, row)
}

func (b *Bindings) write(id string, row Binding) error {
	next := maps.Clone(b.rows)
	next[id] = row
	if err := WriteJSONAtomic(b.path, next); err != nil {
		return err
	}
	b.rows = next
	return nil
}
