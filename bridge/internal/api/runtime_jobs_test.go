package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sdougbrown/derby/bridge/internal/config"
	"github.com/sdougbrown/derby/bridge/internal/domain"
	"github.com/sdougbrown/derby/bridge/internal/events"
	"github.com/sdougbrown/derby/bridge/internal/jobs"
	"github.com/sdougbrown/derby/bridge/internal/ledger"
	"github.com/sdougbrown/derby/bridge/internal/lifecycle"
	"github.com/sdougbrown/derby/bridge/internal/projects"
	derbyruntime "github.com/sdougbrown/derby/bridge/internal/runtime"
	"github.com/sdougbrown/derby/bridge/internal/store"
)

func TestDurableRuntimePersistsBeforeLaunchProjectsEventsAndCompletes(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, service := newRuntimeCatalogServer(t, root, fake, 2)
	type persistedObservation struct {
		state          jobs.State
		ownershipFound bool
	}
	persisted := make(chan persistedObservation, 1)
	fake.AfterPersist = func(request derbyruntime.LaunchRequest) {
		job, _ := service.runtimeJob(request.JobID)
		_, err := os.Stat(filepath.Join(root, "events", request.JobID+".ownership.json"))
		persisted <- persistedObservation{state: job.State, ownershipFound: err == nil}
	}
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-runtime-conversation-0001")
	jobID := createJobForTest(t, server, conversation, "idem-runtime-job-000000001")
	run := waitFakeRun(t, fake, jobID)
	observation := <-persisted
	if observation.state != jobs.StateQueued || !observation.ownershipFound {
		t.Fatalf("job advanced before durable ownership: %#v", observation)
	}
	if _, err := os.Stat(filepath.Join(root, "events", jobID+".ownership.json")); err != nil {
		t.Fatalf("ownership was not persisted before launch returned: %v", err)
	}
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventSessionStarted, SessionID: "pi-session-actual"}); err != nil {
		t.Fatal(err)
	}
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "hello from runtime"}); err != nil {
		t.Fatal(err)
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn, SessionID: "pi-session-actual", StopReason: "end_turn"})
	waitJobState(t, server, jobID, jobs.StateCompleted)
	if _, err := os.Stat(filepath.Join(root, "events", jobID+".ownership.json")); !os.IsNotExist(err) {
		t.Fatalf("reaped runtime ownership was not removed: %v", err)
	}
	messages := authedJSONRequest(t, server, http.MethodGet, "/api/v1/conversations/"+conversation+"/messages", nil, nil)
	if messages.Code != http.StatusOK || !strings.Contains(messages.Body.String(), "hello from runtime") {
		t.Fatalf("messages status=%d body=%s", messages.Code, messages.Body.String())
	}
	journal, err := store.ReadNDJSON[events.Envelope](filepath.Join(root, "events", jobID+".ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(journal.Records) < 4 {
		t.Fatalf("journal records=%d", len(journal.Records))
	}
	for _, event := range journal.Records {
		if err := event.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	segments, err := os.ReadFile(filepath.Join(root, "events", "runtime-segments.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(segments), "pi-session-actual") {
		t.Fatalf("segment store=%s", segments)
	}
}

func TestPersistOwnershipRefusesExistingSymlink(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	_, service := newRuntimeCatalogServer(t, root, fake, 1)
	jobID := "job_abcdef1234567890"
	nonce := "nonce_0123456789abcdef0123456789abcdef"
	path := service.ownershipPath(jobID)
	if err := os.Symlink(filepath.Join(t.TempDir(), "target.json"), path); err != nil {
		t.Fatal(err)
	}
	ownership := derbyruntime.ProcessOwnership{SchemaVersion: derbyruntime.OwnershipSchemaVersion, JobID: jobID, ConversationID: "conv_abcdef1234567890", BackendKind: "pi", RunNonce: nonce, PID: 12345, PGID: 12345, Executable: "/test/bin/avenor", ExecutableSHA256: strings.Repeat("a", 64), CommandSHA256: strings.Repeat("b", 64), StartedAt: "2026-07-12T12:00:00Z", ControlSocket: filepath.Join(root, strings.TrimPrefix(nonce, "nonce_")+".sock"), SupervisorRunID: "0123456789abcdef", HandshakeAt: "2026-07-12T12:00:01Z"}
	if err := service.persistOwnership(ownership); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected existing ownership refusal, got %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("ownership symlink was followed or replaced: %v %v", info, err)
	}
}

func TestRuntimePerConversationFIFOAndGlobalConcurrency(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 2)
	firstConversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-fifo-conversation-00001")
	secondConversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-fifo-conversation-00002")
	first := createJobForTest(t, server, firstConversation, "idem-fifo-job-00000000001")
	waitFakeRun(t, fake, first)
	second := createJobForTest(t, server, firstConversation, "idem-fifo-job-00000000002")
	third := createJobForTest(t, server, secondConversation, "idem-fifo-job-00000000003")
	waitFakeRun(t, fake, third)
	if _, ok := fake.Run(second); ok {
		t.Fatal("second same-conversation job launched concurrently")
	}
	fakeRun, _ := fake.Run(first)
	fakeRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, first, jobs.StateCompleted)
	secondRun := waitFakeRun(t, fake, second)
	secondRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	thirdRun, _ := fake.Run(third)
	thirdRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, second, jobs.StateCompleted)
	waitJobState(t, server, third, jobs.StateCompleted)
}

