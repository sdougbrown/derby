package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/platform"
	"github.com/sdougbrown/derby/bridge/internal/projectlock"
)

var (
	ErrRepositoryUnavailable = errors.New("git repository unavailable")
	ErrOutputLimit           = errors.New("git output exceeds limit")
	ErrCommand               = errors.New("git command failed")
	ErrPathNotAllowed        = errors.New("git path not allowed")
	ErrWorktreeNotFound      = errors.New("git worktree not found")
	ErrWorktreeConflict      = errors.New("git worktree conflict")
	ErrWorktreeDirty         = errors.New("git worktree is dirty")
	ErrWorktreeHookFailed    = errors.New("git worktree hook failed")
	ErrInvalidBranch         = errors.New("git branch name is invalid")
	ErrInvalidRef            = errors.New("git ref name is invalid")
)

type WorktreeDirtyError struct {
	Modified  int
	Untracked int
}

func (e *WorktreeDirtyError) Error() string {
	return fmt.Sprintf("worktree has %d modified and %d untracked item(s)", e.Modified, e.Untracked)
}

func (e *WorktreeDirtyError) Unwrap() error { return ErrWorktreeDirty }

const (
	maxStatusPaths  = 5000
	maxDiffBytes    = 1 << 20
	maxDiffArgBytes = 128 << 10
	maxGitOutput    = 4 << 20
	maxGitStderr    = 64 << 10
)

type PathStatus struct{ Path, Status string }
type Head struct {
	Branch, CommitSHA string
	Dirty             bool
}
type Status struct {
	Head             Head
	Staged, Unstaged []PathStatus
	Untracked        []string
}
type Diff struct {
	Scope, Path, HeadSHA, Text string
	Truncated                  bool
}
type Branch struct {
	Name          string
	IsHead        bool
	LastCommitSHA string
}
type BranchList struct {
	Current string
	Items   []Branch
}
type LogEntry struct{ CommitSHA, AuthorName, CommittedAt, Subject string }
type Worktree struct {
	ID             string
	Name           string
	Path           string
	Branch         string
	HeadSHA        string
	IsMain         bool
	Dirty          bool
	ModifiedCount  int
	UntrackedCount int
	Merged         bool
	Prunable       bool
}

func WorktreeID(canonicalPath string, isMain bool) string {
	if isMain {
		return "main"
	}
	sum := sha256.Sum256([]byte(canonicalPath))
	return "wt_" + hex.EncodeToString(sum[:])[:12]
}

type Runner struct {
	executable string
	hooksPath  string
	paths      domain.CheckoutPathPolicy
}

func NewRunner(stateRoot string, forbiddenSegments, forbiddenPrefixes []string) (*Runner, error) {
	hooks := pathJoin(stateRoot, "git-hooks")
	if err := ensurePrivateDirectory(hooks); err != nil {
		return nil, err
	}
	return newRunner(hooks, forbiddenSegments, forbiddenPrefixes)
}

func NewReadRunner(forbiddenSegments, forbiddenPrefixes []string) (*Runner, error) {
	return newRunner(os.DevNull, forbiddenSegments, forbiddenPrefixes)
}

func newRunner(hooks string, forbiddenSegments, forbiddenPrefixes []string) (*Runner, error) {
	executable, err := fixedExecutable()
	if err != nil {
		return nil, err
	}
	return &Runner{executable: executable, hooksPath: hooks, paths: domain.NewCheckoutPathPolicy(forbiddenSegments, forbiddenPrefixes)}, nil
}

