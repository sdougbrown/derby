package platform

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"unicode"
)

type LaunchAgentConfig struct {
	Label            string
	Program          string
	Arguments        []string
	WorkingDirectory string
	Environment      map[string]string
	StdoutPath       string
	StderrPath       string
}

type SystemdUnitConfig struct {
	Description      string
	ExecStart        string
	ExecStartArgs    []string
	WorkingDirectory string
	Environment      map[string]string
	Restart          string
	RestartSec       string
	KillMode         string
	TimeoutStopSec   string
	WantedBy         string
}

type envPair struct {
	Key   string
	Value string
}

func RenderLaunchAgent(cfg LaunchAgentConfig) (string, error) {
	if strings.TrimSpace(cfg.Label) == "" {
		return "", fmt.Errorf("launch agent label is required")
	}
	if strings.TrimSpace(cfg.Program) == "" {
		return "", fmt.Errorf("launch agent program is required")
	}

	fields := map[string]string{
		"label":             cfg.Label,
		"program":           cfg.Program,
		"working directory": cfg.WorkingDirectory,
		"stdout path":       cfg.StdoutPath,
		"stderr path":       cfg.StderrPath,
	}
	for name, value := range fields {
		if containsControlCharacter(value) {
			return "", fmt.Errorf("launch agent %s contains a forbidden control character", name)
		}
	}
	programArguments := append([]string{cfg.Program}, cfg.Arguments...)
	for index, value := range programArguments {
		if containsControlCharacter(value) {
			return "", fmt.Errorf("launch agent ProgramArguments[%d] contains a forbidden control character", index)
		}
	}
	for key, value := range cfg.Environment {
		if key == "DERBY_OWNER_TOKEN" {
			return "", fmt.Errorf("launch agent environment key %q is forbidden", key)
		}
		if !validEnvironmentKey(key) {
			return "", fmt.Errorf("invalid launch agent environment key %q", key)
		}
		if containsControlCharacter(key) {
			return "", fmt.Errorf("launch agent environment key %q contains a forbidden control character", key)
		}
		if containsControlCharacter(value) {
			return "", fmt.Errorf("launch agent environment value %q contains a forbidden control character", key)
		}
	}

	data := struct {
		Label            string
		ProgramArguments []string
		WorkingDirectory string
		Environment      []envPair
		StdoutPath       string
		StderrPath       string
	}{
		Label:            cfg.Label,
		ProgramArguments: programArguments,
		WorkingDirectory: cfg.WorkingDirectory,
		Environment:      sortedEnv(cfg.Environment),
		StdoutPath:       cfg.StdoutPath,
		StderrPath:       cfg.StderrPath,
	}

	rendered, err := renderTemplate(launchAgentTemplate, data, template.FuncMap{"xml": xmlEscape})
	if err != nil {
		return "", err
	}
	return rendered, nil
}