func TestRuntimeCancellationCoversQueuedAndWorkingAndIsIdempotent(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-cancel-conversation-01")
	active := createJobForTest(t, server, conversation, "idem-cancel-job-active-0001")
	activeRun := waitFakeRun(t, fake, active)
	queued := createJobForTest(t, server, conversation, "idem-cancel-job-queued-0001")
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+queued+"/cancel", nil, map[string]string{"Idempotency-Key": "idem-cancel-queued-000001"})
	if response.Code != http.StatusAccepted {
		t.Fatalf("queued cancel=%d %s", response.Code, response.Body.String())
	}
	waitJobState(t, server, queued, jobs.StateCancelled)
	if _, ok := fake.Run(queued); ok {
		t.Fatal("cancelled queued job launched")
	}
	response = authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+active+"/cancel", nil, map[string]string{"Idempotency-Key": "idem-cancel-active-000001"})
	if response.Code != http.StatusAccepted {
		t.Fatalf("active cancel=%d %s", response.Code, response.Body.String())
	}
	waitJobState(t, server, active, jobs.StateCancelled)
	if !activeRun.Cancelled() {
		t.Fatal("active runtime was not cancelled")
	}
	replay := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+active+"/cancel", nil, map[string]string{"Idempotency-Key": "idem-cancel-active-000001"})
	if replay.Code != http.StatusAccepted || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
}

func TestStartupReconcilesWorkingWithoutPromptReplayAndSchedulesSafeQueued(t *testing.T) {
	root := seedCatalogState(t, seedOptions{fixtures: true})
	catalog := mustReadJSON[store.WorkCatalog](t, filepath.Join(root, "work.json"))
	if len(catalog.Jobs) < 2 {
		t.Fatal("fixture needs jobs")
	}
	working := catalog.Jobs[0]
	working.State = jobs.StateWorking
	catalog.Jobs[0] = working
	queued := catalog.Jobs[1]
	queued.State = jobs.StateQueued
	queued.ResolvedRunConfig = working.ResolvedRunConfig
	catalog.Jobs[1] = queued
	mustWriteJSON(t, filepath.Join(root, "work.json"), catalog)
	version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
	prompt := "safe queued prompt"
	mustWriteJSON(t, filepath.Join(root, "messages.json"), messageCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: messagesSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Messages: []messageRecord{{MessageID: "msg_20260712aa01bb02", ConversationID: queued.ConversationID, JobID: &queued.JobID, Role: messageRoleUser, CreatedAt: queued.CreatedAt, Text: &prompt}}})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 2)
	waitJobState(t, server, working.JobID, jobs.StateRecovered)
	if _, ok := fake.Run(working.JobID); ok {
		t.Fatal("interrupted working prompt was replayed")
	}
	waitFakeRun(t, fake, queued.JobID)
}

