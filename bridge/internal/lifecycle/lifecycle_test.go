package lifecycle

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/runconfig"
)

func TestOpenCodeHelperProcess(t *testing.T) {
	if os.Getenv("DERBY_OPENCODE_HELPER") != "1" {
		return
	}
	if os.Getenv("DERBY_OWNER_TOKEN") != "" {
		os.Exit(4)
	}
	port := ""
	for i, arg := range os.Args {
		if arg == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	if port == "" {
		os.Exit(2)
	}
	_, _ = os.Stdout.WriteString(strings.Repeat("o", 1<<20))
	_, _ = os.Stderr.WriteString(strings.Repeat("e", 1<<20))
	signal.Ignore(syscall.SIGTERM)
	mux := http.NewServeMux()
	mux.HandleFunc("/global/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"healthy":true}`))
	})
	if err := http.ListenAndServe("127.0.0.1:"+port, mux); err != nil {
		os.Exit(3)
	}
}

func TestManagedInstanceProjectBindingReuseNoisyDrainAndKill(t *testing.T) {
	t.Setenv("DERBY_OWNER_TOKEN", "plaintext-secret")
	state := t.TempDir()
	binary := helperBinary(t)
	project := t.TempDir()
	now := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	manager, err := NewInstanceManager(InstanceManagerOptions{StateRoot: state, OpenCodeBinary: binary, MaxInstances: 2, IdleTimeout: time.Minute, VerifyTimeout: 5 * time.Second, MaxStdoutBytes: 128, MaxStderrBytes: 96, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	binding := ProjectBinding{ProjectID: "demo-project", RootPath: project, RootHash: strings.Repeat("a", 64)}
	id := "bki_abcdef1234567890"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, err := manager.Ensure(ctx, id, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := manager.Ensure(ctx, id, binding)
	if err != nil {
		t.Fatal(err)
	}
	if second.Record.PID != first.Record.PID || second.Record.ServerURL != first.Record.ServerURL {
		t.Fatalf("instance was not reused: %#v %#v", first.Record, second.Record)
	}
	second.Release()
	wrong := binding
	wrong.RootHash = strings.Repeat("b", 64)
	if _, err := manager.Ensure(ctx, id, wrong); err == nil {
		t.Fatal("expected project mismatch refusal")
	}
	for pattern, want := range map[string]int64{id + ".*.stdout.log": 128, id + ".*.stderr.log": 96} {
		paths, err := filepath.Glob(filepath.Join(state, "log", "opencode", pattern))
		if err != nil || len(paths) != 1 {
			t.Fatalf("log matches for %s: %v %v", pattern, paths, err)
		}
		info, err := os.Stat(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != want {
			t.Fatalf("%s size=%d", paths[0], info.Size())
		}
	}
	pid := first.Record.PID
	first.Release()
	now = now.Add(2 * time.Minute)
	if count, err := manager.PruneIdle(ctx); err != nil || count != 1 {
		t.Fatalf("prune count=%d error=%v", count, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if processAlive(pid) {
		t.Fatalf("managed process %d survived shutdown", pid)
	}
}

func TestManagedInstanceSerializesDifferentInstanceIDsForOneProject(t *testing.T) {
	state := t.TempDir()
	binary := helperBinary(t)
	project := t.TempDir()
	manager, err := NewInstanceManager(InstanceManagerOptions{StateRoot: state, OpenCodeBinary: binary, MaxInstances: 2, VerifyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	binding := ProjectBinding{ProjectID: "demo-project", RootPath: project, RootHash: strings.Repeat("a", 64)}
	type outcome struct {
		lease *Lease
		err   error
	}
	outcomes := make(chan outcome, 2)
	for _, id := range []string{"bki_abcdef1234567890", "bki_1234567890abcdef"} {
		go func(instanceID string) {
			lease, err := manager.Ensure(context.Background(), instanceID, binding)
			outcomes <- outcome{lease: lease, err: err}
		}(id)
	}
	var successes, failures int
	for range 2 {
		result := <-outcomes
		if result.err != nil {
			failures++
			continue
		}
		successes++
		result.lease.Release()
	}
	if successes != 1 || failures != 1 || len(manager.List()) != 1 {
		t.Fatalf("successes=%d failures=%d records=%#v", successes, failures, manager.List())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := manager.ShutdownAll(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestManagedInstanceRefusesProjectRootReplacement(t *testing.T) {
	state := t.TempDir()
	binary := helperBinary(t)
	parent := t.TempDir()
	project := filepath.Join(parent, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	manager, err := NewInstanceManager(InstanceManagerOptions{StateRoot: state, OpenCodeBinary: binary, VerifyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	binding := ProjectBinding{ProjectID: "demo-project", RootPath: project, RootHash: strings.Repeat("a", 64)}
	lease, err := manager.Ensure(context.Background(), "bki_abcdef1234567890", binding)
	if err != nil {
		t.Fatal(err)
	}
	pid := lease.Record.PID
	lease.Release()
	if err := os.Rename(project, filepath.Join(parent, "old-project")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Ensure(context.Background(), "bki_abcdef1234567890", binding); err == nil || !strings.Contains(err.Error(), "root identity changed") {
		t.Fatalf("expected replaced project root refusal, got %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if processAlive(pid) {
		t.Fatalf("server for replaced project root %d survived", pid)
	}
}

func TestInstanceCatalogIsSeparateAndRestartRecordsFailClosed(t *testing.T) {
	state := t.TempDir()
	binary := helperBinary(t)
	backends := filepath.Join(state, "backends.json")
	original := []byte(`{"sentinel":"catalog-owned-by-api"}`)
	if err := os.WriteFile(backends, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "events"), 0o700); err != nil {
		t.Fatal(err)
	}
	record := InstanceRecord{InstanceID: "bki_abcdef1234567890", ProjectID: "demo-project", ProjectRoot: t.TempDir(), ProjectRootHash: strings.Repeat("a", 64), ServerURL: "http://127.0.0.1:47831", PID: 999999, PGID: 999999, Executable: binary, ExecutableSHA256: mustDigest(t, binary), CommandSHA256: strings.Repeat("b", 64), StartedAt: "2026-07-12T12:00:00Z", LastVerifiedAt: "2026-07-12T12:00:00Z", LastUsedAt: "2026-07-12T12:00:00Z", State: "healthy"}
	content, err := json.Marshal(instanceCatalog{SchemaVersion: instanceCatalogSchema, Instances: []InstanceRecord{record}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "events", "opencode-instances.json"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := NewInstanceManager(InstanceManagerOptions{StateRoot: state, OpenCodeBinary: binary})
	if err != nil {
		t.Fatal(err)
	}
	records := manager.List()
	if len(records) != 1 || records[0].State != "recovered" {
		t.Fatalf("records=%#v", records)
	}
	after, err := os.ReadFile(backends)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) {
		t.Fatalf("backend catalog was changed: %s", after)
	}
}

func TestRecoveredManagedInstanceRefusesDuplicateLaunchWhileRecordedPIDIsLive(t *testing.T) {
	state := t.TempDir()
	binary := helperBinary(t)
	project := t.TempDir()
	canonicalProject, err := canonicalProjectRoot(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "events"), 0o700); err != nil {
		t.Fatal(err)
	}
	record := InstanceRecord{InstanceID: "bki_abcdef1234567890", ProjectID: "demo-project", ProjectRoot: canonicalProject, ProjectRootHash: strings.Repeat("a", 64), ServerURL: "http://127.0.0.1:47831", PID: os.Getpid(), PGID: syscall.Getpgrp(), Executable: binary, ExecutableSHA256: mustDigest(t, binary), CommandSHA256: strings.Repeat("b", 64), StartedAt: "2026-07-12T12:00:00Z", LastVerifiedAt: "2026-07-12T12:00:00Z", LastUsedAt: "2026-07-12T12:00:00Z", State: "healthy"}
	content, err := json.Marshal(instanceCatalog{SchemaVersion: instanceCatalogSchema, Instances: []InstanceRecord{record}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "events", "opencode-instances.json"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := NewInstanceManager(InstanceManagerOptions{StateRoot: state, OpenCodeBinary: binary})
	if err != nil {
		t.Fatal(err)
	}
	binding := ProjectBinding{ProjectID: record.ProjectID, RootPath: project, RootHash: record.ProjectRootHash}
	if _, err := manager.Ensure(context.Background(), record.InstanceID, binding); err == nil || !strings.Contains(err.Error(), "live unverified process") {
		t.Fatalf("expected fail-closed recovered process refusal, got %v", err)
	}
}

func TestSegmentStoreUsesRuntimeIssuedSessionAndPersists(t *testing.T) {
	state := t.TempDir()
	now := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	store, err := NewSegmentStore(state, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	conversation, job := "conv_abcdef1234567890", "job_abcdef1234567890"
	record, err := store.Record(conversation, job, runconfig.BackendPi, nil, nil, "runtime-session-1")
	if err != nil {
		t.Fatal(err)
	}
	if record.SessionID != "runtime-session-1" {
		t.Fatalf("session=%q", record.SessionID)
	}
	now = now.Add(time.Minute)
	nextJob := "job_1234567890abcdef"
	updated, err := store.Record(conversation, nextJob, runconfig.BackendPi, nil, nil, "runtime-session-1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.SegmentID != record.SegmentID || updated.JobID != nextJob {
		t.Fatalf("updated=%#v", updated)
	}
	reloaded, err := NewSegmentStore(state, nil)
	if err != nil {
		t.Fatal(err)
	}
	if session, ok := reloaded.ResumeSession(conversation, runconfig.BackendPi, nil, nil); !ok || session != "runtime-session-1" {
		t.Fatalf("resume=%q %v", session, ok)
	}
	if _, err := reloaded.Record(conversation, "job_aaaaaaaaaaaaaaaa", runconfig.BackendPi, nil, nil, "runtime-session-2"); err != nil {
		t.Fatal(err)
	}
	if records := reloaded.List(); len(records) != 2 || records[0].Active {
		t.Fatalf("segments=%#v", records)
	}
	instance, generationOne, generationTwo := "bki_abcdef1234567890", strings.Repeat("a", 64), strings.Repeat("b", 64)
	if _, err := reloaded.Record("conv_aaaaaaaaaaaaaaaa", "job_bbbbbbbbbbbbbbbb", runconfig.BackendOpenCodeHTTP, &instance, &generationOne, "http-session"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.ResumeSession("conv_aaaaaaaaaaaaaaaa", runconfig.BackendOpenCodeHTTP, &instance, &generationTwo); ok {
		t.Fatal("session resumed across a different managed server generation")
	}
}

func helperBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "opencode")
	script := fmt.Sprintf("#!/bin/sh\nDERBY_OPENCODE_HELPER=1 exec %s -test.run=TestOpenCodeHelperProcess -- \"$@\"\n", strconv.Quote(os.Args[0]))
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
func mustDigest(t *testing.T, path string) string {
	t.Helper()
	value, err := digestFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
