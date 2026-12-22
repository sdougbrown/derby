//go:build derby_e2e || derby_web

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const e2ePooVersion = "v0.34.1"

type scriptedToolCall struct {
	Name      string
	Arguments map[string]any
}

type scriptedAnswer struct {
	Text      string
	ToolCalls []scriptedToolCall
}

// scriptedModel is an OpenAI-compatible endpoint that serves scripted turns
// in order. It serves its last turn a few times when the script runs out.
type scriptedModel struct {
	server  *httptest.Server
	mu      sync.Mutex
	turns   []scriptedAnswer
	index   int
	repeats int
}

const scriptedModelMaxRepeats = 3

func newScriptedModel(answers ...scriptedAnswer) *scriptedModel {
	model := &scriptedModel{turns: answers}
	model.server = httptest.NewServer(http.HandlerFunc(model.serve))
	return model
}

func (m *scriptedModel) URL() string { return m.server.URL }

func (m *scriptedModel) Close() { m.server.Close() }

func (m *scriptedModel) serve(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	if strings.HasSuffix(r.URL.Path, "/systemone") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object":  "systemone.response",
			"id":      "systemone-1",
			"created": 0,
			"answers": map[string]any{},
			"usage":   nil,
		})
		return
	}
	m.mu.Lock()
	answer := m.next()
	m.mu.Unlock()
	m.writeAnswer(w, answer)
}

func (m *scriptedModel) next() scriptedAnswer {
	if len(m.turns) == 0 {
		return scriptedAnswer{Text: "the answer"}
	}
	if m.index < len(m.turns) {
		answer := m.turns[m.index]
		m.index++
		return answer
	}
	m.repeats++
	if m.repeats > scriptedModelMaxRepeats {
		return scriptedAnswer{Text: "the answer"}
	}
	return m.turns[len(m.turns)-1]
}

func (m *scriptedModel) writeAnswer(w http.ResponseWriter, answer scriptedAnswer) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	write := func(payload string) {
		_, _ = io.WriteString(w, "data: "+payload+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	quote := func(text string) string {
		encoded, err := json.Marshal(text)
		if err != nil {
			return `""`
		}
		return string(encoded)
	}
	if answer.Text != "" || len(answer.ToolCalls) == 0 {
		write(`{"choices":[{"index":0,"delta":{"role":"assistant","content":` + quote(answer.Text) + `}}]}`)
	}
	for i, call := range answer.ToolCalls {
		arguments, err := json.Marshal(call.Arguments)
		if err != nil {
			arguments = []byte("{}")
		}
		write(fmt.Sprintf(
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":%d,"id":"call_%d","type":"function","function":{"name":%s,"arguments":%s}}]}}]}`,
			i, i+1, quote(call.Name), quote(string(arguments))))
	}
	finish := "stop"
	if len(answer.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	write(`{"choices":[{"index":0,"delta":{},"finish_reason":"` + finish + `"}]}`)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func scriptedModelSettings(path, endpoint, sessionDir string, imageInput bool, profile string) error {
	inputs := []string{"text"}
	if imageInput {
		inputs = append(inputs, "image")
	}
	document := map[string]any{
		"version":    1,
		"session":    map[string]any{"mode": "logged", "dir": sessionDir},
		"permission": map[string]any{"unmatched": "ask"},
		"endpoints":  map[string]any{"fake": map[string]any{"endpoint": endpoint + "/v1", "skip_probe": true}},
		"models": map[string]any{
			"fixture": map[string]any{
				"endpoint":      "fake",
				"model_id":      "fixture",
				"api":           "chat_completions",
				"tools_mode":    "native",
				"ops":           []string{"chat"},
				"inputs":        inputs,
				"context_limit": 32768,
			},
		},
		"roles": map[string]any{"chat": "fixture"},
	}
	if profile != "" {
		document["profile"] = profile
		document["profiles"] = map[string]any{
			profile: map[string]any{
				"base":       "code",
				"permission": map[string]string{"unmatched": "ask"},
			},
		}
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, encoded, 0o600)
}

func fixtureSettingsModel(turns ...scriptedAnswer) (*scriptedModel, func(string) string) {
	model := newScriptedModel(turns...)
	customize := func(settings string) string {
		return strings.Replace(settings, "http://127.0.0.1:9/v1", model.URL()+"/v1", 1)
	}
	return model, customize
}

func withImageInput(settings string) string {
	return strings.Replace(settings, "inputs: [text]", "inputs: [text, image]", 1)
}

func e2ePooBinary() (string, error) {
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("locate e2e poo binary source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "..", "..", ".."))
	cacheDir := filepath.Join(root, ".cache", "poo", e2ePooVersion)
	cached := filepath.Join(cacheDir, "poo")
	if info, err := os.Stat(cached); err == nil && info.Mode().IsRegular() {
		return cached, nil
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	buildDir, err := os.MkdirTemp(filepath.Join(root, ".cache"), "poo-build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(buildDir)
	goVersion := strings.TrimPrefix(runtime.Version(), "go")
	if !strings.HasPrefix(goVersion, "1.") {
		goVersion = "1.26.8"
	}
	module := fmt.Sprintf(`module github.com/sdougbrown/derby-poobuild

go %s

require github.com/sdougbrown/poo %s

replace github.com/reeflective/readline => github.com/sdougbrown/readline v1.3.0-poo.8
`, goVersion, e2ePooVersion)
	if err := os.WriteFile(filepath.Join(buildDir, "go.mod"), []byte(module), 0o600); err != nil {
		return "", err
	}
	built := filepath.Join(cacheDir, fmt.Sprintf(".poo-%d", os.Getpid()))
	cmd := exec.Command("go", "build", "-o", built, "github.com/sdougbrown/poo/cmd/poo")
	cmd.Dir = buildDir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(built)
		return "", fmt.Errorf("build poo %s: %v: %s", e2ePooVersion, err, output)
	}
	if err := os.Rename(built, cached); err != nil {
		_ = os.Remove(built)
		if info, statErr := os.Stat(cached); statErr == nil && info.Mode().IsRegular() {
			return cached, nil
		}
		return "", err
	}
	return cached, nil
}
