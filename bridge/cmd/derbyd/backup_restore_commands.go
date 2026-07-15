package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/approvals"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

type BackupReport struct {
	SchemaVersion   string `json:"schema_version"`
	StateRoot       string `json:"state_root"`
	BackupRoot      string `json:"backup_root,omitempty"`
	SnapshotRoot    string `json:"snapshot_root,omitempty"`
	DeploymentID    string `json:"deployment_id,omitempty"`
	ActivationEpoch int    `json:"activation_epoch,omitempty"`
	DirectoryCount  int    `json:"directory_count"`
	FileCount       int    `json:"file_count"`
	TotalBytes      int64  `json:"total_bytes"`
	DryRun          bool   `json:"dry_run"`
	Applied         bool   `json:"applied"`
	Verified        bool   `json:"verified"`
	RolledBack      bool   `json:"rolled_back"`
}

type RestoreReport struct {
	SchemaVersion         string   `json:"schema_version"`
	SnapshotRoot          string   `json:"snapshot_root"`
	TargetRoot            string   `json:"target_root"`
	StagingRoot           string   `json:"staging_root,omitempty"`
	SourceDeploymentID    string   `json:"source_deployment_id,omitempty"`
	SourceActivationEpoch int      `json:"source_activation_epoch,omitempty"`
	TargetActivationEpoch int      `json:"target_activation_epoch,omitempty"`
	DirectoryCount        int      `json:"directory_count"`
	FileCount             int      `json:"file_count"`
	TotalBytes            int64    `json:"total_bytes"`
	InvalidatedApprovals  int      `json:"invalidated_approvals"`
	InvalidatedOwnerships int      `json:"invalidated_process_ownerships"`
	SourceEndpointChecked bool     `json:"source_endpoint_checked"`
	DryRun                bool     `json:"dry_run"`
	Applied               bool     `json:"applied"`
	Verified              bool     `json:"verified"`
	Staged                bool     `json:"staged"`
	Activated             bool     `json:"activated"`
	RolledBack            bool     `json:"rolled_back"`
	CreatedPaths          []string `json:"created_paths,omitempty"`
}

func runBackup(cfg config.Config, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("derbyd backup", flag.ContinueOnError)
	fs.SetOutput(stderr)

	sourceRoot := fs.String("source-root", strings.TrimSpace(cfg.Roots.StateRoot), "state root to snapshot")
	fs.StringVar(sourceRoot, "source", strings.TrimSpace(cfg.Roots.StateRoot), "alias for --source-root")
	backupRoot := fs.String("backup-root", strings.TrimSpace(cfg.Roots.BackupRoot), "root directory for generated snapshots")
	snapshotRoot := fs.String("snapshot-root", "", "explicit snapshot output directory")
	fs.StringVar(snapshotRoot, "snapshot", "", "alias for --snapshot-root")
	dryRun := fs.Bool("dry-run", false, "emit proposed backup report without mutating")
	apply := fs.Bool("apply", false, "perform a snapshot now")
	timeout := fs.Duration("timeout", 30*time.Second, "maximum drain wait before aborting")
	maxFiles := fs.Int("max-files", 0, "maximum snapshot file count")
	maxBytes := fs.Int64("max-bytes", 0, "maximum snapshot total bytes")
	maxFileBytes := fs.Int64("max-file-bytes", 0, "maximum managed file bytes")
	maxManifestBytes := fs.Int64("max-manifest-bytes", 0, "maximum snapshot manifest bytes")
	maxJSONBytes := fs.Int64("max-json-bytes", 0, "maximum JSON file bytes")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printBackupUsage(stderr)
		return 2
	}
	if *dryRun == *apply {
		fmt.Fprintln(stderr, "backup requires exactly one of --dry-run or --apply")
		return 2
	}
	if err := validateBackupRestoreLimits(*maxFiles, *maxBytes, *maxFileBytes, *maxManifestBytes, *maxJSONBytes); err != nil {
		fmt.Fprintf(stderr, "backup: %v\n", err)
		return 2
	}

	options := store.SnapshotOptions{
		StateRoot:        *sourceRoot,
		BackupRoot:       *backupRoot,
		SnapshotRoot:     *snapshotRoot,
		Timeout:          *timeout,
		MaxFiles:         *maxFiles,
		MaxBytes:         *maxBytes,
		MaxFileBytes:     *maxFileBytes,
		MaxManifestBytes: *maxManifestBytes,
		MaxJSONBytes:     *maxJSONBytes,
	}

	if *dryRun {
		report, err := runBackupPlan(options)
		if err != nil {
			fmt.Fprintf(stderr, "backup plan: %v\n", err)
			return 1
		}
		report.StateRoot = *sourceRoot
		report.BackupRoot = *backupRoot
		return writeJSON(stdout, report)
	}

	result, err := store.SnapshotState(options)
	if err != nil {
		fmt.Fprintf(stderr, "backup: %v\n", err)
		return 1
	}
	report, err := buildBackupReport(result, *sourceRoot, *backupRoot)
	if err != nil {
		fmt.Fprintf(stderr, "backup report: %v\n", err)
		return 1
	}
	report.DryRun = false
	report.Applied = true
	return writeJSON(stdout, report)
}
func runBackupPlan(opts store.SnapshotOptions) (*BackupReport, error) {
	result, err := store.PlanSnapshot(opts)
	if err != nil {
		return nil, err
	}
	manifest := result.Manifest
	total, err := snapshotTotalBytes(manifest, opts.StateRoot)
	if err != nil {
		return nil, err
	}
	return &BackupReport{
		SchemaVersion:   "derby.backup-report.v1",
		StateRoot:       opts.StateRoot,
		BackupRoot:      opts.BackupRoot,
		SnapshotRoot:    "",
		DeploymentID:    manifest.DeploymentID,
		ActivationEpoch: manifest.ActivationEpoch,
		DirectoryCount:  len(manifest.Directories),
		FileCount:       len(manifest.Files),
		TotalBytes:      total,
		DryRun:          true,
		Applied:         false,
		Verified:        true,
	}, nil
}

