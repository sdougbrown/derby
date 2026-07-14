package api

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func stage7Git(t *testing.T, root string, args ...string) {
	t.Helper()
	command := exec.Command("/usr/bin/git", append([]string{"-C", root}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, output)
	}
}

func seedStage7Repository(t *testing.T) (string, projects.ProjectRecord) {
	t.Helper()
	stateRoot := seedCatalogState(t, seedOptions{})
	sourceRoot := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(sourceRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	stage7Git(t, sourceRoot, "init", "-q", "-b", "main")
	stage7Git(t, sourceRoot, "config", "user.name", "Derby API")
	stage7Git(t, sourceRoot, "config", "user.email", "derby@example.invalid")
	if err := os.Mkdir(filepath.Join(sourceRoot, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceRoot, "src", "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceRoot, "README.md"), []byte("# Demo\nsearch needle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage7Git(t, sourceRoot, "add", "src/main.go", "README.md")
	stage7Git(t, sourceRoot, "commit", "-q", "-m", "initial project")
	canonical, err := ledger.CanonicalRoot(sourceRoot)
	if err != nil {
		t.Fatal(err)
	}
	version := mustReadJSON[store.VersionStore](t, filepath.Join(stateRoot, "version.json"))
	record := projects.ProjectRecord{ProjectID: projectDemoApp, Name: "Demo App", RootPath: canonical, RootHash: ledger.RootHash(canonical), CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt}
	mustWriteJSON(t, filepath.Join(stateRoot, "projects.json"), store.ProjectCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Projects: []projects.ProjectRecord{record}})
	backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(stateRoot, "backends.json"))
	for index := range backends.Instances {
		if backends.Instances[index].ProjectID == record.ProjectID {
			backends.Instances[index].ProjectRootHash = record.RootHash
		}
	}
	mustWriteJSON(t, filepath.Join(stateRoot, "backends.json"), backends)
	projectLedger, _ := ledger.New(stateRoot, record.ProjectID, ledger.Options{Now: func() time.Time { parsed, _ := time.Parse(time.RFC3339, version.ActivatedAt); return parsed }})
	if err := projectLedger.Initialize(ledger.Status{ProjectID: record.ProjectID, State: "active", Priority: "medium", SourcePath: canonical, UpdatedAt: version.ActivatedAt}, record.RootHash); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	return stateRoot, record
}

func TestSourceReadListSearchRoutesAreAuthenticatedBoundedAndConfined(t *testing.T) {
	root, project := seedStage7Repository(t)
	if err := os.WriteFile(filepath.Join(project.RootPath, ".env.local"), []byte("SECRET=never"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(project.RootPath, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project.RootPath, "binary"), []byte{0xff, 0xfe}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project.RootPath, "many.txt"), []byte(strings.Repeat("needle\n", 300)), 0o600); err != nil {
		t.Fatal(err)
	}
	server, _ := newCatalogTestServer(t, root, nil)
	unauth := jsonRequest(t, server, false, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/entries", nil, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth=%d", unauth.Code)
	}
	list := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/entries", nil, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list=%d %s", list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), ".git") || strings.Contains(list.Body.String(), ".env") || strings.Contains(list.Body.String(), "escape") {
		t.Fatalf("unsafe list=%s", list.Body.String())
	}
	file := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/file?path=src/main.go", nil, nil)
	if file.Code != http.StatusOK || !strings.Contains(file.Body.String(), `"media_type":"text/plain; charset=utf-8"`) || !strings.Contains(file.Body.String(), `"truncated":false`) {
		t.Fatalf("file=%d %s", file.Code, file.Body.String())
	}
	for _, path := range []string{"../etc/passwd", ".git/config", "escape", ".env.local", "binary"} {
		response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/file?path="+path, nil, nil)
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), `"code":"path_not_allowed"`) {
			t.Fatalf("%s=%d %s", path, response.Code, response.Body.String())
		}
	}
	search := authedJSONRequest(t, server, http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/source/search", map[string]any{"mode": "literal", "query": "needle", "file_glob": "*.md"}, nil)
	if search.Code != http.StatusOK || !strings.Contains(search.Body.String(), `"path":"README.md"`) || strings.Contains(search.Body.String(), "SECRET") {
		t.Fatalf("search=%d %s", search.Code, search.Body.String())
	}
	limited := authedJSONRequest(t, server, http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/source/search", map[string]any{"mode": "regex", "query": "needle", "file_glob": "*.txt"}, nil)
	if limited.Code != http.StatusOK || strings.Count(limited.Body.String(), `"line":`) != 200 || !strings.Contains(limited.Body.String(), `"limit_hit":true`) {
		t.Fatalf("limited=%d %s", limited.Code, limited.Body.String())
	}
	invalid := authedJSONRequest(t, server, http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/source/search", map[string]any{"mode": "regex", "query": "["}, nil)
	if invalid.Code != http.StatusUnprocessableEntity || !strings.Contains(invalid.Body.String(), "invalid_search_pattern") {
		t.Fatalf("invalid=%d %s", invalid.Code, invalid.Body.String())
	}
	missing := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/missing/source/entries", nil, nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing=%d", missing.Code)
	}
	if response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/entries?page_token=bad", nil, nil); response.Code != http.StatusBadRequest {
		t.Fatalf("page=%d %s", response.Code, response.Body.String())
	}
	if response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/entries?path=.git", nil, nil); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("forbidden list=%d %s", response.Code, response.Body.String())
	}
	if response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/file", nil, nil); response.Code != http.StatusBadRequest {
		t.Fatalf("missing path=%d %s", response.Code, response.Body.String())
	}
	if response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/projects/"+project.ProjectID+"/source/search", map[string]any{"mode": "other", "query": "x"}, nil); response.Code != http.StatusBadRequest {
		t.Fatalf("bad search=%d %s", response.Code, response.Body.String())
	}
}

