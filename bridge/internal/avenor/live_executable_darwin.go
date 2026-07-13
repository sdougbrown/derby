//go:build darwin

package avenor

// The installed Stage 0 surface did not provide a native, verified way to
// identify an orphaned process executable on macOS. Reconciliation therefore
// fails closed instead of trusting a reusable PID.
func verifyLiveExecutable(_ int, _ string) bool { return false }
