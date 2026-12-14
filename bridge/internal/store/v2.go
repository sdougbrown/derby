package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const V2VersionSchema = "derby.version.v2"

var ErrV1StateRoot = errors.New("v1_state_root: use a separate v2 state root")

func (s VersionStore) ValidateV2() error { return s.validate(V2VersionSchema) }

// PrepareV2Root verifies or initializes the root while its exclusive lock is held.
// A missing marker on a nonempty root is not permission to adopt its state.
func PrepareV2Root(root string) error {
	if err := verifyPrivateDirectory(root, "state root"); err != nil {
		return err
	}
	path := filepath.Join(root, "version.json")
	if err := verifyPrivateRegularFile(path, "state root version"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	version, err := ReadJSON[VersionStore](path)
	switch {
	case err == nil:
		if version.SchemaVersion == VersionSchema {
			return ErrV1StateRoot
		}
		return version.ValidateV2()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != ".derby.lock" {
			return fmt.Errorf("unmarked state root contains %q", entry.Name())
		}
	}
	var id [16]byte
	rand.Read(id[:])
	return WriteJSONAtomic(path, VersionStore{
		SchemaVersion: V2VersionSchema, DeploymentID: "dep_" + hex.EncodeToString(id[:]),
		ActivationEpoch: 1, ActivatedAt: time.Now().UTC().Format(time.RFC3339), OwnerCredentialGeneration: 1,
	})
}

func EnsurePrivateDirectory(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return verifyPrivateDirectory(path, "state directory")
}