func TestStartupDoesNotReplayQueuedJobAfterOwnershipWasPersisted(t *testing.T) {
	root := seedCatalogState(t, seedOptions{fixtures: true})
	catalog := mustReadJSON[store.WorkCatalog](t, filepath.Join(root, "work.json"))
	job := catalog.Jobs[0]
	job.State = jobs.StateQueued
	catalog.Jobs = []jobs.Record{job}
	mustWriteJSON(t, filepath.Join(root, "work.json"), catalog)
	nonce := "nonce_0123456789abcdef0123456789abcdef"
	ownership := derbyruntime.ProcessOwnership{SchemaVersion: derbyruntime.OwnershipSchemaVersion, JobID: job.JobID, ConversationID: job.ConversationID, BackendKind: job.ResolvedRunConfig.BackendKind, RunNonce: nonce, PID: 999999, PGID: 999999, Executable: "/test/bin/avenor", ExecutableSHA256: strings.Repeat("a", 64), CommandSHA256: strings.Repeat("b", 64), StartedAt: "2026-07-12T12:00:00Z", ControlSocket: filepath.Join(root, strings.TrimPrefix(nonce, "nonce_")+".sock"), SupervisorRunID: "0123456789abcdef", HandshakeAt: "2026-07-12T12:00:01Z"}
	mustWriteJSON(t, filepath.Join(root, "events", job.JobID+".ownership.json"), ownership)
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	waitJobState(t, server, job.JobID, jobs.StateRecovered)
	if len(fake.Attempts()) != 0 {
		t.Fatalf("persisted launch intent was replayed: %#v", fake.Attempts())
	}
	if _, err := os.Stat(filepath.Join(root, "events", job.JobID+".ownership.json")); !os.IsNotExist(err) {
		t.Fatalf("gone recovered ownership was not removed: %v", err)
	}
	journal, err := store.ReadNDJSON[events.Envelope](filepath.Join(root, "events", job.JobID+".ndjson"))
	if err != nil || len(journal.Records) != 2 || journal.Records[0].Type != events.EventTypeJobState || journal.Records[1].Type != events.EventTypeJobSnapshot {
		t.Fatalf("recovered journal=%#v err=%v", journal, err)
	}
	var recovered events.JobSnapshotPayload
	if err := json.Unmarshal(journal.Records[1].Payload, &recovered); err != nil || recovered.Job.State != jobs.StateRecovered {
		t.Fatalf("recovered snapshot=%#v err=%v", recovered, err)
	}
}

