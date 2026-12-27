package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/domain"
	derbygit "github.com/sdougbrown/derby/bridge/internal/git"
	"github.com/sdougbrown/derby/bridge/internal/harness"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const (
	gateListDefaultLimit = 50
	gateListMaxLimit     = 500
	gateCompensateWait   = 5 * time.Second
)

type gateBindings interface {
	Publish(id, projectID, dir string) error
	BackfillDir(id, dir string) error
	BackfillDirs(dirs map[string]string) error
	Hide(id string) error
	Lookup(id string) (store.Binding, bool)
	View() func(string) (store.Binding, bool)
}

type worktreeResolver interface {
	ResolveWorktree(ctx context.Context, root, worktreeID string) (derbygit.Worktree, error)
}

type sessionGate struct {
	reads          *readState
	bindings       gateBindings
	projects       func() ([]projects.ProjectRecord, error)
	workspaces     string
	profile        string
	requests       *admissions
	publication    sync.RWMutex
	beforeListLock func()
	hiddenMu       sync.Mutex
	hidden         map[string]struct{}
	claimsMu       sync.Mutex
	claimedDirs    map[string]int
	sessionDirs    *sessionDirResolver
	engine         *harness.Manager
	worktrees      worktreeResolver
	cachedWorktree func(projectID, worktreeID string) (string, bool)
}

const maxKnownDirs = 4096

type knownDirEntry struct {
	dir string
	seq uint64
}

type sessionDirResolver struct {
	bindings gateBindings
	upstream func(context.Context, string) (string, error)
	listAll  func(context.Context) (map[string]string, error)
	seedMu   sync.Mutex
	mu       sync.Mutex
	dirs     map[string]knownDirEntry
	seq      uint64
	seeded   bool
}

func newSessionDirResolver(bindings gateBindings, upstream func(context.Context, string) (string, error)) *sessionDirResolver {
	return &sessionDirResolver{
		bindings: bindings,
		upstream: upstream,
		dirs:     map[string]knownDirEntry{},
	}
}

func validateCanonicalSessionDir(dir string) (string, error) {
	if dir == "" {
		return "", os.ErrNotExist
	}
	if !filepath.IsAbs(dir) {
		return "", ledger.ErrUnsafe
	}
	root, err := ledger.CanonicalRoot(dir)
	if err != nil || root != dir {
		return "", ledger.ErrUnsafe
	}
	return root, nil
}

