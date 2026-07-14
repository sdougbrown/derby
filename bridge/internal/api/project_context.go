package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/projects"
)

const projectContextStatusCode = "project_context"
const projectContextPrefix = "### Authoritative Derby project context\nSHA-256: "

type projectContext struct {
	SchemaVersion string                 `json:"schema_version"`
	Project       projects.ProjectRecord `json:"project"`
	Status        ledger.Status          `json:"status"`
	OpenTasks     []projects.TaskRecord  `json:"open_tasks"`
	SourceRoot    string                 `json:"source_root"`
	Git           gitSnapshot            `json:"git"`
}

type gitSnapshot struct {
	Repository bool   `json:"repository"`
	Branch     string `json:"branch,omitempty"`
	HeadSHA    string `json:"head_sha,omitempty"`
	Dirty      bool   `json:"dirty"`
}

func (s *CatalogService) buildProjectContext(snapshot stateSnapshot, projectID string) (string, error) {
	project, ok := projectByID(snapshot.Projects.Projects, projectID)
	if !ok {
		return "", fmt.Errorf("project not found")
	}
	canonical, err := ledger.CanonicalRoot(project.RootPath)
	if err != nil {
		return "", err
	}
	if canonical != project.RootPath || ledger.RootHash(canonical) != project.RootHash {
		return "", fmt.Errorf("project root identity mismatch")
	}
	projectLedger, err := ledger.New(s.config.Roots.StateRoot, projectID)
	if err != nil {
		return "", err
	}
	status, err := projectLedger.Status()
	if err != nil {
		return "", err
	}
	if _, err := projectLedger.List(); err != nil {
		return "", err
	}
	if status.SourcePath != canonical {
		return "", fmt.Errorf("project status source mismatch")
	}
	tasks := make([]projects.TaskRecord, 0)
	for _, task := range snapshot.Tasks.Tasks {
		if task.ProjectID == projectID && task.State != projects.TaskStateDone {
			tasks = append(tasks, task)
		}
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].TaskID < tasks[j].TaskID })
	git, err := snapshotGitState(canonical, s.config.Roots.StateRoot)
	if err != nil {
		return "", err
	}
	value := projectContext{SchemaVersion: "derby.project-context.v1", Project: project, Status: status, OpenTasks: tasks, SourceRoot: canonical, Git: git}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(encoded) > 512<<10 {
		return "", fmt.Errorf("project context exceeds limit")
	}
	sum := sha256.Sum256(encoded)
	return projectContextPrefix + hex.EncodeToString(sum[:]) + "\n" + string(encoded), nil
}

func buildProjectContextMessage(jobID, conversationID, messageID, now, text string) messageRecord {
	code := projectContextStatusCode
	return messageRecord{MessageID: messageID, ConversationID: conversationID, JobID: &jobID, Role: messageRoleStatus, CreatedAt: now, Text: &text, StatusCode: &code}
}

func validateProjectContextText(text string) error {
	if !strings.HasPrefix(text, projectContextPrefix) {
		return fmt.Errorf("project context prefix is invalid")
	}
	rest := strings.TrimPrefix(text, projectContextPrefix)
	newline := strings.IndexByte(rest, '\n')
	if newline != 64 {
		return fmt.Errorf("project context hash is invalid")
	}
	hash := rest[:newline]
	if _, err := hex.DecodeString(hash); err != nil {
		return err
	}
	body := rest[newline+1:]
	var decoded projectContext
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("project context has trailing JSON")
	}
	if decoded.SchemaVersion != "derby.project-context.v1" {
		return fmt.Errorf("project context schema is unsupported")
	}
	if err := decoded.Project.Validate(); err != nil {
		return err
	}
	if err := decoded.Status.Validate(); err != nil {
		return err
	}
	if decoded.Project.ProjectID != decoded.Status.ProjectID || decoded.SourceRoot != decoded.Project.RootPath || decoded.Status.SourcePath != decoded.SourceRoot {
		return fmt.Errorf("project context identity mismatch")
	}
	for index, task := range decoded.OpenTasks {
		if err := task.Validate(); err != nil {
			return err
		}
		if task.ProjectID != decoded.Project.ProjectID || task.State == projects.TaskStateDone {
			return fmt.Errorf("project context task mismatch")
		}
		if index > 0 && decoded.OpenTasks[index-1].TaskID >= task.TaskID {
			return fmt.Errorf("project context tasks are not sorted")
		}
	}
	if decoded.Git.HeadSHA != "" {
		if err := domain.ValidateHex40("git.head_sha", decoded.Git.HeadSHA); err != nil {
			return err
		}
	}
	canonical, err := json.Marshal(decoded)
	if err != nil || string(canonical) != body {
		return fmt.Errorf("project context JSON is not canonical")
	}
	sum := sha256.Sum256([]byte(body))
	if hash != hex.EncodeToString(sum[:]) {
		return fmt.Errorf("project context hash mismatch")
	}
	return nil
}

