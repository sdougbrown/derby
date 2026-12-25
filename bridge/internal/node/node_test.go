package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func fixedNow(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func lookPaths(found ...string) func(string) (string, error) {
	set := map[string]bool{}
	for _, bin := range found {
		set[bin] = true
	}
	return func(bin string) (string, error) {
		if set[bin] {
			return "/usr/bin/" + bin, nil
		}
		return "", errors.New("not found")
	}
}

func versions(byBinary map[string]string) func(context.Context, string, ...string) (string, error) {
	return func(_ context.Context, bin string, _ ...string) (string, error) {
		if value, ok := byBinary[bin]; ok {
			return value, nil
		}
		return "", errors.New("no version")
	}
}

func baseOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		PooHandshake:   func(context.Context) (string, error) { return "v0.34.1", nil },
		LookPath:       lookPaths(),
		RunVersion:     versions(map[string]string{}),
		PolicyPath:     filepath.Join(t.TempDir(), "missing.json"),
		PolicyExplicit: false,
		Now:            fixedNow(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		Refresh:        true,
		Hostname:       "rocky",
		OS:             "linux",
		Arch:           "amd64",
		Version:        "1.2.3",
	}
}

func harnessIDs(info Info) []string {
	ids := make([]string, len(info.Harnesses))
	for i, harness := range info.Harnesses {
		ids[i] = harness.ID
	}
	return ids
}