// validateObservedSessionDir enforces the same canonical root rules as
// validateCanonicalSessionDir for existing directories, and additionally allows
// clean absolute paths whose directory has been removed (with canonical
// non-symlink ancestors) so read-only bindings enrichment can mark worktree_gone.
func validateObservedSessionDir(dir string) (string, bool) {
	if root, err := validateCanonicalSessionDir(dir); err == nil {
		return root, true
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", false
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	ancestor := filepath.Dir(dir)
	for {
		if _, err := os.Lstat(ancestor); errors.Is(err, os.ErrNotExist) {
			parent := filepath.Dir(ancestor)
			if parent == ancestor {
				return "", false
			}
			ancestor = parent
			continue
		} else if err != nil {
			return "", false
		}
		root, err := ledger.CanonicalRoot(ancestor)
		if err == nil && root == ancestor {
			return dir, false
		}
		return "", false
	}
}

func newSessionGate(bindings gateBindings, listProjects func() ([]projects.ProjectRecord, error), root, profile string, requests *admissions) (*sessionGate, error) {
	workspaces := filepath.Join(root, "workspaces")
	if err := store.EnsurePrivateDirectory(workspaces); err != nil {
		return nil, err
	}
	return &sessionGate{
		bindings:    bindings,
		projects:    listProjects,
		workspaces:  workspaces,
		profile:     profile,
		requests:    requests,
		hidden:      map[string]struct{}{},
		sessionDirs: newSessionDirResolver(bindings, nil),
	}, nil
}

func (r *sessionDirResolver) Resolve(ctx context.Context, id string) (string, error) {
	var bound bool
	if r.bindings != nil {
		var row store.Binding
		row, bound = r.bindings.Lookup(id)
		if bound {
			if row.Deleted {
				return "", os.ErrNotExist
			}
			if row.Dir != "" {
				return validateCanonicalSessionDir(row.Dir)
			}
		}
	}
	r.mu.Lock()
	entry, cached := r.dirs[id]
	r.mu.Unlock()
	if cached {
		return validateCanonicalSessionDir(entry.dir)
	}
	if r.upstream == nil {
		return "", os.ErrNotExist
	}
	resolved, err := r.upstream(ctx, id)
	if err != nil {
		return "", err
	}
	dir, err := validateCanonicalSessionDir(resolved)
	if err != nil {
		return "", err
	}
	r.store(id, dir)
	if bound && r.bindings != nil {
		_ = r.bindings.BackfillDir(id, dir)
	}
	return dir, nil
}

func (r *sessionDirResolver) seedFromUpstream(ctx context.Context) {
	if r.listAll == nil || ctx.Err() != nil {
		return
	}
	r.seedMu.Lock()
	defer r.seedMu.Unlock()
	r.mu.Lock()
	alreadySeeded := r.seeded
	startSeq := r.seq
	r.mu.Unlock()
	if alreadySeeded {
		return
	}
	seen, err := r.listAll(ctx)
	if err != nil {
		return
	}
	r.ReplaceObserved(seen, startSeq)
}

func (r *sessionDirResolver) Lookup(ctx context.Context, id string) string {
	var bound bool
	if r.bindings != nil {
		var row store.Binding
		row, bound = r.bindings.Lookup(id)
		if bound {
			if row.Deleted {
				return ""
			}
			if row.Dir != "" {
				dir, _ := validateObservedSessionDir(row.Dir)
				return dir
			}
		}
	}
	r.mu.Lock()
	entry, cached := r.dirs[id]
	seeded := r.seeded
	r.mu.Unlock()
	if cached {
		dir, _ := validateObservedSessionDir(entry.dir)
		return dir
	}
	if strings.HasPrefix(id, "av-") || ctx.Err() != nil {
		return ""
	}
	if r.listAll != nil {
		if !seeded {
			r.seedFromUpstream(ctx)
			if r.bindings != nil {
				if row, ok := r.bindings.Lookup(id); ok && !row.Deleted && row.Dir != "" {
					dir, _ := validateObservedSessionDir(row.Dir)
					return dir
				}
			}
			r.mu.Lock()
			entry, cached = r.dirs[id]
			r.mu.Unlock()
			if cached {
				dir, _ := validateObservedSessionDir(entry.dir)
				return dir
			}
		}
		return ""
	}
	if r.upstream == nil {
		return ""
	}
	resolved, err := r.upstream(ctx, id)
	if err != nil {
		return ""
	}
	dir, canonical := validateObservedSessionDir(resolved)
	if dir == "" {
		return ""
	}
	r.store(id, dir)
	if bound && canonical && r.bindings != nil {
		_ = r.bindings.BackfillDir(id, dir)
	}
	return dir
}

func (r *sessionDirResolver) store(id, dir string) {
	r.mu.Lock()
	r.seq++
	r.dirs[id] = knownDirEntry{dir: dir, seq: r.seq}
	r.trimLocked()
	r.mu.Unlock()
}

func (r *sessionDirResolver) Forget(sessionID string) {
	r.mu.Lock()
	delete(r.dirs, sessionID)
	r.mu.Unlock()
}

func (r *sessionDirResolver) CurrentSeq() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

func (r *sessionDirResolver) ReplaceObserved(seen map[string]string, sinceSeq uint64) {
	validated, backfills := r.validateBatch(seen)
	r.mu.Lock()
	next := make(map[string]knownDirEntry, len(validated))
	for id, dir := range validated {
		r.seq++
		next[id] = knownDirEntry{dir: dir, seq: r.seq}
	}
	for id, entry := range r.dirs {
		if entry.seq > sinceSeq {
			if _, ok := next[id]; !ok {
				next[id] = entry
			}
		}
	}
	r.dirs = next
	r.seeded = true
	r.trimLocked()
	r.mu.Unlock()
	r.applyBackfills(backfills)
}

func (r *sessionDirResolver) MergeObserved(seen map[string]string) {
	if len(seen) == 0 {
		return
	}
	validated, backfills := r.validateBatch(seen)
	if len(validated) > 0 {
		r.mu.Lock()
		for id, dir := range validated {
			r.seq++
			r.dirs[id] = knownDirEntry{dir: dir, seq: r.seq}
		}
		r.trimLocked()
		r.mu.Unlock()
	}
	r.applyBackfills(backfills)
}

func (r *sessionDirResolver) validateBatch(seen map[string]string) (map[string]string, map[string]string) {
	var lookup func(string) (store.Binding, bool)
	if r.bindings != nil {
		lookup = r.bindings.View()
	}
	validated := make(map[string]string, len(seen))
	var backfills map[string]string
	for id, raw := range seen {
		var row store.Binding
		var bound bool
		if lookup != nil {
			row, bound = lookup(id)
			if bound && (row.Deleted || row.Dir != "") {
				continue
			}
		}
		dir, canonical := validateObservedSessionDir(raw)
		if dir == "" {
			continue
		}
		if bound && canonical {
			if backfills == nil {
				backfills = map[string]string{}
			}
			backfills[id] = dir
			continue
		}
		validated[id] = dir
	}
	return validated, backfills
}

func (r *sessionDirResolver) applyBackfills(backfills map[string]string) {
	if r.bindings == nil || len(backfills) == 0 {
		return
	}
	_ = r.bindings.BackfillDirs(backfills)
}

func (r *sessionDirResolver) trimLocked() {
	for len(r.dirs) > maxKnownDirs {
		oldestID := ""
		var oldestSeq uint64
		for id, entry := range r.dirs {
			if oldestID == "" || entry.seq < oldestSeq {
				oldestID = id
				oldestSeq = entry.seq
			}
		}
		if oldestID == "" {
			break
		}
		delete(r.dirs, oldestID)
	}
}

func bindingSessionDirectory(bindings *store.Bindings, upstream func(context.Context, string) (string, error)) func(ctx context.Context, id string) (string, error) {
	var b gateBindings
	if bindings != nil {
		b = bindings
	}
	return newSessionDirResolver(b, upstream).Resolve
}

func (g *sessionGate) handles(method string) bool {
	switch method {
	case "session/create", "session/fork", "session/load", "session/attach", "session/list":
		return true
	}
	return false
}

func (g *sessionGate) dispatch(c *proxyConn, id json.RawMessage, method string, params json.RawMessage, original []byte) {
	switch method {
	case "session/create":
		g.handleCreate(c, id, params)
	case "session/fork":
		g.handleFork(c, id, params)
	case "session/load":
		g.handleLoad(c, id, params, original)
	case "session/attach":
		g.handleAttach(c, id, params, original)
	case "session/list":
		g.handleList(c, id, params)
	}
}

func (g *sessionGate) markHidden(id string) {
	g.hiddenMu.Lock()
	g.hidden[id] = struct{}{}
	g.hiddenMu.Unlock()
	if g.sessionDirs != nil {
		g.sessionDirs.Forget(id)
	}
}

func (g *sessionGate) clearHidden(id string) {
	g.hiddenMu.Lock()
	delete(g.hidden, id)
	g.hiddenMu.Unlock()
}

func (g *sessionGate) isHidden(id string) bool {
	g.hiddenMu.Lock()
	_, ok := g.hidden[id]
	g.hiddenMu.Unlock()
	return ok
}

func (g *sessionGate) hiddenIDs() []string {
	g.hiddenMu.Lock()
	defer g.hiddenMu.Unlock()
	ids := make([]string, 0, len(g.hidden))
	for id := range g.hidden {
		ids = append(ids, id)
	}
	return ids
}

func (g *sessionGate) retryHidden() {
	for _, id := range g.hiddenIDs() {
		if err := g.bindings.Hide(id); err == nil {
			g.clearHidden(id)
		}
	}
}

func (g *sessionGate) hiddenSession(id string) bool {
	if g.isHidden(id) {
		return true
	}
	row, ok := g.bindings.Lookup(id)
	return ok && row.Deleted
}

func rowSessionDir(row json.RawMessage) (string, string) {
	var fields struct {
		SessionID  string `json:"session_id"`
		WorkingDir string `json:"working_dir"`
	}
	if err := json.Unmarshal(row, &fields); err != nil || fields.SessionID == "" || fields.WorkingDir == "" {
		return "", ""
	}
	return fields.SessionID, fields.WorkingDir
}

func (g *sessionGate) begin() (func(), *rpcError) {
	done, ok := g.requests.begin()
	if !ok {
		return nil, rpcErrorf(codeServerError, "service_unavailable", "%s", errDraining)
	}
	return done, nil
}

func gateSessionDirError() *rpcError {
	return rpcErrorf(codeInvalidParams, dataInvalidParams, "session_dir overrides are not allowed")
}

func (g *sessionGate) projectRoot(id string) (string, *rpcError) {
	if err := domain.ValidateProjectID("project_id", id); err != nil {
		return "", rpcErrorf(codeServerError, "path_not_allowed", "working_dir must be a registered project slug or -")
	}
	rows, err := g.projects()
	if err != nil {
		return "", rpcErrorf(codeServerError, "service_unavailable", "%s", err)
	}
	for _, project := range rows {
		if project.ProjectID != id {
			continue
		}
		root, err := ledger.CanonicalRoot(project.RootPath)
		if err != nil || root != project.RootPath || ledger.RootHash(root) != project.RootHash {
			message := "registered project root no longer matches"
			if err != nil {
				message = fmt.Sprintf("%s: %v", message, err)
			}
			return "", rpcErrorf(codeServerError, "service_unavailable", "%s", message)
		}
		return root, nil
	}
	return "", rpcErrorf(codeServerError, "not_found", "project not found")
}

// claimDir marks a resolved canonical working directory as having an in-flight
// session/room creation so concurrent remove_worktree refuses with worktree_busy
// even after gate.publication is released.
func (g *sessionGate) claimDir(dir string) func() {
	canonical := derbygit.CanonicalWorktreePath(dir)
	g.claimsMu.Lock()
	if g.claimedDirs == nil {
		g.claimedDirs = map[string]int{}
	}
	g.claimedDirs[canonical]++
	g.claimsMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.claimsMu.Lock()
			if g.claimedDirs[canonical] <= 1 {
				delete(g.claimedDirs, canonical)
			} else {
				g.claimedDirs[canonical]--
			}
			g.claimsMu.Unlock()
		})
	}
}