func findProjectContextMessage(messages []messageRecord, jobID string) (messageRecord, bool) {
	for _, message := range messages {
		if message.JobID != nil && *message.JobID == jobID && message.Role == messageRoleStatus && message.StatusCode != nil && *message.StatusCode == projectContextStatusCode {
			return message, true
		}
	}
	return messageRecord{}, false
}

func snapshotGitState(root, stateRoot string) (gitSnapshot, error) {
	gitPath := filepath.Join(root, ".git")
	info, err := os.Lstat(gitPath)
	if os.IsNotExist(err) {
		return gitSnapshot{Repository: false}, nil
	}
	if err != nil {
		return gitSnapshot{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return gitSnapshot{}, fmt.Errorf("git metadata path is unsafe")
	}
	hooks := filepath.Join(stateRoot, "git-hooks")
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		return gitSnapshot{}, err
	}
	hooksInfo, err := os.Lstat(hooks)
	if err != nil {
		return gitSnapshot{}, err
	}
	if !hooksInfo.IsDir() || hooksInfo.Mode()&os.ModeSymlink != 0 || hooksInfo.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(hooksInfo) {
		return gitSnapshot{}, fmt.Errorf("git hooks directory is unsafe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.hooksPath=" + hooks, "-c", "core.pager=cat", "-c", "pager.status=false", "-c", "diff.external=", "-c", "core.quotePath=true", "-c", "submodule.recurse=false", "-c", "status.submoduleSummary=false", "-c", "diff.ignoreSubmodules=all", "-C", root, "status", "--porcelain=v2", "--branch", "--untracked-files=normal"}
	gitExecutable, err := fixedGitExecutable()
	if err != nil {
		return gitSnapshot{}, err
	}
	cmd := exec.CommandContext(ctx, gitExecutable, args...)
	cmd.Dir = root
	cmd.Env = safeGitEnvironment()
	stdout := &boundedCommandBuffer{max: 1 << 20}
	stderr := &boundedCommandBuffer{max: 64 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return gitSnapshot{}, fmt.Errorf("git status timed out")
	}
	if stdout.exceeded || stderr.exceeded {
		return gitSnapshot{}, fmt.Errorf("git status output exceeds limit")
	}
	if err != nil {
		return gitSnapshot{}, fmt.Errorf("git status: %w", err)
	}
	return parseGitStatus(stdout.String())
}

type boundedCommandBuffer struct {
	buf      bytes.Buffer
	max      int
	exceeded bool
}

func (b *boundedCommandBuffer) Write(p []byte) (int, error) {
	original := len(p)
	remaining := b.max - b.buf.Len()
	if remaining <= 0 {
		b.exceeded = true
		return original, nil
	}
	if len(p) > remaining {
		b.exceeded = true
		p = p[:remaining]
	}
	_, _ = b.buf.Write(p)
	return original, nil
}
func (b *boundedCommandBuffer) String() string { return b.buf.String() }

func fixedGitExecutable() (string, error) {
	const candidate = "/usr/bin/git"
	info, err := os.Lstat(candidate)
	if err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return candidate, nil
	}
	return "", fmt.Errorf("approved git executable is unavailable")
}

func safeGitEnvironment() []string {
	return []string{"PATH=/usr/bin:/bin:/usr/local/bin:/opt/homebrew/bin", "HOME=/nonexistent", "LANG=C", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "GIT_PAGER=cat", "PAGER=cat", "GIT_EXTERNAL_DIFF=", "GIT_OPTIONAL_LOCKS=0"}
}

func parseGitStatus(output string) (gitSnapshot, error) {
	result := gitSnapshot{Repository: true}
	for _, line := range strings.Split(output, "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.oid "):
			value := strings.TrimPrefix(line, "# branch.oid ")
			if value != "(initial)" {
				if len(value) != 40 {
					return gitSnapshot{}, fmt.Errorf("invalid git head")
				}
				result.HeadSHA = value
			}
		case strings.HasPrefix(line, "# branch.head "):
			value := strings.TrimPrefix(line, "# branch.head ")
			if len(value) > 255 {
				return gitSnapshot{}, fmt.Errorf("invalid git branch")
			}
			if value != "(detached)" {
				result.Branch = value
			}
		case strings.HasPrefix(line, "1 "), strings.HasPrefix(line, "2 "), strings.HasPrefix(line, "u "), strings.HasPrefix(line, "? "):
			result.Dirty = true
		case line == "", strings.HasPrefix(line, "# "), strings.HasPrefix(line, "! "):
		default:
			return gitSnapshot{}, fmt.Errorf("unknown git status record")
		}
	}
	return result, nil
}

var errNoProjectContext = errors.New("project context is unavailable")
