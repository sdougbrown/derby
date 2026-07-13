package platform

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"text/template"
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

	data := struct {
		Label            string
		ProgramArguments []string
		WorkingDirectory string
		Environment      []envPair
		StdoutPath       string
		StderrPath       string
	}{
		Label:            cfg.Label,
		ProgramArguments: append([]string{cfg.Program}, cfg.Arguments...),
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
		if strings.ContainsAny(value, "\r\n\x00") {
			return "", fmt.Errorf("systemd %s contains a forbidden control character", name)
		}
	}
	for key, value := range cfg.Environment {
		if !validEnvironmentKey(key) {
			return "", fmt.Errorf("invalid systemd environment key %q", key)
		}
		if strings.ContainsRune(value, '\x00') {
			return "", fmt.Errorf("systemd environment value %q contains NUL", key)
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

	rendered, err := renderTemplate(systemdUnitTemplate, struct {
		SystemdUnitConfig
		Environment []envPair
	}{
		SystemdUnitConfig: cfg,
		Environment:       sortedEnv(cfg.Environment),
	}, template.FuncMap{"quote": strconv.Quote})
	if err != nil {
		return "", err
	}
	return rendered, nil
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
Description={{ .Description }}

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