func TestSourceFileHonorsLowerConfiguredAndFrozenWireLimits(t *testing.T) {
	root, project := seedStage7Repository(t)
	if err := os.WriteFile(filepath.Join(project.RootPath, "large.txt"), []byte(strings.Repeat("x", 2048)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Default(filepath.Join(t.TempDir(), "home"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = root
	cfg.Limits.Source.MaxTextFileBytes = 1024
	server, _, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Shutdown(t.Context()) })
	response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/"+project.ProjectID+"/source/file?path=large.txt", nil, nil)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "content_too_large") {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
}

func TestReadOnlyGitRoutesReturnFrozenSanitizedShapes(t *testing.T) {
	root, project := seedStage7Repository(t)
	if err := os.WriteFile(filepath.Join(project.RootPath, "history.txt"), []byte("history\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage7Git(t, project.RootPath, "add", "history.txt")
	stage7Git(t, project.RootPath, "commit", "-q", "-m", "second project")
	if err := os.WriteFile(filepath.Join(project.RootPath, "README.md"), []byte("# Demo\nchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project.RootPath, "staged.txt"), []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage7Git(t, project.RootPath, "add", "staged.txt")
	if err := os.WriteFile(filepath.Join(project.RootPath, "untracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server, _ := newCatalogTestServer(t, root, nil)
	base := "/api/v1/projects/" + project.ProjectID + "/git"
	status := authedJSONRequest(t, server, http.MethodGet, base+"/status", nil, nil)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"branch":"main"`) || !strings.Contains(status.Body.String(), `"path":"staged.txt"`) || !strings.Contains(status.Body.String(), `"untracked":["untracked.txt"]`) {
		t.Fatalf("status=%d %s", status.Code, status.Body.String())
	}
	diff := authedJSONRequest(t, server, http.MethodGet, base+"/diff?scope=working&path=README.md", nil, nil)
	if diff.Code != http.StatusOK || !strings.Contains(diff.Body.String(), `"scope":"working"`) || !strings.Contains(diff.Body.String(), "+changed") {
		t.Fatalf("diff=%d %s", diff.Code, diff.Body.String())
	}
	staged := authedJSONRequest(t, server, http.MethodGet, base+"/diff?scope=staged", nil, nil)
	if staged.Code != http.StatusOK || !strings.Contains(staged.Body.String(), "staged.txt") {
		t.Fatalf("staged=%d %s", staged.Code, staged.Body.String())
	}
	branches := authedJSONRequest(t, server, http.MethodGet, base+"/branches", nil, nil)
	if branches.Code != http.StatusOK || !strings.Contains(branches.Body.String(), `"current":"main"`) || !strings.Contains(branches.Body.String(), `"is_head":true`) {
		t.Fatalf("branches=%d %s", branches.Code, branches.Body.String())
	}
	log := authedJSONRequest(t, server, http.MethodGet, base+"/log?page_size=1", nil, nil)
	if log.Code != http.StatusOK || !strings.Contains(log.Body.String(), `"subject":"second project"`) || !strings.Contains(log.Body.String(), `"next_page_token":"1"`) {
		t.Fatalf("log=%d %s", log.Code, log.Body.String())
	}
	var envelope map[string]any
	if err := json.Unmarshal(log.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	logNext := authedJSONRequest(t, server, http.MethodGet, base+"/log?page_size=1&page_token=1", nil, nil)
	if logNext.Code != http.StatusOK || !strings.Contains(logNext.Body.String(), `"subject":"initial project"`) {
		t.Fatalf("next=%d %s", logNext.Code, logNext.Body.String())
	}
	badScope := authedJSONRequest(t, server, http.MethodGet, base+"/diff?scope=other", nil, nil)
	if badScope.Code != http.StatusBadRequest {
		t.Fatalf("scope=%d", badScope.Code)
	}
	badPath := authedJSONRequest(t, server, http.MethodGet, base+"/diff?scope=working&path=.git/config", nil, nil)
	if badPath.Code != http.StatusUnprocessableEntity || !strings.Contains(badPath.Body.String(), "path_not_allowed") {
		t.Fatalf("path=%d %s", badPath.Code, badPath.Body.String())
	}
	if unauth := jsonRequest(t, server, false, http.MethodGet, base+"/status", nil, nil); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth=%d", unauth.Code)
	}
	if response := authedJSONRequest(t, server, http.MethodGet, base+"/log?page_token=bad", nil, nil); response.Code != http.StatusBadRequest {
		t.Fatalf("log page=%d %s", response.Code, response.Body.String())
	}
	for _, suffix := range []string{"/status", "/diff?scope=working", "/branches", "/log"} {
		response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/projects/missing/git"+suffix, nil, nil)
		if response.Code != http.StatusNotFound {
			t.Fatalf("missing %s=%d %s", suffix, response.Code, response.Body.String())
		}
	}

}

func TestGitRouteUnavailableMappingsStayFrozen(t *testing.T) {
	root, project := seedStage7Repository(t)
	if err := os.Rename(filepath.Join(project.RootPath, ".git"), filepath.Join(project.RootPath, "git-disabled")); err != nil {
		t.Fatal(err)
	}
	server, _ := newCatalogTestServer(t, root, nil)
	base := "/api/v1/projects/" + project.ProjectID + "/git"
	if response := authedJSONRequest(t, server, http.MethodGet, base+"/status", nil, nil); response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "capability_unavailable") {
		t.Fatalf("status=%d %s", response.Code, response.Body.String())
	}
	if response := authedJSONRequest(t, server, http.MethodGet, base+"/branches", nil, nil); response.Code != http.StatusNotFound {
		t.Fatalf("branches=%d %s", response.Code, response.Body.String())
	}
}
