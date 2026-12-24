package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/avenor"
)

const (
	modelsCacheTTL         = 5 * time.Minute
	usageCacheTTL          = 60 * time.Second
	catalogProbeTimeout    = 10 * time.Second
	catalogWaitDelay       = 500 * time.Millisecond
	maxCatalogOutput       = 256 << 10
	maxCatalogStderr       = 4 << 10
	maxCatalogErrorLen     = 512
	maxModelIDLen          = 128
	maxModelLabelLen       = 256
	maxUsageNameLen        = 128
	maxUsageWindowLen      = 64
	maxUsageDescriptionLen = 512
)

// HarnessModel is one selectable model reported by a harness catalog.
type HarnessModel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// HarnessModelsResult is the derby/harness.models result.
type HarnessModelsResult struct {
	Harness  string         `json:"harness"`
	Models   []HarnessModel `json:"models"`
	ProbedAt string         `json:"probed_at"`
	Error    string         `json:"error,omitempty"`
}

// HarnessUsageBucket is one quota window in a usage group.
type HarnessUsageBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window"`
	RemainingFraction float64 `json:"remaining_fraction"`
	ResetTime         string  `json:"reset_time,omitempty"`
	Description       string  `json:"description,omitempty"`
}

// HarnessUsageGroup is one quota family reported by a harness.
type HarnessUsageGroup struct {
	Name        string               `json:"name"`
	Description string               `json:"description,omitempty"`
	Buckets     []HarnessUsageBucket `json:"buckets"`
}

// HarnessUsageResult is the derby/harness.usage result.
type HarnessUsageResult struct {
	Harness  string              `json:"harness"`
	Groups   []HarnessUsageGroup `json:"groups"`
	ProbedAt string              `json:"probed_at"`
	Error    string              `json:"error,omitempty"`
}

// CatalogCommand is one agy catalog invocation.
type CatalogCommand struct {
	Name string
	Args []string
	Env  []string
}

// CatalogRunner executes a catalog command. Tests inject a fake to assert argv
// and environment without launching a process.
type CatalogRunner func(context.Context, CatalogCommand) ([]byte, error)

// CatalogOptions supplies the environment and deterministic hooks for catalog
// probes. Zero-value hooks use the operating system and clock.
type CatalogOptions struct {
	Harness         string
	Env             map[string]string
	ExtraEnv        map[string]string
	Runner          CatalogRunner
	Now             func() time.Time
	Binary          string
	CodexModelsPath string
	Refresh         bool
}

type catalogCacheEntry[T any] struct {
	value      T
	at         time.Time
	generation uint64
}

type catalogCacheCall[T any] struct {
	done       chan struct{}
	value      T
	generation uint64
}

type catalogCache[T any] struct {
	mu         sync.Mutex
	entry      *catalogCacheEntry[T]
	inflight   *catalogCacheCall[T]
	generation uint64
}

func (c *catalogCache[T]) probe(ctx context.Context, refresh bool, ttl time.Duration, now time.Time, fetch func(context.Context) T) T {
	c.mu.Lock()
	if c.inflight != nil && !refresh {
		call := c.inflight
		c.mu.Unlock()
		<-call.done
		return call.value
	}
	if !refresh && c.entry != nil && !now.Before(c.entry.at) && now.Sub(c.entry.at) < ttl {
		value := c.entry.value
		c.mu.Unlock()
		return value
	}
	c.generation++
	call := &catalogCacheCall[T]{done: make(chan struct{}), generation: c.generation}
	c.inflight = call
	c.mu.Unlock()

	value := fetch(ctx)

	c.mu.Lock()
	call.value = value
	if c.inflight == call {
		c.inflight = nil
	}
	if ctx.Err() == nil && (c.entry == nil || call.generation >= c.entry.generation) {
		c.entry = &catalogCacheEntry[T]{value: value, at: now, generation: call.generation}
	}
	close(call.done)
	c.mu.Unlock()
	return value
}

// CatalogProber holds the per-harness model and usage caches and coalesces
// concurrent probes so a refresh cannot be overwritten by an older in-flight
// result.
type CatalogProber struct {
	mu     sync.Mutex
	models map[string]*catalogCache[HarnessModelsResult]
	usage  catalogCache[HarnessUsageResult]
}