func TestProbeReportsPooAndAgy(t *testing.T) {
	opts := baseOptions(t)
	opts.LookPath = lookPaths("avenor", "agy", "claude", "codex", "paddock")
	opts.RunVersion = versions(map[string]string{
		"avenor":  "avenor v0.59.0\ncommit deadbeef\n",
		"agy":     "1.6.1\nextra",
		"claude":  "2.1.0",
		"codex":   "0.101.0",
		"paddock": "paddock 0.4.0",
	})
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(`{
		"allowed_argv": [["/usr/bin/bwrap"]],
		"launch_wrappers": [
			{"id": "plain", "description": "Plain wrapper", "argv": ["/usr/bin/bwrap", "--", "sh"]},
			{"id": "sandbox", "description": "Paddock sandbox", "argv": ["/usr/local/bin/paddock", "run"]}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	opts.PolicyPath = policy
	opts.PolicyExplicit = true

	info := Probe(context.Background(), opts)

	if info.Node != (NodeInfo{Hostname: "rocky", OS: "linux", Arch: "amd64", DerbydVersion: "1.2.3"}) {
		t.Fatalf("node = %+v", info.Node)
	}
	if got, want := strings.Join(harnessIDs(info), ","), "poo,agy,claude,codex"; got != want {
		t.Fatalf("harness order = %s, want %s", got, want)
	}
	byID := map[string]HarnessInfo{}
	for _, harness := range info.Harnesses {
		byID[harness.ID] = harness
	}
	if poo := byID["poo"]; !poo.Detected || !poo.Supported || poo.Via != "poo-server" || poo.Version != "v0.34.1" || poo.Reason != "" {
		t.Errorf("poo harness = %+v", poo)
	}
	if agy := byID["agy"]; !agy.Detected || !agy.Supported || agy.Via != "avenor" || agy.Version != "1.6.1" || agy.Reason != "" {
		t.Errorf("agy harness = %+v", agy)
	}
	if claude := byID["claude"]; !claude.Detected || !claude.Supported || claude.Via != "avenor" || claude.Version != "2.1.0" || claude.Reason != "" {
		t.Errorf("claude harness = %+v", claude)
	}
	if codex := byID["codex"]; !codex.Detected || !codex.Supported || codex.Via != "avenor" || codex.Version != "0.101.0" || codex.Reason != "" {
		t.Errorf("codex harness = %+v", codex)
	}
	if !info.Avenor.Detected || info.Avenor.Version != "avenor v0.59.0" {
		t.Errorf("avenor = %+v", info.Avenor)
	}
	if !info.Paddock.Detected || info.Paddock.Version != "paddock 0.4.0" {
		t.Errorf("paddock = %+v", info.Paddock)
	}
	if len(info.Placements) != 2 {
		t.Fatalf("placements = %+v", info.Placements)
	}
	if info.Placements[0].ID != "plain" || info.Placements[0].Paddock || info.Placements[1].ID != "sandbox" || !info.Placements[1].Paddock {
		t.Fatalf("placements = %+v", info.Placements)
	}
	if info.PlacementsError != "" {
		t.Fatalf("placements_error = %q", info.PlacementsError)
	}
	if info.ProbedAt != "2026-12-22T12:00:00Z" {
		t.Fatalf("probed_at = %q", info.ProbedAt)
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["placements_error"]; ok {
		t.Errorf("empty placements_error was not omitted: %s", raw)
	}
	if _, ok := decoded["room_error"]; ok {
		t.Errorf("empty room_error was not omitted: %s", raw)
	}
	for _, key := range []string{"node", "harnesses", "avenor", "paddock", "placements", "probed_at"} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("missing %q in %s", key, raw)
		}
	}
}

func TestProbeBoundsRoomErrorAtUTF8Boundary(t *testing.T) {
	opts := baseOptions(t)
	prefix := strings.Repeat("界", 341)
	opts.RoomError = prefix + "界"
	raw, err := json.Marshal(Probe(context.Background(), opts))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["room_error"] != prefix {
		t.Fatalf("room_error = %q, want 1023 bytes of complete runes", decoded["room_error"])
	}
}

func TestProbeUnreachablePoo(t *testing.T) {
	opts := baseOptions(t)
	opts.PooHandshake = func(context.Context) (string, error) { return "", errors.New("dial unix: no such file") }
	opts.LookPath = lookPaths("agy")

	info := Probe(context.Background(), opts)

	byID := map[string]HarnessInfo{}
	for _, harness := range info.Harnesses {
		byID[harness.ID] = harness
	}
	poo, ok := byID["poo"]
	if !ok {
		t.Fatal("poo is always advertised")
	}
	if poo.Detected || poo.Supported || poo.Version != "" || poo.Reason != "poo server unreachable" {
		t.Errorf("poo harness = %+v", poo)
	}
	if info.Avenor.Detected || info.Avenor.Version != "" {
		t.Errorf("avenor = %+v", info.Avenor)
	}
}

func TestProbeDetectedOnlyHarness(t *testing.T) {
	opts := baseOptions(t)
	opts.LookPath = lookPaths("avenor", "claude", "codex")
	opts.RunVersion = versions(map[string]string{
		"avenor": "v0.59.0",
		"claude": "2.1.0",
		"codex":  "0.101.0",
	})

	info := Probe(context.Background(), opts)

	if got, want := strings.Join(harnessIDs(info), ","), "poo,agy,claude,codex"; got != want {
		t.Fatalf("harness order = %s, want %s", got, want)
	}
	byID := map[string]HarnessInfo{}
	for _, harness := range info.Harnesses {
		byID[harness.ID] = harness
	}
	if claude := byID["claude"]; !claude.Detected || !claude.Supported || claude.Via != "avenor" || claude.Reason != "" || claude.Version != "2.1.0" {
		t.Errorf("claude harness = %+v", claude)
	}
	if codex := byID["codex"]; !codex.Detected || !codex.Supported || codex.Via != "avenor" || codex.Reason != "" || codex.Version != "0.101.0" {
		t.Errorf("codex harness = %+v", codex)
	}
	agy, ok := byID["agy"]
	if !ok {
		t.Fatal("agy stays present when undetected")
	}
	if agy.Detected || !agy.Supported || agy.Reason != "" || agy.Version != "" {
		t.Errorf("agy harness = %+v", agy)
	}
}

func TestProbeTimeoutBounded(t *testing.T) {
	opts := baseOptions(t)
	opts.LookPath = lookPaths("avenor", "agy")
	var observedDeadline atomic.Bool
	opts.RunVersion = func(ctx context.Context, bin string, _ ...string) (string, error) {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= probeTimeout+50*time.Millisecond {
			observedDeadline.Store(true)
		}
		<-ctx.Done()
		return "", ctx.Err()
	}

	start := time.Now()
	info := Probe(context.Background(), opts)
	elapsed := time.Since(start)

	if elapsed < probeTimeout-50*time.Millisecond || elapsed > probeTimeout+time.Second {
		t.Fatalf("blocked probe returned after %s, want about %s", elapsed, probeTimeout)
	}
	if !observedDeadline.Load() {
		t.Fatal("RunVersion did not receive a bounded context")
	}
	for _, harness := range info.Harnesses {
		if harness.Via == "avenor" && harness.Version != "" {
			t.Errorf("blocked probe reported a version: %+v", harness)
		}
	}
	if info.Avenor.Version != "" {
		t.Errorf("blocked avenor probe reported a version: %+v", info.Avenor)
	}
}

func TestPlacementsFromPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{
		"allowed_argv": [["/usr/bin/paddock"]],
		"launch_wrappers": [
			{"id": "paddock", "description": "Paddock sandbox", "argv": ["/opt/paddock", "--sandbox"]},
			{"id": "plain", "description": "Plain", "argv": ["/usr/bin/bwrap", "--", "sh"]}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := baseOptions(t)
	opts.PolicyPath = path
	opts.PolicyExplicit = true

	info := Probe(context.Background(), opts)

	if info.PlacementsError != "" {
		t.Fatalf("placements_error = %q", info.PlacementsError)
	}
	if len(info.Placements) != 2 {
		t.Fatalf("placements = %+v", info.Placements)
	}
	if info.Placements[0].ID != "paddock" || info.Placements[0].Description != "Paddock sandbox" || !info.Placements[0].Paddock {
		t.Errorf("placements[0] = %+v", info.Placements[0])
	}
	if info.Placements[1].ID != "plain" || info.Placements[1].Paddock {
		t.Errorf("placements[1] = %+v", info.Placements[1])
	}
}

func TestPlacementsExplicitMissingIsError(t *testing.T) {
	opts := baseOptions(t)
	opts.PolicyPath = filepath.Join(t.TempDir(), "missing.json")
	opts.PolicyExplicit = true

	info := Probe(context.Background(), opts)

	if info.PlacementsError == "" {
		t.Fatal("explicit missing policy must report placements_error")
	}
	if info.Placements == nil || len(info.Placements) != 0 {
		t.Fatalf("placements = %#v, want empty", info.Placements)
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"placements":[]`) {
		t.Fatalf("placements must encode as []: %s", raw)
	}
}

