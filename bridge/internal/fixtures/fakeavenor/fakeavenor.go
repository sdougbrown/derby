package fakeavenor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Options struct {
	StateRoot   string
	ProjectRoot string
}

type Manifest struct {
	StateRoot   string    `json:"state_root"`
	ProjectRoot string    `json:"project_root"`
	SocketPath  string    `json:"socket_path"`
	EventsPath  string    `json:"events_path"`
	CreatedAt   time.Time `json:"created_at"`
}

type Process struct {
	StateRoot    string
	ProjectRoot  string
	SocketPath   string
	EventsPath   string
	ManifestPath string
	tempState    bool
	tempProject  bool
}

func NewProcess(opts Options) (*Process, error) {
	stateRoot, tempState, err := ensureRoot(opts.StateRoot, "derby-fake-avenor-state-*")
	if err != nil {
		return nil, err
	}
	projectRoot, tempProject, err := ensureRoot(opts.ProjectRoot, "derby-fake-avenor-project-*")
	if err != nil {
		if tempState {
			_ = os.RemoveAll(stateRoot)
		}
		return nil, err
	}
	cleanupTemporaryRoots := func() {
		if tempState {
			_ = os.RemoveAll(stateRoot)
		}
		if tempProject {
			_ = os.RemoveAll(projectRoot)
		}
	}

	if err := os.MkdirAll(filepath.Join(stateRoot, "control"), 0o700); err != nil {
		cleanupTemporaryRoots()
		return nil, err
	}

	proc := &Process{
		StateRoot:    stateRoot,
		ProjectRoot:  projectRoot,
		SocketPath:   filepath.Join(stateRoot, "control", "avenor.sock"),
		EventsPath:   filepath.Join(stateRoot, "events.ndjson"),
		ManifestPath: filepath.Join(stateRoot, "manifest.json"),
		tempState:    tempState,
		tempProject:  tempProject,
	}

	manifest := Manifest{
		StateRoot:   proc.StateRoot,
		ProjectRoot: proc.ProjectRoot,
		SocketPath:  proc.SocketPath,
		EventsPath:  proc.EventsPath,
		CreatedAt:   time.Now().UTC(),
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		cleanupTemporaryRoots()
		return nil, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(proc.ManifestPath, data, 0o600); err != nil {
		cleanupTemporaryRoots()
		return nil, err
	}
	return proc, nil
}

func (p *Process) EmitEvent(event string) error {
	trimmed := strings.TrimRight(event, "\n") + "\n"
	file, err := os.OpenFile(p.EventsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()

	_, err = file.WriteString(trimmed)
	return err
}

func (p *Process) Cleanup() error {
	if p.tempState {
		if err := os.RemoveAll(p.StateRoot); err != nil {
			return err
		}
	}
	if p.tempProject {
		if err := os.RemoveAll(p.ProjectRoot); err != nil {
			return err
		}
	}
	return nil
}

func ensureRoot(root, pattern string) (string, bool, error) {
	if strings.TrimSpace(root) == "" {
		created, err := os.MkdirTemp("", pattern)
		return created, true, err
	}
	cleaned := filepath.Clean(root)
	if err := os.MkdirAll(cleaned, 0o700); err != nil {
		return "", false, err
	}
	return cleaned, false, nil
}
