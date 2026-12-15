package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultMaxFiles         = 8192
	defaultMaxBytes         = int64(512) << 20
	defaultMaxFileBytes     = int64(64) << 20
	defaultMaxManifestBytes = int64(4) << 20
	defaultMaxJSONBytes     = int64(64) << 20
)

func verifySnapshot(root string) (SnapshotManifest, error) {
	if err := verifyPrivateDirectory(root, filepath.Base(root)); err != nil {
		return SnapshotManifest{}, err
	}
	manifestPath := filepath.Join(root, "manifest.json")
	if err := verifyPrivateRegularFile(manifestPath, "manifest.json"); err != nil {
		return SnapshotManifest{}, err
	}
	manifest, err := readJSONBounded[SnapshotManifest](manifestPath, defaultMaxManifestBytes)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := manifest.Validate(); err != nil {
		return SnapshotManifest{}, err
	}
	if len(manifest.Files) > defaultMaxFiles || len(manifest.Directories) > defaultMaxFiles {
		return SnapshotManifest{}, limitError("snapshot entry count exceeds limit")
	}
	if err := checkManifestSize(manifest, defaultMaxManifestBytes); err != nil {
		return SnapshotManifest{}, err
	}

	allowedDirs := make(map[string]struct{}, len(manifest.Directories))
	allowedFiles := make(map[string]string, len(manifest.Files)+1)
	allowedFiles["manifest.json"] = ""
	for _, dir := range manifest.Directories {
		path := filepath.Join(root, filepath.FromSlash(dir.Path))
		if err := verifyPrivateDirectory(path, dir.Path); err != nil {
			return SnapshotManifest{}, err
		}
		allowedDirs[dir.Path] = struct{}{}
	}
	total := int64(0)
	for _, file := range manifest.Files {
		path := filepath.Join(root, filepath.FromSlash(file.Path))
		if err := verifyPrivateRegularFile(path, file.Path); err != nil {
			return SnapshotManifest{}, err
		}
		hash, size, err := hashFileBounded(path, defaultMaxFileBytes)
		if err != nil {
			return SnapshotManifest{}, err
		}
		if strings.HasSuffix(file.Path, ".json") && size > defaultMaxJSONBytes {
			return SnapshotManifest{}, limitError("json file exceeds limit")
		}
		total, err = addBounded(total, size, defaultMaxBytes)
		if err != nil {
			return SnapshotManifest{}, err
		}
		if hash != file.SHA256 {
			return SnapshotManifest{}, fmt.Errorf("%w: %s", ErrHashMismatch, file.Path)
		}
		if err := checkManagedNDJSON(file.Path, path, defaultMaxFileBytes); err != nil {
			return SnapshotManifest{}, err
		}
		allowedFiles[file.Path] = file.SHA256
	}
	walked := 0
	if err := filepath.WalkDir(root, func(current string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == root {
			return nil
		}
		walked++
		if walked > len(allowedDirs)+len(allowedFiles) {
			return fmt.Errorf("%w: snapshot contains extra entries", ErrInvalidSnapshot)
		}
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEncountered, current)
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if info.IsDir() {
			if _, ok := allowedDirs[rel]; ok {
				return nil
			}
			return fmt.Errorf("%w: extra directory %q", ErrInvalidSnapshot, rel)
		}
		if info.Mode().IsRegular() {
			if _, ok := allowedFiles[rel]; ok {
				return nil
			}
			return fmt.Errorf("%w: extra file %q", ErrInvalidSnapshot, rel)
		}
		return fmt.Errorf("%w: unsupported entry %q", ErrInvalidSnapshot, rel)
	}); err != nil {
		return SnapshotManifest{}, err
	}
	if err := rejectPendingTransaction(manifest); err != nil {
		return SnapshotManifest{}, err
	}
	version, err := ReadJSON[VersionStore](filepath.Join(root, "version.json"))
	if err != nil || version.ValidateV2() != nil || version.DeploymentID != manifest.DeploymentID || version.ActivationEpoch != manifest.ActivationEpoch {
		return SnapshotManifest{}, fmt.Errorf("%w: invalid snapshot identity", ErrInvalidSnapshot)
	}
	return manifest, nil
}

func readJSONBounded[T any](path string, maxBytes int64) (T, error) {
	var value T
	data, err := readFileBounded(path, maxBytes)
	if err != nil {
		return value, err
	}
	if err := decodeExactJSON(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	file, before, err := openVerifiedEntry(path, false)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if maxBytes <= 0 || before.Size() > maxBytes {
		return nil, limitError("file exceeds configured bound")
	}
	data, err := io.ReadAll(io.LimitReader(file, limitPlusOne(maxBytes)))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, limitError("file exceeds configured bound")
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() != int64(len(data)) || before.Size() != after.Size() {
		return nil, fmt.Errorf("managed state changed while reading: %s", path)
	}
	return data, nil
}

func hashFileBounded(path string, maxBytes int64) (string, int64, error) {
	file, before, err := openVerifiedEntry(path, false)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	if maxBytes <= 0 || before.Size() > maxBytes {
		return "", 0, limitError("file exceeds configured bound")
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, limitPlusOne(maxBytes)))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, limitError("file exceeds configured bound")
	}
	after, err := file.Stat()
	if err != nil {
		return "", 0, err
	}
	if before.Size() != n || after.Size() != n {
		return "", 0, fmt.Errorf("managed state changed while hashing: %s", path)
	}
	return hex.EncodeToString(hash.Sum(nil)), n, nil
}

func checkManagedNDJSON(relative, absolute string, maxBytes int64) error {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	if len(parts) < 2 || !strings.HasSuffix(parts[len(parts)-1], ".ndjson") {
		return nil
	}
	if parts[0] != "ledger" && parts[0] != "uploads" {
		return nil
	}
	data, err := readFileBounded(absolute, maxBytes)
	if err != nil {
		return err
	}
	_, recovered, err := decodeNDJSON[map[string]any](data)
	if err != nil {
		return fmt.Errorf("%w: invalid NDJSON in %s: %v", ErrInvalidSnapshot, relative, err)
	}
	if recovered {
		return fmt.Errorf("%w: incomplete NDJSON in %s: %v", ErrInvalidSnapshot, relative, ErrNDJSONCorrupt)
	}
	return nil
}

func rejectPendingTransaction(manifest SnapshotManifest) error {
	for _, file := range manifest.Files {
		if file.Path == "catalog-transaction.json" {
			return fmt.Errorf("%w: %s: catalog-transaction.json", ErrInvalidSnapshot, pendingCatalogTxnErrorText)
		}
	}
	return nil
}

func checkManifestSize(manifest SnapshotManifest, maxBytes int64) error {
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if int64(len(encoded))+1 > maxBytes {
		return limitError("manifest exceeds max bytes")
	}
	return nil
}

func addBounded(total, size, max int64) (int64, error) {
	if size < 0 || total > max-size {
		return 0, limitError("snapshot total bytes exceed limit")
	}
	return total + size, nil
}

func limitPlusOne(limit int64) int64 {
	if limit == math.MaxInt64 {
		return limit
	}
	return limit + 1
}

func limitError(message string) error {
	return fmt.Errorf("%w: %s", ErrInvalidSnapshot, message)
}