func (g *sessionGate) claimedCountInDir(dir string) int {
	target := derbygit.CanonicalWorktreePath(dir)
	g.claimsMu.Lock()
	defer g.claimsMu.Unlock()
	count := 0
	for claimed, n := range g.claimedDirs {
		if dirWithin(claimed, target) {
			count += n
		}
	}
	return count
}

// resolveWorkingDir applies the session_create working_dir rules: "-" makes
// an isolated workspace, a slug resolves to its registered canonical root,
// "<project_id>:<worktree_id>" resolves to that project's linked worktree
// path, and anything else is refused.
func (g *sessionGate) resolveWorkingDir(workingDir string) (projectID, dir, workspace string, rpcErr *rpcError) {
	if workingDir == "-" {
		created, err := os.MkdirTemp(g.workspaces, "session-")
		if err != nil {
			return "", "", "", rpcErrorf(codeServerError, "service_unavailable", "%s", err)
		}
		canonical, err := ledger.CanonicalRoot(created)
		if err != nil {
			_ = os.Remove(created)
			return "", "", "", rpcErrorf(codeServerError, "service_unavailable", "%s", err)
		}
		return "", canonical, canonical, nil
	}
	if project, worktreeID, ok := strings.Cut(workingDir, ":"); ok {
		if project == "" || worktreeID == "" {
			return "", "", "", rpcErrorf(codeInvalidParams, dataInvalidParams, "working_dir worktree selector must be <project_id>:<worktree_id>")
		}
		root, rpcErr := g.projectRoot(project)
		if rpcErr != nil {
			return "", "", "", rpcErr
		}
		if worktreeID == "main" {
			return project, root, "", nil
		}
		if g.cachedWorktree != nil {
			if path, ok := g.cachedWorktree(project, worktreeID); ok {
				return project, path, "", nil
			}
		}
		if g.worktrees == nil {
			return "", "", "", rpcErrorf(codeServerError, "service_unavailable", "worktree resolver is unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		worktree, err := g.worktrees.ResolveWorktree(ctx, root, worktreeID)
		if err != nil {
			if errors.Is(err, derbygit.ErrWorktreeNotFound) {
				return "", "", "", rpcErrorf(codeServerError, "not_found", "worktree not found")
			}
			return "", "", "", rpcErrorf(codeServerError, "service_unavailable", "resolve worktree: %v", err)
		}
		if worktree.IsMain {
			return project, root, "", nil
		}
		return project, worktree.Path, "", nil
	}
	projectID = workingDir
	root, rpcErr := g.projectRoot(projectID)
	if rpcErr != nil {
		return "", "", "", rpcErr
	}
	return projectID, root, "", nil
}

func (g *sessionGate) handleCreate(c *proxyConn, id json.RawMessage, raw json.RawMessage) {
	done, rpcErr := g.begin()
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	defer done()
	params, rpcErr := decodeGateParams(raw)
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	sessionDir, _, rpcErr := gateStringParam(params, "session_dir")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if sessionDir != "" {
		c.gateError(id, gateSessionDirError())
		return
	}
	workingDir, _, rpcErr := gateStringParam(params, "working_dir")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	profile, _, rpcErr := gateStringParam(params, "profile")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	g.publication.Lock()
	projectID, dir, workspace, resolveErr := g.resolveWorkingDir(workingDir)
	if resolveErr != nil {
		g.publication.Unlock()
		c.gateError(id, resolveErr)
		return
	}
	workingDir = dir
	if err := setGateParam(params, "working_dir", workingDir); err != nil {
		g.publication.Unlock()
		cleanupWorkspace(workspace)
		c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
		return
	}
	if profile == "" && g.profile != "" {
		if err := setGateParam(params, "profile", g.profile); err != nil {
			g.publication.Unlock()
			cleanupWorkspace(workspace)
			c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
			return
		}
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		g.publication.Unlock()
		cleanupWorkspace(workspace)
		c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
		return
	}
	response, err := c.clientCallHoldingSession(id, "session/create", encoded)
	if err != nil {
		g.publication.Unlock()
		cleanupWorkspace(workspace)
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "%s", err))
		return
	}
	g.finishPublication(c, id, response, projectID, dir, workspace)
}