func TestOpenCodeSessionReusesVerifiedProjectInstance(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	version := mustReadJSON[store.VersionStore](t, filepath.Join(root, "version.json"))
	projectRoot, err := ledger.CanonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootHash := ledger.RootHash(projectRoot)
	mustWriteJSON(t, filepath.Join(root, "projects.json"), store.ProjectCatalog{StoreHeader: domain.StoreHeader{SchemaVersion: store.ProjectsSchema, DeploymentID: version.DeploymentID, ActivationEpoch: version.ActivationEpoch, UpdatedAt: version.ActivatedAt}, Projects: []projects.ProjectRecord{{ProjectID: "demo-app", Name: "Demo", RootPath: projectRoot, RootHash: rootHash, CreatedAt: version.ActivatedAt, UpdatedAt: version.ActivatedAt}}})
	backends := mustReadJSON[store.BackendCatalog](t, filepath.Join(root, "backends.json"))
	backends.Instances[0].ProjectRootHash = rootHash
	mustWriteJSON(t, filepath.Join(root, "backends.json"), backends)
	projectLedger, _ := ledger.New(root, "demo-app")
	if err := projectLedger.Initialize(ledger.Status{ProjectID: "demo-app", State: "active", Priority: "medium", SourcePath: projectRoot, UpdatedAt: version.ActivatedAt}, rootHash); err != nil {
		t.Fatal(err)
	}
	fake := derbyruntime.NewFakeRuntime()
	instances := &fakeManagedInstances{record: lifecycle.InstanceRecord{InstanceID: "bki_20260712aa01bb01", ProjectID: "demo-app", ProjectRoot: projectRoot, ProjectRootHash: rootHash, ServerURL: "http://127.0.0.1:47831"}}
	server, _ := newRuntimeCatalogServerWithInstances(t, root, fake, instances, 1)
	projectID := "demo-app"
	conversation := createConversationForTest(t, server, "preset_20260712aa01c003", &projectID, "idem-http-conversation-0001")
	first := createJobForTest(t, server, conversation, "idem-http-job-0000000001")
	firstRun := waitFakeRun(t, fake, first)
	if firstRun.Request().WorkingDirectory != "" || firstRun.Request().ServerURL != instances.record.ServerURL {
		t.Fatalf("first request = %#v", firstRun.Request())
	}
	_ = firstRun.Emit(derbyruntime.Event{Kind: derbyruntime.EventSessionStarted, SessionID: "opencode-session-actual"})
	firstRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, first, jobs.StateCompleted)
	second := createJobForTest(t, server, conversation, "idem-http-job-0000000002")
	secondRun := waitFakeRun(t, fake, second)
	if secondRun.Request().ResumeSessionID != "opencode-session-actual" || secondRun.Request().ServerURL != instances.record.ServerURL || !strings.Contains(secondRun.Request().Prompt, projectContextPrefix) || !strings.Contains(secondRun.Request().Prompt, "test prompt") {
		t.Fatalf("resume request = %#v", secondRun.Request())
	}
	secondRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, second, jobs.StateCompleted)
	instances.mu.Lock()
	instances.record.PID = 99
	instances.record.StartedAt = "2026-07-12T12:00:00Z"
	instances.record.CommandSHA256 = strings.Repeat("c", 64)
	instances.mu.Unlock()
	third := createJobForTest(t, server, conversation, "idem-http-job-0000000003")
	thirdRun := waitFakeRun(t, fake, third)
	if thirdRun.Request().ResumeSessionID != "" || !strings.Contains(thirdRun.Request().Prompt, "test prompt") {
		t.Fatalf("new generation request = %#v", thirdRun.Request())
	}
	thirdRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, third, jobs.StateCompleted)
	instances.mu.Lock()
	calls := append([]lifecycle.ProjectBinding(nil), instances.calls...)
	instances.mu.Unlock()
	if len(calls) != 3 || calls[0].ProjectID != "demo-app" || calls[0].RootHash != rootHash {
		t.Fatalf("bindings = %#v", calls)
	}
}

func TestRuntimePromptExcludesInternalStatusMessages(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-prompt-status-conversation")
	first := createJobForTest(t, server, conversation, "idem-prompt-status-job-0001")
	firstRun := waitFakeRun(t, fake, first)
	firstRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "test_failure"})
	waitJobState(t, server, first, jobs.StateFailed)

	second := createJobForTest(t, server, conversation, "idem-prompt-status-job-0002")
	secondRun := waitFakeRun(t, fake, second)
	prompt := secondRun.Request().Prompt
	if strings.Contains(prompt, "runtime stopped: test_failure") || strings.Contains(prompt, "**status:**") {
		t.Fatalf("runtime prompt leaked an internal status message: %q", prompt)
	}
	if !strings.Contains(prompt, "**user:** test prompt") {
		t.Fatalf("runtime prompt omitted authoritative user context: %q", prompt)
	}
	secondRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, second, jobs.StateCompleted)
}