func TestPlacementsImplicitMissingIsEmpty(t *testing.T) {
	opts := baseOptions(t)
	opts.PolicyPath = filepath.Join(t.TempDir(), "missing.json")
	opts.PolicyExplicit = false

	info := Probe(context.Background(), opts)

	if info.PlacementsError != "" {
		t.Fatalf("placements_error = %q, want empty", info.PlacementsError)
	}
	if info.Placements == nil || len(info.Placements) != 0 {
		t.Fatalf("placements = %#v, want empty", info.Placements)
	}
}

func TestPlacementsInvalidPolicy(t *testing.T) {
	for name, content := range map[string]string{
		"malformed json":      `{"launch_wrappers": [`,
		"empty policy":        `{}`,
		"empty id":            `{"launch_wrappers":[{"id":"","description":"x","argv":["/bin/sh"]}]}`,
		"invalid id":          `{"launch_wrappers":[{"id":"two words","description":"x","argv":["/bin/sh"]}]}`,
		"missing description": `{"launch_wrappers":[{"id":"a","argv":["/bin/sh"]}]}`,
		"duplicate id":        `{"launch_wrappers":[{"id":"a","description":"x","argv":["/bin/sh"]},{"id":"a","description":"y","argv":["/bin/sh"]}]}`,
		"empty argv":          `{"launch_wrappers":[{"id":"a","description":"x","argv":[]}]}`,
		"relative executable": `{"launch_wrappers":[{"id":"a","description":"x","argv":["sh"]}]}`,
		"empty argv element":  `{"launch_wrappers":[{"id":"a","description":"x","argv":["/bin/sh",""]}]}`,
		"unknown field":       `{"launch_wrappers":[{"id":"a","description":"x","argv":["/bin/sh"],"extra":true}]}`,
		"trailing data":       `{"launch_wrappers":[{"id":"a","description":"x","argv":["/bin/sh"]}]} trailing`,
		"wrong allowed_argv":  `{"allowed_argv":["sh"]}`,
		"wrong shape":         `{"launch_wrappers":"nope"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "policy.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			opts := baseOptions(t)
			opts.PolicyPath = path
			opts.PolicyExplicit = true

			info := Probe(context.Background(), opts)

			if info.PlacementsError == "" {
				t.Fatalf("policy %q: expected placements_error", content)
			}
			if len(info.Placements) != 0 {
				t.Fatalf("policy %q: placements = %+v, want none", content, info.Placements)
			}
		})
	}
}

func TestPlacementsStaleWhenRecordedHashDiffers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{"launch_wrappers":[{"id":"plain","description":"Plain","argv":["/bin/sh"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := baseOptions(t)
	opts.PolicyPath = path
	opts.PolicyExplicit = true
	opts.RecordedPolicy = func() (PolicyRecord, bool) {
		return PolicyRecord{Path: path, SHA256: "old-hash"}, true
	}

	info := Probe(context.Background(), opts)

	if !info.PlacementsStale {
		t.Fatal("placements_stale = false, want true")
	}
}

func TestProbeCached(t *testing.T) {
	prober := NewProber()
	var probes atomic.Int32
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	opts := baseOptions(t)
	opts.Version = "cache-test"
	opts.Now = clock
	opts.Refresh = false
	opts.PooHandshake = func(context.Context) (string, error) {
		probes.Add(1)
		return "v0.34.1", nil
	}

	first := prober.Probe(context.Background(), opts)
	if probes.Load() != 1 {
		t.Fatalf("first probe count = %d, want 1", probes.Load())
	}
	now = now.Add(30 * time.Second)
	second := prober.Probe(context.Background(), opts)
	if probes.Load() != 1 {
		t.Fatalf("cached probe re-ran: count = %d, want 1", probes.Load())
	}
	if second.ProbedAt != first.ProbedAt {
		t.Fatalf("cached probed_at changed: %q -> %q", first.ProbedAt, second.ProbedAt)
	}
	now = now.Add(31 * time.Second)
	third := prober.Probe(context.Background(), opts)
	if probes.Load() != 2 {
		t.Fatalf("expired cache did not re-probe: count = %d, want 2", probes.Load())
	}
	if third.ProbedAt == first.ProbedAt {
		t.Fatalf("expired cache kept probed_at %q", third.ProbedAt)
	}
	now = now.Add(5 * time.Second)
	refresh := opts
	refresh.Refresh = true
	fourth := prober.Probe(context.Background(), refresh)
	if probes.Load() != 3 {
		t.Fatalf("refresh did not re-probe: count = %d, want 3", probes.Load())
	}
	if fourth.ProbedAt == third.ProbedAt {
		t.Fatalf("refresh kept probed_at %q", fourth.ProbedAt)
	}
}

func pooVersion(info Info) string {
	for _, harness := range info.Harnesses {
		if harness.ID == "poo" {
			return harness.Version
		}
	}
	return ""
}

func TestProberCoalescesConcurrentProbes(t *testing.T) {
	prober := NewProber()
	fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var nowCalls atomic.Int32
	secondInProbe := make(chan struct{})
	resumeSecond := make(chan struct{})
	var probes atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstReturning := make(chan struct{})
	opts := baseOptions(t)
	opts.Refresh = false
	opts.Now = func() time.Time {
		if nowCalls.Add(1) == 2 {
			close(secondInProbe)
			<-resumeSecond
		}
		return fixed
	}
	opts.PooHandshake = func(ctx context.Context) (string, error) {
		if probes.Add(1) == 1 {
			close(firstStarted)
			select {
			case <-releaseFirst:
				close(firstReturning)
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "v0.34.1", nil
	}

	first := make(chan Info, 1)
	go func() { first <- prober.Probe(context.Background(), opts) }()
	<-firstStarted
	second := make(chan Info, 1)
	go func() { second <- prober.Probe(context.Background(), opts) }()
	<-secondInProbe
	close(releaseFirst)
	<-firstReturning
	close(resumeSecond)

	firstInfo := <-first
	secondInfo := <-second
	if got := probes.Load(); got != 1 {
		t.Fatalf("concurrent uncached probes ran %d times, want 1", got)
	}
	if firstInfo.ProbedAt != secondInfo.ProbedAt {
		t.Fatalf("coalesced probes returned different snapshots: %q and %q", firstInfo.ProbedAt, secondInfo.ProbedAt)
	}
	if got := pooVersion(secondInfo); got != "v0.34.1" {
		t.Fatalf("second probe version = %q, want v0.34.1", got)
	}
	if got := pooVersion(prober.Probe(context.Background(), opts)); got != "v0.34.1" {
		t.Fatalf("cached version = %q, want v0.34.1", got)
	}
	if got := probes.Load(); got != 1 {
		t.Fatalf("cached call re-ran the probe: count = %d, want 1", got)
	}
}

func TestProberRefreshBeatsOlderInFlight(t *testing.T) {
	prober := NewProber()
	olderAt := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	newerAt := olderAt.Add(10 * time.Second)
	readAt := newerAt.Add(5 * time.Second)

	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	oldOpts := baseOptions(t)
	oldOpts.Now = fixedNow(olderAt)
	oldOpts.Refresh = false
	oldOpts.PooHandshake = func(ctx context.Context) (string, error) {
		close(oldStarted)
		select {
		case <-releaseOld:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return "v0.1.0", nil
	}
	oldDone := make(chan Info, 1)
	go func() { oldDone <- prober.Probe(context.Background(), oldOpts) }()
	<-oldStarted

	var newerProbes atomic.Int32
	newerOpts := baseOptions(t)
	newerOpts.Now = fixedNow(newerAt)
	newerOpts.Refresh = true
	newerOpts.PooHandshake = func(context.Context) (string, error) {
		newerProbes.Add(1)
		return "v0.2.0", nil
	}
	newer := prober.Probe(context.Background(), newerOpts)
	if newerProbes.Load() != 1 {
		t.Fatalf("refresh probe ran %d times, want 1", newerProbes.Load())
	}
	if got := pooVersion(newer); got != "v0.2.0" {
		t.Fatalf("refresh version = %q, want v0.2.0", got)
	}

	close(releaseOld)
	older := <-oldDone
	if got := pooVersion(older); got != "v0.1.0" {
		t.Fatalf("older in-flight version = %q, want v0.1.0", got)
	}

	var cachedProbes atomic.Int32
	readOpts := baseOptions(t)
	readOpts.Now = fixedNow(readAt)
	readOpts.Refresh = false
	readOpts.PooHandshake = func(context.Context) (string, error) {
		cachedProbes.Add(1)
		return "v0.9.9", nil
	}
	cached := prober.Probe(context.Background(), readOpts)
	if cachedProbes.Load() != 0 {
		t.Fatalf("cache miss after refresh: probes = %d, want 0", cachedProbes.Load())
	}
	if got := pooVersion(cached); got != "v0.2.0" {
		t.Fatalf("cached version = %q, want newer v0.2.0", got)
	}
	if cached.ProbedAt != newer.ProbedAt {
		t.Fatalf("cached probed_at = %q, want newer %q", cached.ProbedAt, newer.ProbedAt)
	}
}

func TestProbeLookPathBounded(t *testing.T) {
	blocked := make(chan struct{})
	t.Cleanup(func() { close(blocked) })
	opts := baseOptions(t)
	opts.LookPath = func(string) (string, error) {
		<-blocked
		return "", errors.New("released")
	}

	result := make(chan Info, 1)
	start := time.Now()
	go func() { result <- Probe(context.Background(), opts) }()
	timer := time.NewTimer(probeTimeout + time.Second)
	defer timer.Stop()
	var info Info
	select {
	case info = <-result:
	case <-timer.C:
		t.Fatal("probe did not return while LookPath was blocked")
	}
	elapsed := time.Since(start)
	if elapsed > probeTimeout+500*time.Millisecond {
		t.Fatalf("blocked LookPath probe returned after %s, want within %s", elapsed, probeTimeout)
	}
	if info.Avenor.Detected || info.Paddock.Detected {
		t.Fatalf("blocked lookups were treated as detected: avenor=%+v paddock=%+v", info.Avenor, info.Paddock)
	}
	if got := pooVersion(info); got != "v0.34.1" {
		t.Fatalf("poo version = %q, want v0.34.1", got)
	}
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return false
	}
	if err != nil {
		return errors.Is(err, syscall.EPERM)
	}
	data, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(readErr, os.ErrNotExist) || errors.Is(readErr, syscall.ESRCH) {
		return false
	}
	if readErr != nil {
		return true
	}
	index := bytes.LastIndexByte(data, ')')
	if index < 0 || index+2 >= len(data) {
		return true
	}
	state := data[index+2]
	return state != 'Z' && state != 'X'
}

func TestVersionProbeKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "version.sh")
	quoted := strings.ReplaceAll(pidFile, "'", "'\\''")
	content := fmt.Sprintf("#!/bin/sh\nsleep 60 &\nchild=$!\nprintf '%%s' \"$child\" > '%s'\nwait\n", quoted)
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && processAlive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	cleanupDone := make(chan error, 1)
	start := time.Now()
	out := versionProbe(context.Background(), func(ctx context.Context, _ string, _ ...string) (string, error) {
		value, err := RunVersion(ctx, script)
		cleanupDone <- err
		return value, err
	}, "avenor", "--version")
	elapsed := time.Since(start)
	if out != "" {
		t.Fatalf("version output = %q, want empty", out)
	}
	if elapsed > probeTimeout+500*time.Millisecond {
		t.Fatalf("version probe returned after %s, want within %s", elapsed, probeTimeout)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-cleanupDone:
	case <-timer.C:
		t.Fatal("version command did not finish cleanup")
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("script did not record its child pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse child pid %q: %v", data, err)
	}
	// Wait returns once the shell exits; the grandchild may still be
	// finishing its group SIGKILL, so give it a moment to die.
	deadline := time.Now().Add(2 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("child process %d survived version probe", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPolicyRejectsNonRegularFile(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "policy.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("create fifo: %v", err)
	}
	opts := baseOptions(t)
	opts.PolicyPath = fifo
	opts.PolicyExplicit = true

	info := Probe(context.Background(), opts)

	if !strings.Contains(info.PlacementsError, "not a regular file") {
		t.Fatalf("placements_error = %q, want non-regular file refusal", info.PlacementsError)
	}
	if len(info.Placements) != 0 {
		t.Fatalf("placements = %+v, want empty", info.Placements)
	}
}

func TestPolicyRejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	oversized := append([]byte(`{"launch_wrappers":[]}`), bytes.Repeat([]byte(" "), maxPolicyBytes)...)
	if err := os.WriteFile(path, oversized, 0o600); err != nil {
		t.Fatal(err)
	}
	opts := baseOptions(t)
	opts.PolicyPath = path
	opts.PolicyExplicit = true

	info := Probe(context.Background(), opts)

	if !strings.Contains(info.PlacementsError, "exceeds") {
		t.Fatalf("placements_error = %q, want size refusal", info.PlacementsError)
	}
	if len(info.Placements) != 0 {
		t.Fatalf("placements = %+v, want empty", info.Placements)
	}
}
