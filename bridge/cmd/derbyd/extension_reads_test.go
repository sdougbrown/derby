package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/api"
	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/projectlock"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

const fixtureTime = "2026-12-13T17:00:00Z"

const projectReadID = "derby"

type readFixtureFrame struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
	Result json.RawMessage
	Error  *rpcError
}

func TestCatalogReadFixtures(t *testing.T) {
	root, head := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root)
	ext := derbyExtension{catalog: catalog}
	for _, label := range []string{"valid", "invalid"} {
		file, err := os.Open(filepath.Join("..", "..", "..", "contracts", "derby", "fixtures", label+".ndjson"))
		mustReadFixture(t, err)
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			raw := bytes.Clone(scanner.Bytes())
			var request readFixtureFrame
			mustReadFixture(t, json.Unmarshal(raw, &request))
			if request.Method == "" || len(request.ID) == 0 {
				continue
			}
			if !scanner.Scan() {
				t.Fatal("missing fixture response")
			}
			var want readFixtureFrame
			mustReadFixture(t, json.Unmarshal(scanner.Bytes(), &want))
			if request.Method == "derby/projects.register" {
				continue
			}
			if !strings.HasPrefix(request.Method, "derby/projects.") && !strings.HasPrefix(request.Method, "derby/git.") && (!strings.HasPrefix(request.Method, "derby/source.") || request.Method == "derby/source.patch") {
				continue
			}
			if request.Method == "derby/git.create_worktree" || request.Method == "derby/git.remove_worktree" {
				continue
			}
			if !slices.Contains(ext.Methods(), request.Method) {
				t.Fatalf("fixture method %s is not registered", request.Method)
			}
			name := strings.Trim(string(request.ID), `"`)
			// Decoder fixtures cover malformed and compatibility-only replies.
			if strings.HasSuffix(name, "/invalid_reply") || strings.HasSuffix(name, "/decoder_only") {
				continue
			}
			t.Run(label+"/"+name, func(t *testing.T) {
				prepareReadExchange(t, cfg, catalog, root, name)
				if name == "protocol/not_initialized" {
					up := newFakeUpstream()
					proxy := newProxy(up, derbyExtension{catalog: catalog}, "test-version")
					ws, _ := startTestProxy(t, proxy)
					conn := awaitFakeConn(t, up)
					writeWSFrame(t, ws, string(raw))
					got := decodeTestFrame(t, readWSFrame(t, ws))
					if !bytes.Equal(got.ID, request.ID) {
						t.Fatalf("reply id = %s, want %s", got.ID, request.ID)
					}
					assertReadError(t, got.Error, want.Error)
					if writes := conn.written(); len(writes) != 0 {
						t.Fatalf("uninitialized local method reached upstream: %q", writes)
					}
					return
				}
				got, rpcErr := ext.Dispatch(request.Method, request.Params, nil)
				assertReadError(t, rpcErr, want.Error)
				if want.Error == nil {
					encoded, err := json.Marshal(got)
					mustReadFixture(t, err)
					rootJSON, _ := json.Marshal(root)
					encoded = bytes.ReplaceAll(encoded, rootJSON, []byte(`"~/Code/derby"`))
					encoded = bytes.ReplaceAll(encoded, []byte(`"`+head+`"`), []byte(`"`+strings.Repeat("a", 40)+`"`))
					assertReadJSON(t, encoded, want.Result)
				}
			})
		}
		mustReadFixture(t, scanner.Err())
		mustReadFixture(t, file.Close())
	}
	if _, err := os.Lstat(filepath.Join(cfg.Roots.StateRoot, "git-hooks")); !os.IsNotExist(err) {
		t.Fatalf("read created Git runtime state: %v", err)
	}
}

