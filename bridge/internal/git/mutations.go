package git

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/source"
)

var (
	ErrStaleHead    = errors.New("Git HEAD is stale")
	ErrIndexChanged = errors.New("Git index changed")
)

const maxIndexBytes = 64 << 20

type PathSnapshot struct {
	Path          string `json:"path"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	GitBlobSHA    string `json:"git_blob_sha,omitempty"`
	Mode          string `json:"mode,omitempty"`
	Deleted       bool   `json:"deleted,omitempty"`
}

type indexPreparation struct {
	actual, temporary string
	existed           bool
	before            os.FileInfo
	beforeHash        [32]byte
	mode              os.FileMode
}

func (r *Runner) SnapshotPaths(ctx context.Context, root, expectedHead string, paths []string) ([]PathSnapshot, error) {
	clean, err := r.validateMutationPaths(paths)
	if err != nil {
		return nil, err
	}
	var result []PathSnapshot
	err = r.withProject(root, func() error {
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		browser, err := source.Open(root, mapKeys(r.forbiddenSegments), r.forbiddenPrefixes, 1<<30)
		if err != nil {
			return err
		}
		defer browser.Close()
		result = make([]PathSnapshot, 0, len(clean))
		for _, relative := range clean {
			file, info, openErr := browser.OpenRegular(relative)
			if errors.Is(openErr, source.ErrNotFound) {
				result = append(result, PathSnapshot{Path: relative, Deleted: true})
				continue
			}
			if openErr != nil {
				return ErrPathNotAllowed
			}
			hash := sha256.New()
			tee := io.TeeReader(file, hash)
			output, runErr := r.runAdvanced(ctx, root, 30*time.Second, 128, false, tee, nil, "hash-object", "--stdin")
			closeErr := file.Close()
			if runErr != nil {
				return runErr
			}
			if closeErr != nil {
				return closeErr
			}
			blob := strings.TrimSpace(string(output.stdout))
			if len(blob) != 40 {
				return ErrCommand
			}
			mode := "100644"
			if info.Mode().Perm()&0o111 != 0 {
				mode = "100755"
			}
			result = append(result, PathSnapshot{Path: relative, ContentSHA256: hex.EncodeToString(hash.Sum(nil)), GitBlobSHA: blob, Mode: mode})
		}
		return r.requireHead(ctx, root, expectedHead)
	})
	return result, err
}

func (r *Runner) IndexMatches(ctx context.Context, root string, snapshots []PathSnapshot, headEntries bool) (bool, error) {
	matched := true
	err := r.withProject(root, func() error {
		for _, snapshot := range snapshots {
			if headEntries {
				headOut, err := r.run(ctx, root, 10*time.Second, 8192, false, "ls-tree", "-z", "HEAD", "--", snapshot.Path)
				if err != nil {
					return err
				}
				indexOut, err := r.run(ctx, root, 10*time.Second, 8192, false, "ls-files", "-s", "-z", "--", snapshot.Path)
				if err != nil {
					return err
				}
				hm, hs, hf := parseIndexEntry(headOut.stdout, snapshot.Path)
				im, is, inf := parseIndexEntry(indexOut.stdout, snapshot.Path)
				if hf != inf || hm != im || hs != is {
					matched = false
					return nil
				}
				continue
			}
			output, err := r.run(ctx, root, 10*time.Second, 8192, false, "ls-files", "-s", "-z", "--", snapshot.Path)
			if err != nil {
				return err
			}
			mode, sha, found := parseIndexEntry(output.stdout, snapshot.Path)
			if snapshot.Deleted {
				if found {
					matched = false
					return nil
				}
			} else if !found || mode != snapshot.Mode || sha != snapshot.GitBlobSHA {
				matched = false
				return nil
			}
		}
		return nil
	})
	return matched, err
}

func parseIndexEntry(output []byte, expected string) (string, string, bool) {
	if len(output) == 0 {
		return "", "", false
	}
	if bytes.Count(output, []byte{0}) != 1 {
		return "", "", false
	}
	line := strings.TrimSuffix(string(output), "\x00")
	tab := strings.IndexByte(line, '\t')
	if tab < 0 || line[tab+1:] != expected {
		return "", "", false
	}
	fields := strings.Fields(line[:tab])
	if len(fields) < 3 {
		return "", "", false
	}
	return fields[0], fields[1], true
}

func (r *Runner) CommitMatches(ctx context.Context, root, expectedHead, message string) (string, bool, error) {
	var current string
	var matched bool
	err := r.withProject(root, func() error {
		value, err := r.headSHA(ctx, root)
		if err != nil {
			return err
		}
		current = value
		output, err := r.run(ctx, root, 5*time.Second, 8192, false, "show", "-s", "--format=%P%x00%T%x00%B", current)
		if err != nil {
			return err
		}
		fields := bytes.SplitN(output.stdout, []byte{0}, 3)
		if len(fields) != 3 {
			return ErrCommand
		}
		treeOutput, err := r.run(ctx, root, 5*time.Second, 128, false, "write-tree")
		if err != nil {
			return err
		}
		parents := strings.Fields(string(fields[0]))
		tree := strings.TrimSpace(string(fields[1]))
		indexTree := strings.TrimSpace(string(treeOutput.stdout))
		body := strings.TrimSuffix(string(fields[2]), "\n")
		matched = len(parents) > 0 && parents[0] == expectedHead && tree == indexTree && body == message
		return nil
	})
	return current, matched, err
}

func (r *Runner) IndexHash(ctx context.Context, root, expectedHead string) (string, error) {
	var result string
	err := r.withProject(root, func() error {
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		path := filepath.Join(root, ".git", "index")
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		data, err := readIndex(path, info)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		result = hex.EncodeToString(sum[:])
		return r.requireHead(ctx, root, expectedHead)
	})
	return result, err
}

func (r *Runner) HeadSHA(ctx context.Context, root string) (string, error) {
	var result string
	err := r.withProject(root, func() error { value, err := r.headSHA(ctx, root); result = value; return err })
	return result, err
}

func (r *Runner) Stage(ctx context.Context, root, expectedHead string, paths []string) ([]string, error) {
	return r.stage(ctx, root, expectedHead, paths, nil, "")
}
func (r *Runner) StageBound(ctx context.Context, root, expectedHead string, paths []string, snapshots []PathSnapshot, expectedIndex string) ([]string, error) {
	return r.stage(ctx, root, expectedHead, paths, snapshots, expectedIndex)
}
func (r *Runner) stage(ctx context.Context, root, expectedHead string, paths []string, expectedSnapshots []PathSnapshot, expectedIndex string) ([]string, error) {
	clean, err := r.validateMutationPaths(paths)
	if err != nil {
		return nil, err
	}
	err = r.withProject(root, func() error {
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		index, err := r.prepareIndex(ctx, root)
		if err != nil {
			return err
		}
		defer index.cleanup()
		if expectedIndex != "" && hex.EncodeToString(index.beforeHash[:]) != expectedIndex {
			return ErrIndexChanged
		}
		browser, err := source.Open(root, mapKeys(r.forbiddenSegments), r.forbiddenPrefixes, 1<<30)
		if err != nil {
			return err
		}
		defer browser.Close()
		for _, relative := range clean {
			file, _, openErr := browser.OpenRegular(relative)
			if openErr == nil {
				if closeErr := file.Close(); closeErr != nil {
					return closeErr
				}
				continue
			}
			if !errors.Is(openErr, source.ErrNotFound) {
				return ErrPathNotAllowed
			}
		}
		expectedByPath := map[string]PathSnapshot{}
		if len(expectedSnapshots) > 0 {
			for _, snapshot := range expectedSnapshots {
				expectedByPath[snapshot.Path] = snapshot
			}
		}
		for _, relative := range clean {
			file, info, openErr := browser.OpenRegular(relative)
			if errors.Is(openErr, source.ErrNotFound) {
				if expected, ok := expectedByPath[relative]; ok && !expected.Deleted {
					return ErrIndexChanged
				}
				if _, err := r.runIndex(ctx, root, index.temporary, nil, "update-index", "--force-remove", "--", relative); err != nil {
					return err
				}
				continue
			}
			if openErr != nil {
				return ErrPathNotAllowed
			}
			contentHash := sha256.New()
			output, hashErr := r.runAdvanced(ctx, root, 30*time.Second, 128, false, io.TeeReader(file, contentHash), nil, "hash-object", "-w", "--stdin")
			closeErr := file.Close()
			if hashErr != nil {
				return hashErr
			}
			if closeErr != nil {
				return closeErr
			}
			blob := strings.TrimSpace(string(output.stdout))
			if len(blob) != 40 {
				return ErrCommand
			}
			mode := "100644"
			if info.Mode().Perm()&0o111 != 0 {
				mode = "100755"
			}
			if expected, ok := expectedByPath[relative]; ok && (expected.Deleted || expected.GitBlobSHA != blob || expected.ContentSHA256 != hex.EncodeToString(contentHash.Sum(nil)) || expected.Mode != mode) {
				return ErrIndexChanged
			}
			if _, err := r.runIndex(ctx, root, index.temporary, nil, "update-index", "--add", "--cacheinfo", mode+","+blob+","+relative); err != nil {
				return err
			}
		}
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		return index.publish()
	})
	return clean, err
}

func (r *Runner) Unstage(ctx context.Context, root, expectedHead string, paths []string) ([]string, error) {
	return r.unstage(ctx, root, expectedHead, paths, "")
}
func (r *Runner) UnstageBound(ctx context.Context, root, expectedHead string, paths []string, expectedIndex string) ([]string, error) {
	return r.unstage(ctx, root, expectedHead, paths, expectedIndex)
}
func (r *Runner) unstage(ctx context.Context, root, expectedHead string, paths []string, expectedIndex string) ([]string, error) {
	clean, err := r.validateMutationPaths(paths)
	if err != nil {
		return nil, err
	}
	err = r.withProject(root, func() error {
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		index, err := r.prepareIndex(ctx, root)
		if err != nil {
			return err
		}
		defer index.cleanup()
		if expectedIndex != "" && hex.EncodeToString(index.beforeHash[:]) != expectedIndex {
			return ErrIndexChanged
		}
		for _, relative := range clean {
			output, err := r.run(ctx, root, 10*time.Second, 8192, false, "ls-tree", "-z", "HEAD", "--", relative)
			if err != nil {
				return err
			}
			if len(output.stdout) == 0 {
				if _, err := r.runIndex(ctx, root, index.temporary, nil, "update-index", "--force-remove", "--", relative); err != nil {
					return err
				}
				continue
			}
			if bytes.Count(output.stdout, []byte{0}) != 1 {
				return ErrPathNotAllowed
			}
			line := strings.TrimSuffix(string(output.stdout), "\x00")
			tab := strings.IndexByte(line, '\t')
			if tab < 0 {
				return ErrCommand
			}
			metadata, foundPath := line[:tab], line[tab+1:]
			fields := strings.Fields(metadata)
			if len(fields) != 3 || fields[1] != "blob" || foundPath != relative {
				return ErrPathNotAllowed
			}
			if _, err := r.runIndex(ctx, root, index.temporary, nil, "update-index", "--add", "--cacheinfo", fields[0]+","+fields[2]+","+relative); err != nil {
				return err
			}
		}
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		return index.publish()
	})
	return clean, err
}

func (r *Runner) Commit(ctx context.Context, root, expectedHead, message string) (string, error) {
	return r.commit(ctx, root, expectedHead, message, "")
}
func (r *Runner) CommitBound(ctx context.Context, root, expectedHead, message, expectedIndex string) (string, error) {
	return r.commit(ctx, root, expectedHead, message, expectedIndex)
}
func (r *Runner) commit(ctx context.Context, root, expectedHead, message, expectedIndex string) (string, error) {
	if !utf8.ValidString(message) || strings.IndexByte(message, 0) >= 0 || len(message) < 1 || len(message) > 4096 {
		return "", fmt.Errorf("invalid commit message")
	}
	var commitSHA string
	err := r.withProject(root, func() error {
		if err := r.requireHead(ctx, root, expectedHead); err != nil {
			return err
		}
		if expectedIndex != "" {
			current, err := currentIndexHash(root)
			if err != nil {
				return err
			}
			if current != expectedIndex {
				return ErrIndexChanged
			}
		}
		if _, err := os.Lstat(filepath.Join(root, ".git", "index.lock")); err == nil {
			return ErrIndexChanged
		} else if !os.IsNotExist(err) {
			return err
		}
		_, err := r.runAdvanced(ctx, root, 30*time.Second, 1<<20, false, strings.NewReader(message), nil, "-c", "commit.gpgSign=false", "-c", "commit.cleanup=verbatim", "-c", "i18n.commitEncoding=UTF-8", "commit", "--no-verify", "--no-gpg-sign", "-F", "-")
		if err != nil {
			return err
		}
		value, err := r.headSHA(ctx, root)
		if err != nil {
			return err
		}
		if value == expectedHead {
			return ErrCommand
		}
		commitSHA = value
		return nil
	})
	return commitSHA, err
}

func currentIndexHash(root string) (string, error) {
	path := filepath.Join(root, ".git", "index")
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	data, err := readIndex(path, info)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (r *Runner) requireHead(ctx context.Context, root, expected string) error {
	current, err := r.headSHA(ctx, root)
	if err != nil {
		return err
	}
	if current != expected {
		return ErrStaleHead
	}
	return nil
}
func (r *Runner) validateMutationPaths(paths []string) ([]string, error) {
	if len(paths) < 1 || len(paths) > 100 {
		return nil, ErrPathNotAllowed
	}
	seen := map[string]bool{}
	result := make([]string, 0, len(paths))
	for _, value := range paths {
		if r.validatePath(value) != nil || seen[value] {
			return nil, ErrPathNotAllowed
		}
		seen[value] = true
		result = append(result, value)
	}
	return result, nil
}

func (r *Runner) prepareIndex(ctx context.Context, root string) (*indexPreparation, error) {
	gitDir := filepath.Join(root, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrRepositoryUnavailable
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	temporary := filepath.Join(gitDir, ".derby-index-"+hex.EncodeToString(random[:]))
	actual := filepath.Join(gitDir, "index")
	prepared := &indexPreparation{actual: actual, temporary: temporary, mode: 0o644}
	before, err := os.Lstat(actual)
	if err == nil {
		if !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 || before.Size() > maxIndexBytes || !platform.OwnedByCurrentUser(before) {
			return nil, ErrIndexChanged
		}
		data, err := readIndex(actual, before)
		if err != nil {
			return nil, err
		}
		prepared.existed = true
		prepared.before = before
		prepared.beforeHash = sha256.Sum256(data)
		prepared.mode = before.Mode().Perm()
		file, createErr := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, prepared.mode)
		if createErr != nil {
			return nil, createErr
		}
		written, writeErr := file.Write(data)
		if writeErr == nil && written != len(data) {
			writeErr = io.ErrShortWrite
		}
		if closeErr := file.Close(); writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			return nil, writeErr
		}
	} else if os.IsNotExist(err) {
		file, createErr := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if createErr != nil {
			return nil, createErr
		}
		if closeErr := file.Close(); closeErr != nil {
			return nil, closeErr
		}
		if _, err := r.runIndex(ctx, root, temporary, nil, "read-tree", "HEAD"); err != nil {
			prepared.cleanup()
			return nil, err
		}
	} else {
		return nil, err
	}
	return prepared, nil
}

func (r *Runner) runIndex(ctx context.Context, root, index string, stdin io.Reader, args ...string) (commandOutput, error) {
	return r.runAdvanced(ctx, root, 15*time.Second, 1<<20, false, stdin, []string{"GIT_INDEX_FILE=" + index}, args...)
}
func (p *indexPreparation) cleanup() {
	if p != nil && p.temporary != "" {
		_ = os.Remove(p.temporary)
		_ = os.Remove(p.temporary + ".lock")
	}
}
func (p *indexPreparation) publish() error {
	if _, err := os.Lstat(p.actual + ".lock"); err == nil {
		return ErrIndexChanged
	} else if !os.IsNotExist(err) {
		return err
	}
	if p.existed {
		current, err := os.Lstat(p.actual)
		if err != nil || !os.SameFile(p.before, current) || current.Size() > maxIndexBytes {
			return ErrIndexChanged
		}
		data, err := readIndex(p.actual, current)
		if err != nil || sha256.Sum256(data) != p.beforeHash {
			return ErrIndexChanged
		}
	} else if _, err := os.Lstat(p.actual); !os.IsNotExist(err) {
		return ErrIndexChanged
	}
	if err := os.Chmod(p.temporary, p.mode); err != nil {
		return err
	}
	file, err := os.OpenFile(p.temporary, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(p.temporary, p.actual); err != nil {
		return err
	}
	p.temporary = ""
	return platform.SyncDir(filepath.Dir(p.actual))
}
func readIndex(path string, expected os.FileInfo) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(expected, info) || !info.Mode().IsRegular() || !platform.OwnedByCurrentUser(info) {
		return nil, ErrIndexChanged
	}
	data, err := io.ReadAll(io.LimitReader(file, maxIndexBytes+1))
	if err != nil || len(data) > maxIndexBytes || int64(len(data)) != info.Size() {
		return nil, ErrIndexChanged
	}
	return data, nil
}
func mapKeys(values map[string]bool) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	return result
}
