package main

import (
	"context"
	"encoding/json"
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
		ctx, cancel := context.WithTimeout(ctx, pooLookupTimeout)
		defer cancel()
		conn, err := pooConnect(ctx, socket, version)
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		before := ""
		count := 0
		for {
			params := struct {
				Limit    int    `json:"limit"`
				Before   string `json:"before,omitempty"`
				LiveOnly bool   `json:"live_only"`
			}{Limit: pooSessionListLimit, Before: before, LiveOnly: true}
			raw, rerr, err := pooCall(ctx, conn, "session/list", params)
			if err != nil {
				return 0, err
			}
			if rerr != nil {
				return 0, rerr
			}
			var page struct {
				Sessions []pooListedSession `json:"sessions"`
				HasMore  bool               `json:"has_more"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return 0, err
			}
			for _, row := range page.Sessions {
				if strings.HasPrefix(row.SessionID, "av-") {
					continue
				}
				if row.Live != nil && !*row.Live {
					continue
				}
				if row.WorkingDir == "" {
					continue
				}
				if dirWithin(derbygit.CanonicalWorktreePath(row.WorkingDir), canonicalDir) {
					count++
				}
			}
			if !page.HasMore || len(page.Sessions) == 0 {
				return count, nil
			}
			last := page.Sessions[len(page.Sessions)-1].SessionID
			if last == "" || last == before {
				return count, nil
			}
			before = last
		}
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