func runRestoreProduction(cfg config.Config, args []string, stdout, stderr io.Writer) int {
	return runRestoreWithSourceCheck(cfg, args, stdout, stderr, verifySourceEndpointUnreachable)
}

func runRestoreWithSourceCheck(cfg config.Config, args []string, stdout, stderr io.Writer, sourceCheck func(string, time.Duration) error) int {
	fs := flag.NewFlagSet("derbyd restore", flag.ContinueOnError)
	fs.SetOutput(stderr)

	snapshotRoot := fs.String("snapshot-root", "", "snapshot root to restore from")
	fs.StringVar(snapshotRoot, "snapshot", "", "alias for --snapshot-root")
	targetRoot := fs.String("target-root", "", "inactive target root to activate")
	fs.StringVar(targetRoot, "target", "", "alias for --target-root")
	sourceEndpoint := fs.String("source-endpoint", "", "Tailscale Serve HTTPS origin of the source deployment")
	sourceCheckTimeout := fs.Duration("source-check-timeout", 5*time.Second, "maximum source health check")
	dryRun := fs.Bool("dry-run", false, "emit planned restore report without mutating")
	apply := fs.Bool("apply", false, "perform restore into target root")
	timeout := fs.Duration("timeout", 30*time.Second, "maximum drain wait before aborting")
	maxFiles := fs.Int("max-files", 0, "maximum snapshot file count")
	maxBytes := fs.Int64("max-bytes", 0, "maximum snapshot total bytes")
	maxFileBytes := fs.Int64("max-file-bytes", 0, "maximum managed file bytes")
	maxManifestBytes := fs.Int64("max-manifest-bytes", 0, "maximum snapshot manifest bytes")
	maxJSONBytes := fs.Int64("max-json-bytes", 0, "maximum JSON file bytes")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		printRestoreUsage(stderr)
		return 2
	}
	if strings.TrimSpace(*snapshotRoot) == "" || strings.TrimSpace(*targetRoot) == "" || strings.TrimSpace(*sourceEndpoint) == "" {
		fmt.Fprintln(stderr, "restore requires --snapshot-root, --target-root, and --source-endpoint")
		printRestoreUsage(stderr)
		return 2
	}
	if *dryRun == *apply {
		fmt.Fprintln(stderr, "restore requires exactly one of --dry-run or --apply")
		return 2
	}
	if *sourceCheckTimeout <= 0 {
		fmt.Fprintln(stderr, "restore source-check-timeout must be positive")
		return 2
	}
	if err := validateBackupRestoreLimits(*maxFiles, *maxBytes, *maxFileBytes, *maxManifestBytes, *maxJSONBytes); err != nil {
		fmt.Fprintf(stderr, "restore: %v\n", err)
		return 2
	}
	if sourceCheck == nil {
		sourceCheck = verifySourceEndpointUnreachable
	}
	checkSource := func() error {
		if _, err := validateSourceEndpoint(*sourceEndpoint); err != nil {
			return err
		}
		return sourceCheck(*sourceEndpoint, *sourceCheckTimeout)
	}

	restoreOptions := store.RestoreOptions{
		SnapshotRoot:     *snapshotRoot,
		TargetRoot:       *targetRoot,
		Timeout:          *timeout,
		MaxFiles:         *maxFiles,
		MaxBytes:         *maxBytes,
		MaxFileBytes:     *maxFileBytes,
		MaxManifestBytes: *maxManifestBytes,
		MaxJSONBytes:     *maxJSONBytes,
		ActivationCheck:  checkSource,
	}

	if *dryRun {
		report, err := runRestorePlan(restoreOptions)
		if err != nil {
			fmt.Fprintf(stderr, "restore plan: %v\n", err)
			return 1
		}
		if err := checkSource(); err != nil {
			fmt.Fprintf(stderr, "restore plan: source reachability: %v\n", err)
			return 1
		}
		report.SourceEndpointChecked = true
		return writeJSON(stdout, report)
	}

	report, err := runRestoreApply(restoreOptions)
	if err != nil {
		fmt.Fprintf(stderr, "restore: %v\n", err)
		return 1
	}
	return writeJSON(stdout, report)
}
func runRestorePlan(opts store.RestoreOptions) (*RestoreReport, error) {
	snap, err := store.PlanRestoreSnapshot(opts)
	if err != nil {
		return nil, err
	}
	invalidatedApprovals, invalidatedOwnerships, err := plannedRestoreInvalidations(opts.SnapshotRoot, snap, opts.MaxJSONBytes)
	if err != nil {
		return nil, err
	}
	plan := RestoreReport{
		SchemaVersion:         "derby.restore-report.v1",
		SnapshotRoot:          opts.SnapshotRoot,
		TargetRoot:            opts.TargetRoot,
		SourceDeploymentID:    snap.DeploymentID,
		SourceActivationEpoch: snap.ActivationEpoch,
		TargetActivationEpoch: snap.ActivationEpoch + 1,
		DirectoryCount:        len(snap.Directories),
		FileCount:             len(snap.Files) - invalidatedOwnerships,
		InvalidatedApprovals:  invalidatedApprovals,
		InvalidatedOwnerships: invalidatedOwnerships,
		Verified:              true,
		DryRun:                true,
		Applied:               false,
		Staged:                false,
		Activated:             false,
		RolledBack:            false,
	}
	total, err := snapshotTotalBytes(snap, opts.SnapshotRoot)
	if err != nil {
		return nil, err
	}
	plan.TotalBytes = total
	return &plan, nil
}

