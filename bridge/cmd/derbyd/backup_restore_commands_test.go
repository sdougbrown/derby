package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const unreachableSourceEndpoint = "https://fixture-unreachable.invalid.ts.net"

func runRestore(cfg config.Config, args []string, stdout, stderr io.Writer) int {
	return runRestoreWithSourceCheck(cfg, args, stdout, stderr, func(endpoint string, timeout time.Duration) error {
		if endpoint == unreachableSourceEndpoint {
			return nil
		}
		return verifySourceEndpointUnreachable(endpoint, timeout)
	})
}

func TestRunBackupModeRequirement(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	t.Run("missing-mode", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		code := runBackup(cfg, []string{"--source-root", cfg.Roots.StateRoot}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "backup requires exactly one of --dry-run or --apply") {
			t.Fatalf("stderr = %s", stderr.String())
		}
	})
	t.Run("both-modes", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		code := runBackup(cfg, []string{"--dry-run", "--apply", "--source-root", cfg.Roots.StateRoot}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "backup requires exactly one of --dry-run or --apply") {
			t.Fatalf("stderr = %s", stderr.String())
		}
	})
}

func TestRunRestoreModeRequirement(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	snapshot := snapshotForCLI(t, cfg)
	target := filepath.Join(t.TempDir(), "target")

	var stdout, stderr bytes.Buffer
	code := runRestore(cfg, []string{"--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "restore requires exactly one of --dry-run or --apply") {
		t.Fatalf("stderr = %s", stderr.String())
	}
}

func TestRunBackupDryRunNoMutation(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	var stdout, stderr bytes.Buffer
	code := runBackup(cfg, []string{"--dry-run", "--source-root", cfg.Roots.StateRoot, "--backup-root", cfg.Roots.BackupRoot}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(cfg.Roots.StateRoot, ".derby.lock")); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create state root lock: %v", err)
	}
	var report BackupReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal backup report: %v", err)
	}
	if !report.DryRun || report.Applied || !report.Verified {
		t.Fatalf("unexpected report: %#v", report)
	}

	customSnapshot := filepath.Join(t.TempDir(), "snapshot-root")
	stdout.Reset()
	stderr.Reset()
	code = runBackup(cfg, []string{"--dry-run", "--source-root", cfg.Roots.StateRoot, "--snapshot-root", customSnapshot}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(customSnapshot); !os.IsNotExist(err) {
		t.Fatalf("custom snapshot root should not be created by dry-run: %v", err)
	}
}

func TestRunRestoreDryRunNoMutation(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	snapshot := snapshotForCLI(t, cfg)
	target := filepath.Join(t.TempDir(), "target")
	var stdout, stderr bytes.Buffer
	code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("dry-run restore should not create target root")
	}
	var report RestoreReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal restore report: %v", err)
	}
	if !report.DryRun || report.Applied || !report.Verified || report.Staged || report.Activated || !report.SourceEndpointChecked {
		t.Fatalf("unexpected report: %#v", report)
	}
	if report.InvalidatedApprovals != 0 {
		t.Fatalf("unexpected invalidated approvals: %d", report.InvalidatedApprovals)
	}
	if report.SourceActivationEpoch == 0 || report.TargetActivationEpoch != report.SourceActivationEpoch+1 {
		t.Fatalf("unexpected activation epochs: source=%d target=%d", report.SourceActivationEpoch, report.TargetActivationEpoch)
	}
}

func TestRunBackupApplyStructuredOutput(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	var stdout, stderr bytes.Buffer
	code := runBackup(cfg, []string{"--apply", "--source-root", cfg.Roots.StateRoot, "--backup-root", cfg.Roots.BackupRoot}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var report BackupReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal backup report: %v", err)
	}
	if report.DryRun || !report.Applied || !report.Verified || report.RolledBack || report.StateRoot != cfg.Roots.StateRoot || report.BackupRoot != cfg.Roots.BackupRoot {
		t.Fatalf("unexpected report: %#v", report)
	}
	if report.SnapshotRoot == "" {
		t.Fatal("expected snapshot root in apply report")
	}
	if _, err := os.Stat(report.SnapshotRoot); err != nil {
		t.Fatalf("snapshot root %q missing: %v", report.SnapshotRoot, err)
	}
}