func (g *sessionGate) handleFork(c *proxyConn, id json.RawMessage, raw json.RawMessage) {
	done, rpcErr := g.begin()
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	defer done()
	params, rpcErr := decodeGateParams(raw)
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	sessionDir, _, rpcErr := gateStringParam(params, "session_dir")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if sessionDir != "" {
		c.gateError(id, gateSessionDirError())
		return
	}
	sourceID, _, rpcErr := gateStringParam(params, "session_id")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if !validSessionID(sourceID) {
		c.gateError(id, rpcErrorf(codeInvalidParams, dataInvalidParams, "the session id is not a plain name"))
		return
	}
	if g.hiddenSession(sourceID) {
		c.gateError(id, rpcErrorf(codeServerError, "not_found", "session not found"))
		return
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
		return
	}
	g.publication.Lock()
	parent, _ := g.bindings.Lookup(sourceID)
	response, err := c.clientCallHoldingSession(id, "session/fork", encoded)
	if err != nil {
		g.publication.Unlock()
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "%s", err))
		return
	}
	g.finishPublication(c, id, response, parent.ProjectID, parent.Dir, "")
}

func (g *sessionGate) handleLoad(c *proxyConn, id json.RawMessage, raw json.RawMessage, original []byte) {
	done, rpcErr := g.begin()
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	defer done()
	params, rpcErr := decodeGateParams(raw)
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	sessionDir, _, rpcErr := gateStringParam(params, "session_dir")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if sessionDir != "" {
		c.gateError(id, gateSessionDirError())
		return
	}
	sessionID, _, rpcErr := gateStringParam(params, "session_id")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if !validSessionID(sessionID) {
		c.gateError(id, rpcErrorf(codeInvalidParams, dataInvalidParams, "the session id is not a plain name"))
		return
	}
	if g.hiddenSession(sessionID) {
		c.gateError(id, rpcErrorf(codeServerError, "not_found", "session not found"))
		return
	}
	if err := c.forwardClientRequest(id, original); err != nil {
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "%s", err))
	}
}

