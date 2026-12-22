package avenor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/placement"
)

const supervisorLaunchRecordName = "launch.json"

type supervisorLaunchRecord struct {
	CapabilityID string            `json:"capability_id"`
	EnvHash      string            `json:"env_hash"`
	Policy       placement.Binding `json:"policy"`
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