func prepareReadExchange(t *testing.T, cfg config.Config, catalog *api.CatalogService, root, name string) {
	t.Helper()
	if strings.HasSuffix(name, "/service_unavailable") {
		path := filepath.Join(cfg.Roots.StateRoot, "version.json")
		swapReadFixture(t, path, path+".bak")
	}
	switch {
	case name == "0":
		second := filepath.Join(filepath.Dir(root), "second")
		mustReadFixture(t, os.Mkdir(second, 0o700))
		_, err := catalog.RegisterProject("second", second, "Second")
		mustReadFixture(t, err)
		t.Cleanup(func() { _, err := catalog.RemoveRegisteredProject("second"); mustReadFixture(t, err) })
	case strings.HasSuffix(name, "/content_too_large"):
		writeReadFixture(t, root, "README.md", strings.Repeat("x", cfg.Limits.Source.MaxTextFileBytes+1))
		t.Cleanup(func() { writeReadFixture(t, root, "README.md", "Original") })
	case strings.HasSuffix(name, "/capability_unavailable"):
		swapReadFixture(t, filepath.Join(root, ".git"), filepath.Join(filepath.Dir(root), "git-metadata"))
	case name == "git.status/unused_filter":
		gitReadFixture(t, root, "config", "filter.fixture.clean", "false")
		t.Cleanup(func() { gitReadFixture(t, root, "config", "--remove-section", "filter.fixture") })
	case name == "git.status" || name == "git.diff":
		mustReadFixture(t, os.WriteFile(filepath.Join(root, "README.md"), []byte("Updated\n"), 0o600))
		gitReadFixture(t, root, "add", "--", "README.md")
		writeReadFixture(t, root, "notes.txt", "untracked")
		t.Cleanup(func() {
			mustReadFixture(t, os.Remove(filepath.Join(root, "notes.txt")))
			writeReadFixture(t, root, "README.md", "Original")
			gitReadFixture(t, root, "add", "--", "README.md")
		})
	}
}

func TestCatalogReadProjectPaging(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	cfg := readFixtureConfig(t, root)
	catalog := seedReadCatalog(t, cfg, root)
	ext := derbyExtension{catalog: catalog}
	second := filepath.Join(filepath.Dir(root), "second")
	mustReadFixture(t, os.Mkdir(second, 0o700))
	_, err := catalog.RegisterProject("second", second, "Second")
	mustReadFixture(t, err)
	automationsPath := filepath.Join(cfg.Roots.StateRoot, "automations.json")
	automations, err := store.ReadJSON[store.AutomationCatalog](automationsPath)
	mustReadFixture(t, err)
	for _, row := range []struct{ project, suffix string }{
		{"second", "aaaaaaaaaaaaaaaa"},
		{projectReadID, "bbbbbbbbbbbbbbbb"},
		{"second", "cccccccccccccccc"},
		{projectReadID, "dddddddddddddddd"},
		{"second", "eeeeeeeeeeeeeeee"},
	} {
		_, err := catalog.PutTask(api.TaskInput{SchemaVersion: api.TaskInputSchema, TaskID: "task_" + row.suffix, ProjectID: row.project, Title: "Review", State: projects.TaskStateInProgress, Priority: projects.TaskPriorityMedium, CreatedAt: fixtureTime, UpdatedAt: fixtureTime})
		mustReadFixture(t, err)
		automations.Automations = append(automations.Automations, projects.AutomationRecord{AutomationID: "auto_" + row.suffix, ProjectID: row.project, Name: "Review", Mode: projects.AutomationModePaused, CreatedAt: fixtureTime, UpdatedAt: fixtureTime})
	}
	mustReadFixture(t, store.WriteJSONAtomic(automationsPath, automations))

	for _, tc := range []struct{ method, prefix string }{{"list_tasks", "task_"}, {"list_automations", "auto_"}} {
		t.Run(tc.method, func(t *testing.T) {
			token := ""
			want := []string{"abcdefghijklmnop", "bbbbbbbbbbbbbbbb", "dddddddddddddddd"}
			for i, suffix := range want {
				params, err := json.Marshal(struct {
					ProjectID string `json:"project_id"`
					PageSize  int    `json:"page_size"`
					PageToken string `json:"page_token,omitempty"`
				}{projectReadID, 1, token})
				mustReadFixture(t, err)
				got, rpcErr := ext.Dispatch("derby/projects."+tc.method, params, nil)
				if rpcErr != nil {
					t.Fatal(rpcErr)
				}
				encoded, err := json.Marshal(got)
				mustReadFixture(t, err)
				var page struct {
					Items []struct{ ID string }
					Page  struct {
						Next string `json:"next_page_token"`
					}
				}
				mustReadFixture(t, json.Unmarshal(encoded, &page))
				if len(page.Items) != 1 || page.Items[0].ID != tc.prefix+suffix {
					t.Fatalf("page %d: got %s, want %s%s", i+1, encoded, tc.prefix, suffix)
				}
				token = page.Page.Next
				if (token == "") != (i == len(want)-1) {
					t.Fatalf("page %d: unexpected continuation token %q", i+1, token)
				}
			}
		})
	}
}