func (g *sessionGate) handleAttach(c *proxyConn, id json.RawMessage, raw json.RawMessage, original []byte) {
	done, rpcErr := g.begin()
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	defer done()
	params, rpcErr := decodeGateParams(raw)
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	sessionID, _, rpcErr := gateStringParam(params, "session_id")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if !validSessionID(sessionID) {
		c.gateError(id, rpcErrorf(codeInvalidParams, dataInvalidParams, "the session id is not a plain name"))
		return
	}
	if g.hiddenSession(sessionID) {
		c.gateError(id, rpcErrorf(codeServerError, "not_found", "session not found"))
		return
	}
	if err := c.forwardClientRequest(id, original); err != nil {
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "%s", err))
	}
}

func (g *sessionGate) finishPublication(c *proxyConn, id json.RawMessage, response []byte, projectID, dir, workspace string) {
	defer g.publication.Unlock()
	var env rpcEnvelope
	if err := json.Unmarshal(response, &env); err != nil {
		cleanupWorkspace(workspace)
		c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "upstream response is not JSON: %v", err))
		return
	}
	if len(env.Error) > 0 && !isJSONNull(env.Error) {
		cleanupWorkspace(workspace)
		c.gateErrorRaw(id, env.Error)
		return
	}
	sessionID, ok := gateSessionID(env.Result)
	if !ok {
		cleanupWorkspace(workspace)
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "session response named no session"))
		return
	}
	published := false
	defer func() {
		if !published {
			c.dropHeldSessionEvents(sessionID)
		}
	}()
	if strings.HasPrefix(sessionID, "av-") {
		cleanupWorkspace(workspace)
		closeParams, _ := json.Marshal(map[string]string{"session_id": sessionID})
		closeCtx, cancel := context.WithTimeout(c.ctx, gateCompensateWait)
		_, _ = c.internalCall(closeCtx, "session/close", closeParams)
		cancel()
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "native session returned reserved av- id"))
		return
	}
	if err := g.bindings.Publish(sessionID, projectID, dir); err != nil {
		g.markHidden(sessionID)
		closeParams, _ := json.Marshal(map[string]string{"session_id": sessionID})
		closeCtx, cancel := context.WithTimeout(c.ctx, gateCompensateWait)
		_, _ = c.internalCall(closeCtx, "session/close", closeParams)
		cancel()
		hideErr := g.bindings.Hide(sessionID)
		if hideErr == nil {
			g.clearHidden(sessionID)
		}
		cleanupWorkspace(workspace)
		c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "publish session binding: %v", errors.Join(err, hideErr)))
		return
	}
	published = true
	c.publishHeldSessionResult(id, sessionID, env.Result)
}