// NewCatalogProber returns an empty catalog prober.
func NewCatalogProber() *CatalogProber {
	return &CatalogProber{models: map[string]*catalogCache[HarnessModelsResult]{}}
}

func (p *CatalogProber) modelsCache(harnessName string) *catalogCache[HarnessModelsResult] {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.models == nil {
		p.models = map[string]*catalogCache[HarnessModelsResult]{}
	}
	cache := p.models[harnessName]
	if cache == nil {
		cache = &catalogCache[HarnessModelsResult]{}
		p.models[harnessName] = cache
	}
	return cache
}

// ProbeModels returns the model catalog for opts.Harness, defaulting to agy.
// Repeated calls within five minutes reuse that harness's cache unless
// opts.Refresh is true.
func (p *CatalogProber) ProbeModels(ctx context.Context, opts CatalogOptions) HarnessModelsResult {
	if ctx == nil {
		ctx = context.Background()
	}
	harnessName := strings.TrimSpace(opts.Harness)
	if harnessName == "" {
		harnessName = HarnessAgy
	}
	now := catalogNow(opts)
	return p.modelsCache(harnessName).probe(ctx, opts.Refresh, modelsCacheTTL, now(), func(ctx context.Context) HarnessModelsResult {
		result := HarnessModelsResult{
			Harness:  harnessName,
			Models:   []HarnessModel{},
			ProbedAt: now().UTC().Format(time.RFC3339),
		}
		switch harnessName {
		case HarnessAgy:
			env, err := avenor.SanitizedEnv(opts.Env, nil, opts.ExtraEnv)
			if err != nil {
				result.Error = sanitizeCatalogError(err)
				return result
			}
			probeCtx, cancel := context.WithTimeout(ctx, catalogProbeTimeout)
			defer cancel()
			out, err := catalogRunner(opts)(probeCtx, CatalogCommand{
				Name: catalogBinary(opts),
				Args: []string{"models"},
				Env:  env,
			})
			if err != nil {
				result.Error = sanitizeCatalogError(err)
				return result
			}
			result.Models = ParseAgyModels(string(out))
		case HarnessClaude:
			result.Models = claudeModels()
		case HarnessCodex:
			result.Models, result.Error = probeCodexModels(opts)
		default:
			result.Error = sanitizeCatalogError(fmt.Errorf("unsupported harness %q", harnessName))
		}
		return result
	})
}

func claudeModels() []HarnessModel {
	return []HarnessModel{
		{ID: "sonnet", Label: "Claude Sonnet (latest)"},
		{ID: "opus", Label: "Claude Opus (latest)"},
		{ID: "haiku", Label: "Claude Haiku (latest)"},
		{ID: "opusplan", Label: "Claude Opus Plan"},
	}
}

func probeCodexModels(opts CatalogOptions) ([]HarnessModel, string) {
	path := codexModelsPath(opts)
	if path == "" {
		return []HarnessModel{}, ""
	}
	data, err := readBoundedCatalogFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []HarnessModel{}, ""
		}
		return []HarnessModel{}, sanitizeCatalogError(err)
	}
	models, err := parseCodexModels(data)
	if err != nil {
		return []HarnessModel{}, sanitizeCatalogError(err)
	}
	return models, ""
}

func codexModelsPath(opts CatalogOptions) string {
	if path := strings.TrimSpace(opts.CodexModelsPath); path != "" {
		return path
	}
	envValue := func(key string) string {
		if opts.Env != nil && strings.TrimSpace(opts.Env[key]) != "" {
			return strings.TrimSpace(opts.Env[key])
		}
		if opts.ExtraEnv != nil && strings.TrimSpace(opts.ExtraEnv[key]) != "" {
			return strings.TrimSpace(opts.ExtraEnv[key])
		}
		return ""
	}
	if home := envValue("CODEX_HOME"); home != "" {
		return filepath.Join(home, "models_cache.json")
	}
	if home := strings.TrimSpace(os.Getenv("CODEX_HOME")); home != "" {
		return filepath.Join(home, "models_cache.json")
	}
	home := envValue("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".codex", "models_cache.json")
}

func readBoundedCatalogFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCatalogOutput+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCatalogOutput {
		return nil, fmt.Errorf("models cache exceeds %d bytes", maxCatalogOutput)
	}
	return data, nil
}

