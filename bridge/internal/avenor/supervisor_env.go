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
)

const supervisorLaunchRecordName = "launch.json"

type supervisorLaunchRecord struct {
	EnvHash string `json:"env_hash"`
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

func writeSupervisorLaunch(avenorDir, envHash string) error {
	data, err := json.Marshal(supervisorLaunchRecord{EnvHash: envHash})
	if err != nil {
		return err
	}
	path := filepath.Join(avenorDir, supervisorLaunchRecordName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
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

func hasLiveAvenorRun(rows []map[string]any) bool {
	for _, row := range rows {
		switch strings.ToLower(stringField(row, "status")) {
		case "ended", "completed", "failed", "cancelled", "canceled", "stopped", "exited":
			continue
		default:
			return true
		}
	}
	return false
}