func (g *sessionGate) handleList(c *proxyConn, id json.RawMessage, raw json.RawMessage) {
	done, rpcErr := g.begin()
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	defer done()
	params, rpcErr := decodeGateParams(raw)
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	limit, _, rpcErr := gateIntParam(params, "limit")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	if limit < 0 {
		c.gateError(id, rpcErrorf(codeInvalidParams, dataInvalidParams, "the limit must not be negative"))
		return
	}
	if limit == 0 {
		limit = gateListDefaultLimit
	}
	if limit > gateListMaxLimit {
		limit = gateListMaxLimit
	}
	before, _, rpcErr := gateStringParam(params, "before")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	liveOnly, _, rpcErr := gateBoolParam(params, "live_only")
	if rpcErr != nil {
		c.gateError(id, rpcErr)
		return
	}
	pageSize := max(limit, gateListDefaultLimit)
	if g.beforeListLock != nil {
		g.beforeListLock()
	}
	g.publication.RLock()
	pubLocked := true
	defer func() {
		if pubLocked {
			g.publication.RUnlock()
		}
	}()
	g.retryHidden()
	hidden := g.hiddenIDs()
	lookup := g.bindings.View()
	collected := make([]json.RawMessage, 0, limit)
	seenDirs := map[string]string{}
	var startDirsSeq uint64
	if g.sessionDirs != nil {
		startDirsSeq = g.sessionDirs.CurrentSeq()
	}
	exhausted := false
	currentBefore := before
	first := true
	for len(collected) <= limit {
		pageParams := maps.Clone(params)
		if err := setGateParam(pageParams, "limit", pageSize); err != nil {
			c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
			return
		}
		if currentBefore != "" {
			if err := setGateParam(pageParams, "before", currentBefore); err != nil {
				c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
				return
			}
		} else {
			delete(pageParams, "before")
		}
		encoded, err := json.Marshal(pageParams)
		if err != nil {
			c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
			return
		}
		var response []byte
		if first {
			first = false
			response, err = c.clientCall(c.ctx, id, "session/list", encoded)
		} else {
			response, err = c.internalCall(c.ctx, "session/list", encoded)
		}
		if err != nil {
			c.gateError(id, rpcErrorf(codeServerError, "service_unavailable", "%s", err))
			return
		}
		var env rpcEnvelope
		if err := json.Unmarshal(response, &env); err != nil {
			c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "upstream response is not JSON: %v", err))
			return
		}
		if len(env.Error) > 0 && !isJSONNull(env.Error) {
			c.gateErrorRaw(id, env.Error)
			return
		}
		page, err := decodeListPage(env.Result)
		if err != nil {
			c.gateError(id, rpcErrorf(codeInternalError, "internal_error", "%s", err))
			return
		}
		for _, row := range page.rows {
			rowID := rowSessionID(row)
			if strings.HasPrefix(rowID, "av-") || slices.Contains(hidden, rowID) {
				continue
			}
			if b, ok := lookup(rowID); ok && b.Deleted {
				continue
			}
			if sid, dir := rowSessionDir(row); sid != "" {
				seenDirs[sid] = dir
			}
			collected = append(collected, row)
			if len(collected) > limit {
				break
			}
		}
		if len(collected) > limit {
			break
		}
		if len(page.rows) == 0 || !page.hasMore {
			exhausted = true
			break
		}
		lastID := rowSessionID(page.rows[len(page.rows)-1])
		if lastID == "" {
			break
		}
		currentBefore = lastID
	}
	engineRows := g.engineListRows(limit, before, liveOnly, hidden, lookup)
	g.publication.RUnlock()
	pubLocked = false
	if g.sessionDirs != nil {
		if before == "" && !liveOnly && exhausted {
			g.sessionDirs.ReplaceObserved(seenDirs, startDirsSeq)
		} else {
			g.sessionDirs.MergeObserved(seenDirs)
		}
	}
	merged := make([]json.RawMessage, 0, len(collected)+len(engineRows))
	merged = append(merged, collected...)
	merged = append(merged, engineRows...)
	sort.SliceStable(merged, func(i, j int) bool {
		return rowSessionID(merged[i]) > rowSessionID(merged[j])
	})
	hasMore := len(merged) > limit
	if hasMore {
		merged = merged[:limit]
	}
	g.reads.observe(merged)
	c.gateRawResult(id, encodeListResult(merged, hasMore))
}