func RenderSystemdUserUnit(cfg SystemdUnitConfig) (string, error) {
	if strings.TrimSpace(cfg.Description) == "" {
		return "", fmt.Errorf("systemd description is required")
	}
	if len(cfg.ExecStartArgs) > 0 {
		for index, value := range cfg.ExecStartArgs {
			if containsControlCharacter(value) {
				return "", fmt.Errorf("systemd ExecStartArgs[%d] contains a forbidden control character", index)
			}
		}
		cfg.ExecStart = renderSystemdExecStart(cfg.ExecStartArgs)
	}
	if strings.TrimSpace(cfg.ExecStart) == "" {
		return "", fmt.Errorf("systemd ExecStart is required")
	}

	fields := map[string]string{
		"description":      cfg.Description,
		"ExecStart":        cfg.ExecStart,
		"WorkingDirectory": cfg.WorkingDirectory,
		"Restart":          cfg.Restart,
		"RestartSec":       cfg.RestartSec,
		"KillMode":         cfg.KillMode,
		"TimeoutStopSec":   cfg.TimeoutStopSec,
		"WantedBy":         cfg.WantedBy,
	}
	for name, value := range fields {
		if containsControlCharacter(value) {
			return "", fmt.Errorf("systemd %s contains a forbidden control character", name)
		}
	}
	for key, value := range cfg.Environment {
		if key == "DERBY_OWNER_TOKEN" {
			return "", fmt.Errorf("systemd environment key %q is forbidden", key)
		}
		if !validEnvironmentKey(key) {
			return "", fmt.Errorf("invalid systemd environment key %q", key)
		}
		if containsControlCharacter(value) {
			return "", fmt.Errorf("systemd environment value %q contains a forbidden control character", key)
		}
	}

	if cfg.Restart == "" {
		cfg.Restart = "on-failure"
	}
	if cfg.RestartSec == "" {
		cfg.RestartSec = "5s"
	}
	if cfg.KillMode == "" {
		cfg.KillMode = "mixed"
	}
	if cfg.TimeoutStopSec == "" {
		cfg.TimeoutStopSec = "20s"
	}
	if cfg.WantedBy == "" {
		cfg.WantedBy = "default.target"
	}

	// WorkingDirectory takes a literal path, not a shell-quoted argument.
	cfg.WorkingDirectory = strings.ReplaceAll(cfg.WorkingDirectory, "%", "%%")
	rendered, err := renderTemplate(systemdUnitTemplate, struct {
		SystemdUnitConfig
		Environment []envPair
	}{
		SystemdUnitConfig: cfg,
		Environment:       sortedEnv(cfg.Environment),
	}, template.FuncMap{"quote": systemdQuote})
	if err != nil {
		return "", err
	}
	return rendered, nil
}

func containsControlCharacter(value string) bool {
	for _, char := range value {
		if unicode.IsControl(char) {
			return true
		}
	}
	return false
}

func validEnvironmentKey(key string) bool {
	if key == "" {
		return false
	}
	for index, char := range key {
		if (char >= 'A' && char <= 'Z') || (char >= 'a' && char <= 'z') || char == '_' {
			continue
		}
		if index > 0 && char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return true
}

func sortedEnv(env map[string]string) []envPair {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	values := make([]envPair, 0, len(keys))
	for _, key := range keys {
		values = append(values, envPair{Key: key, Value: env[key]})
	}
	return values
}

func renderTemplate(source string, data any, funcs template.FuncMap) (string, error) {
	tmpl, err := template.New("unit").Funcs(funcs).Parse(source)
	if err != nil {
		return "", err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func xmlEscape(value string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(value))
	return buf.String()
}

func renderSystemdExecStart(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, systemdQuote(strings.ReplaceAll(arg, "$", "$$")))
	}
	return strings.Join(quoted, " ")
}

func systemdQuote(value string) string {
	return strconv.Quote(strings.ReplaceAll(value, "%", "%%"))
}

const launchAgentTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>{{ xml .Label }}</string>
  <key>ProgramArguments</key>
  <array>
{{- range .ProgramArguments }}
    <string>{{ xml . }}</string>
{{- end }}
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ProcessType</key>
  <string>Background</string>
  <key>WorkingDirectory</key>
  <string>{{ xml .WorkingDirectory }}</string>
  <key>EnvironmentVariables</key>
  <dict>
{{- range .Environment }}
    <key>{{ xml .Key }}</key>
    <string>{{ xml .Value }}</string>
{{- end }}
  </dict>
  <key>StandardOutPath</key>
  <string>{{ xml .StdoutPath }}</string>
  <key>StandardErrorPath</key>
  <string>{{ xml .StderrPath }}</string>
</dict>
</plist>
`

const systemdUnitTemplate = `[Unit]
Description={{ quote .Description }}

[Service]
Type=simple
WorkingDirectory={{ .WorkingDirectory }}
ExecStart={{ .ExecStart }}
{{- range .Environment }}
Environment={{ quote (printf "%s=%s" .Key .Value) }}
{{- end }}
Restart={{ .Restart }}
RestartSec={{ .RestartSec }}
KillMode={{ .KillMode }}
TimeoutStopSec={{ .TimeoutStopSec }}

[Install]
WantedBy={{ .WantedBy }}
`