func TestRunRestoreApplyStructuredOutput(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	eventsRoot := filepath.Join(cfg.Roots.StateRoot, "events")
	if err := os.Mkdir(eventsRoot, 0o700); err != nil {
		t.Fatalf("Mkdir events returned error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(eventsRoot, "job.ownership.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("WriteFile ownership returned error: %v", err)
	}
	snapshot := snapshotForCLI(t, cfg)
	target := filepath.Join(t.TempDir(), "restored")
	plan, err := runRestorePlan(store.RestoreOptions{SnapshotRoot: snapshot, TargetRoot: target})
	if err != nil {
		t.Fatalf("runRestorePlan returned error: %v", err)
	}
	var stdout, stderr bytes.Buffer
	code := runRestore(cfg, []string{"--apply", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", unreachableSourceEndpoint, "--timeout", time.Second.String()}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var report RestoreReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal restore report: %v", err)
	}
	if report.DryRun || !report.Applied || !report.Verified || !report.Staged || !report.Activated || !report.SourceEndpointChecked {
		t.Fatalf("unexpected report: %#v", report)
	}
	if report.InvalidatedApprovals != 0 || report.InvalidatedOwnerships != 1 {
		t.Fatalf("unexpected invalidations: approvals=%d ownerships=%d", report.InvalidatedApprovals, report.InvalidatedOwnerships)
	}
	if report.TotalBytes != plan.TotalBytes || report.FileCount != plan.FileCount {
		t.Fatalf("dry-run/apply size mismatch: plan=%+v apply=%+v", plan, report)
	}
	if report.SourceActivationEpoch == 0 || report.TargetActivationEpoch != report.SourceActivationEpoch+1 {
		t.Fatalf("unexpected activation epochs: source=%d target=%d", report.SourceActivationEpoch, report.TargetActivationEpoch)
	}
	if report.SnapshotRoot != snapshot {
		t.Fatalf("snapshot root mismatch: %s != %s", report.SnapshotRoot, snapshot)
	}
	if report.TargetRoot != target {
		t.Fatalf("target root mismatch: %s != %s", report.TargetRoot, target)
	}
	if _, err := os.Stat(filepath.Join(target, "version.json")); err != nil {
		t.Fatalf("restored target missing version.json: %v", err)
	}
}

func TestRunRestoreActiveOverlapAndSymlinkRefusal(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	snapshot := snapshotForCLI(t, cfg)
	t.Run("active-snapshot-root", func(t *testing.T) {
		lock, err := store.AcquireStateRootLock(snapshot)
		if err != nil {
			t.Fatalf("AcquireStateRootLock returned error: %v", err)
		}
		defer lock.Close()
		var stdout, stderr bytes.Buffer
		code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", filepath.Join(t.TempDir(), "target"), "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("expected failure stdout=%s stderr=%s", stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "state root is active") {
			t.Fatalf("stderr = %s", stderr.String())
		}
	})
	t.Run("overlap-target", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		target := filepath.Join(snapshot, "target")
		code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("expected failure stdout=%s stderr=%s", stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "must not overlap") {
			t.Fatalf("stderr = %s", stderr.String())
		}
	})
	t.Run("symlinked-snapshot-root", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		link := filepath.Join(t.TempDir(), "snapshot-link")
		if err := os.Symlink(snapshot, link); err != nil {
			t.Fatalf("os.Symlink returned error: %v", err)
		}
		target := filepath.Join(t.TempDir(), "target")
		code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", link, "--target-root", target, "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("expected failure stdout=%s stderr=%s", stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "symlink") {
			t.Fatalf("stderr = %s", stderr.String())
		}
	})
}

func TestRunRestoreTargetRequirements(t *testing.T) {
	t.Parallel()

	cfg := backupRestoreCLIConfig(t)
	snapshot := snapshotForCLI(t, cfg)
	var stdout, stderr bytes.Buffer
	code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "restore requires --snapshot-root, --target-root, and --source-endpoint") {
		t.Fatalf("stderr = %s", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = runRestore(cfg, []string{"--dry-run", "--target-root", filepath.Join(t.TempDir(), "target"), "--source-endpoint", unreachableSourceEndpoint}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "restore requires --snapshot-root, --target-root, and --source-endpoint") {
		t.Fatalf("stderr = %s", stderr.String())
	}
}

func TestRunRestoreRequiresUnreachableHTTPSSource(t *testing.T) {
	t.Parallel()
	cfg := backupRestoreCLIConfig(t)
	snapshot := snapshotForCLI(t, cfg)
	target := filepath.Join(t.TempDir(), "target")

	var stdout, stderr bytes.Buffer
	code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", "http://source.invalid"}, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), "must be an HTTPS origin") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = runRestoreProduction(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", "https://example.invalid"}, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), "Tailscale .ts.net hostname") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = runRestoreProduction(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", "https://old-host.example.ts.net:9"}, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), "default HTTPS port 443") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	const explicitDefaultPortEndpoint = "https://old-host.example.ts.net:443"
	stdout.Reset()
	stderr.Reset()
	code = runRestoreWithSourceCheck(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", target, "--source-endpoint", explicitDefaultPortEndpoint}, &stdout, &stderr, func(endpoint string, _ time.Duration) error {
		if endpoint != explicitDefaultPortEndpoint {
			t.Errorf("source endpoint = %q", endpoint)
		}
		return nil
	})
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var report RestoreReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("Unmarshal restore report: %v", err)
	}
	if !report.SourceEndpointChecked {
		t.Fatalf("source endpoint was not checked: %#v", report)
	}
}

