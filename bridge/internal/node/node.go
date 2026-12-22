// Package node reports what a Derby host has installed and what it supports.
// It is a diagnostics snapshot only: nothing here starts a process or changes
// configuration. Probes are bounded and cached for a short interval.
package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	probeTimeout     = 2 * time.Second
	versionWaitDelay = 500 * time.Millisecond
	maxPolicyBytes   = 1 << 20
	cacheTTL         = 60 * time.Second
)

const (
	reasonPooUnreachable = "poo server unreachable"
	reasonNotSupported   = "not yet supported"
)

// Options supplies the probes' environment. Zero-value functions default to the
// operating system; tests inject them to keep probes deterministic.
type Options struct {
	PooHandshake   func(context.Context) (string, error)
	LookPath       func(string) (string, error)
	RunVersion     func(context.Context, string, ...string) (string, error)
	PolicyPath     string
	PolicyExplicit bool
	Now            func() time.Time
	Refresh        bool
	Hostname       string
	OS             string
	Arch           string
	Version        string
}

// Info is the node snapshot advertised through derby/node.info.
type Info struct {
	Node            NodeInfo      `json:"node"`
	Harnesses       []HarnessInfo `json:"harnesses"`
	Avenor          ToolInfo      `json:"avenor"`
	Paddock         ToolInfo      `json:"paddock"`
	Placements      []Placement   `json:"placements"`
	PlacementsError string        `json:"placements_error,omitempty"`
	ProbedAt        string        `json:"probed_at"`
}

type NodeInfo struct {
	Hostname      string `json:"hostname"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	DerbydVersion string `json:"derbyd_version"`
}

type HarnessInfo struct {
	ID        string `json:"id"`
	Via       string `json:"via"`
	Detected  bool   `json:"detected"`
	Supported bool   `json:"supported"`
	Version   string `json:"version,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type ToolInfo struct {
	Detected bool   `json:"detected"`
	Version  string `json:"version,omitempty"`
}

type Placement struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Paddock     bool   `json:"paddock"`
}

type viaAvenorHarness struct {
	id        string
	binary    string
	supported bool
}

// agy and the unsupported Avenor backends in output order: agy first, then the
// detected-only harnesses alphabetically.
var viaAvenorHarnesses = []viaAvenorHarness{
	{id: "agy", binary: "agy", supported: true},
	{id: "claude", binary: "claude"},
	{id: "codex-app-server", binary: "codex"},
	{id: "cursor-acp", binary: "agent"},
	{id: "gemini-acp", binary: "gemini"},
	{id: "opencode-acp", binary: "opencode"},
	{id: "pi", binary: "pi"},
}

type cacheEntry struct {
	info       Info
	at         time.Time
	generation uint64
}

type probeCall struct {
	done       chan struct{}
	info       Info
	generation uint64
}

// Prober holds the cache for one host's node snapshot and coalesces concurrent
// probes so one refresh cannot overwrite a newer result.
type Prober struct {
	mu         sync.Mutex
	cache      *cacheEntry
	inflight   *probeCall
	generation uint64
}

// NewProber returns an empty prober.
func NewProber() *Prober {
	return &Prober{}
}