func (g *sessionGate) engineListRows(limit int, before string, liveOnly bool, hidden []string, lookup func(string) (store.Binding, bool)) []json.RawMessage {
	if g.engine == nil {
		return nil
	}
	rows := g.engine.ListRows()
	filtered := make([]harness.SessionRow, 0, len(rows))
	for _, row := range rows {
		if before != "" && row.SessionID >= before {
			continue
		}
		if liveOnly && !row.Live {
			continue
		}
		if slices.Contains(hidden, row.SessionID) {
			continue
		}
		if binding, ok := lookup(row.SessionID); ok && binding.Deleted {
			continue
		}
		filtered = append(filtered, row)
	}
	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].SessionID > filtered[j].SessionID })
	if len(filtered) > limit+1 {
		filtered = filtered[:limit+1]
	}
	out := make([]json.RawMessage, 0, len(filtered))
	for _, row := range filtered {
		data, err := json.Marshal(row)
		if err != nil {
			continue
		}
		out = append(out, data)
	}
	return out
}

type listPage struct {
	rows    []json.RawMessage
	hasMore bool
}

func decodeListPage(raw json.RawMessage) (listPage, error) {
	var fields struct {
		Sessions []json.RawMessage `json:"sessions"`
		HasMore  bool              `json:"has_more"`
	}
	if len(raw) == 0 || isJSONNull(raw) {
		return listPage{}, nil
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return listPage{}, err
	}
	return listPage{rows: fields.Sessions, hasMore: fields.HasMore}, nil
}

