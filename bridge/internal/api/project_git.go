package api

import (
	"context"
	"os"
	"path/filepath"

	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
)

type gitSnapshot struct {
	Repository bool   `json:"repository"`
	Branch     string `json:"branch,omitempty"`
	HeadSHA    string `json:"head_sha,omitempty"`
	Dirty      bool   `json:"dirty"`
}

func snapshotGitState(ctx context.Context, root string, forbiddenSegments, forbiddenPrefixes []string) (gitSnapshot, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		return gitSnapshot{Repository: false}, nil
	} else if err != nil {
		return gitSnapshot{}, err
	}
	runner, err := derbygit.NewReadRunner(forbiddenSegments, forbiddenPrefixes)
	if err != nil {
		return gitSnapshot{}, err
	}
	head, err := runner.Snapshot(ctx, root)
	if err != nil {
		return gitSnapshot{}, err
	}
	return gitSnapshot{Repository: true, Branch: head.Branch, HeadSHA: head.CommitSHA, Dirty: head.Dirty}, nil
}