// Probe returns the node snapshot. Repeated calls within cacheTTL reuse the
// previous result unless Options.Refresh is true. Concurrent uncached calls
// share one probe, and a refresh started later wins over an older in-flight
// result.
func (p *Prober) Probe(ctx context.Context, opts Options) Info {
	if ctx == nil {
		ctx = context.Background()
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	runVersion := opts.RunVersion
	if runVersion == nil {
		runVersion = RunVersion
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	version := opts.Version

	p.mu.Lock()
	nowTime := now()
	if p.inflight != nil && !opts.Refresh {
		call := p.inflight
		p.mu.Unlock()
		<-call.done
		return call.info
	}
	if !opts.Refresh && p.cache != nil && !nowTime.Before(p.cache.at) && nowTime.Sub(p.cache.at) < cacheTTL {
		info := p.cache.info
		p.mu.Unlock()
		return info
	}
	p.generation++
	call := &probeCall{done: make(chan struct{}), generation: p.generation}
	p.inflight = call
	p.mu.Unlock()

	info := probeAll(ctx, opts, lookPath, runVersion, version, nowTime)

	p.mu.Lock()
	call.info = info
	if p.inflight == call {
		p.inflight = nil
	}
	if ctx.Err() == nil && (p.cache == nil || call.generation >= p.cache.generation) {
		p.cache = &cacheEntry{info: info, at: nowTime, generation: call.generation}
	}
	close(call.done)
	p.mu.Unlock()
	return info
}

// Probe returns the node snapshot using a fresh Prober.
func Probe(ctx context.Context, opts Options) Info {
	return NewProber().Probe(ctx, opts)
}

// RunVersion runs a version command under ctx in its own process group and
// returns its output. Cancellation kills the whole group, and WaitDelay bounds
// any pipe wait left by an orphaned child.
func RunVersion(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = versionWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func probeAll(ctx context.Context, opts Options, lookPath func(string) (string, error), runVersion func(context.Context, string, ...string) (string, error), version string, now time.Time) Info {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	info := Info{
		Node: NodeInfo{
			Hostname:      opts.Hostname,
			OS:            opts.OS,
			Arch:          opts.Arch,
			DerbydVersion: version,
		},
		Placements: []Placement{},
		ProbedAt:   now.UTC().Format(time.RFC3339),
	}
	if info.Node.Hostname == "" {
		info.Node.Hostname, _ = os.Hostname()
	}
	if info.Node.OS == "" {
		info.Node.OS = runtime.GOOS
	}
	if info.Node.Arch == "" {
		info.Node.Arch = runtime.GOARCH
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	// poo is always advertised; the handshake decides whether it is reachable.
	wg.Add(1)
	go func() {
		defer wg.Done()
		poo := HarnessInfo{ID: "poo", Via: "poo-server"}
		pooVersion, handshakeErr := boundedValue(probeCtx, func(probeCtx context.Context) (string, error) {
			if opts.PooHandshake == nil {
				return "", errors.New("poo handshake is not configured")
			}
			return opts.PooHandshake(probeCtx)
		})
		if handshakeErr != nil {
			poo.Detected = false
			poo.Supported = false
			poo.Reason = reasonPooUnreachable
		} else {
			poo.Detected = true
			poo.Supported = true
			poo.Version = firstLine(pooVersion)
		}
		mu.Lock()
		info.Harnesses = append(info.Harnesses, poo)
		mu.Unlock()
	}()

	var avenor ToolInfo
	wg.Add(1)
	go func() {
		defer wg.Done()
		var detected bool
		var version string
		if _, err := lookPathBounded(probeCtx, lookPath, "avenor"); err == nil {
			detected = true
			version = versionProbe(probeCtx, runVersion, "avenor", "--version")
		}
		mu.Lock()
		avenor = ToolInfo{Detected: detected, Version: version}
		mu.Unlock()
	}()

	var paddock ToolInfo
	wg.Add(1)
	go func() {
		defer wg.Done()
		var detected bool
		var version string
		if _, err := lookPathBounded(probeCtx, lookPath, "paddock"); err == nil {
			detected = true
			version = versionProbe(probeCtx, runVersion, "paddock", "version")
		}
		mu.Lock()
		paddock = ToolInfo{Detected: detected, Version: version}
		mu.Unlock()
	}()

	harnesses := make([]HarnessInfo, 0, len(viaAvenorHarnesses))
	for _, harness := range viaAvenorHarnesses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entry := HarnessInfo{
				ID:        harness.id,
				Via:       "avenor",
				Supported: harness.supported,
			}
			if _, err := lookPathBounded(probeCtx, lookPath, "avenor"); err == nil {
				if _, err := lookPathBounded(probeCtx, lookPath, harness.binary); err == nil {
					entry.Detected = true
					entry.Version = versionProbe(probeCtx, runVersion, harness.binary, "--version")
				}
			}
			if entry.Detected && !harness.supported {
				entry.Reason = reasonNotSupported
			}
			mu.Lock()
			harnesses = append(harnesses, entry)
			mu.Unlock()
		}()
	}

	placements, placementsErr := boundedValue(probeCtx, func(context.Context) ([]Placement, error) {
		return loadPlacements(opts)
	})
	wg.Wait()

	// Order: poo, agy, then the rest of the Avenor harnesses in their declared
	// (alphabetical) order. Undetected ones are omitted except agy.
	ordered := make([]HarnessInfo, 0, len(harnesses)+1)
	for _, entry := range info.Harnesses {
		if entry.ID == "poo" {
			ordered = append(ordered, entry)
		}
	}
	harnessesByID := map[string]HarnessInfo{}
	for _, entry := range harnesses {
		harnessesByID[entry.ID] = entry
	}
	for _, harness := range viaAvenorHarnesses {
		entry, ok := harnessesByID[harness.id]
		if !ok {
			continue
		}
		if entry.Detected || harness.id == "agy" {
			ordered = append(ordered, entry)
		}
	}
	info.Harnesses = ordered
	info.Avenor = avenor
	info.Paddock = paddock
	if placementsErr != nil {
		info.PlacementsError = placementsErr.Error()
		info.Placements = []Placement{}
	} else {
		info.Placements = placements
	}
	return info
}

func versionProbe(ctx context.Context, runVersion func(context.Context, string, ...string) (string, error), bin string, args ...string) string {
	out, err := boundedValue(ctx, func(probeCtx context.Context) (string, error) {
		return runVersion(probeCtx, bin, args...)
	})
	if err != nil {
		return ""
	}
	return firstLine(out)
}

func lookPathBounded(ctx context.Context, lookPath func(string) (string, error), bin string) (string, error) {
	return boundedValue(ctx, func(context.Context) (string, error) {
		return lookPath(bin)
	})
}

func boundedValue[T any](ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	type result struct {
		value T
		err   error
	}
	var zero T
	if err := probeCtx.Err(); err != nil {
		return zero, err
	}
	done := make(chan result, 1)
	go func() {
		value, err := fn(probeCtx)
		done <- result{value: value, err: err}
	}()
	select {
	case res := <-done:
		return res.value, res.err
	case <-probeCtx.Done():
		select {
		case res := <-done:
			return res.value, res.err
		default:
			return zero, probeCtx.Err()
		}
	}
}

func firstLine(value string) string {
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line != "" {
			return line
		}
	}
	return ""
}

type policyFile struct {
	AllowedArgv    []string `json:"allowed_argv"`
	LaunchWrappers []struct {
		ID          string   `json:"id"`
		Description string   `json:"description"`
		Argv        []string `json:"argv"`
	} `json:"launch_wrappers"`
}

func loadPlacements(opts Options) ([]Placement, error) {
	path := opts.PolicyPath
	if path == "" {
		if opts.PolicyExplicit {
			return nil, errors.New("launch wrapper policy path is empty")
		}
		return []Placement{}, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !opts.PolicyExplicit {
				return []Placement{}, nil
			}
			return nil, fmt.Errorf("launch wrapper policy not found: %s", path)
		}
		return nil, fmt.Errorf("read launch wrapper policy: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("launch wrapper policy is not a regular file: %s", path)
	}
	if info.Size() > maxPolicyBytes {
		return nil, fmt.Errorf("launch wrapper policy exceeds %d bytes: %s", maxPolicyBytes, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read launch wrapper policy: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxPolicyBytes+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read launch wrapper policy: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("read launch wrapper policy: %w", closeErr)
	}
	if len(data) > maxPolicyBytes {
		return nil, fmt.Errorf("launch wrapper policy exceeds %d bytes: %s", maxPolicyBytes, path)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("launch wrapper policy must be a JSON object")
	}
	var policy policyFile
	if err := json.Unmarshal(trimmed, &policy); err != nil {
		return nil, fmt.Errorf("parse launch wrapper policy: %w", err)
	}
	seen := make(map[string]bool, len(policy.LaunchWrappers))
	placements := make([]Placement, 0, len(policy.LaunchWrappers))
	for index, wrapper := range policy.LaunchWrappers {
		id := strings.TrimSpace(wrapper.ID)
		if id == "" {
			return nil, fmt.Errorf("launch wrapper %d has an empty id", index)
		}
		if seen[id] {
			return nil, fmt.Errorf("launch wrapper id %q is duplicated", id)
		}
		seen[id] = true
		if len(wrapper.Argv) == 0 {
			return nil, fmt.Errorf("launch wrapper %q has an empty argv", id)
		}
		placements = append(placements, Placement{
			ID:          wrapper.ID,
			Description: wrapper.Description,
			Paddock:     filepath.Base(wrapper.Argv[0]) == "paddock",
		})
	}
	return placements, nil
}
