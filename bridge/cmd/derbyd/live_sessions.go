package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/harness"
)

// pooListLiveSessions counts live poo sessions whose canonical working dir is
// equal to or inside the requested canonical worktree path.
func pooListLiveSessions(socket, version string) func(context.Context, string) (int, error) {
	return func(ctx context.Context, canonicalDir string) (int, error) {
		count := 0
		err := pooWalkSessions(ctx, socket, version, true, func(row pooListedSession) bool {
			if strings.HasPrefix(row.SessionID, "av-") {
				return true
			}
			if row.Live != nil && !*row.Live {
				return true
			}
			if row.WorkingDir == "" {
				return true
			}
			if dirWithin(derbygit.CanonicalWorktreePath(row.WorkingDir), canonicalDir) {
				count++
			}
			return true
		})
		if err != nil {
			return 0, err
		}
		return count, nil
	}
}

// liveSessionCountInDir counts live sessions from the Avenor harness engine,
// active creation claims, and the poo server for one canonical worktree directory.
func liveSessionCountInDir(engine *harness.Manager, socket, version string, claimedInDir func(string) int) func(context.Context, string) (int, error) {
	pooLookup := pooListLiveSessions(socket, version)
	return func(ctx context.Context, canonicalDir string) (int, error) {
		target := derbygit.CanonicalWorktreePath(canonicalDir)
		count := 0
		if claimedInDir != nil {
			count += claimedInDir(target)
		}
		if engine != nil {
			for _, row := range engine.ListRows() {
				if !row.Live || row.WorkingDir == "" {
					continue
				}
				if dirWithin(derbygit.CanonicalWorktreePath(row.WorkingDir), target) {
					count++
				}
			}
		}
		pooCount, err := pooLookup(ctx, target)
		if err != nil {
			return 0, err
		}
		return count + pooCount, nil
	}
}

func dirWithin(path, root string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}