func TestRuntimeRetryPreservesConfigAndDispatches(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-retry-conversation-001")
	first := createJobForTest(t, server, conversation, "idem-retry-first-job-00001")
	firstRun := waitFakeRun(t, fake, first)
	firstConfig := firstRun.Request().ResolvedConfig
	firstRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishFailed, FailureCode: "test_failure"})
	waitJobState(t, server, first, jobs.StateFailed)
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/jobs/"+first+"/retry", nil, map[string]string{"Idempotency-Key": "idem-retry-dispatch-00001"})
	if response.Code != http.StatusAccepted {
		t.Fatalf("retry=%d %s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			ID      string  `json:"id"`
			RetryOf *string `json:"retry_of"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	retryRun := waitFakeRun(t, fake, envelope.Data.ID)
	if envelope.Data.RetryOf == nil || *envelope.Data.RetryOf != first || !reflect.DeepEqual(retryRun.Request().ResolvedConfig, firstConfig) {
		t.Fatalf("retry link/config mismatch: %#v %#v", envelope.Data, retryRun.Request().ResolvedConfig)
	}
	retryRun.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, envelope.Data.ID, jobs.StateCompleted)
}

func TestRuntimeSelectionFailsBeforeJobPersistenceWithoutFallback(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	fake.ValidateError = derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeCapabilityStale, Message: "unverified control"}
	server, service := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-preflight-conversation-01")
	response := authedJSONRequest(t, server, http.MethodPost, "/api/v1/conversations/"+conversation+"/jobs", map[string]any{"prompt": "must not launch"}, map[string]string{"Idempotency-Key": "idem-preflight-job-0000001"})
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "capability_unavailable") {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	service.mu.RLock()
	snapshot, err := service.loadSnapshot()
	service.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Work.Jobs) != 0 || len(fake.Launches()) != 0 {
		t.Fatalf("rejected selection persisted/launched: jobs=%d launches=%d", len(snapshot.Work.Jobs), len(fake.Launches()))
	}
}

func TestRuntimeLaunchFailureBecomesDurableFailedState(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	fake.LaunchError = derbyruntime.LaunchError{Code: derbyruntime.LaunchCodeBackendUnavailable, Message: "offline"}
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-failure-conversation-01")
	jobID := createJobForTest(t, server, conversation, "idem-failure-job-00000001")
	waitJobState(t, server, jobID, jobs.StateFailed)
}

func TestRuntimeAnswerProjectionThrottlesAndFlushesTerminal(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, _ := newRuntimeCatalogServer(t, root, fake, 1)
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-throttle-conversation-0001")
	jobID := createJobForTest(t, server, conversation, "idem-throttle-job-00000001")
	run := waitFakeRun(t, fake, jobID)
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "a"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if answer := getJobAnswerText(t, server, jobID); answer == "a" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if answer := getJobAnswerText(t, server, jobID); answer != "a" {
		t.Fatalf("first persisted answer = %q", answer)
	}
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: "c"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if answer := getJobAnswerText(t, server, jobID); answer != "a" {
		t.Fatalf("projection should be throttled, got %q", answer)
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, jobID, jobs.StateCompleted)
	if answer := getJobAnswerText(t, server, jobID); answer != "abc" {
		t.Fatalf("terminal answer = %q", answer)
	}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		journal, err := store.ReadNDJSON[events.Envelope](filepath.Join(root, "events", jobID+".ndjson"))
		if err != nil {
			t.Fatal(err)
		}
		snapshots := 0
		for _, event := range journal.Records {
			if event.Type == events.EventTypeJobSnapshot {
				snapshots++
			}
		}
		if snapshots == 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("terminal snapshot checkpoint was not flushed")
}

func TestRuntimeJournalCompactsAndRotatesInsteadOfFailingJob(t *testing.T) {
	root := seedCatalogState(t, seedOptions{})
	fake := derbyruntime.NewFakeRuntime()
	server, service := newRuntimeCatalogServer(t, root, fake, 1)
	// Use a deliberately tiny internal limit to force the compaction branch;
	// validated production configuration requires enough room for a snapshot.
	service.config.Limits.Events.MaxJournalBytes = 128 << 10
	conversation := createConversationForTest(t, server, "preset_20260712aa01c001", nil, "idem-compact-conversation-0001")
	jobID := createJobForTest(t, server, conversation, "idem-compact-job-00000001")
	run := waitFakeRun(t, fake, jobID)
	chunk := strings.Repeat("x", 32768)
	for i := 0; i < 6; i++ {
		if err := run.Emit(derbyruntime.Event{Kind: derbyruntime.EventAnswerDelta, Text: chunk}); err != nil {
			t.Fatalf("emit %d: %v", i, err)
		}
	}
	run.Finish(derbyruntime.Result{Reason: derbyruntime.FinishEndTurn})
	waitJobState(t, server, jobID, jobs.StateCompleted)
	journalPath := filepath.Join(root, "events", jobID+".ndjson")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		journal, err := store.ReadNDJSON[events.Envelope](journalPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(journal.Records) == 0 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		rotated := journal.Records[0].StreamID
		if rotated == streamID(jobID) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		for _, event := range journal.Records {
			if event.StreamID != rotated {
				t.Fatalf("mixed stream ids after compaction")
			}
		}
		info, err := os.Stat(journalPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > 6<<20 {
			t.Fatalf("compacted journal size = %d", info.Size())
		}
		return
	}
	t.Fatal("journal never compacted")
}

type fakeManagedInstances struct {
	mu     sync.Mutex
	record lifecycle.InstanceRecord
	calls  []lifecycle.ProjectBinding
}

func (f *fakeManagedInstances) Ensure(_ context.Context, _ string, binding lifecycle.ProjectBinding) (*lifecycle.Lease, error) {
	f.mu.Lock()
	f.calls = append(f.calls, binding)
	record := f.record
	f.mu.Unlock()
	return &lifecycle.Lease{Record: record}, nil
}
func (f *fakeManagedInstances) PruneIdle(context.Context) (int, error) { return 0, nil }
func (f *fakeManagedInstances) ShutdownAll(context.Context) error      { return nil }

type runtimeServerOptions struct {
	keepalive    time.Duration
	hubMax       int
	hubQueue     int
	mutateConfig func(*config.Config)
}

func newRuntimeCatalogServer(t *testing.T, stateRoot string, fake *derbyruntime.FakeRuntime, max int) (*Server, *CatalogService) {
	return newRuntimeCatalogServerWithOptions(t, stateRoot, fake, nil, max, runtimeServerOptions{})
}
func newRuntimeCatalogServerWithInstances(t *testing.T, stateRoot string, fake *derbyruntime.FakeRuntime, instances ManagedInstances, max int) (*Server, *CatalogService) {
	return newRuntimeCatalogServerWithOptions(t, stateRoot, fake, instances, max, runtimeServerOptions{})
}
func newRuntimeCatalogServerWithOptions(t *testing.T, stateRoot string, fake *derbyruntime.FakeRuntime, instances ManagedInstances, max int, opts runtimeServerOptions) (*Server, *CatalogService) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	cfg, err := config.Default(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Roots.StateRoot = stateRoot
	cfg.Limits.Jobs.MaxConcurrentJobs = max
	if opts.mutateConfig != nil {
		opts.mutateConfig(&cfg)
	}
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	server, service, err := NewCatalogServer(CatalogServerOptions{Config: cfg, Version: "test", Token: testToken, Runtime: RuntimeOptions{Agent: fake, Instances: instances, CancelGrace: 10 * time.Millisecond}, SSEKeepalive: opts.keepalive, EventHubMaxSubscribers: opts.hubMax, EventSubscriberQueue: opts.hubQueue})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.controlSocketPath("job_aaaaaaaaaaaaaaaa"); err != nil {
		t.Fatalf("control socket path: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})
	return server, service
}
func waitFakeRun(t *testing.T, fake *derbyruntime.FakeRuntime, jobID string) *derbyruntime.FakeRun {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if run, ok := fake.Run(jobID); ok {
			return run
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("runtime %s did not launch; attempts=%#v", jobID, fake.Attempts())
	return nil
}
func waitJobState(t *testing.T, server *Server, jobID string, want jobs.State) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/"+jobID, nil, nil)
		if response.Code == http.StatusOK {
			var envelope struct {
				Data struct {
					State string `json:"state"`
				} `json:"data"`
			}
			if json.Unmarshal(response.Body.Bytes(), &envelope) == nil && envelope.Data.State == string(want) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/"+jobID, nil, nil)
	t.Fatalf("job %s did not reach %s: %s", jobID, want, response.Body.String())
}
func getJobAnswerText(t *testing.T, server *Server, jobID string) string {
	t.Helper()
	response := authedJSONRequest(t, server, http.MethodGet, "/api/v1/jobs/"+jobID, nil, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("get job status = %d body=%s", response.Code, response.Body.String())
	}
	var envelope struct {
		Data struct {
			AnswerText string `json:"answer_text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data.AnswerText
}
