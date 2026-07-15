package store

import (
	"os"
	"path/filepath"
)

type RestoreResult struct {
	SourceDeploymentID    string   `json:"source_deployment_id"`
	SourceActivationEpoch int      `json:"source_activation_epoch"`
	TargetActivationEpoch int      `json:"target_activation_epoch"`
	DirectoryCount        int      `json:"directory_count"`
	FileCount             int      `json:"file_count"`
	TotalBytes            int64    `json:"total_bytes"`
	InvalidatedApprovals  int      `json:"invalidated_approvals"`
	InvalidatedOwnerships int      `json:"invalidated_process_ownerships"`
	DryRun                bool     `json:"dry_run"`
	Applied               bool     `json:"applied"`
	Verified              bool     `json:"verified"`
	StagingRoot           string   `json:"staging_root,omitempty"`
	Staged                bool     `json:"staged"`
	Activated             bool     `json:"activated"`
	RolledBack            bool     `json:"rolled_back"`
	CreatedPaths          []string `json:"created_paths,omitempty"`
}

func RestoreSnapshotWithResult(opts RestoreOptions) (RestoreResult, error) {
	return stage14RestoreSnapshotWithResult(opts)
}

func restoreSnapshotTotalBytes(manifest SnapshotManifest, snapshotRoot string) (int64, error) {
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
