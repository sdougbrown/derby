package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const ownerCredentialSchema = "derby.owner-credential.v1"

type ownerCredentialRecord struct {
	SchemaVersion       string `json:"schema_version"`
	DeploymentID        string `json:"deployment_id"`
	ActivationEpoch     int    `json:"activation_epoch"`
	Generation          int    `json:"generation"`
	TokenSHA256         string `json:"token_sha256"`
	PreviousTokenSHA256 string `json:"previous_token_sha256,omitempty"`
	UpdatedAt           string `json:"updated_at"`
}

func (r ownerCredentialRecord) Validate(version store.VersionStore) error {
	if r.SchemaVersion != ownerCredentialSchema || r.DeploymentID != version.DeploymentID || r.ActivationEpoch != version.ActivationEpoch || r.Generation < 1 {
		return fmt.Errorf("owner credential record identity mismatch")
	}
	if domain.ValidateHex64("token_sha256", r.TokenSHA256) != nil {
		return fmt.Errorf("owner credential hash invalid")
	}
	if r.PreviousTokenSHA256 != "" {
		if domain.ValidateHex64("previous_token_sha256", r.PreviousTokenSHA256) != nil || r.PreviousTokenSHA256 == r.TokenSHA256 {
			return fmt.Errorf("previous owner credential hash invalid")
		}
	}
	return domain.ValidateTimestamp("updated_at", r.UpdatedAt)
}

func (s *CatalogService) OwnerCredentialDigest() (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return "", err
	}
	record, err := store.ReadJSON[ownerCredentialRecord](s.paths.OwnerCredential)
	if err != nil {
		return "", err
	}
	if err := record.Validate(snapshot.Version); err != nil {
		return "", err
	}
	if record.Generation != snapshot.Version.OwnerCredentialGeneration {
		return "", fmt.Errorf("owner credential generation mismatch")
	}
	return record.TokenSHA256, nil
}

// RotateOwnerCredential generates a canonical base64url token with the OS
// CSPRNG, durably installs only its digest, and returns the plaintext once to
// the initiating local command.
func (s *CatalogService) RotateOwnerCredential() (string, int, error) {
	byteCount := max(32, (s.config.Validation.Auth.MinimumTokenBits+7)/8)
	random := make([]byte, byteCount)
	if _, err := rand.Read(random); err != nil {
		return "", 0, err
	}
	token := base64.RawURLEncoding.EncodeToString(random)
	sum := sha256.Sum256([]byte(token))
	generation, err := s.replaceOwnerCredentialDigest(hex.EncodeToString(sum[:]), false)
	if err != nil {
		return "", 0, err
	}
	return token, generation, nil
}

// RollbackOwnerCredential swaps the current digest with the immediately
// previous digest. The old plaintext is intentionally not recoverable here.
func (s *CatalogService) RollbackOwnerCredential() (int, error) {
	return s.replaceOwnerCredentialDigest("", true)
}

func (s *CatalogService) replaceOwnerCredentialDigest(nextDigest string, rollback bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.loadSnapshot()
	if err != nil {
		return 0, err
	}
	now := s.nowRFC3339()
	loaded, readErr := store.ReadJSON[ownerCredentialRecord](s.paths.OwnerCredential)
	if os.IsNotExist(readErr) {
		if rollback {
			return 0, fmt.Errorf("owner credential rollback is unavailable")
		}
		if domainValidateHex64(nextDigest) != nil {
			return 0, fmt.Errorf("owner credential hash invalid")
		}
		snapshot.Version.OwnerCredentialGeneration++
		record := ownerCredentialRecord{
			SchemaVersion: ownerCredentialSchema, DeploymentID: snapshot.Version.DeploymentID,
			ActivationEpoch: snapshot.Version.ActivationEpoch, Generation: snapshot.Version.OwnerCredentialGeneration,
			TokenSHA256: nextDigest, UpdatedAt: now,
		}
		if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Version, value: snapshot.Version}, transactionTarget{path: s.paths.OwnerCredential, value: record}); err != nil {
			return 0, err
		}
		return record.Generation, nil
	}
	if readErr != nil {
		return 0, readErr
	}
	if err := loaded.Validate(snapshot.Version); err != nil {
		return 0, err
	}
	if loaded.Generation != snapshot.Version.OwnerCredentialGeneration {
		return 0, fmt.Errorf("owner credential generation mismatch")
	}
	if rollback {
		if loaded.PreviousTokenSHA256 == "" {
			return 0, fmt.Errorf("owner credential rollback is unavailable")
		}
		nextDigest = loaded.PreviousTokenSHA256
	} else if domainValidateHex64(nextDigest) != nil {
		return 0, fmt.Errorf("owner credential hash invalid")
	}
	if nextDigest == loaded.TokenSHA256 {
		return 0, fmt.Errorf("owner credential is unchanged")
	}
	previousDigest := loaded.TokenSHA256
	snapshot.Version.OwnerCredentialGeneration++
	record := ownerCredentialRecord{
		SchemaVersion: ownerCredentialSchema, DeploymentID: snapshot.Version.DeploymentID,
		ActivationEpoch: snapshot.Version.ActivationEpoch, Generation: snapshot.Version.OwnerCredentialGeneration,
		TokenSHA256: nextDigest, PreviousTokenSHA256: previousDigest, UpdatedAt: now,
	}
	if err := s.writeCatalogTransaction(transactionTarget{path: s.paths.Version, value: snapshot.Version}, transactionTarget{path: s.paths.OwnerCredential, value: record}); err != nil {
		return 0, err
	}
	return record.Generation, nil
}