type codexModelsCache struct {
	Models []struct {
		Slug        string `json:"slug"`
		DisplayName string `json:"display_name"`
		Visibility  string `json:"visibility"`
		ID          string `json:"id"`
		Name        string `json:"name"`
		Label       string `json:"label"`
	} `json:"models"`
}

func parseCodexModels(data []byte) ([]HarnessModel, error) {
	var cache codexModelsCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, fmt.Errorf("decode codex models cache: %w", err)
	}
	models := make([]HarnessModel, 0, len(cache.Models))
	for _, raw := range cache.Models {
		if strings.EqualFold(strings.TrimSpace(raw.Visibility), "hide") {
			continue
		}
		id := firstNonEmpty(strings.TrimSpace(raw.Slug), strings.TrimSpace(raw.ID), strings.TrimSpace(raw.Name))
		if id == "" {
			continue
		}
		label := firstNonEmpty(strings.TrimSpace(raw.DisplayName), strings.TrimSpace(raw.Label), strings.TrimSpace(raw.Name), id)
		models = append(models, HarnessModel{
			ID:    truncateCatalogText(id, maxModelIDLen),
			Label: truncateCatalogText(label, maxModelLabelLen),
		})
	}
	return models, nil
}

// ProbeUsage returns the agy quota usage. Repeated calls within 60 seconds
// reuse the cache unless Options.Refresh is true.
func (p *CatalogProber) ProbeUsage(ctx context.Context, opts CatalogOptions) HarnessUsageResult {
	if ctx == nil {
		ctx = context.Background()
	}
	now := catalogNow(opts)
	return p.usage.probe(ctx, opts.Refresh, usageCacheTTL, now(), func(ctx context.Context) HarnessUsageResult {
		result := HarnessUsageResult{
			Harness:  HarnessAgy,
			Groups:   []HarnessUsageGroup{},
			ProbedAt: now().UTC().Format(time.RFC3339),
		}
		env, err := avenor.SanitizedEnv(opts.Env, nil, opts.ExtraEnv)
		if err != nil {
			result.Error = sanitizeCatalogError(err)
			return result
		}
		probeCtx, cancel := context.WithTimeout(ctx, catalogProbeTimeout)
		defer cancel()
		out, err := catalogRunner(opts)(probeCtx, CatalogCommand{
			Name: catalogBinary(opts),
			Args: []string{"usage", "--json"},
			Env:  env,
		})
		if err != nil {
			result.Error = sanitizeCatalogError(err)
			return result
		}
		groups, err := ParseAgyUsage(out)
		if err != nil {
			result.Error = sanitizeCatalogError(err)
			return result
		}
		result.Groups = groups
		return result
	})
}

func catalogNow(opts CatalogOptions) func() time.Time {
	if opts.Now != nil {
		return opts.Now
	}
	return time.Now
}

func catalogBinary(opts CatalogOptions) string {
	if strings.TrimSpace(opts.Binary) != "" {
		return opts.Binary
	}
	return "agy"
}

func catalogRunner(opts CatalogOptions) CatalogRunner {
	if opts.Runner != nil {
		return opts.Runner
	}
	return runCatalogCommand
}

type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
	full  bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.full || b.buf.Len()+len(p) > b.limit {
		b.full = true
		return 0, fmt.Errorf("output exceeds %d bytes", b.limit)
	}
	return b.buf.Write(p)
}

func (b *boundedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *boundedBuffer) String() string { return b.buf.String() }

