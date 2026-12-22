// Package placement loads the Avenor launch-wrapper policy Derby uses to
// offer and validate placed sessions. It mirrors Avenor's policy validation
// and resolution so derbyd and the supervisor agree on the accepted entries.
package placement

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

const (
	// EnvPolicy is the environment variable that names an explicit policy file.
	EnvPolicy = "AVENOR_MCP_LAUNCH_WRAPPER_POLICY"
	// FileName is the well-known policy file inside Avenor's config home.
	FileName = "launch-wrapper-policy.json"
	// MaxBytes bounds the policy file Derby will read.
	MaxBytes = 1 << 20
)

var launchWrapperIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// Placement is one named launch wrapper from the policy.
type Placement struct {
	ID          string
	Description string
	Argv        []string
	Paddock     bool
	ArgvHash    string
}

// Binding identifies the exact policy content a supervisor generation loaded.
type Binding struct {
	Path   string `json:"source_path"`
	SHA256 string `json:"sha256"`
}

// Policy is the loaded effective policy. When Loaded is false, Placements is
// empty; Path and SHA256 still identify the file that was examined so callers
// can detect a later change.
type Policy struct {
	Path           string
	SHA256         string
	Loaded         bool
	Placements     []Placement
	ValidatedBytes []byte `json:"-"`
}

// Binding returns the policy binding recorded with a supervisor generation.
func (p Policy) Binding() Binding {
	return Binding{Path: p.Path, SHA256: p.SHA256}
}

// Find returns the placement with the exact id.
func (p Policy) Find(id string) (Placement, bool) {
	for _, placement := range p.Placements {
		if placement.ID == id {
			return placement, true
		}
	}
	return Placement{}, false
}

// ResolvePath applies the effective policy path chain: Derby's explicit
// configuration, then AVENOR_MCP_LAUNCH_WRAPPER_POLICY, then the well-known
// file in avenorConfigHome. The boolean reports whether the path was named
// explicitly rather than being the implicit default.
func ResolvePath(configured string, getenv func(string) string, avenorConfigHome string) (string, bool) {
	if explicit := strings.TrimSpace(configured); explicit != "" {
		return explicit, true
	}
	if getenv != nil {
		if envPath := strings.TrimSpace(getenv(EnvPolicy)); envPath != "" {
			return envPath, true
		}
	}
	if avenorConfigHome != "" {
		return filepath.Join(avenorConfigHome, FileName), false
	}
	return "", false
}

type policyFile struct {
	AllowedArgv    [][]string           `json:"allowed_argv,omitempty"`
	LaunchWrappers []namedLaunchWrapper `json:"launch_wrappers,omitempty"`
}

type namedLaunchWrapper struct {
	ID          string   `json:"id"`
	Description string   `json:"description"`
	Argv        []string `json:"argv"`
}

// Load reads and validates the policy at path. A missing implicit policy is
// not an error and yields an unloaded Policy carrying its path. An explicit
// missing policy, a malformed policy, or an unreadable non-regular file is an
// error; the returned Policy still carries the path and the file hash when the
// bytes could be read.
func Load(path string, explicit bool) (Policy, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		if explicit {
			return Policy{}, errors.New("launch wrapper policy path is empty")
		}
		return Policy{}, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !explicit {
				return Policy{Path: path}, nil
			}
			return Policy{Path: path}, fmt.Errorf("launch wrapper policy not found: %s", path)
		}
		return Policy{Path: path}, fmt.Errorf("read launch wrapper policy: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Policy{Path: path}, fmt.Errorf("launch wrapper policy is not a regular file: %s", path)
	}
	if info.Size() > MaxBytes {
		return Policy{Path: path}, fmt.Errorf("launch wrapper policy exceeds %d bytes: %s", MaxBytes, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return Policy{Path: path}, fmt.Errorf("read launch wrapper policy: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, MaxBytes+1))
	closeErr := file.Close()
	if readErr != nil {
		return Policy{Path: path}, fmt.Errorf("read launch wrapper policy: %w", readErr)
	}
	if closeErr != nil {
		return Policy{Path: path}, fmt.Errorf("read launch wrapper policy: %w", closeErr)
	}
	if len(data) > MaxBytes {
		return Policy{Path: path}, fmt.Errorf("launch wrapper policy exceeds %d bytes: %s", MaxBytes, path)
	}
	policy := Policy{Path: path, SHA256: Hash(data)}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return policy, errors.New("launch wrapper policy must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var filePolicy policyFile
	if err := dec.Decode(&filePolicy); err != nil {
		return policy, fmt.Errorf("parse launch wrapper policy: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return policy, errors.New("parse launch wrapper policy: trailing data after JSON object")
	}
	if len(filePolicy.AllowedArgv) == 0 && len(filePolicy.LaunchWrappers) == 0 {
		return policy, errors.New("launch wrapper policy must contain allowed_argv or launch_wrappers")
	}
	for i, argv := range filePolicy.AllowedArgv {
		if err := validateArgv(fmt.Sprintf("allowed_argv entry %d", i), argv); err != nil {
			return policy, err
		}
	}
	seen := make(map[string]bool, len(filePolicy.LaunchWrappers))
	placements := make([]Placement, 0, len(filePolicy.LaunchWrappers))
	for i, wrapper := range filePolicy.LaunchWrappers {
		if !launchWrapperIDPattern.MatchString(wrapper.ID) {
			return policy, fmt.Errorf("launch_wrappers entry %d id must start with a letter or digit and contain only letters, digits, hyphens and underscores", i)
		}
		if seen[wrapper.ID] {
			return policy, fmt.Errorf("launch_wrappers: duplicate id %q", wrapper.ID)
		}
		seen[wrapper.ID] = true
		if strings.TrimSpace(wrapper.Description) == "" || strings.ContainsFunc(wrapper.Description, unicode.IsControl) {
			return policy, fmt.Errorf("launch wrapper %q description must be non-blank and contain no control characters", wrapper.ID)
		}
		if err := validateArgv(fmt.Sprintf("launch wrapper %q argv", wrapper.ID), wrapper.Argv); err != nil {
			return policy, err
		}
		placements = append(placements, Placement{
			ID:          wrapper.ID,
			Description: wrapper.Description,
			Argv:        append([]string(nil), wrapper.Argv...),
			Paddock:     filepath.Base(wrapper.Argv[0]) == "paddock",
			ArgvHash:    ArgvHash(wrapper.Argv),
		})
	}
	policy.Loaded = true
	policy.ValidatedBytes = data
	policy.Placements = placements
	return policy, nil
}

func validateArgv(field string, argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("%s is empty", field)
	}
	if !filepath.IsAbs(argv[0]) {
		return fmt.Errorf("%s executable must be an absolute path: %q", field, argv[0])
	}
	for i, element := range argv {
		if element == "" {
			return fmt.Errorf("%s element %d is empty", field, i)
		}
		if strings.ContainsRune(element, '\x00') {
			return fmt.Errorf("%s element %d contains a NUL byte", field, i)
		}
	}
	return nil
}

// Hash returns the lowercase hex SHA-256 of data.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ArgvHash returns a stable hash of one launch wrapper argv.
func ArgvHash(argv []string) string {
	canonical, _ := json.Marshal(argv)
	return Hash(canonical)
}
