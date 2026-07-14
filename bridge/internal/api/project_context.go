package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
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
	git, err := snapshotGitState(canonical, s.config.Roots.StateRoot, s.config.Validation.Project.ForbiddenPathSegments, s.config.Validation.Project.ForbiddenPathPrefixes)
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

func snapshotGitState(root, stateRoot string, forbiddenSegments, forbiddenPrefixes []string) (gitSnapshot, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		return gitSnapshot{Repository: false}, nil
	} else if err != nil {
		return gitSnapshot{}, err
	}
	runner, err := derbygit.NewRunner(stateRoot, forbiddenSegments, forbiddenPrefixes)
	if err != nil {
		return gitSnapshot{}, err
	}
	head, err := runner.Snapshot(context.Background(), root)
	if err != nil {
		return gitSnapshot{}, err
	}
	return gitSnapshot{Repository: true, Branch: head.Branch, HeadSHA: head.CommitSHA, Dirty: head.Dirty}, nil
}

var errNoProjectContext = errors.New("project context is unavailable")
