package harness

const (
	HarnessPoo    = "poo"
	HarnessAgy    = "agy"
	HarnessClaude = "claude"
	HarnessCodex  = "codex"
)

var avenorHarnesses = []string{HarnessAgy, HarnessClaude, HarnessCodex}

// SupportedAvenorHarnesses returns the Avenor-backed harness names Derby runs.
func SupportedAvenorHarnesses() []string {
	return append([]string(nil), avenorHarnesses...)
}

// IsAvenorHarness reports whether name is an Avenor-backed harness.
func IsAvenorHarness(name string) bool {
	switch name {
	case HarnessAgy, HarnessClaude, HarnessCodex:
		return true
	default:
		return false
	}
}

// AvenorBackend maps a harness name to the Avenor backend it runs.
func AvenorBackend(name string) (string, bool) {
	switch name {
	case HarnessAgy:
		return "agy", true
	case HarnessClaude:
		return "claude", true
	case HarnessCodex:
		return "codex-app-server", true
	default:
		return "", false
	}
}

// HarnessBinary maps a harness name to the CLI binary it needs on PATH.
func HarnessBinary(name string) (string, bool) {
	switch name {
	case HarnessAgy:
		return "agy", true
	case HarnessClaude:
		return "claude", true
	case HarnessCodex:
		return "codex", true
	default:
		return "", false
	}
}

// SupportsThinkingOnResume reports whether the Avenor backend accepts a
// thinking setting when resuming a backend session.
func SupportsThinkingOnResume(name string) bool {
	switch name {
	case HarnessAgy, HarnessCodex:
		return true
	default:
		return false
	}
}

// SupportsUsage reports whether the harness exposes quota usage.
func SupportsUsage(name string) bool {
	return name == HarnessAgy
}
