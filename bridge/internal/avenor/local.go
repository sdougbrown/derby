package avenor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const supervisorSocketPrefix = "avenor-conv-"

// Supervisors counts the supervisor sockets under dir. A missing directory
// means no Avenor supervisors, not a failure; any other read error is
// reported so a caller can tell "nothing running" from "cannot look".
func Supervisors(dir string) (int, error) {
	if strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, supervisorSocketPrefix) && strings.HasSuffix(name, ".sock") {
			count++
		}
	}
	return count, nil
}

// LocalConversations builds conversation rows from the supervisors on this
// machine, for the view that has no hub. Each supervisor serves one poo
// conversation, so its newest run row names the conversation the hub would
// list. A supervisor that does not answer is skipped: a stopped process leaves
// its socket behind.
func LocalConversations(ctx context.Context, socketsDir string) ([]Conversation, error) {
	rows := []Conversation{}
	socketPaths, err := supervisorSockets(socketsDir)
	if err != nil {
		return nil, err
	}
	for _, socketPath := range socketPaths {
		if ctx.Err() != nil {
			break
		}
		runs, control, err := listSupervisor(ctx, socketPath)
		if err != nil {
			continue
		}
		row := newestRun(runs)
		_ = control.Close()
		if row == nil {
			continue
		}
		sessionID := stringField(row, "session_id")
		if sessionID == "" {
			continue
		}
		rows = append(rows, Conversation{
			ConversationID:    sessionID,
			Label:             stringField(row, "label"),
			Status:            stringField(row, "status"),
			Backend:           stringField(row, "backend"),
			Model:             stringField(row, "model"),
			Dir:               stringField(row, "dir"),
			SessionID:         sessionID,
			PendingPermission: boolField(row, "pending_permission"),
			ActivityAt:        int64Field(row, "started_at"),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ActivityAt != rows[j].ActivityAt {
			return rows[i].ActivityAt > rows[j].ActivityAt
		}
		return rows[i].ConversationID < rows[j].ConversationID
	})
	return rows, nil
}

func supervisorSockets(socketsDir string) ([]string, error) {
	if strings.TrimSpace(socketsDir) == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(socketsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, supervisorSocketPrefix) && strings.HasSuffix(name, ".sock") {
			paths = append(paths, filepath.Join(socketsDir, name))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func newestRun(rows []map[string]any) map[string]any {
	var newest map[string]any
	var newestAt int64
	for _, row := range rows {
		if stringField(row, "session_id") == "" {
			continue
		}
		started := int64Field(row, "started_at")
		if newest == nil || started > newestAt {
			newest, newestAt = row, started
		}
	}
	return newest
}