func TestRunBackupRestoreRejectNegativeLimits(t *testing.T) {
	t.Parallel()
	cfg := backupRestoreCLIConfig(t)
	var stdout, stderr bytes.Buffer
	if code := runBackup(cfg, []string{"--dry-run", "--max-files", "-1"}, &stdout, &stderr); code != 2 {
		t.Fatalf("backup code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	snapshot := snapshotForCLI(t, cfg)
	stdout.Reset()
	stderr.Reset()
	if code := runRestore(cfg, []string{"--dry-run", "--snapshot-root", snapshot, "--target-root", filepath.Join(t.TempDir(), "target"), "--source-endpoint", unreachableSourceEndpoint, "--max-bytes", "-1"}, &stdout, &stderr); code != 2 {
		t.Fatalf("restore code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestVerifySourceEndpointUnreachableHealthSemantics(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name                string
		statusCode          int
		tailscaleProxyError bool
		wantError           bool
	}{
		{name: "tailscale-backend-unavailable", statusCode: http.StatusBadGateway, tailscaleProxyError: true, wantError: false},
		{name: "generic-application-bad-gateway", statusCode: http.StatusBadGateway, wantError: true},
		{name: "generic-gateway-timeout", statusCode: http.StatusGatewayTimeout, wantError: true},
		{name: "derby-healthy", statusCode: http.StatusOK, wantError: true},
		{name: "derby-draining", statusCode: http.StatusServiceUnavailable, wantError: true},
		{name: "redirect-refused", statusCode: http.StatusTemporaryRedirect, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			client := &http.Client{
				Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
					if request.URL.Path != "/health" {
						t.Errorf("health-check path = %q", request.URL.Path)
					}
					header := make(http.Header)
					body := ""
					if test.statusCode == http.StatusTemporaryRedirect {
						header.Set("Location", "https://example.invalid/health")
					}
					if test.tailscaleProxyError {
						header.Set("Content-Type", "text/plain; charset=utf-8")
						header.Set("X-Content-Type-Options", "nosniff")
						body = "Bad Gateway\n"
					}
					return &http.Response{
						StatusCode: test.statusCode,
						Header:     header,
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    request,
					}, nil
				}),
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			err := verifySourceEndpointUnreachableWithClient("https://fixture-source.ts.net:443", time.Second, client)
			if (err != nil) != test.wantError {
				t.Fatalf("verifySourceEndpointUnreachableWithClient() error = %v, wantError=%t", err, test.wantError)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func backupRestoreCLIConfig(t *testing.T) config.Config {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatalf("config.Default returned error: %v", err)
	}
	cfg.Roots.StateRoot = filepath.Join(t.TempDir(), "state")
	cfg.Roots.BackupRoot = filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(cfg.Roots.StateRoot, 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	if err := os.MkdirAll(cfg.Roots.BackupRoot, 0o700); err != nil {
		t.Fatalf("MkdirAll returned error: %v", err)
	}
	writeFixtureFile(t, cfg.Roots.StateRoot, "version.json", "contracts/fixtures/stores/v1/version.valid.json")
	if err := os.Chmod(cfg.Roots.StateRoot, 0o700); err != nil {
		t.Fatalf("Chmod returned error: %v", err)
	}
	return cfg
}

func snapshotForCLI(t *testing.T, cfg config.Config) string {
	t.Helper()
	snapshot, err := store.SnapshotState(store.SnapshotOptions{StateRoot: cfg.Roots.StateRoot, BackupRoot: cfg.Roots.BackupRoot, Timeout: time.Second})
	if err != nil {
		t.Fatalf("snapshot state returned error: %v", err)
	}
	return snapshot.Root
}
