package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

const discoveryName = "local.json"
const errLocalDiscovery localError = "local_discovery_failed: cannot publish private local.json"

type localDiscovery struct {
	Version      int       `json:"version"`
	PID          int       `json:"pid"`
	Socket       string    `json:"socket"`
	StateRoot    string    `json:"state_root"`
	StartedAt    time.Time `json:"started_at"`
	BuildVersion string    `json:"build_version"`
	BinaryPath   string    `json:"binary_path,omitempty"`
	BinarySHA256 string    `json:"binary_sha256,omitempty"`
}

// The directory lock excludes other publishers. Never treat an unrelated
// local.json (e.g. settings) as stale Derby metadata.
func readDiscovery(root *os.Root, socket string) (os.FileInfo, localDiscovery, error) {
	var d localDiscovery
	info, err := root.Lstat(discoveryName)
	if os.IsNotExist(err) {
		return nil, d, nil
	}
	if err != nil || info.Mode() != 0600 || !owned(info) || info.Size() > maxServiceMetadataBytes {
		return nil, d, errLocalDiscovery
	}
	data, err := root.ReadFile(discoveryName)
	if err != nil || json.Unmarshal(data, &d) != nil || d.Version != 1 || d.Socket != socket {
		return nil, d, errLocalDiscovery
	}
	return info, d, nil
}

func publishDiscovery(root *os.Root, socket, stateRoot, version string) (func() error, error) {
	if _, _, err := readDiscovery(root, socket); err != nil {
		return nil, err
	}
	d := localDiscovery{Version: 1, PID: os.Getpid(), Socket: socket, StateRoot: stateRoot, StartedAt: time.Now().UTC(), BuildVersion: version}
	d.BinaryPath, d.BinarySHA256 = localBinaryIdentity()
	tmp := ".local-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, errLocalDiscovery
	}
	writeErr := json.NewEncoder(f).Encode(d)
	published, statErr := f.Stat()
	if f.Close() != nil || writeErr != nil || statErr != nil || published.Mode() != 0600 || !owned(published) || root.Rename(tmp, discoveryName) != nil {
		_ = root.Remove(tmp)
		return nil, errLocalDiscovery
	}
	return func() error {
		info, current, err := readDiscovery(root, socket)
		if err != nil || info == nil || !os.SameFile(published, info) || current != d {
			return nil
		}
		return root.Remove(discoveryName)
	}, nil
}

// localBinaryIdentity records the executable serving the local socket so a
// desktop client can tell when a newer derbyd is running.
func localBinaryIdentity() (string, string) {
	exe, err := os.Executable()
	if err != nil {
		return "", ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	file, err := os.Open(exe)
	if err != nil {
		return exe, ""
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return exe, ""
	}
	return exe, hex.EncodeToString(hash.Sum(nil))
}
