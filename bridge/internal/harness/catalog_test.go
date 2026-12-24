package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseAgyModelsHandlesSpinnerFrames(t *testing.T) {
	output := "\r⠋ Fetching available models...\r⠙ Fetching available models...\n" +
		"\r⠹ Fetching models...\r gemini-4-neon-high            Gemini Neon (High)\n" +
		"gemini-4-neon-xhigh\tGemini Neon (XHigh)\n" +
		"\n" +
		"claude-opus-5-5-high          Claude Opus 5.5 (High)\n" +
		"bad id          Bad Label\n" +
		"⠸ Fetching available models...\n" +
		"label-missing   \n"
	models := ParseAgyModels(output)
	want := []HarnessModel{
		{ID: "gemini-4-neon-high", Label: "Gemini Neon (High)"},
		{ID: "gemini-4-neon-xhigh", Label: "Gemini Neon (XHigh)"},
		{ID: "claude-opus-5-5-high", Label: "Claude Opus 5.5 (High)"},
	}
	if len(models) != len(want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
	for i := range want {
		if models[i] != want[i] {
			t.Fatalf("models[%d] = %+v, want %+v", i, models[i], want[i])
		}
	}
	if empty := ParseAgyModels("\r⠋ Fetching available models...\n"); empty == nil || len(empty) != 0 {
		t.Fatalf("empty output models = %#v, want non-nil empty slice", empty)
	}
}

func TestParseAgyUsage(t *testing.T) {
	longDescription := strings.Repeat("é", 400)
	output, err := json.Marshal(map[string]any{
		"conversation_id": "",
		"status":          "SUCCESS",
		"command": map[string]any{
			"name": "usage",
			"data": map[string]any{
				"description": "Quota usage",
				"groups": []any{
					map[string]any{
						"name":        "Gemini Models",
						"description": "Models within this group: Gemini Neon",
						"buckets": []any{
							map[string]any{
								"id":                 "gemini-weekly",
								"name":               "Weekly Limit Remaining",
								"description":        "You have used some of your weekly limit.",
								"window":             "weekly",
								"remaining_fraction": 0.3441203534603119,
								"reset_time":         "2026-12-25T05:18:40Z",
							},
							map[string]any{
								"id":                 "gemini-five-hour",
								"name":               "Five Hour Limit Remaining",
								"window":             "five_hour",
								"remaining_fraction": 1,
							},
						},
					},
					map[string]any{
						"name":        "Claude Models",
						"description": longDescription,
						"buckets": []any{
							map[string]any{
								"id":                 "claude-weekly",
								"name":               "Weekly Limit Remaining",
								"description":        longDescription,
								"window":             "weekly",
								"remaining_fraction": 1.8,
								"reset_time":         "not-a-time",
							},
							map[string]any{
								"id":                 "claude-daily",
								"name":               "Daily Limit Remaining",
								"window":             "daily",
								"remaining_fraction": -0.2,
							},
						},
					},
					map[string]any{
						"name": "",
						"buckets": []any{
							map[string]any{"id": "ignored", "name": "Ignored", "window": "weekly", "remaining_fraction": 0.5},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := ParseAgyUsage(output)
	if err != nil {
		t.Fatalf("ParseAgyUsage: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("groups = %+v, want 2", groups)
	}
	gemini := groups[0]
	if gemini.Name != "Gemini Models" || gemini.Description != "Models within this group: Gemini Neon" {
		t.Fatalf("gemini group = %+v", gemini)
	}
	if len(gemini.Buckets) != 2 {
		t.Fatalf("gemini buckets = %+v, want 2", gemini.Buckets)
	}
	weekly := gemini.Buckets[0]
	if weekly.ID != "gemini-weekly" || weekly.Name != "Weekly Limit Remaining" || weekly.Window != "weekly" {
		t.Fatalf("weekly bucket = %+v", weekly)
	}
	if weekly.RemainingFraction != 0.3441203534603119 || weekly.ResetTime != "2026-12-25T05:18:40Z" {
		t.Fatalf("weekly bucket quota = %+v", weekly)
	}
	if weekly.Description != "You have used some of your weekly limit." {
		t.Fatalf("weekly description = %q", weekly.Description)
	}
	if five := gemini.Buckets[1]; five.ResetTime != "" || five.Description != "" || five.RemainingFraction != 1 {
		t.Fatalf("five-hour bucket = %+v", five)
	}
	claude := groups[1]
	if !utf8.ValidString(claude.Description) || len(claude.Description) > maxUsageDescriptionLen {
		t.Fatalf("claude description length = %d valid=%t", len(claude.Description), utf8.ValidString(claude.Description))
	}
	if len(claude.Buckets) != 2 {
		t.Fatalf("claude buckets = %+v, want 2", claude.Buckets)
	}
	if bucket := claude.Buckets[0]; bucket.RemainingFraction != 1 || bucket.ResetTime != "" {
		t.Fatalf("clamped bucket = %+v", bucket)
	}
	if bucket := claude.Buckets[1]; bucket.RemainingFraction != 0 {
		t.Fatalf("negative bucket = %+v", bucket)
	}
}

func TestParseAgyUsageRejectsNonSuccessAndMalformed(t *testing.T) {
	if _, err := ParseAgyUsage([]byte(`{"status":"FAILED","command":{"data":{"groups":[]}}}`)); err == nil {
		t.Fatal("non-SUCCESS status accepted")
	}
	if _, err := ParseAgyUsage([]byte(`not json`)); err == nil {
		t.Fatal("malformed JSON accepted")
	}
}

func TestCatalogProberCachesModelsAndUsageSeparately(t *testing.T) {
	prober := NewCatalogProber()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var modelCalls, usageCalls atomic.Int32
	models := "gemini-4-neon-high   Gemini Neon (High)\n"
	usage := `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"w","name":"Weekly","window":"weekly","remaining_fraction":0.5}]}]}}}`
	opts := CatalogOptions{
		Now: func() time.Time { return now },
		Runner: func(_ context.Context, spec CatalogCommand) ([]byte, error) {
			switch strings.Join(spec.Args, " ") {
			case "models":
				modelCalls.Add(1)
				return []byte(models), nil
			case "usage --json":
				usageCalls.Add(1)
				return []byte(usage), nil
			default:
				return nil, errors.New("unexpected args")
			}
		},
	}

	firstModels := prober.ProbeModels(context.Background(), opts)
	if modelCalls.Load() != 1 || len(firstModels.Models) != 1 {
		t.Fatalf("first models = %+v calls=%d", firstModels, modelCalls.Load())
	}
	now = now.Add(30 * time.Second)
	secondModels := prober.ProbeModels(context.Background(), opts)
	if modelCalls.Load() != 1 || secondModels.ProbedAt != firstModels.ProbedAt {
		t.Fatalf("cached models = %+v calls=%d", secondModels, modelCalls.Load())
	}

	firstUsage := prober.ProbeUsage(context.Background(), opts)
	if usageCalls.Load() != 1 || len(firstUsage.Groups) != 1 {
		t.Fatalf("first usage = %+v calls=%d", firstUsage, usageCalls.Load())
	}
	now = now.Add(31 * time.Second)
	if _, calls := prober.ProbeUsage(context.Background(), opts), usageCalls.Load(); calls != 1 {
		t.Fatalf("usage cache re-ran within TTL: calls=%d", calls)
	}
	if _, calls := prober.ProbeModels(context.Background(), opts), modelCalls.Load(); calls != 1 {
		t.Fatalf("models cache expired early: calls=%d", calls)
	}
	now = now.Add(30 * time.Second)
	usageAgain := prober.ProbeUsage(context.Background(), opts)
	if usageCalls.Load() != 2 || usageAgain.ProbedAt == firstUsage.ProbedAt {
		t.Fatalf("expired usage cache = %+v calls=%d", usageAgain, usageCalls.Load())
	}

	now = now.Add(5 * time.Minute)
	modelsAgain := prober.ProbeModels(context.Background(), opts)
	if modelCalls.Load() != 2 || modelsAgain.ProbedAt == firstModels.ProbedAt {
		t.Fatalf("expired models cache = %+v calls=%d", modelsAgain, modelCalls.Load())
	}
	now = now.Add(time.Second)
	refresh := opts
	refresh.Refresh = true
	refreshed := prober.ProbeModels(context.Background(), refresh)
	if modelCalls.Load() != 3 || refreshed.ProbedAt == modelsAgain.ProbedAt {
		t.Fatalf("refresh models = %+v calls=%d", refreshed, modelCalls.Load())
	}
}

func TestCatalogProberCoalescesConcurrentProbes(t *testing.T) {
	prober := NewCatalogProber()
	fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var probes atomic.Int32
	opts := CatalogOptions{
		Now: func() time.Time { return fixed },
		Runner: func(ctx context.Context, _ CatalogCommand) ([]byte, error) {
			if probes.Add(1) == 1 {
				close(firstStarted)
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return []byte("gemini-4-neon-high   Gemini Neon (High)\n"), nil
		},
	}
	first := make(chan HarnessModelsResult, 1)
	go func() { first <- prober.ProbeModels(context.Background(), opts) }()
	<-firstStarted
	second := make(chan HarnessModelsResult, 1)
	go func() { second <- prober.ProbeModels(context.Background(), opts) }()
	time.Sleep(10 * time.Millisecond)
	close(releaseFirst)
	firstResult := <-first
	secondResult := <-second
	if got := probes.Load(); got != 1 {
		t.Fatalf("concurrent uncached probes ran %d times, want 1", got)
	}
	if firstResult.ProbedAt != secondResult.ProbedAt || len(secondResult.Models) != 1 {
		t.Fatalf("coalesced results = %+v and %+v", firstResult, secondResult)
	}
}

func TestCatalogProberRefreshBeatsOlderInFlight(t *testing.T) {
	prober := NewCatalogProber()
	olderAt := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	newerAt := olderAt.Add(10 * time.Second)
	readAt := newerAt.Add(5 * time.Second)
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	oldOpts := CatalogOptions{
		Now: func() time.Time { return olderAt },
		Runner: func(ctx context.Context, _ CatalogCommand) ([]byte, error) {
			close(oldStarted)
			select {
			case <-releaseOld:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte("older-model   Older\n"), nil
		},
	}
	oldDone := make(chan HarnessModelsResult, 1)
	go func() { oldDone <- prober.ProbeModels(context.Background(), oldOpts) }()
	<-oldStarted

	var newerProbes atomic.Int32
	newerOpts := CatalogOptions{
		Now:     func() time.Time { return newerAt },
		Refresh: true,
		Runner: func(context.Context, CatalogCommand) ([]byte, error) {
			newerProbes.Add(1)
			return []byte("newer-model   Newer\n"), nil
		},
	}
	newer := prober.ProbeModels(context.Background(), newerOpts)
	if newerProbes.Load() != 1 || len(newer.Models) != 1 || newer.Models[0].ID != "newer-model" {
		t.Fatalf("refresh result = %+v calls=%d", newer, newerProbes.Load())
	}
	close(releaseOld)
	older := <-oldDone
	if len(older.Models) != 1 || older.Models[0].ID != "older-model" {
		t.Fatalf("older result = %+v", older)
	}

	var cachedProbes atomic.Int32
	readOpts := CatalogOptions{
		Now: func() time.Time { return readAt },
		Runner: func(context.Context, CatalogCommand) ([]byte, error) {
			cachedProbes.Add(1)
			return []byte("stale-model   Stale\n"), nil
		},
	}
	cached := prober.ProbeModels(context.Background(), readOpts)
	if cachedProbes.Load() != 0 {
		t.Fatalf("cache miss after refresh: probes=%d", cachedProbes.Load())
	}
	if len(cached.Models) != 1 || cached.Models[0].ID != "newer-model" || cached.ProbedAt != newer.ProbedAt {
		t.Fatalf("cached result = %+v, want newer %+v", cached, newer)
	}
}

func TestCatalogProbeUsesSanitizedEnvAndArgs(t *testing.T) {
	prober := NewCatalogProber()
	var got []CatalogCommand
	opts := CatalogOptions{
		Env: map[string]string{
			"PATH":            "/opt/bin",
			"HOME":            "/home/me",
			"XDG_RUNTIME_DIR": "/run/user/1000",
		},
		ExtraEnv: map[string]string{
			"SSH_CONNECTION": "derby 0 derby 0",
			"B":              "2",
			"A":              "1",
			"HOME":           "/ignored",
			"AVENOR_X":       "ignored",
			"BAD-NAME":       "ignored",
		},
		Refresh: true,
		Runner: func(_ context.Context, spec CatalogCommand) ([]byte, error) {
			got = append(got, spec)
			if len(spec.Args) > 0 && spec.Args[0] == "models" {
				return []byte("gemini-4-neon-high   Gemini Neon (High)\n"), nil
			}
			return []byte(`{"status":"SUCCESS","command":{"data":{"groups":[]}}}`), nil
		},
	}
	prober.ProbeModels(context.Background(), opts)
	opts.Refresh = true
	prober.ProbeUsage(context.Background(), opts)
	if len(got) != 2 {
		t.Fatalf("commands = %+v, want 2", got)
	}
	wantEnv := []string{
		"PATH=/opt/bin",
		"HOME=/home/me",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"A=1",
		"B=2",
		"SSH_CONNECTION=derby 0 derby 0",
	}
	if got[0].Name != "agy" || strings.Join(got[0].Args, " ") != "models" {
		t.Fatalf("models command = %+v", got[0])
	}
	if strings.Join(got[0].Env, "\n") != strings.Join(wantEnv, "\n") {
		t.Fatalf("models env = %q, want %q", got[0].Env, wantEnv)
	}
	if got[1].Name != "agy" || strings.Join(got[1].Args, " ") != "usage --json" {
		t.Fatalf("usage command = %+v", got[1])
	}
	if strings.Join(got[1].Env, "\n") != strings.Join(wantEnv, "\n") {
		t.Fatalf("usage env = %q, want %q", got[1].Env, wantEnv)
	}
}

func TestCatalogProbeFailureReturnsEmptyResultWithBoundedError(t *testing.T) {
	prober := NewCatalogProber()
	failure := errors.New("auth required\r\n" + strings.Repeat("x", 1200))
	opts := CatalogOptions{
		Now: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		Runner: func(context.Context, CatalogCommand) ([]byte, error) {
			return nil, failure
		},
	}
	models := prober.ProbeModels(context.Background(), opts)
	if models.Harness != HarnessAgy || models.ProbedAt != "2026-12-22T12:00:00Z" {
		t.Fatalf("failed models result = %+v", models)
	}
	if models.Models == nil || len(models.Models) != 0 {
		t.Fatalf("failed models = %#v, want non-nil empty slice", models.Models)
	}
	if models.Error == "" || len(models.Error) > maxCatalogErrorLen || strings.ContainsAny(models.Error, "\r\n") || !utf8.ValidString(models.Error) {
		t.Fatalf("failed models error = %q", models.Error)
	}

	usage := prober.ProbeUsage(context.Background(), opts)
	if usage.Harness != HarnessAgy || usage.Groups == nil || len(usage.Groups) != 0 {
		t.Fatalf("failed usage result = %+v", usage)
	}
	if usage.Error == "" || len(usage.Error) > maxCatalogErrorLen || strings.ContainsAny(usage.Error, "\r\n") || !utf8.ValidString(usage.Error) {
		t.Fatalf("failed usage error = %q", usage.Error)
	}
}

func TestCatalogProberClaudeModels(t *testing.T) {
	prober := NewCatalogProber()
	var runnerCalls atomic.Int32
	opts := CatalogOptions{
		Harness: HarnessClaude,
		Now:     func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		Runner: func(context.Context, CatalogCommand) ([]byte, error) {
			runnerCalls.Add(1)
			return nil, errors.New("claude models must not run a subprocess")
		},
	}
	result := prober.ProbeModels(context.Background(), opts)
	if result.Error != "" || result.Harness != HarnessClaude || result.ProbedAt != "2026-12-22T12:00:00Z" {
		t.Fatalf("claude models result = %+v", result)
	}
	want := []HarnessModel{
		{ID: "sonnet", Label: "Claude Sonnet (latest)"},
		{ID: "opus", Label: "Claude Opus (latest)"},
		{ID: "haiku", Label: "Claude Haiku (latest)"},
		{ID: "opusplan", Label: "Claude Opus Plan"},
	}
	if len(result.Models) != len(want) {
		t.Fatalf("claude models = %+v, want %+v", result.Models, want)
	}
	for i := range want {
		if result.Models[i] != want[i] {
			t.Fatalf("claude models[%d] = %+v, want %+v", i, result.Models[i], want[i])
		}
	}
	if runnerCalls.Load() != 0 {
		t.Fatalf("claude models ran a subprocess %d times", runnerCalls.Load())
	}
}

func TestCatalogProberCodexMissingCache(t *testing.T) {
	prober := NewCatalogProber()
	result := prober.ProbeModels(context.Background(), CatalogOptions{
		Harness:         HarnessCodex,
		CodexModelsPath: filepath.Join(t.TempDir(), "models_cache.json"),
		Now:             func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
	})
	if result.Error != "" || result.Harness != HarnessCodex || result.ProbedAt != "2026-12-22T12:00:00Z" {
		t.Fatalf("missing codex cache result = %+v", result)
	}
	if result.Models == nil || len(result.Models) != 0 {
		t.Fatalf("missing codex models = %#v, want non-nil empty slice", result.Models)
	}
}

func TestCatalogProberCodexModelsCache(t *testing.T) {
	codexHome := t.TempDir()
	cache := `{"models":[
		{"slug":"gpt-5-codex","display_name":"GPT-5 Codex","visibility":"list"},
		{"slug":"hidden-model","display_name":"Hidden Model","visibility":"hide"},
		{"slug":"","display_name":"Missing Slug","visibility":"list"},
		{"id":"id-model","name":"ID Model"},
		{"name":"name-model","label":"Name Model"}
	]}`
	if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"), []byte(cache), 0o600); err != nil {
		t.Fatal(err)
	}
	prober := NewCatalogProber()
	result := prober.ProbeModels(context.Background(), CatalogOptions{
		Harness: HarnessCodex,
		Env:     map[string]string{"CODEX_HOME": codexHome},
		Now:     func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
	})
	if result.Error != "" || result.Harness != HarnessCodex {
		t.Fatalf("codex models result = %+v", result)
	}
	want := []HarnessModel{
		{ID: "gpt-5-codex", Label: "GPT-5 Codex"},
		{ID: "id-model", Label: "ID Model"},
		{ID: "name-model", Label: "Name Model"},
	}
	if len(result.Models) != len(want) {
		t.Fatalf("codex models = %+v, want %+v", result.Models, want)
	}
	for i := range want {
		if result.Models[i] != want[i] {
			t.Fatalf("codex models[%d] = %+v, want %+v", i, result.Models[i], want[i])
		}
	}
}

func TestCatalogProberCodexMalformedCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models_cache.json")
	if err := os.WriteFile(path, []byte(`{"models": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	prober := NewCatalogProber()
	result := prober.ProbeModels(context.Background(), CatalogOptions{
		Harness:         HarnessCodex,
		CodexModelsPath: path,
		Now:             func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
	})
	if result.Harness != HarnessCodex || result.Models == nil || len(result.Models) != 0 {
		t.Fatalf("malformed codex result = %+v", result)
	}
	if result.Error == "" || len(result.Error) > maxCatalogErrorLen || strings.ContainsAny(result.Error, "\r\n") || !utf8.ValidString(result.Error) {
		t.Fatalf("malformed codex error = %q", result.Error)
	}
}

func TestCatalogProberCachesModelsPerHarness(t *testing.T) {
	codexHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-5-codex","display_name":"GPT-5 Codex","visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	prober := NewCatalogProber()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var agyCalls atomic.Int32
	optsFor := func(name string) CatalogOptions {
		return CatalogOptions{
			Harness: name,
			Env:     map[string]string{"CODEX_HOME": codexHome},
			Now:     func() time.Time { return now },
			Runner: func(context.Context, CatalogCommand) ([]byte, error) {
				agyCalls.Add(1)
				return []byte("gemini-4-neon-high   Gemini Neon (High)\n"), nil
			},
		}
	}
	agy := prober.ProbeModels(context.Background(), optsFor(HarnessAgy))
	if agyCalls.Load() != 1 || len(agy.Models) != 1 || agy.Models[0].ID != "gemini-4-neon-high" {
		t.Fatalf("agy models = %+v calls=%d", agy, agyCalls.Load())
	}
	claude := prober.ProbeModels(context.Background(), optsFor(HarnessClaude))
	if agyCalls.Load() != 1 || claude.Harness != HarnessClaude || len(claude.Models) != 4 || claude.Models[0].ID != "sonnet" {
		t.Fatalf("claude models = %+v calls=%d", claude, agyCalls.Load())
	}
	codex := prober.ProbeModels(context.Background(), optsFor(HarnessCodex))
	if agyCalls.Load() != 1 || codex.Harness != HarnessCodex || len(codex.Models) != 1 || codex.Models[0].ID != "gpt-5-codex" {
		t.Fatalf("codex models = %+v calls=%d", codex, agyCalls.Load())
	}
	agyAgain := prober.ProbeModels(context.Background(), optsFor(HarnessAgy))
	if agyCalls.Load() != 1 || len(agyAgain.Models) != 1 || agyAgain.Models[0].ID != "gemini-4-neon-high" {
		t.Fatalf("cached agy models = %+v calls=%d", agyAgain, agyCalls.Load())
	}
	claudeAgain := prober.ProbeModels(context.Background(), optsFor(HarnessClaude))
	if agyCalls.Load() != 1 || len(claudeAgain.Models) != 4 || claudeAgain.Models[0].ID != "sonnet" {
		t.Fatalf("cached claude models = %+v calls=%d", claudeAgain, agyCalls.Load())
	}
	// An empty harness defaults to agy and shares its cache.
	defaulted := prober.ProbeModels(context.Background(), CatalogOptions{
		Env: map[string]string{"CODEX_HOME": codexHome},
		Now: func() time.Time { return now },
		Runner: func(context.Context, CatalogCommand) ([]byte, error) {
			t.Fatal("default harness re-ran the agy probe instead of using its cache")
			return nil, nil
		},
	})
	if defaulted.Harness != HarnessAgy || len(defaulted.Models) != 1 || defaulted.Models[0].ID != "gemini-4-neon-high" {
		t.Fatalf("default harness models = %+v", defaulted)
	}
}