func (r *Runner) Status(ctx context.Context, root string) (Status, error) {
	var result Status
	err := r.withProjectContext(ctx, root, func() error {
		status := func(mode string) (commandOutput, error) {
			return r.run(ctx, root, 5*time.Second, maxGitOutput, false, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files="+mode, "--ignore-submodules=all")
		}
		output, err := status("all")
		if err == nil {
			parsed, parseErr := r.parseStatus(output.stdout, false)
			if parseErr == nil {
				result = parsed
				return nil
			}
			if !errors.Is(parseErr, ErrOutputLimit) {
				return parseErr
			}
		}
		// A generated directory can contain thousands of untracked files. Collapse
		// untracked directories rather than refusing the whole status; this is also
		// much faster when listing every file exceeds the command budget.
		output, err = status("normal")
		if err != nil {
			return err
		}
		parsed, err := r.parseStatus(output.stdout, false)
		if err != nil {
			return err
		}
		result = parsed
		return nil
	})
	return result, err
}

// Snapshot returns the bounded Git state used in authoritative project context.
// Unlike the public status shape, it permits a repository without an initial commit.
func (r *Runner) Snapshot(ctx context.Context, root string) (Head, error) {
	var result Head
	err := r.withProjectContext(ctx, root, func() error {
		output, err := r.run(ctx, root, 5*time.Second, maxGitOutput, false, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=normal", "--ignore-submodules=all")
		if err != nil {
			output, err = r.run(ctx, root, 5*time.Second, maxGitOutput, false, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=no", "--ignore-submodules=all")
			if err != nil {
				return err
			}
		}
		status, err := r.parseStatusMode(output.stdout, true, false)
		if err != nil {
			return err
		}
		result = status.Head
		return nil
	})
	return result, err
}

func (r *Runner) Diff(ctx context.Context, root, scope, relative string) (Diff, error) {
	if scope != "working" && scope != "staged" {
		return Diff{}, fmt.Errorf("invalid diff scope")
	}
	if relative != "" {
		if err := r.validatePath(relative); err != nil {
			return Diff{}, err
		}
	}
	var result Diff
	err := r.withProjectContext(ctx, root, func() error {
		head, err := r.headSHA(ctx, root)
		if err != nil {
			return err
		}
		const budget = 10 * time.Second
		diffCtx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=all", "--src-prefix=a/", "--dst-prefix=b/"}
		if scope == "staged" {
			args = append(args, "--cached")
		}
		// Without rename/copy detection, each pair has one path: a modification
		// has the same path on both sides, and additions/deletions have one side.
		nameArgs := append(args, "--name-only", "-z", "--")
		if relative != "" {
			nameArgs = append(nameArgs, ":(top,literal)"+relative)
		}
		names, err := r.run(diffCtx, root, budget, maxGitOutput, false, nameArgs...)
		if err != nil {
			return err
		}
		pathspecs, err := r.diffPathspecs(names.stdout)
		if err != nil {
			return err
		}
		var output commandOutput
		if len(pathspecs) != 0 {
			output, err = r.run(diffCtx, root, budget, maxDiffBytes, true, append(append(args, "--patch", "--"), pathspecs...)...)
			if err != nil {
				return err
			}
		}
		headAfter, err := r.headSHA(ctx, root)
		if err != nil || headAfter != head {
			return ErrCommand
		}
		text := sanitizeGitText(strings.ToValidUTF8(string(output.stdout), "�"), true)
		sanitizedTruncated := len(text) > maxDiffBytes
		text = truncateUTF8Bytes(text, maxDiffBytes)
		result = Diff{Scope: scope, Path: relative, HeadSHA: head, Text: text, Truncated: output.truncated || sanitizedTruncated}
		return nil
	})
	return result, err
}

func (r *Runner) diffPathspecs(names []byte) ([]string, error) {
	if len(names) != 0 && names[len(names)-1] != 0 {
		return nil, ErrCommand
	}
	var specs []string
	argBytes := 0
	for name := range strings.SplitSeq(string(names), "\x00") {
		if !r.paths.Allows(name) {
			continue
		}
		// A literal pathspec also matches descendants. Force an exact glob by
		// escaping the last byte even when the name has no metacharacters.
		var pattern strings.Builder
		for i := range len(name) {
			if i == len(name)-1 || strings.ContainsRune("*?[", rune(name[i])) {
				pattern.WriteByte('\\')
			}
			pattern.WriteByte(name[i])
		}
		include := ":(top,glob)" + pattern.String()
		// Git tries a literal prefix match before globbing. The escaped spelling
		// contains a backslash, so it and its descendants can never be allowed.
		exclude := ":(top,literal,exclude)" + pattern.String()
		argBytes += len(include) + len(exclude) + 2*(1+8) // NUL and argv pointer per argument
		if argBytes > maxDiffArgBytes {
			return nil, ErrOutputLimit
		}
		specs = append(specs, include, exclude)
	}
	return specs, nil
}

func (r *Runner) Branches(ctx context.Context, root string) (BranchList, error) {
	var result BranchList
	err := r.withProjectContext(ctx, root, func() error {
		currentOutput, err := r.run(ctx, root, 5*time.Second, 512, false, "branch", "--show-current")
		if err != nil {
			return err
		}
		current := strings.TrimSpace(string(currentOutput.stdout))
		if current == "" {
			current = "HEAD"
		}
		if !validRefDisplay(current) {
			return ErrCommand
		}
		output, err := r.run(ctx, root, 5*time.Second, maxGitOutput, false, "for-each-ref", "--format=%(refname:short)%00%(objectname)%00%(HEAD)", "refs/heads")
		if err != nil {
			return err
		}
		items, err := parseBranches(output.stdout)
		if err != nil {
			return err
		}
		result = BranchList{Current: current, Items: items}
		return nil
	})
	return result, err
}

func (r *Runner) Log(ctx context.Context, root string, skip, count int) ([]LogEntry, bool, error) {
	if skip < 0 || count < 1 || count > 501 {
		return nil, false, fmt.Errorf("invalid log bounds")
	}
	var entries []LogEntry
	var more bool
	err := r.withProjectContext(ctx, root, func() error {
		// Git accepts a signed 32-bit offset; the wire permits signed 64-bit offsets.
		start := min(skip, math.MaxInt32)
		output, err := r.run(ctx, root, 5*time.Second, maxGitOutput, false, "log", fmt.Sprintf("--skip=%d", start), fmt.Sprintf("--max-count=%d", count), "--format=%H%x00%an%x00%ct%x00%s")
		if err != nil {
			return err
		}
		parsed, err := parseLog(output.stdout)
		if err != nil {
			return err
		}
		if start != skip && len(parsed) != 0 {
			return ErrOutputLimit
		}
		entries = parsed
		more = len(entries) == count
		return nil
	})
	return entries, more, err
}

func (r *Runner) ListWorktrees(ctx context.Context, root string) ([]Worktree, error) {
	var items []Worktree
	err := r.withProjectContext(ctx, root, func() error {
		entries, err := r.readWorktreeEntries(ctx, root)
		if err != nil {
			return err
		}
		items = buildWorktrees(entries, root)
		return nil
	})
	return items, err
}

func (r *Runner) Worktrees(ctx context.Context, root string) ([]Worktree, error) {
	var items []Worktree
	err := r.withProjectContext(ctx, root, func() error {
		entries, err := r.readWorktreeEntries(ctx, root)
		if err != nil {
			return err
		}
		items = buildWorktrees(entries, root)
		defaultRef := r.defaultBranchRef(ctx, root)
		for i := range items {
			wt := &items[i]
			if wt.Prunable {
				continue
			}
			if _, err := os.Stat(wt.Path); err != nil {
				if os.IsNotExist(err) {
					wt.Prunable = true
					continue
				}
				return err
			}
			output, err := r.run(ctx, wt.Path, 5*time.Second, maxGitOutput, false, "status", "--porcelain=v2", "-z", "--untracked-files=normal", "--ignore-submodules=all")
			if err != nil {
				if _, statErr := os.Stat(wt.Path); statErr != nil && os.IsNotExist(statErr) {
					wt.Prunable = true
					continue
				}
				return err
			}
			dirty, modified, untracked, err := parseWorktreeStatusCounts(output.stdout)
			if err != nil {
				return err
			}
			wt.Dirty = dirty
			wt.ModifiedCount = modified
			wt.UntrackedCount = untracked
			if !wt.IsMain && defaultRef != "" && len(wt.HeadSHA) == 40 {
				wt.Merged = r.isAncestor(ctx, root, wt.HeadSHA, defaultRef)
			}
		}
		return nil
	})
	return items, err
}

func (r *Runner) ResolveWorktree(ctx context.Context, root, worktreeID string) (Worktree, error) {
	if worktreeID == "" || worktreeID == "main" {
		canonical := CanonicalWorktreePath(root)
		return Worktree{ID: "main", Name: filepath.Base(canonical), Path: canonical, IsMain: true}, nil
	}
	var items []Worktree
	err := r.withProjectContext(ctx, root, func() error {
		entries, err := r.readWorktreeEntries(ctx, root)
		if err != nil {
			return err
		}
		items = buildWorktrees(entries, root)
		return nil
	})
	if err != nil {
		return Worktree{}, err
	}
	for _, item := range items {
		if item.ID == worktreeID {
			if item.Prunable {
				return Worktree{}, ErrWorktreeNotFound
			}
			return item, nil
		}
	}
	return Worktree{}, ErrWorktreeNotFound
}

func (r *Runner) BranchExists(ctx context.Context, root, branch string) (bool, error) {
	if !validRefSelector(branch) {
		return false, ErrInvalidRef
	}
	var exists bool
	err := r.withProjectContext(ctx, root, func() error {
		code, err := r.runExit(ctx, root, 5*time.Second, 128, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
		if err != nil {
			return err
		}
		exists = code == 0
		return nil
	})
	return exists, err
}

// CreateWorktree adds a linked worktree at targetPath, creating branch when it
// does not exist locally and checking out the existing branch otherwise.
// The returned bool reports whether CreateWorktree created the branch.
func (r *Runner) CreateWorktree(ctx context.Context, mainRoot, targetPath, branch, baseRef string) (Worktree, bool, error) {
	if strings.TrimSpace(targetPath) == "" || !filepath.IsAbs(targetPath) {
		return Worktree{}, false, ErrPathNotAllowed
	}
	targetPath = CanonicalWorktreePath(targetPath)
	if branch == "" || strings.ContainsAny(branch, "\x00\r\n") || utf8.RuneCountInString(branch) > 200 {
		return Worktree{}, false, ErrInvalidBranch
	}
	if baseRef != "" && (!validRefSelector(baseRef) || utf8.RuneCountInString(baseRef) > 200) {
		return Worktree{}, false, ErrInvalidRef
	}
	createdBranch := false
	err := r.withProjectContext(ctx, mainRoot, func() error {
		if code, err := r.runExit(ctx, mainRoot, 5*time.Second, 128, "check-ref-format", "--branch", branch); err != nil {
			return err
		} else if code != 0 {
			return ErrInvalidBranch
		}
		if _, err := os.Lstat(targetPath); err == nil {
			return ErrWorktreeConflict
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
			return err
		}
		if parent, err := filepath.EvalSymlinks(filepath.Dir(targetPath)); err == nil {
			targetPath = filepath.Join(parent, filepath.Base(targetPath))
		}
		code, err := r.runExit(ctx, mainRoot, 5*time.Second, 128, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
		if err != nil {
			return err
		}
		if code == 0 {
			entries, err := r.readWorktreeEntries(ctx, mainRoot)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if !entry.bare && entry.branch == branch {
					return ErrWorktreeConflict
				}
			}
			_, err = r.run(ctx, mainRoot, 15*time.Second, maxGitStderr, false, "worktree", "add", targetPath, branch)
			return err
		}
		args := []string{"worktree", "add", "-b", branch, targetPath}
		if baseRef != "" {
			args = append(args, baseRef)
		}
		_, err = r.run(ctx, mainRoot, 15*time.Second, maxGitStderr, false, args...)
		if err == nil {
			createdBranch = true
		}
		return err
	})
	if err != nil {
		return Worktree{}, createdBranch, err
	}
	items, err := r.Worktrees(ctx, mainRoot)
	if err != nil {
		return Worktree{}, createdBranch, err
	}
	for _, item := range items {
		if item.Path == targetPath {
			return item, createdBranch, nil
		}
	}
	return Worktree{}, createdBranch, ErrCommand
}

// RemoveWorktree removes a linked worktree and optionally deletes its local
// branch. Dirty worktrees refuse unless force is true; prunable entries are
// pruned. The returned bool reports whether a branch was deleted.
func (r *Runner) RemoveWorktree(ctx context.Context, mainRoot string, wt Worktree, force, deleteBranch bool) (bool, error) {
	if wt.IsMain {
		return false, ErrWorktreeConflict
	}
	canonical := CanonicalWorktreePath(wt.Path)
	branchDeleted := false
	err := r.withProjectContext(ctx, mainRoot, func() error {
		entries, err := r.readWorktreeEntries(ctx, mainRoot)
		if err != nil {
			return err
		}
		items := buildWorktrees(entries, mainRoot)
		var current *Worktree
		for i := range items {
			if items[i].Path == canonical {
				current = &items[i]
				break
			}
		}
		if current == nil {
			return ErrWorktreeNotFound
		}
		if current.IsMain {
			return ErrWorktreeConflict
		}
		prunable := current.Prunable
		if !prunable && !force {
			output, err := r.run(ctx, current.Path, 5*time.Second, maxGitOutput, false, "status", "--porcelain=v2", "-z", "--untracked-files=normal", "--ignore-submodules=all")
			if err != nil {
				if _, statErr := os.Stat(current.Path); statErr != nil && os.IsNotExist(statErr) {
					prunable = true
				} else {
					return err
				}
			} else {
				dirty, modified, untracked, err := parseWorktreeStatusCounts(output.stdout)
				if err != nil {
					return err
				}
				if dirty {
					return &WorktreeDirtyError{Modified: modified, Untracked: untracked}
				}
			}
		}
		if prunable {
			if _, err := r.run(ctx, mainRoot, 5*time.Second, maxGitStderr, false, "worktree", "prune"); err != nil {
				return err
			}
		} else {
			args := []string{"worktree", "remove"}
			if force {
				args = append(args, "--force")
			}
			args = append(args, current.Path)
			if _, err := r.run(ctx, mainRoot, 15*time.Second, maxGitStderr, false, args...); err != nil {
				if _, statErr := os.Stat(current.Path); statErr != nil && os.IsNotExist(statErr) {
					if _, pruneErr := r.run(ctx, mainRoot, 5*time.Second, maxGitStderr, false, "worktree", "prune"); pruneErr != nil {
						return pruneErr
					}
				} else {
					return err
				}
			}
		}
		if deleteBranch && current.Branch != "" {
			code, err := r.runExit(ctx, mainRoot, 5*time.Second, 128, "show-ref", "--verify", "--quiet", "refs/heads/"+current.Branch)
			if err != nil {
				return err
			}
			if code == 0 {
				if force {
					if _, err := r.run(ctx, mainRoot, 5*time.Second, 512, false, "branch", "-D", "--", current.Branch); err != nil {
						return err
					}
					branchDeleted = true
				} else {
					branchCode, err := r.runExit(ctx, mainRoot, 5*time.Second, 512, "branch", "-d", "--", current.Branch)
					if err != nil {
						return err
					}
					branchDeleted = branchCode == 0
				}
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return branchDeleted, nil
}

func validRefSelector(value string) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= 255 && value[0] != '-' && !strings.ContainsAny(value, " \t\r\n\x00")
}

func (r *Runner) readWorktreeEntries(ctx context.Context, root string) ([]worktreeEntry, error) {
	output, err := r.run(ctx, root, 5*time.Second, maxGitOutput, false, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parseWorktreePorcelain(output.stdout)
}

func (r *Runner) defaultBranchRef(ctx context.Context, root string) string {
	if output, err := r.run(ctx, root, 5*time.Second, 512, false, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(string(output.stdout))
		if validRefDisplay(ref) && strings.HasPrefix(ref, "refs/") {
			return ref
		}
	}
	for _, name := range []string{"refs/heads/main", "refs/heads/master"} {
		if _, err := r.run(ctx, root, 5*time.Second, 128, false, "show-ref", "--verify", "--quiet", name); err == nil {
			return name
		}
	}
	return ""
}

func (r *Runner) isAncestor(ctx context.Context, root, ancestor, descendant string) bool {
	code, err := r.runExit(ctx, root, 5*time.Second, 128, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil && code == 0
}

type worktreeEntry struct {
	path     string
	head     string
	branch   string
	detached bool
	bare     bool
	prunable bool
}

func parseWorktreePorcelain(output []byte) ([]worktreeEntry, error) {
	lines := strings.Split(strings.TrimRight(string(output), "\r\n"), "\n")
	entries := make([]worktreeEntry, 0)
	var current *worktreeEntry
	flush := func() error {
		if current == nil {
			return nil
		}
		if current.path == "" {
			return ErrCommand
		}
		entries = append(entries, *current)
		current = nil
		return nil
	}
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			if err := flush(); err != nil {
				return nil, err
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			if err := flush(); err != nil {
				return nil, err
			}
			current = &worktreeEntry{path: strings.TrimPrefix(line, "worktree ")}
		case current == nil:
			return nil, ErrCommand
		case strings.HasPrefix(line, "HEAD "):
			current.head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			current.branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "detached":
			current.detached = true
		case line == "bare":
			current.bare = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			current.prunable = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
		default:
			return nil, ErrCommand
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return entries, nil
}

func buildWorktrees(entries []worktreeEntry, root string) []Worktree {
	canonicalRoot := CanonicalWorktreePath(root)
	items := make([]Worktree, 0, len(entries))
	mainFound := false
	for _, entry := range entries {
		if entry.bare {
			continue
		}
		path := CanonicalWorktreePath(entry.path)
		isMain := false
		if !mainFound && path == canonicalRoot {
			isMain = true
			mainFound = true
		}
		branch := entry.branch
		if entry.detached || !validRefDisplay(branch) {
			branch = ""
		}
		prunable := entry.prunable
		if _, err := os.Stat(path); err != nil && os.IsNotExist(err) {
			prunable = true
		}
		items = append(items, Worktree{
			ID:       WorktreeID(path, isMain),
			Name:     filepath.Base(path),
			Path:     path,
			Branch:   branch,
			HeadSHA:  normalizeWorktreeHead(entry.head),
			IsMain:   isMain,
			Prunable: prunable,
		})
	}
	return items
}

// CanonicalWorktreePath normalizes a worktree path to its canonical clean
// absolute form, falling back to Abs+Clean when the directory no longer exists.
func CanonicalWorktreePath(value string) string {
	if absolute, err := filepath.Abs(value); err == nil {
		value = absolute
	}
	if resolved, err := filepath.EvalSymlinks(value); err == nil {
		value = resolved
	}
	return filepath.Clean(value)
}

func normalizeWorktreeHead(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "HEAD" {
		return value
	}
	if domain.ValidateHex40("head_sha", value) != nil || strings.Trim(value, "0") == "" {
		return ""
	}
	return value
}

func parseWorktreeStatusCounts(output []byte) (bool, int, int, error) {
	modified, untracked := 0, 0
	records := bytes.Split(output, []byte{0})
	for index := 0; index < len(records); index++ {
		record := string(records[index])
		if record == "" || strings.HasPrefix(record, "# ") {
			continue
		}
		switch {
		case strings.HasPrefix(record, "1 "):
			if len(strings.SplitN(record, " ", 9)) != 9 {
				return false, 0, 0, ErrCommand
			}
			modified++
		case strings.HasPrefix(record, "2 "):
			if len(strings.SplitN(record, " ", 10)) != 10 || index+1 >= len(records) {
				return false, 0, 0, ErrCommand
			}
			modified++
			index++
		case strings.HasPrefix(record, "u "):
			if len(strings.SplitN(record, " ", 11)) != 11 {
				return false, 0, 0, ErrCommand
			}
			modified++
		case strings.HasPrefix(record, "? "):
			untracked++
		case strings.HasPrefix(record, "! "):
		default:
			return false, 0, 0, ErrCommand
		}
	}
	return modified+untracked > 0, modified, untracked, nil
}

func (r *Runner) headSHA(ctx context.Context, root string) (string, error) {
	output, err := r.run(ctx, root, 5*time.Second, 128, false, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(output.stdout))
	if err := domain.ValidateHex40("head_sha", value); err != nil {
		return "", ErrRepositoryUnavailable
	}
	return value, nil
}

func (r *Runner) withProject(root string, fn func() error) error {
	return r.withProjectContext(context.Background(), root, fn)
}

func (r *Runner) withProjectContext(ctx context.Context, root string, fn func() error) error {
	return projectlock.WithContext(ctx, root, func() error {
		rootBefore, gitBefore, err := repositoryIdentity(root)
		if err != nil {
			return err
		}
		if err := fn(); err != nil {
			return err
		}
		rootAfter, gitAfter, err := repositoryIdentity(root)
		if err != nil || !os.SameFile(rootBefore, rootAfter) || !os.SameFile(gitBefore, gitAfter) {
			return ErrRepositoryUnavailable
		}
		if gitBefore.Mode().IsRegular() && (gitBefore.Size() != gitAfter.Size() || !gitBefore.ModTime().Equal(gitAfter.ModTime())) {
			return ErrRepositoryUnavailable
		}
		return nil
	})
}

type commandOutput struct {
	stdout    []byte
	truncated bool
}

func (r *Runner) run(parent context.Context, root string, timeout time.Duration, stdoutLimit int, allowTruncate bool, args ...string) (commandOutput, error) {
	output, _, err := r.runAdvanced(parent, root, timeout, stdoutLimit, allowTruncate, nil, nil, args...)
	return output, err
}

func (r *Runner) runExit(parent context.Context, root string, timeout time.Duration, stdoutLimit int, args ...string) (int, error) {
	_, code, err := r.runAdvanced(parent, root, timeout, stdoutLimit, false, nil, nil, args...)
	if errors.Is(err, ErrCommand) && code > 0 {
		return code, nil
	}
	return code, err
}

func (r *Runner) runAdvanced(parent context.Context, root string, timeout time.Duration, stdoutLimit int, allowTruncate bool, stdin io.Reader, extraEnv []string, args ...string) (commandOutput, int, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	common := []string{"--no-optional-locks", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.hooksPath=" + r.hooksPath, "-c", "core.pager=cat", "-c", "pager.status=false", "-c", "pager.diff=false", "-c", "pager.log=false", "-c", "pager.branch=false", "-c", "core.attributesFile=/dev/null", "-c", "core.excludesFile=/dev/null", "-c", "diff.external=", "-c", "interactive.diffFilter=", "-c", "core.quotePath=true", "-c", "submodule.recurse=false", "-c", "status.submoduleSummary=false", "-c", "diff.ignoreSubmodules=all", "-c", "color.ui=false", "-C", root}
	command := exec.CommandContext(ctx, r.executable, append(common, args...)...)
	command.Dir = root
	command.Env = append(safeEnvironment(), extraEnv...)
	command.Stdin = stdin
	stdout := &boundedBuffer{max: stdoutLimit}
	stderr := &boundedBuffer{max: maxGitStderr}
	command.Stdout, command.Stderr = stdout, stderr
	err := command.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
	}
	if ctx.Err() != nil {
		return commandOutput{}, exitCode, fmt.Errorf("%w: timeout", ErrCommand)
	}
	if stderr.exceeded {
		return commandOutput{}, exitCode, ErrOutputLimit
	}
	if err != nil {
		return commandOutput{}, exitCode, ErrCommand
	}
	if stdout.exceeded && !allowTruncate {
		return commandOutput{}, exitCode, ErrOutputLimit
	}
	return commandOutput{stdout: append([]byte(nil), stdout.buf.Bytes()...), truncated: stdout.exceeded}, exitCode, nil
}

func (r *Runner) parseStatus(output []byte, allowInitial bool) (Status, error) {
	return r.parseStatusMode(output, allowInitial, true)
}

func (r *Runner) parseStatusMode(output []byte, allowInitial, collect bool) (Status, error) {
	var result Status
	rawDirty := false
	records := bytes.Split(output, []byte{0})
	for index := 0; index < len(records); index++ {
		record := string(records[index])
		if record == "" {
			continue
		}
		switch {
		case strings.HasPrefix(record, "# branch.oid "):
			sha := strings.TrimPrefix(record, "# branch.oid ")
			if sha == "(initial)" {
				result.Head.CommitSHA = ""
				continue
			}
			if err := domain.ValidateHex40("head_sha", sha); err != nil {
				return Status{}, ErrCommand
			}
			result.Head.CommitSHA = sha
		case strings.HasPrefix(record, "# branch.head "):
			branch := strings.TrimPrefix(record, "# branch.head ")
			if branch == "(detached)" {
				branch = "HEAD"
			}
			if !validRefDisplay(branch) {
				return Status{}, ErrCommand
			}
			result.Head.Branch = branch
		case strings.HasPrefix(record, "# "):
			// Upstream tracking and other branch headers accompany --branch;
			// the session view only needs the local branch and HEAD.
		case strings.HasPrefix(record, "1 "):
			rawDirty = true
			fields := strings.SplitN(record, " ", 9)
			if len(fields) != 9 {
				return Status{}, ErrCommand
			}
			if collect {
				r.addStatus(fields[1], fields[8], &result)
			}
		case strings.HasPrefix(record, "2 "):
			rawDirty = true
			fields := strings.SplitN(record, " ", 10)
			if len(fields) != 10 || index+1 >= len(records) {
				return Status{}, ErrCommand
			}
			if collect {
				r.addStatus(fields[1], fields[9], &result)
			}
			index++
		case strings.HasPrefix(record, "u "):
			rawDirty = true
			fields := strings.SplitN(record, " ", 11)
			if len(fields) != 11 {
				return Status{}, ErrCommand
			}
			if collect {
				r.addStatus(fields[1], fields[10], &result)
			}
		case strings.HasPrefix(record, "? "):
			rawDirty = true
			value := strings.TrimSuffix(strings.TrimPrefix(record, "? "), "/")
			if collect && r.validatePath(value) == nil {
				result.Untracked = append(result.Untracked, value)
			}
		case strings.HasPrefix(record, "! "):
		default:
			return Status{}, ErrCommand
		}
		if collect && len(result.Staged)+len(result.Unstaged)+len(result.Untracked) > maxStatusPaths {
			return Status{}, ErrOutputLimit
		}
	}
	if result.Head.Branch == "" || (!allowInitial && result.Head.CommitSHA == "") {
		return Status{}, ErrRepositoryUnavailable
	}
	sort.Slice(result.Staged, func(i, j int) bool { return result.Staged[i].Path < result.Staged[j].Path })
	sort.Slice(result.Unstaged, func(i, j int) bool { return result.Unstaged[i].Path < result.Unstaged[j].Path })
	sort.Strings(result.Untracked)
	result.Head.Dirty = rawDirty
	return result, nil
}

func (r *Runner) addStatus(xy, value string, result *Status) {
	if len(xy) != 2 || r.validatePath(value) != nil {
		return
	}
	if xy[0] != '.' {
		result.Staged = append(result.Staged, PathStatus{Path: value, Status: string(xy[0])})
	}
	if xy[1] != '.' {
		result.Unstaged = append(result.Unstaged, PathStatus{Path: value, Status: string(xy[1])})
	}
}

func parseBranches(output []byte) ([]Branch, error) {
	lines := bytes.Split(bytes.TrimSuffix(output, []byte{'\n'}), []byte{'\n'})
	items := make([]Branch, 0, len(lines))
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		fields := bytes.Split(line, []byte{0})
		if len(fields) != 3 {
			return nil, ErrCommand
		}
		name, sha := string(fields[0]), string(fields[1])
		if !validRefDisplay(name) || domain.ValidateHex40("commit_sha", sha) != nil {
			return nil, ErrCommand
		}
		items = append(items, Branch{Name: name, IsHead: strings.TrimSpace(string(fields[2])) == "*", LastCommitSHA: sha})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items, nil
}

func parseLog(output []byte) ([]LogEntry, error) {
	lines := bytes.Split(bytes.TrimSuffix(output, []byte{'\n'}), []byte{'\n'})
	items := make([]LogEntry, 0, len(lines))
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		fields := bytes.SplitN(line, []byte{0}, 4)
		if len(fields) != 4 {
			return nil, ErrCommand
		}
		sha, author, committedRaw, subject := string(fields[0]), string(fields[1]), string(fields[2]), string(fields[3])
		seconds, err := strconv.ParseInt(committedRaw, 10, 64)
		if domain.ValidateHex40("commit_sha", sha) != nil || err != nil || subject == "" {
			return nil, ErrCommand
		}
		committedAt := time.Unix(seconds, 0).UTC().Format(time.RFC3339)
		items = append(items, LogEntry{CommitSHA: sha, AuthorName: truncateRunes(sanitizeGitText(strings.ToValidUTF8(author, "�"), false), 256), CommittedAt: committedAt, Subject: truncateRunes(sanitizeGitText(strings.ToValidUTF8(subject, "�"), false), 4096)})
	}
	return items, nil
}

func (r *Runner) validatePath(value string) error {
	if !r.paths.Allows(value) {
		return ErrPathNotAllowed
	}
	return nil
}

func repositoryIdentity(root string) (os.FileInfo, os.FileInfo, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, nil, ErrRepositoryUnavailable
	}
	gitInfo, err := os.Lstat(pathJoin(root, ".git"))
	if err != nil {
		return nil, nil, ErrRepositoryUnavailable
	}
	if gitInfo.Mode()&os.ModeSymlink != 0 || (!gitInfo.IsDir() && !gitInfo.Mode().IsRegular()) || !platform.OwnedByCurrentUser(gitInfo) || (gitInfo.Mode().IsRegular() && gitInfo.Size() > 4096) {
		return nil, nil, ErrRepositoryUnavailable
	}
	return rootInfo, gitInfo, nil
}

func ensurePrivateDirectory(value string) error {
	if err := os.MkdirAll(value, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(value)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 || !platform.OwnedByCurrentUser(info) {
		return fmt.Errorf("unsafe Git runtime directory")
	}
	return nil
}

func fixedExecutable() (string, error) {
	const candidate = "/usr/bin/git"
	info, err := os.Lstat(candidate)
	if err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
		return candidate, nil
	}
	return "", ErrRepositoryUnavailable
}

func safeEnvironment() []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "LANG=C", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_PAGER=cat", "PAGER=cat", "GIT_EXTERNAL_DIFF=", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1"}
}

type boundedBuffer struct {
	buf      bytes.Buffer
	max      int
	exceeded bool
}

func (b *boundedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	remaining := b.max - b.buf.Len()
	if remaining <= 0 {
		b.exceeded = true
		return original, nil
	}
	if len(value) > remaining {
		b.exceeded = true
		value = value[:remaining]
	}
	_, _ = b.buf.Write(value)
	return original, nil
}

func sanitizeGitText(value string, allowLayout bool) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !(allowLayout && (r == '\n' || r == '\t')) {
			return '�'
		}
		return r
	}, value)
}
func validRefDisplay(value string) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= 255 && !strings.ContainsAny(value, "\x00\r\n")
}
func truncateRunes(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max])
}
func truncateUTF8Bytes(value string, max int) string {
	if len(value) <= max {
		return value
	}
	value = value[:max]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}
func pathJoin(a, b string) string {
	if strings.HasSuffix(a, "/") {
		return a + b
	}
	return a + "/" + b
}
