package artifacts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testJobID = "job_abcdef1234567890"

func TestStorePublishesListsAndOpensWithoutBuffering(t *testing.T) {
	root := filepath.Join(t.TempDir(), "artifacts")
	now := func() time.Time { return time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC) }
	artifactStore, err := NewStore(root, 8<<20, now)
	if err != nil {
		t.Fatal(err)
	}
	reader := &chunkReader{remaining: 3 << 20, chunk: 4096, value: 'a'}
	record, err := artifactStore.Publish(testJobID, "recording.bin", "application/octet-stream", reader)
	if err != nil {
		t.Fatal(err)
	}
	if record.SizeBytes != 3<<20 || reader.maxRequest > 32<<10 {
		t.Fatalf("record=%+v max read request=%d", record, reader.maxRequest)
	}
	listed, err := artifactStore.List(testJobID)
	if err != nil || len(listed) != 1 || listed[0] != record {
		t.Fatalf("listed=%+v err=%v", listed, err)
	}
	opened, file, err := artifactStore.Open(record.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if opened != record {
		t.Fatalf("opened=%+v", opened)
	}
	buffer := make([]byte, 4)
	if _, err := io.ReadFull(file, buffer); err != nil || string(buffer) != "aaaa" {
		t.Fatalf("read=%q err=%v", buffer, err)
	}
	jobDir := filepath.Join(root, testJobID)
	assertMode(t, root, 0o700)
	assertMode(t, jobDir, 0o700)
	assertMode(t, filepath.Join(jobDir, record.ArtifactID+".json"), 0o600)
	assertMode(t, filepath.Join(jobDir, record.ArtifactID+".bin"), 0o600)
}

func TestStoreEnforcesPerJobLimitAndReplaysAtExactLimit(t *testing.T) {
	artifactStore, err := NewStore(filepath.Join(t.TempDir(), "artifacts"), 8, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := artifactStore.Publish(testJobID, "a.txt", "text/plain", strings.NewReader("12345678"))
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := artifactStore.Publish(testJobID, "a.txt", "text/plain", strings.NewReader("12345678"))
	if err != nil || replayed != first {
		t.Fatalf("replayed=%+v err=%v", replayed, err)
	}
	if _, err := artifactStore.Publish(testJobID, "b.txt", "text/plain", strings.NewReader("x")); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("limit err=%v", err)
	}
	otherJob := "job_1234567890abcdef"
	if _, err := artifactStore.Publish(otherJob, "b.txt", "text/plain", strings.NewReader("12345678")); err != nil {
		t.Fatalf("per-job limit leaked across jobs: %v", err)
	}
}

func TestStoreRecoveryRemovesInterruptedFilesAndRefusesIncompleteState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "artifacts")
	artifactStore, err := NewStore(root, 1024, nil)
	if err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(root, testJobID)
	if err := os.Mkdir(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		".tmp-interrupted":         "partial",
		"art_aaaaaaaaaaaaaaaa.bin": "orphan",
	} {
		if err := os.WriteFile(filepath.Join(jobDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := artifactStore.Recover(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".tmp-interrupted", "art_aaaaaaaaaaaaaaaa.bin"} {
		if _, err := os.Stat(filepath.Join(jobDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s survived recovery: %v", name, err)
		}
	}

	record := Record{SchemaVersion: SchemaVersion, ArtifactID: "art_abcdef1234567890", JobID: testJobID, Name: "a.txt", MediaType: "text/plain", SizeBytes: 1, SHA256: strings.Repeat("a", 64), CreatedAt: "2026-07-12T12:00:00Z"}
	data, err := encodeJSON(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, record.ArtifactID+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := artifactStore.Recover(); err == nil {
		t.Fatal("expected metadata without content refusal")
	}
}

func TestStoreRecoveryRefusesUnknownUnsafeAndCorruptState(t *testing.T) {
	t.Run("unknown root entry", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "artifacts")
		artifactStore, err := NewStore(root, 1024, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "unknown"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := artifactStore.Recover(); err == nil {
			t.Fatal("expected unknown entry refusal")
		}
	})

	t.Run("unsafe job directory", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "artifacts")
		artifactStore, err := NewStore(root, 1024, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, testJobID), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := artifactStore.Recover(); err == nil {
			t.Fatal("expected unsafe directory refusal")
		}
	})

	t.Run("tampered content hash", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "artifacts")
		artifactStore, err := NewStore(root, 1024, nil)
		if err != nil {
			t.Fatal(err)
		}
		record, err := artifactStore.Publish(testJobID, "a.txt", "text/plain", strings.NewReader("safe"))
		if err != nil {
			t.Fatal(err)
		}
		content := filepath.Join(root, testJobID, record.ArtifactID+".bin")
		if err := os.WriteFile(content, []byte("evil"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := artifactStore.Recover(); err == nil {
			t.Fatal("expected hash mismatch refusal")
		}
	})
}

func TestStoreRefusesSymlinkContent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "artifacts")
	artifactStore, err := NewStore(root, 1024, nil)
	if err != nil {
		t.Fatal(err)
	}
	record, err := artifactStore.Publish(testJobID, "a.txt", "text/plain", bytes.NewBufferString("safe"))
	if err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(root, testJobID, record.ArtifactID+".bin")
	if err := os.Remove(content); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("unsafe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, content); err != nil {
		t.Fatal(err)
	}
	if _, file, err := artifactStore.Open(record.ArtifactID); err == nil {
		_ = file.Close()
		t.Fatal("expected symlink refusal")
	}
}

func TestStoreSerializesConcurrentIdenticalPublish(t *testing.T) {
	artifactStore, err := NewStore(filepath.Join(t.TempDir(), "artifacts"), 1024, nil)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	records := make(chan Record, 2)
	errorsFound := make(chan error, 2)
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			record, err := artifactStore.Publish(testJobID, "same.txt", "text/plain", strings.NewReader("same"))
			if err != nil {
				errorsFound <- err
				return
			}
			records <- record
		}()
	}
	wait.Wait()
	close(records)
	close(errorsFound)
	for err := range errorsFound {
		t.Error(err)
	}
	var first *Record
	for record := range records {
		if first == nil {
			copy := record
			first = &copy
		} else if *first != record {
			t.Fatalf("concurrent records differ: %+v %+v", *first, record)
		}
	}
	listed, err := artifactStore.List(testJobID)
	if err != nil || len(listed) != 1 {
		t.Fatalf("listed=%+v err=%v", listed, err)
	}
}

type chunkReader struct {
	remaining  int
	chunk      int
	value      byte
	maxRequest int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(p) > r.maxRequest {
		r.maxRequest = len(p)
	}
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > r.chunk {
		n = r.chunk
	}
	if n > r.remaining {
		n = r.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = r.value
	}
	r.remaining -= n
	return n, nil
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode=%#o want=%#o", path, got, want)
	}
}

func encodeJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
