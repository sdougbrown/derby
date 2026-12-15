package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestOfflineCredentialRotationAndRollback(t *testing.T) {
	cfg := ownerCLIConfig(t)
	service, lock, err := openCredentialService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, generation, err := service.RotateOwnerCredential()
	if err != nil || first == "" || generation != 2 {
		t.Fatalf("first rotation: generation %d, err %v", generation, err)
	}
	if _, err := service.RollbackOwnerCredential(); err == nil {
		t.Fatal("rolled back without a previous credential")
	}
	second, next, err := service.RotateOwnerCredential()
	if err != nil || second == first || next != generation+1 {
		t.Fatalf("second rotation: generation %d, err %v", next, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	service, lock, err = openCredentialService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	rolled, err := service.RollbackOwnerCredential()
	if err != nil || rolled != next+1 {
		t.Fatalf("rollback: generation %d, err %v", rolled, err)
	}
	want := sha256.Sum256([]byte(first))
	if digest, err := service.OwnerCredentialDigest(); err != nil || digest != hex.EncodeToString(want[:]) {
		t.Fatalf("rollback did not restore the original digest: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(cfg.Roots.StateRoot, "owner-credential.json"))
	if err != nil || bytes.Contains(data, []byte(first)) || bytes.Contains(data, []byte(second)) {
		t.Fatalf("expected a digest-only credential: %v", err)
	}
	path := filepath.Join(cfg.Roots.StateRoot, "version.json")
	version, err := store.ReadJSON[store.VersionStore](path)
	if err != nil || version.OwnerCredentialGeneration != rolled {
		t.Fatalf("version generation = %d: %v", version.OwnerCredentialGeneration, err)
	}
	version.OwnerCredentialGeneration--
	if err := store.WriteJSONAtomic(path, version); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.RotateOwnerCredential(); err == nil {
		t.Fatal("accepted mismatched credential and state generations")
	}
}
