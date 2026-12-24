package avenor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/placement"
)

const supervisorLaunchRecordName = "launch.json"

type supervisorLaunchRecord struct {
	CapabilityID string       `json:"capability_id"`
	EnvHash      string       `json:"env_hash"`
	Policy       launchPolicy `json:"policy"`
}

type launchPolicy struct {
	placement.Binding
	SnapshotPath string `json:"snapshot_path"`
}

// Ensure serializes snapshot creation and cleanup with supervisor replacement.
func (p launchPolicy) snapshot(data []byte) error {
	if p.SnapshotPath == "" {
		return nil
	}
	info, err := os.Lstat(p.SnapshotPath)
	if errors.Is(err, os.ErrNotExist) {
		return writeSupervisorFile(filepath.Dir(p.SnapshotPath), filepath.Base(p.SnapshotPath), data)
	}
	if err != nil {
		return err
	}
	if info.Mode() != 0600 || info.Size() != int64(len(data)) {
		return errors.New("invalid policy snapshot")
	}
	existing, err := os.ReadFile(p.SnapshotPath)
	if err != nil {
		return err
	}
	if placement.Hash(existing) != p.SHA256 {
		return errors.New("policy snapshot content mismatch")
	}
	return nil
}

var snapshotName = regexp.MustCompile(`^policy-[0-9a-f]{64}\.json$`)

func (p launchPolicy) pruneSnapshots(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.Type().IsRegular() && snapshotName.MatchString(entry.Name()) && path != p.SnapshotPath && path != p.Path {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}

// SanitizedEnv builds the minimal environment for a child process owned by
// derbyd: PATH, HOME and XDG_RUNTIME_DIR, then fixed base entries, then sorted
// ExtraEnv entries whose names are not reserved by derbyd.
func SanitizedEnv(env map[string]string, base []string, extra map[string]string) ([]string, error) {
	value := func(key string) string {
		if env != nil {
			if override, ok := env[key]; ok {
				return override
			}
		}
		return os.Getenv(key)
	}
	result := []string{
		"PATH=" + value("PATH"),
		"HOME=" + value("HOME"),
		"XDG_RUNTIME_DIR=" + value("XDG_RUNTIME_DIR"),
	}
	result = append(result, base...)
	for _, name := range extraEnvNames(extra) {
		if !allowedChildEnvName(name) {
			continue
		}
		result = append(result, name+"="+extra[name])
	}
	for _, entry := range result {
		if strings.ContainsAny(entry, "\x00\n") {
			return nil, errors.New("invalid supervisor environment line")
		}
	}
	return result, nil
}

func allowedChildEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !(i > 0 && isDigit) {
			return false
		}
	}
	if name == "PATH" || name == "HOME" || name == "XDG_RUNTIME_DIR" || strings.HasPrefix(name, "AVENOR_") {
		return false
	}
	return true
}

func extraEnvNames(extra map[string]string) []string {
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func extraEnvHash(extra map[string]string) string {
	digest := sha256.New()
	for _, name := range extraEnvNames(extra) {
		digest.Write([]byte(name))
		digest.Write([]byte{'='})
		digest.Write([]byte(extra[name]))
		digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func writeSupervisorLaunch(avenorDir string, record supervisorLaunchRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeSupervisorFile(avenorDir, supervisorLaunchRecordName, data)
}

func writeSupervisorFile(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func readSupervisorLaunch(avenorDir string) (supervisorLaunchRecord, bool, error) {
	data, err := os.ReadFile(filepath.Join(avenorDir, supervisorLaunchRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return supervisorLaunchRecord{}, false, nil
	}
	if err != nil {
		return supervisorLaunchRecord{}, false, err
	}
	var record supervisorLaunchRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return supervisorLaunchRecord{}, false, err
	}
	return record, true, nil
}

// hasLiveAvenorRun reports whether any listed runtime still has an active
// run. Idle parked runtimes hold no live turn and do not block a policy
// replacement; the next prompt respawns them with their backend session id.
func hasLiveAvenorRun(rows []map[string]any) bool {
	for _, row := range rows {
		switch strings.ToLower(stringField(row, "status")) {
		case "ended", "completed", "failed", "cancelled", "canceled", "stopped", "exited", "idle", "done", "killed", "timeout":
			continue
		default:
			return true
		}
	}
	return false
}