func runCatalogCommand(ctx context.Context, spec CatalogCommand) ([]byte, error) {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = catalogWaitDelay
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
	stdout := &boundedBuffer{limit: maxCatalogOutput}
	stderr := &boundedBuffer{limit: maxCatalogStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

// ParseAgyModels reads `agy models` output: spinner-prefixed progress lines
// followed by two-column id and label lines separated by two or more spaces or
// a tab.
func ParseAgyModels(output string) []HarnessModel {
	models := []HarnessModel{}
	for _, rawLine := range strings.Split(output, "\n") {
		line := rawLine
		if at := strings.LastIndexByte(line, '\r'); at >= 0 {
			line = line[at+1:]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		id, label := splitModelLine(line)
		id = strings.TrimSpace(id)
		label = strings.TrimSpace(label)
		if id == "" || label == "" || strings.ContainsAny(id, " \t\r\n") {
			continue
		}
		models = append(models, HarnessModel{
			ID:    truncateCatalogText(id, maxModelIDLen),
			Label: truncateCatalogText(label, maxModelLabelLen),
		})
	}
	return models
}

func splitModelLine(line string) (string, string) {
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\t':
			return line[:i], line[i+1:]
		case line[i] == ' ' && i+1 < len(line) && line[i+1] == ' ':
			end := i
			for end < len(line) && (line[end] == ' ' || line[end] == '\t') {
				end++
			}
			return line[:i], line[end:]
		}
	}
	return line, ""
}

type agyUsageEnvelope struct {
	Status  string `json:"status"`
	Command struct {
		Data struct {
			Groups []agyUsageGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type agyUsageGroup struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Buckets     []agyUsageBucket `json:"buckets"`
}

type agyUsageBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Description       string  `json:"description"`
	Window            string  `json:"window"`
	RemainingFraction float64 `json:"remaining_fraction"`
	ResetTime         string  `json:"reset_time"`
}

// ParseAgyUsage reads `agy usage --json` output and validates its envelope.
func ParseAgyUsage(output []byte) ([]HarnessUsageGroup, error) {
	var envelope agyUsageEnvelope
	if err := json.Unmarshal(output, &envelope); err != nil {
		return nil, fmt.Errorf("decode agy usage: %w", err)
	}
	if envelope.Status != "SUCCESS" {
		return nil, fmt.Errorf("agy usage status %q", envelope.Status)
	}
	groups := make([]HarnessUsageGroup, 0, len(envelope.Command.Data.Groups))
	for _, raw := range envelope.Command.Data.Groups {
		name := truncateCatalogText(strings.TrimSpace(raw.Name), maxUsageNameLen)
		if name == "" {
			continue
		}
		group := HarnessUsageGroup{
			Name:        name,
			Description: truncateCatalogText(strings.TrimSpace(raw.Description), maxUsageDescriptionLen),
			Buckets:     make([]HarnessUsageBucket, 0, len(raw.Buckets)),
		}
		for _, rawBucket := range raw.Buckets {
			id := truncateCatalogText(strings.TrimSpace(rawBucket.ID), maxUsageNameLen)
			bucketName := truncateCatalogText(strings.TrimSpace(rawBucket.Name), maxUsageNameLen)
			window := truncateCatalogText(strings.TrimSpace(rawBucket.Window), maxUsageWindowLen)
			if id == "" || bucketName == "" || window == "" {
				continue
			}
			bucket := HarnessUsageBucket{
				ID:                id,
				Name:              bucketName,
				Window:            window,
				RemainingFraction: clampFraction(rawBucket.RemainingFraction),
				Description:       truncateCatalogText(strings.TrimSpace(rawBucket.Description), maxUsageDescriptionLen),
			}
			if reset := strings.TrimSpace(rawBucket.ResetTime); reset != "" {
				if _, err := time.Parse(time.RFC3339, reset); err == nil {
					bucket.ResetTime = reset
				}
			}
			group.Buckets = append(group.Buckets, bucket)
		}
		groups = append(groups, group)
	}
	return groups, nil
}

func clampFraction(value float64) float64 {
	switch {
	case math.IsNaN(value), value < 0:
		return 0
	case value > 1:
		return 1
	default:
		return value
	}
}

func sanitizeCatalogError(err error) string {
	if err == nil {
		return ""
	}
	raw := strings.ToValidUTF8(err.Error(), "\uFFFD")
	var b strings.Builder
	pendingSpace := false
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		text = "harness command failed"
	}
	return truncateCatalogText(text, maxCatalogErrorLen)
}

func truncateCatalogText(value string, max int) string {
	if len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}