func TestCatalogReadsWithUnusedGitFilter(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	ext := derbyExtension{catalog: seedReadCatalog(t, readFixtureConfig(t, root), root)}
	writeReadFixture(t, root, "README.md", "Working change\n")
	for _, tc := range []struct{ method, params string }{
		{"git.status", `{"project_id":"derby"}`},
		{"git.diff", `{"project_id":"derby","scope":"working"}`},
		{"projects.get", `{"project_id":"derby"}`},
	} {
		t.Run(tc.method, func(t *testing.T) {
			call := func() []byte {
				t.Helper()
				got, rpcErr := ext.Dispatch("derby/"+tc.method, json.RawMessage(tc.params), nil)
				if rpcErr != nil {
					t.Fatal(rpcErr)
				}
				data, err := json.Marshal(got)
				mustReadFixture(t, err)
				return data
			}
			want := call()
			gitReadFixture(t, root, "config", "filter.unused.clean", "false")
			t.Cleanup(func() { gitReadFixture(t, root, "config", "--remove-section", "filter.unused") })
			assertReadJSON(t, call(), want)
		})
	}
}

func TestCatalogSourceConfinesReads(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	ext := derbyExtension{catalog: seedReadCatalog(t, readFixtureConfig(t, root), root)}
	outside := filepath.Join(filepath.Dir(root), "secret.txt")
	writeReadFixture(t, filepath.Dir(root), "secret.txt", "secret-marker")
	mustReadFixture(t, os.Symlink(outside, filepath.Join(root, "link.txt")))
	for _, path := range []string{"../secret.txt", outside, "link.txt"} {
		for _, method := range []string{"list", "read", "search"} {
			params := map[string]string{"project_id": "derby", "path": path}
			if method == "search" {
				params["mode"], params["query"] = "literal", "secret-marker"
			}
			raw, _ := json.Marshal(params)
			got, err := ext.Dispatch("derby/source."+method, raw, nil)
			if got != nil || err == nil || rpcDataCode(err.Data) != "path_not_allowed" {
				t.Errorf("%s %q: %v, %v", method, path, got, err)
			}
		}
	}
	got, err := ext.Dispatch("derby/source.read", json.RawMessage(`{"project_id":"unknown","path":"README.md"}`), nil)
	if got != nil || err == nil || rpcDataCode(err.Data) != "not_found" {
		t.Fatalf("unregistered project read: %v, %v", got, err)
	}
	got, err = ext.Dispatch("derby/source.search", json.RawMessage(`{"project_id":"derby","mode":"literal","query":"secret-marker"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, marshalErr := json.Marshal(got)
	mustReadFixture(t, marshalErr)
	assertReadJSON(t, encoded, []byte(`{"matches":[],"timed_out":false,"limit_hit":false}`))
}

func TestCatalogGitLogCancelsWhileProjectIsLocked(t *testing.T) {
	root, _ := readFixtureCheckout(t)
	catalog := seedReadCatalog(t, readFixtureConfig(t, root), root)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	holding, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		_ = projectlock.With(root, func() error {
			close(holding)
			<-release
			return nil
		})
	}()
	defer func() { close(release); <-exited }()
	select {
	case <-holding:
	case <-ctx.Done():
		t.Fatal("project lock was never acquired")
	}
	request, stop := context.WithCancel(ctx)
	defer stop()
	started := make(chan struct{}, 1)
	done := make(chan *api.APIError, 1)
	go func() {
		_, err := catalog.GitLog(logWaitContext{request, started}, projectReadID, "", catalog.PublishedPage(nil, ""))
		done <- err
	}()
	select {
	case <-started:
		stop()
	case <-ctx.Done():
		t.Fatal("log never waited for the lock")
	}
	select {
	case err := <-done:
		if err == nil || err.Code != "not_found" {
			t.Fatalf("cancelled log returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("log did not finish while the project remained locked")
	}
}

type logWaitContext struct {
	context.Context
	started chan struct{}
}

func (c logWaitContext) Done() <-chan struct{} {
	select {
	case c.started <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func readFixtureCheckout(t *testing.T) (string, string) {
	t.Helper()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	mustReadFixture(t, err)
	root := filepath.Join(workspace, "checkout")
	mustReadFixture(t, os.Mkdir(root, 0o700))
	gitReadFixture(t, root, "init", "--initial-branch=main", "--object-format=sha1")
	gitReadFixture(t, root, "config", "core.abbrev", "7")
	writeReadFixture(t, root, "README.md", "Original")
	gitReadFixture(t, root, "add", "--", "README.md")
	gitReadFixture(t, root, "-c", "user.name=Owner", "-c", "user.email=owner@example.test", "-c", "commit.gpgsign=false", "commit", "-m", "Write specs")
	return root, gitReadFixture(t, root, "rev-parse", "HEAD")
}

func readFixtureConfig(t *testing.T, root string) config.Config {
	t.Helper()
	cfg, err := config.Default(t.TempDir())
	mustReadFixture(t, err)
	cfg.Roots.StateRoot, cfg.Roots.WorkspaceRoot = privateTestRoot(t), filepath.Dir(root)
	cfg.Limits.HTTP.MaxJSONBodyBytes = 1024
	cfg.Limits.Source.MaxTextFileBytes = 1024
	return cfg
}

func seedReadCatalog(t *testing.T, cfg config.Config, root string) *api.CatalogService {
	t.Helper()
	mustReadFixture(t, store.PrepareV2Root(cfg.Roots.StateRoot))
	catalog, err := api.NewCatalogService(api.CatalogOptions{Config: cfg, Now: func() time.Time { return readFixtureTime(t) }})
	mustReadFixture(t, err)
	_, err = catalog.RegisterProject(projectReadID, root, "Derby")
	mustReadFixture(t, err)
	focus := "Write specs"
	_, err = catalog.SetProjectStatus(projectReadID, api.ProjectStatusInput{SchemaVersion: api.ProjectStatusInputSchema, State: "active", Priority: "high", Focus: &focus, NextActions: []string{"Review"}, UpdatedAt: fixtureTime})
	mustReadFixture(t, err)
	projectLedger, err := ledger.New(cfg.Roots.StateRoot, projectReadID)
	mustReadFixture(t, err)
	mustReadFixture(t, projectLedger.Append(ledger.Entry{ProjectID: projectReadID, OccurredAt: fixtureTime, Objective: focus}))
	_, err = catalog.PutTask(api.TaskInput{SchemaVersion: api.TaskInputSchema, TaskID: "task_abcdefghijklmnop", ProjectID: projectReadID, Title: "Review", State: projects.TaskStateInProgress, Priority: projects.TaskPriorityMedium, CreatedAt: fixtureTime, UpdatedAt: fixtureTime})
	mustReadFixture(t, err)
	version, err := store.ReadJSON[store.VersionStore](filepath.Join(cfg.Roots.StateRoot, "version.json"))
	mustReadFixture(t, err)
	mustReadFixture(t, store.WriteJSONAtomic(filepath.Join(cfg.Roots.StateRoot, "automations.json"), store.AutomationCatalog{
		StoreHeader: domain.StoreHeader{SchemaVersion: store.AutomationsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: fixtureTime},
		Automations: []projects.AutomationRecord{{AutomationID: "auto_abcdefghijklmnop", ProjectID: projectReadID, Name: "Review", Mode: projects.AutomationModePaused, CreatedAt: fixtureTime, UpdatedAt: fixtureTime}},
	}))
	return catalog
}

func readFixtureTime(t *testing.T) time.Time {
	t.Helper()
	when, err := time.Parse(time.RFC3339, fixtureTime)
	mustReadFixture(t, err)
	return when
}

func gitReadFixture(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_DATE="+fixtureTime, "GIT_COMMITTER_DATE="+fixtureTime)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func swapReadFixture(t *testing.T, from, to string) {
	t.Helper()
	mustReadFixture(t, os.Rename(from, to))
	t.Cleanup(func() { mustReadFixture(t, os.Rename(to, from)) })
}

func writeReadFixture(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, name)
	mustReadFixture(t, os.WriteFile(path, []byte(body), 0o600))
	mtime := readFixtureTime(t)
	mustReadFixture(t, os.Chtimes(path, mtime, mtime))
}

func assertReadJSON(t *testing.T, got, want []byte) {
	t.Helper()
	var a, b any
	mustReadFixture(t, json.Unmarshal(got, &a))
	mustReadFixture(t, json.Unmarshal(want, &b))
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func assertReadError(t *testing.T, got, want *rpcError) {
	t.Helper()
	if got == nil && want == nil {
		return
	}
	// Error identifiers are contractual; messages are for people.
	if got == nil || want == nil || got.Code != want.Code || rpcDataCode(got.Data) != rpcDataCode(want.Data) {
		t.Fatalf("got error %+v; want %+v", got, want)
	}
}

func rpcDataCode(data json.RawMessage) string {
	var parsed struct {
		Code string `json:"code"`
	}
	if len(data) == 0 || json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	return parsed.Code
}

func rpcDataDetail(data json.RawMessage) string {
	var parsed struct {
		Detail string `json:"detail"`
	}
	if len(data) == 0 || json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	return parsed.Detail
}

func mustReadFixture(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