func plannedRestoreInvalidations(snapshotRoot string, manifest store.SnapshotManifest, maxJSONBytes int64) (int, int, error) {
	invalidatedApprovals := 0
	invalidatedOwnerships := 0
	for _, file := range manifest.Files {
		if strings.HasPrefix(file.Path, "events/") && strings.HasSuffix(file.Path, ".ownership.json") {
			invalidatedOwnerships++
		}
		if file.Path != "approvals.json" {
			continue
		}
		catalog, err := readApprovalCatalogBounded(filepath.Join(snapshotRoot, "approvals.json"), maxJSONBytes)
		if err != nil {
			return 0, 0, err
		}
		for _, record := range catalog.Approvals {
			if record.State == approvals.StateRequested || record.State == approvals.StateApproved {
				invalidatedApprovals++
			}
		}
	}
	return invalidatedApprovals, invalidatedOwnerships, nil
}

func readApprovalCatalogBounded(path string, maxBytes int64) (store.ApprovalCatalog, error) {
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	info, err := os.Lstat(path)
	if err != nil {
		return store.ApprovalCatalog{}, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxBytes {
		return store.ApprovalCatalog{}, fmt.Errorf("approval catalog is unsafe or exceeds the JSON limit")
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return store.ApprovalCatalog{}, err
	}
	defer file.Close()
	limit := maxBytes
	if maxBytes < math.MaxInt64 {
		limit++
	}
	var catalog store.ApprovalCatalog
	decoder := json.NewDecoder(io.LimitReader(file, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&catalog); err != nil {
		return store.ApprovalCatalog{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return store.ApprovalCatalog{}, fmt.Errorf("approval catalog must contain one JSON value")
	}
	return catalog, nil
}

func runRestoreApply(opts store.RestoreOptions) (*RestoreReport, error) {
	result, err := store.RestoreSnapshotWithResult(opts)
	if err != nil {
		return nil, err
	}
	return &RestoreReport{
		SchemaVersion:         "derby.restore-report.v1",
		SnapshotRoot:          opts.SnapshotRoot,
		TargetRoot:            opts.TargetRoot,
		SourceDeploymentID:    result.SourceDeploymentID,
		SourceActivationEpoch: result.SourceActivationEpoch,
		TargetActivationEpoch: result.TargetActivationEpoch,
		DirectoryCount:        result.DirectoryCount,
		FileCount:             result.FileCount,
		TotalBytes:            result.TotalBytes,
		InvalidatedApprovals:  result.InvalidatedApprovals,
		InvalidatedOwnerships: result.InvalidatedOwnerships,
		SourceEndpointChecked: opts.ActivationCheck != nil,
		DryRun:                result.DryRun,
		Applied:               result.Applied,
		Verified:              result.Verified,
		StagingRoot:           result.StagingRoot,
		Staged:                result.Staged,
		Activated:             result.Activated,
		RolledBack:            result.RolledBack,
		CreatedPaths:          result.CreatedPaths,
	}, nil
}

func buildBackupReport(result store.SnapshotResult, stateRoot, backupRoot string) (*BackupReport, error) {
	manifest := result.Manifest
	total, err := snapshotTotalBytes(manifest, result.Root)
	if err != nil {
		return nil, err
	}
	return &BackupReport{
		SchemaVersion:   "derby.backup-report.v1",
		StateRoot:       stateRoot,
		BackupRoot:      backupRoot,
		SnapshotRoot:    result.Root,
		DeploymentID:    manifest.DeploymentID,
		ActivationEpoch: manifest.ActivationEpoch,
		DirectoryCount:  len(manifest.Directories),
		FileCount:       len(manifest.Files),
		TotalBytes:      total,
		DryRun:          true,
		Applied:         false,
		Verified:        true,
		RolledBack:      false,
	}, nil
}

func snapshotTotalBytes(manifest store.SnapshotManifest, snapshotRoot string) (int64, error) {
	var total int64
	for _, file := range manifest.Files {
		info, err := os.Stat(filepath.Join(snapshotRoot, filepath.FromSlash(file.Path)))
		if err != nil {
			return 0, err
		}
		total += info.Size()
	}
	return total, nil
}

func validateBackupRestoreLimits(maxFiles int, values ...int64) error {
	if maxFiles < 0 {
		return fmt.Errorf("max-files must be zero or positive")
	}
	for _, value := range values {
		if value < 0 {
			return fmt.Errorf("byte limits must be zero or positive")
		}
	}
	return nil
}

func verifySourceEndpointUnreachable(endpoint string, timeout time.Duration) error {
	return verifySourceEndpointUnreachableWithClient(endpoint, timeout, nil)
}

func verifySourceEndpointUnreachableWithClient(endpoint string, timeout time.Duration, client *http.Client) error {
	parsed, err := validateSourceEndpoint(endpoint)
	if err != nil {
		return err
	}
	checkTimeout := timeout
	if checkTimeout > 5*time.Second || checkTimeout <= 0 {
		checkTimeout = 5 * time.Second
	}
	requestURL := *parsed
	requestURL.Path = "/health"
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
	if err != nil {
		return fmt.Errorf("build source endpoint health check: %w", err)
	}
	if client == nil {
		client = &http.Client{
			Timeout: checkTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	response, err := client.Do(request)
	if err != nil {
		var dnsErr *net.DNSError
		if (errors.As(err, &dnsErr) && dnsErr.IsNotFound) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) {
			return nil
		}
		// A timeout, TLS error, reset, or malformed response can come from a
		// live but unhealthy source and therefore does not prove inactivity.
		return fmt.Errorf("could not prove source endpoint unreachable: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 16*1024))
	if err != nil {
		return fmt.Errorf("could not verify source endpoint response: %w", err)
	}
	if response.StatusCode == http.StatusBadGateway &&
		string(body) == "Bad Gateway\n" &&
		strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "text/plain;") &&
		strings.EqualFold(response.Header.Get("X-Content-Type-Options"), "nosniff") {
		// Go's reverse proxy emits this exact bounded shape when Tailscale Serve
		// cannot connect to Derby. A generic application 502 is not sufficient.
		return nil
	}
	return fmt.Errorf("source endpoint is reachable or did not return the expected Tailscale Serve backend-unavailable response; stop and disable the source deployment before restore")
}

func validateSourceEndpoint(endpoint string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return nil, fmt.Errorf("parse source endpoint: %w", err)
	}
	if parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("source endpoint must be an HTTPS origin without credentials, query, or fragment")
	}
	if parsed.Host != parsed.Hostname() && !strings.EqualFold(parsed.Host, net.JoinHostPort(parsed.Hostname(), "443")) {
		return nil, fmt.Errorf("source endpoint must use the default HTTPS port 443")
	}
	if !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".ts.net") {
		return nil, fmt.Errorf("source endpoint must use the source deployment's Tailscale .ts.net hostname")
	}
	return parsed, nil
}

func printBackupUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: derbyd backup [--dry-run|--apply] [--source-root ROOT] [--backup-root ROOT] [--snapshot-root DIR] [--timeout DURATION] [--max-files N] [--max-bytes N] [--max-file-bytes N] [--max-manifest-bytes N] [--max-json-bytes N]")
}

func printRestoreUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: derbyd restore [--dry-run|--apply] --snapshot-root DIR --target-root DIR --source-endpoint https://SOURCE [--source-check-timeout DURATION] [--timeout DURATION] [--max-files N] [--max-bytes N] [--max-file-bytes N] [--max-manifest-bytes N] [--max-json-bytes N]")
}