func rowSessionID(row json.RawMessage) string {
	var fields struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(row, &fields); err != nil {
		return ""
	}
	return fields.SessionID
}

func encodeListResult(rows []json.RawMessage, hasMore bool) json.RawMessage {
	var buf bytes.Buffer
	buf.WriteString(`{"sessions":[`)
	for i, row := range rows {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(row)
	}
	buf.WriteString(`],"has_more":`)
	if hasMore {
		buf.WriteString("true")
	} else {
		buf.WriteString("false")
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

func gateSessionID(result json.RawMessage) (string, bool) {
	var fields struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(result, &fields); err != nil || fields.SessionID == "" {
		return "", false
	}
	return fields.SessionID, true
}

func validSessionID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return false
	}
	return true
}

func cleanupWorkspace(workspace string) {
	if workspace != "" {
		_ = os.Remove(workspace)
	}
}

func decodeGateParams(raw json.RawMessage) (map[string]json.RawMessage, *rpcError) {
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	if isJSONNull(raw) {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the params are null")
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "%s", err)
	}
	if params == nil {
		return nil, rpcErrorf(codeInvalidParams, dataInvalidParams, "the params are null")
	}
	return params, nil
}

func gateStringParam(params map[string]json.RawMessage, name string) (string, bool, *rpcError) {
	raw, ok := params[name]
	if !ok {
		return "", false, nil
	}
	if isJSONNull(raw) {
		return "", true, rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q is null", name)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q must be a string", name)
	}
	return value, true, nil
}

func gateIntParam(params map[string]json.RawMessage, name string) (int, bool, *rpcError) {
	raw, ok := params[name]
	if !ok {
		return 0, false, nil
	}
	if isJSONNull(raw) {
		return 0, true, rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q is null", name)
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, true, rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q must be an integer", name)
	}
	return value, true, nil
}

func gateBoolParam(params map[string]json.RawMessage, name string) (bool, bool, *rpcError) {
	raw, ok := params[name]
	if !ok {
		return false, false, nil
	}
	if isJSONNull(raw) {
		return false, true, rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q is null", name)
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, true, rpcErrorf(codeInvalidParams, dataInvalidParams, "the field %q must be a boolean", name)
	}
	return value, true, nil
}

func setGateParam(params map[string]json.RawMessage, name string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	params[name] = encoded
	return nil
}

func (c *proxyConn) gateError(id json.RawMessage, rerr *rpcError) {
	if len(id) == 0 {
		return
	}
	_ = c.sendError(id, rerr)
}

func (c *proxyConn) gateErrorRaw(id json.RawMessage, rawError json.RawMessage) {
	if len(id) == 0 {
		return
	}
	line := make([]byte, 0, len(id)+len(rawError)+40)
	line = append(line, `{"jsonrpc":"2.0","id":`...)
	line = append(line, id...)
	line = append(line, `,"error":`...)
	line = append(line, rawError...)
	line = append(line, '}')
	_ = c.sendLine(line)
}

func (c *proxyConn) gateRawResult(id json.RawMessage, result json.RawMessage) error {
	if len(id) == 0 {
		return nil
	}
	if len(result) == 0 {
		result = json.RawMessage("null")
	}
	line := make([]byte, 0, len(id)+len(result)+40)
	line = append(line, `{"jsonrpc":"2.0","id":`...)
	line = append(line, id...)
	line = append(line, `,"result":`...)
	line = append(line, result...)
	line = append(line, '}')
	return c.sendLine(line)
}
