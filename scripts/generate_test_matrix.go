package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sdougbrown/derby/internal/contractmatrix"
)

type row struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Key       string `json:"key"`
	Fixture   string `json:"fixture"`
	Test      string `json:"test"`
	SwiftTest string `json:"swift_test,omitempty"`
}

type namedCase struct {
	Name string `json:"name"`
}

type rawStateFixture map[string]json.RawMessage

const (
	swiftContractTests = "ios/DerbyCoreTests/DerbyCoreTests.swift"
	swiftStateTests    = "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
	swiftStoreTests    = "ios/DerbyCoreTests/StoreFixtureTests.swift"
)

var stateTests = map[string]string{
	"approval":     "bridge/internal/approvals/types_test.go",
	"conversation": "bridge/internal/conversations/types_test.go",
	"job":          "bridge/internal/jobs/types_test.go",
	"upload":       "bridge/internal/uploads/types_test.go",
}

var stage2ReadOperations = map[string]bool{
	"getHealth":                true,
	"getSystem":                true,
	"listRuntimeCapabilities":  true,
	"listBackendInstances":     true,
	"getBackendInstance":       true,
	"listRunPresets":           true,
	"getRunPreset":             true,
	"listConversations":        true,
	"getConversation":          true,
	"listConversationMessages": true,
	"listConversationJobs":     true,
	"listJobs":                 true,
	"getJob":                   true,
}

var stage2MutationTests = map[string]string{
	"createConversation|201|success":                     "bridge/internal/api/catalog_matrix_test.go",
	"createConversation|400|invalid_idempotency_key":     "bridge/internal/api/catalog_matrix_test.go",
	"createConversation|400|invalid_request":             "bridge/internal/api/catalog_matrix_test.go",
	"createConversation|401|unauthenticated":             "bridge/internal/api/catalog_matrix_test.go",
	"createConversation|409|idempotency_key_conflict":    "bridge/internal/api/catalog_matrix_test.go",
	"createConversation|422|capability_unavailable":      "bridge/internal/api/catalog_handlers_test.go",
	"createConversation|422|incompatible_selection":      "bridge/internal/api/catalog_handlers_test.go",
	"createConversation|503|backend_unavailable":         "bridge/internal/api/catalog_handlers_test.go",
	"createConversation|503|service_unavailable":         "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|202|success":                  "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|400|invalid_idempotency_key":  "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|400|invalid_request":          "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|401|unauthenticated":          "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|404|not_found":                "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|409|conversation_locked":      "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|409|idempotency_key_conflict": "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|409|state_conflict":           "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|413|request_too_large":        "bridge/internal/api/catalog_handlers_test.go",
	"createConversationJob|422|capability_unavailable":   "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|422|incompatible_selection":   "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|503|backend_unavailable":      "bridge/internal/api/catalog_matrix_test.go",
	"createConversationJob|503|service_unavailable":      "bridge/internal/api/catalog_matrix_test.go",
	"cancelJob|200|success":                              "bridge/internal/api/catalog_matrix_test.go",
	"cancelJob|202|success":                              "bridge/internal/api/catalog_matrix_test.go",
	"cancelJob|401|unauthenticated":                      "bridge/internal/api/catalog_matrix_test.go",
	"cancelJob|404|not_found":                            "bridge/internal/api/catalog_matrix_test.go",
	"cancelJob|409|idempotency_key_conflict":             "bridge/internal/api/catalog_matrix_test.go",
	"retryJob|202|success":                               "bridge/internal/api/catalog_handlers_test.go",
	"retryJob|401|unauthenticated":                       "bridge/internal/api/catalog_matrix_test.go",
	"retryJob|404|not_found":                             "bridge/internal/api/catalog_matrix_test.go",
	"retryJob|409|idempotency_key_conflict":              "bridge/internal/api/catalog_matrix_test.go",
	"retryJob|409|state_conflict":                        "bridge/internal/api/catalog_matrix_test.go",
	"retryJob|422|capability_unavailable":                "bridge/internal/api/catalog_matrix_test.go",
}

var stage2BehaviorRows = []row{
	{ID: "stage2-config-strict-load", Category: "stage2_behavior", Key: "config.strict-json-and-loopback-only", Fixture: "contracts/fixtures/config/valid/defaults.json", Test: "bridge/internal/config/config_test.go"},
	{ID: "stage2-auth-bearer", Category: "stage2_behavior", Key: "auth.constant-time-bearer-and-minimum-strength", Fixture: "contracts/config.schema.json", Test: "bridge/internal/auth/bearer_test.go"},
	{ID: "stage2-http-request-id", Category: "stage2_behavior", Key: "http.request-id-and-stable-envelopes", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/api/server_test.go"},
	{ID: "stage2-http-redaction", Category: "stage2_behavior", Key: "http.structured-logs-redact-authorization", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/api/server_test.go"},
	{ID: "stage2-http-limits", Category: "stage2_behavior", Key: "http.body-framing-timeouts-and-concurrency", Fixture: "contracts/config.schema.json", Test: "bridge/internal/api/server_test.go"},
	{ID: "stage2-http-shutdown", Category: "stage2_behavior", Key: "http.graceful-shutdown-retains-lock-until-drained", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/api/server_test.go"},
	{ID: "stage2-store-exclusive-lock", Category: "stage2_behavior", Key: "store.exclusive-state-root-lock", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/primitives_test.go"},
	{ID: "stage2-store-atomic-json", Category: "stage2_behavior", Key: "store.atomic-json-rmw-and-private-modes", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/primitives_test.go"},
	{ID: "stage2-store-catalog-transaction", Category: "stage2_behavior", Key: "store.catalog-wal-roll-forward-and-idempotency-replay", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/api/catalog_handlers_test.go"},
	{ID: "stage2-store-ndjson", Category: "stage2_behavior", Key: "store.ndjson-partial-tail-recovery-midfile-refusal", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/primitives_test.go"},
	{ID: "stage2-store-startup-validation", Category: "stage2_behavior", Key: "store.startup-schema-validation-before-serving", Fixture: "contracts/fixtures/stores/v1/version.refuse-unsupported-schema.json", Test: "bridge/internal/api/catalog_handlers_test.go"},
	{ID: "stage2-store-permissions", Category: "stage2_behavior", Key: "store.permission-dry-run-snapshot-and-idempotent-apply", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/safety_test.go"},
	{ID: "stage2-store-snapshot", Category: "stage2_behavior", Key: "store.drain-lock-order-manifest-and-hash-verification", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/safety_test.go"},
	{ID: "stage2-store-restore", Category: "stage2_behavior", Key: "store.quiesced-verified-nondestructive-restore", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/safety_test.go"},
	{ID: "stage2-presets-owner-cli", Category: "stage2_behavior", Key: "presets.local-owner-exclusive-cli", Fixture: "contracts/fixtures/stores/v1/run-presets.valid.json", Test: "bridge/cmd/derbyd/main_test.go"},
}

var stage3BehaviorRows = []row{
	{ID: "stage3-scheduler-fifo-global-fairness", Category: "stage3_behavior", Key: "scheduler.per-conversation-fifo-global-limit-and-round-robin", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/scheduler/scheduler_test.go"},
	{ID: "stage3-runtime-persist-before-launch", Category: "stage3_behavior", Key: "runtime.submission-and-process-ownership-persist-before-launch", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage3-runtime-structured-boundary", Category: "stage3_behavior", Key: "runtime.structured-ndjson-jsonrpc-and-hidden-reasoning-refusal", Fixture: "docs/evidence/avenor/2026-07-12-control-and-backend-probes.txt", Test: "bridge/internal/avenor/adapter_test.go"},
	{ID: "stage3-runtime-bounded-drains", Category: "stage3_behavior", Key: "runtime.noisy-stdout-stderr-and-event-drains-remain-bounded", Fixture: "contracts/config.schema.json", Test: "bridge/internal/lifecycle/lifecycle_test.go"},
	{ID: "stage3-runtime-cancellation", Category: "stage3_behavior", Key: "runtime.terminate-grace-kill-and-reap-sigterm-ignoring-process", Fixture: "contracts/fixtures/state-machines/v1/job.json", Test: "bridge/internal/avenor/adapter_test.go"},
	{ID: "stage3-runtime-cancellation-api", Category: "stage3_behavior", Key: "runtime.idempotent-queued-and-active-cancel", Fixture: "contracts/fixtures/state-machines/v1/job.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage3-runtime-reconciliation", Category: "stage3_behavior", Key: "runtime.restart-reconciles-without-prompt-replay", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage3-runtime-pi-segments", Category: "stage3_behavior", Key: "runtime.actual-session-id-segments-and-resume", Fixture: "docs/evidence/avenor/2026-07-12-pi-resume.ndjson", Test: "bridge/internal/lifecycle/lifecycle_test.go"},
	{ID: "stage3-runtime-opencode-binding", Category: "stage3_behavior", Key: "runtime.project-bound-opencode-instance-health-reuse-and-idle-stop", Fixture: "docs/evidence/avenor/2026-07-12-opencode-http-smokes.txt", Test: "bridge/internal/lifecycle/lifecycle_test.go"},
	{ID: "stage3-runtime-real-opencode-smoke", Category: "stage3_behavior", Key: "runtime.real-macos-opencode-adapter-health-answer-and-shutdown", Fixture: "docs/evidence/avenor/2026-07-12-derby-stage3-runtime-smoke.txt", Test: "bridge/internal/avenor/real_runtime_test.go"},
	{ID: "stage3-runtime-cross-project-refusal", Category: "stage3_behavior", Key: "runtime.opencode-cross-project-instance-reuse-refused", Fixture: "contracts/fixtures/stores/v1/backends.valid.json", Test: "bridge/internal/lifecycle/lifecycle_test.go"},
	{ID: "stage3-runtime-journal-projection", Category: "stage3_behavior", Key: "runtime.bounded-journal-answer-projection-and-authoritative-polling", Fixture: "contracts/events.schema.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage3-runtime-journal-append", Category: "stage3_behavior", Key: "runtime.append-only-journal-terminal-reserve-and-partial-tail-refusal", Fixture: "contracts/events.schema.json", Test: "bridge/internal/events/types_test.go"},
	{ID: "stage3-runtime-fork-context", Category: "stage3_behavior", Key: "runtime.linked-fork-transfers-only-hash-matched-context", Fixture: "contracts/fixtures/api/valid/fork.json", Test: "bridge/internal/api/linked_conversations_test.go"},
	{ID: "stage3-runtime-promotion-context", Category: "stage3_behavior", Key: "runtime.promotion-preview-and-create-recompute-exact-context", Fixture: "contracts/fixtures/api/valid/promotion-preview.json", Test: "bridge/internal/api/linked_conversations_test.go"},
	{ID: "stage3-runtime-no-fallback", Category: "stage3_behavior", Key: "runtime.unverified-controls-and-runtime-fallback-fail-closed", Fixture: "docs/decisions/0002-avenor-runtime-boundary.md", Test: "bridge/internal/avenor/adapter_test.go"},
}

var stage4BehaviorRows = []row{
	{ID: "stage4-sse-auth-snapshot-live-terminal", Category: "stage4_behavior", Key: "sse.authenticated-initial-snapshot-live-update-and-terminal-close", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/job_events_test.go"},
	{ID: "stage4-sse-replay-reset-rotation", Category: "stage4_behavior", Key: "sse.retained-cursor-replay-stale-reset-and-stream-rotation", Fixture: "contracts/events.schema.json", Test: "bridge/internal/events/types_test.go"},
	{ID: "stage4-sse-keepalive-write-bound", Category: "stage4_behavior", Key: "sse.keepalive-refreshes-bounded-per-write-deadline", Fixture: "contracts/config.schema.json", Test: "bridge/internal/api/job_events_test.go"},
	{ID: "stage4-sse-slow-client-bounds", Category: "stage4_behavior", Key: "sse.global-subscriber-cap-bounded-queues-and-overflow-disconnect", Fixture: "contracts/config.schema.json", Test: "bridge/internal/events/hub_test.go"},
	{ID: "stage4-sse-cancel-convergence", Category: "stage4_behavior", Key: "sse.queued-and-active-cancel-terminal-snapshots", Fixture: "contracts/fixtures/state-machines/v1/job.json", Test: "bridge/internal/api/job_events_test.go"},
	{ID: "stage4-sse-recovery-convergence", Category: "stage4_behavior", Key: "sse.restart-recovery-persists-terminal-snapshot", Fixture: "contracts/fixtures/state-machines/v1/job.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage4-projection-throttle-terminal-flush", Category: "stage4_behavior", Key: "projection.at-most-four-hz-and-terminal-flush", Fixture: "contracts/events.schema.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage4-journal-compaction-concurrency", Category: "stage4_behavior", Key: "journal.atomic-compaction-partial-tail-recovery-and-multi-instance-serialization", Fixture: "contracts/events.schema.json", Test: "bridge/internal/events/types_test.go"},
	{ID: "stage4-events-frozen-sanitized-payloads", Category: "stage4_behavior", Key: "events.frozen-answer-summary-tool-approval-artifact-and-inert-ui-payloads", Fixture: "contracts/events.schema.json", Test: "bridge/internal/events/types_test.go"},
	{ID: "stage4-transport-oracle-drop-reconnect-poll", Category: "stage4_behavior", Key: "transport.intentional-drop-reconnect-and-authoritative-poll-fallback", Fixture: "contracts/openapi.yaml", Test: "bridge/cmd/derby-oracle/main_test.go"},
}

var stage5OperationTests = map[string]string{
	"reserveUpload":    "bridge/internal/api/uploads_test.go",
	"putUploadContent": "bridge/internal/api/uploads_test.go",
	"getUpload":        "bridge/internal/api/uploads_test.go",
	"getMedia":         "bridge/internal/api/uploads_test.go",
	"listJobArtifacts": "bridge/internal/api/artifacts_test.go",
	"getArtifact":      "bridge/internal/api/artifacts_test.go",
}

var stage5BehaviorRows = []row{
	{ID: "stage5-upload-reservation-idempotency-normalization", Category: "stage5_behavior", Key: "uploads.idempotent-reservation-and-safe-filename-media-normalization", Fixture: "contracts/fixtures/api/valid/reserve-upload.json", Test: "bridge/internal/api/uploads_test.go"},
	{ID: "stage5-upload-stream-exact-length-mime-bounds", Category: "stage5_behavior", Key: "uploads.chunked-streaming-exact-short-long-duplicate-and-mime-validation", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/uploads_test.go"},
	{ID: "stage5-upload-private-publish-restart-sweep", Category: "stage5_behavior", Key: "uploads.private-fsync-publish-interruption-reconciliation-expiry-and-sweep", Fixture: "contracts/fixtures/state-machines/v1/upload.json", Test: "bridge/internal/api/uploads_test.go"},
	{ID: "stage5-attachment-claim-retry-consume", Category: "stage5_behavior", Key: "attachments.atomic-claim-internal-path-preparation-retry-and-terminal-consumption", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/api/attachments_test.go"},
	{ID: "stage5-attachment-avenor-boundary", Category: "stage5_behavior", Key: "attachments.installed-avenor-contract-absence-fails-before-process-launch", Fixture: "docs/evidence/avenor/2026-07-12-stage5-attachment-boundary.txt", Test: "bridge/internal/avenor/adapter_test.go"},
	{ID: "stage5-media-auth-range-identity", Category: "stage5_behavior", Key: "media.authenticated-full-single-range-etag-disposition-and-hash-identity", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/uploads_test.go"},
	{ID: "stage5-artifact-private-bounded-recovery", Category: "stage5_behavior", Key: "artifacts.per-job-private-streaming-limit-idempotency-and-fail-closed-recovery", Fixture: "contracts/fixtures/events/valid/artifact_created.json", Test: "bridge/internal/artifacts/store_test.go"},
	{ID: "stage5-artifact-api-event", Category: "stage5_behavior", Key: "artifacts.authenticated-pagination-range-and-durable-live-created-event", Fixture: "contracts/events.schema.json", Test: "bridge/internal/api/artifacts_test.go"},
}

var stage6OperationTests = map[string]string{
	"listProjects":             "bridge/internal/api/projects_test.go",
	"getProject":               "bridge/internal/api/projects_test.go",
	"getProjectStatus":         "bridge/internal/api/projects_test.go",
	"listProjectLedgerEntries": "bridge/internal/api/projects_test.go",
	"getProjectLedgerEntry":    "bridge/internal/api/projects_test.go",
	"listProjectTasks":         "bridge/internal/api/projects_test.go",
	"listProjectAutomations":   "bridge/internal/api/projects_test.go",
}

var stage6BehaviorRows = []row{
	{ID: "stage6-project-owner-cli", Category: "stage6_behavior", Key: "projects.local-owner-canonical-add-list-remove", Fixture: "contracts/fixtures/stores/v1/projects.valid.json", Test: "bridge/cmd/derbyd/project_commands_test.go"},
	{ID: "stage6-project-collision-refusal", Category: "stage6_behavior", Key: "projects.slug-case-and-canonical-root-collisions-refused", Fixture: "contracts/fixtures/stores/v1/projects.refuse-noncanonical-root.json", Test: "bridge/internal/api/project_admin_test.go"},
	{ID: "stage6-project-remove-nondestructive", Category: "stage6_behavior", Key: "projects.removal-archives-ledger-and-preserves-source", Fixture: "contracts/fixtures/stores/v1/projects.valid.json", Test: "bridge/internal/api/project_admin_test.go"},
	{ID: "stage6-ledger-private-append-reindex", Category: "stage6_behavior", Key: "ledger.private-status-same-day-append-and-generated-metadata", Fixture: "contracts/fixtures/stores/v1/projects.valid.json", Test: "bridge/internal/ledger/ledger_test.go"},
	{ID: "stage6-ledger-concurrent-restart", Category: "stage6_behavior", Key: "ledger.concurrent-append-reindex-and-restart-convergence", Fixture: "contracts/fixtures/stores/v1/tasks.valid.json", Test: "bridge/internal/ledger/ledger_test.go"},
	{ID: "stage6-ledger-corruption-refusal", Category: "stage6_behavior", Key: "ledger.symlink-mode-hash-and-unknown-entry-refusal", Fixture: "contracts/fixtures/stores/v1/projects.valid.json", Test: "bridge/internal/ledger/ledger_test.go"},
	{ID: "stage6-project-cross-reference-startup", Category: "stage6_behavior", Key: "projects.startup-validates-ledger-task-and-automation-references", Fixture: "contracts/fixtures/stores/v1/automations.valid.json", Test: "bridge/internal/api/projects_test.go"},
	{ID: "stage6-project-context-exact", Category: "stage6_behavior", Key: "projects.job-linked-hashed-context-persisted-and-launched-exactly", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/api/projects_test.go"},
	{ID: "stage6-project-context-retry", Category: "stage6_behavior", Key: "projects.retry-snapshots-fresh-authoritative-context", Fixture: "contracts/fixtures/stores/v1/work.valid.json", Test: "bridge/internal/api/projects_test.go"},
	{ID: "stage6-project-git-context", Category: "stage6_behavior", Key: "projects.bounded-sanitized-read-only-git-context", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/projects_test.go"},
}

var stage7OperationTests = map[string]string{
	"listProjectSourceEntries": "bridge/internal/api/source_git_test.go",
	"getProjectSourceFile":     "bridge/internal/api/source_git_test.go",
	"searchProjectSource":      "bridge/internal/api/source_git_test.go",
	"getProjectGitStatus":      "bridge/internal/api/source_git_test.go",
	"getProjectGitDiff":        "bridge/internal/api/source_git_test.go",
	"listProjectGitBranches":   "bridge/internal/api/source_git_test.go",
	"listProjectGitLog":        "bridge/internal/api/source_git_test.go",
}

var stage7BehaviorRows = []row{
	{ID: "stage7-source-descriptor-confinement", Category: "stage7_behavior", Key: "source.descriptor-rooted-no-symlink-list-and-read", Fixture: "contracts/config.schema.json", Test: "bridge/internal/source/browser_test.go"},
	{ID: "stage7-source-component-swap", Category: "stage7_behavior", Key: "source.component-swap-never-escapes-open-root", Fixture: "contracts/config.schema.json", Test: "bridge/internal/source/browser_test.go"},
	{ID: "stage7-source-sensitive-and-content-limits", Category: "stage7_behavior", Key: "source.credentials-build-binary-and-oversized-content-refused", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/source_git_test.go"},
	{ID: "stage7-source-search-bounds", Category: "stage7_behavior", Key: "source.literal-regex-glob-time-file-and-match-bounds", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/source_git_test.go"},
	{ID: "stage7-git-sanitized-runner", Category: "stage7_behavior", Key: "git.fixed-executable-no-shell-pager-hook-helper-textconv-or-submodule", Fixture: "contracts/config.schema.json", Test: "bridge/internal/git/runner_test.go"},
	{ID: "stage7-git-malicious-names-output-bounds", Category: "stage7_behavior", Key: "git.malicious-names-and-bounded-status-diff-log-output", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/git/runner_test.go"},
	{ID: "stage7-git-read-api", Category: "stage7_behavior", Key: "git.authenticated-status-diff-branches-log-frozen-shapes", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/source_git_test.go"},
}

var stage8OperationTests = map[string]string{
	"patchProjectSourceFile": "bridge/internal/api/stage8_test.go",
	"listApprovals":          "bridge/internal/api/stage8_test.go",
	"createApprovalRequest":  "bridge/internal/api/stage8_test.go",
	"getApproval":            "bridge/internal/api/stage8_test.go",
	"approveApproval":        "bridge/internal/api/stage8_test.go",
	"rejectApproval":         "bridge/internal/api/stage8_test.go",
	"executeApproval":        "bridge/internal/api/stage8_test.go",
}

var stage8BehaviorRows = []row{
	{ID: "stage8-owner-edit-optimistic-atomic-audit", Category: "stage8_behavior", Key: "source.owner-direct-original-sha-atomic-mode-preserving-audited-edit", Fixture: "contracts/fixtures/api/valid/source-edit.json", Test: "bridge/internal/api/stage8_test.go"},
	{ID: "stage8-approval-separate-execute", Category: "stage8_behavior", Key: "approvals.request-approve-explicit-execute-separation", Fixture: "contracts/fixtures/state-machines/v1/approval.json", Test: "bridge/internal/api/stage8_test.go"},
	{ID: "stage8-approval-terminal-stale-expiry", Category: "stage8_behavior", Key: "approvals.reject-expire-credential-rotate-stale-and-consumed-no-write", Fixture: "contracts/fixtures/stores/v1/approvals.valid.json", Test: "bridge/internal/api/stage8_test.go"},
	{ID: "stage8-git-safe-index-mutations", Category: "stage8_behavior", Key: "git.stage-unstage-atomic-index-no-clean-filter-or-partial-publish", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/git/mutations_test.go"},
	{ID: "stage8-git-approved-commit", Category: "stage8_behavior", Key: "git.approved-unsigned-local-commit-fixed-message-and-stale-head", Fixture: "contracts/openapi.yaml", Test: "bridge/internal/api/stage8_test.go"},
	{ID: "stage8-ledger-outcomes", Category: "stage8_behavior", Key: "mutations.outcomes-appended-once-to-project-ledger", Fixture: "contracts/fixtures/stores/v1/projects.valid.json", Test: "bridge/internal/api/stage8_test.go"},
}

var stage9BehaviorRows = []row{
	{ID: "stage9-endpoint-keychain", Category: "stage9_behavior", Key: "ios.https-endpoint-and-device-only-keychain-enrollment", Fixture: "contracts/fixtures/api/valid/health.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-auth-rotation", Category: "stage9_behavior", Key: "ios.bearer-auth-read-per-request-and-rotation", Fixture: "contracts/fixtures/api/valid/get-job.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-error-redaction", Category: "stage9_behavior", Key: "ios.typed-errors-request-id-and-redacted-details", Fixture: "contracts/fixtures/api/shared/operation-status-error-matrix.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-redirect-content-type", Category: "stage9_behavior", Key: "ios.redirect-refusal-and-content-type-validation", Fixture: "contracts/openapi.yaml", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-event-contract", Category: "stage9_behavior", Key: "ios.frozen-event-fixtures-strictly-decoded", Fixture: "contracts/events.schema.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-sse-parser", Category: "stage9_behavior", Key: "ios.sse-comments-multiline-eof-cursors-and-bounds", Fixture: "contracts/fixtures/events/valid/job_snapshot.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-long-stream", Category: "stage9_behavior", Key: "ios.long-stream-retains-only-bounded-pending-state", Fixture: "contracts/fixtures/events/valid/job_snapshot.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-authoritative-reconciliation", Category: "stage9_behavior", Key: "ios.snapshot-before-sse-and-duplicate-suppression", Fixture: "contracts/fixtures/events/valid/job_snapshot.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-stale-stream", Category: "stage9_behavior", Key: "ios.stale-stream-resets-to-authoritative-polling", Fixture: "contracts/fixtures/events/valid/job_state.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-reachability-foreground", Category: "stage9_behavior", Key: "ios.network-and-foreground-snapshot-reconciliation", Fixture: "contracts/fixtures/events/valid/job_snapshot.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage9-backoff-cancellation", Category: "stage9_behavior", Key: "ios.bounded-backoff-and-cancellation", Fixture: "contracts/openapi.yaml", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
}

var stage10BehaviorRows = []row{
	{ID: "stage10-conversation-active-unread", Category: "stage10_behavior", Key: "ios.conversation.per-conversation-active-and-unread-state", Fixture: "contracts/fixtures/api/valid/pagination-conversations.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-create-rollback", Category: "stage10_behavior", Key: "ios.conversation.provisional-create-success-and-rollback", Fixture: "contracts/fixtures/api/valid/create-conversation.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-selectors-fork", Category: "stage10_behavior", Key: "ios.conversation.capability-selectors-locked-settings-and-fork", Fixture: "contracts/fixtures/api/valid/runtime-capabilities.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-promotion-context", Category: "stage10_behavior", Key: "ios.conversation.pi-promotion-preview-and-confirmation-context", Fixture: "contracts/fixtures/api/valid/promotion-preview.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-selection-guard", Category: "stage10_behavior", Key: "ios.conversation.authoritative-history-selection-generation-guard", Fixture: "contracts/fixtures/api/valid/pagination-conversations.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-stream-poll", Category: "stage10_behavior", Key: "ios.conversation.stream-poll-convergence-no-duplicate-assistant", Fixture: "contracts/fixtures/events/valid/answer_delta.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-job-controls", Category: "stage10_behavior", Key: "ios.conversation.submit-cancel-retry-lane-state", Fixture: "contracts/fixtures/api/valid/create-job.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-empty-assistant", Category: "stage10_behavior", Key: "ios.conversation.answer-start-no-empty-assistant-bubble", Fixture: "contracts/fixtures/events/valid/answer_start.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-notification-long-message", Category: "stage10_behavior", Key: "ios.conversation.foreground-notification-deferral-terminal-transition-and-long-markdown", Fixture: "contracts/fixtures/api/valid/get-job.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-model-compatibility", Category: "stage10_behavior", Key: "ios.api.additive-response-fields-strict-enums-and-hidden-reasoning-refusal", Fixture: "contracts/fixtures/api/valid/create-conversation.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage10-conversation-post-boundaries", Category: "stage10_behavior", Key: "ios.api.auth-idempotency-body-exact-status-and-bounded-post-response", Fixture: "contracts/fixtures/api/valid/create-job.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
}

var stage11BehaviorRows = []row{
	{ID: "stage11-attachment-sources", Category: "stage11_behavior", Key: "ios.attachments.document-photo-camera-scanner-file-backed-private-preparation", Fixture: "contracts/openapi.yaml", Test: "ios/DerbyApp/AttachmentSources.swift"},
	{ID: "stage11-attachment-durability", Category: "stage11_behavior", Key: "ios.attachments.bounded-retry-relaunch-status-reconciliation-and-redacted-state", Fixture: "docs/operations/stage5-content.md", Test: "ios/DerbyCoreTests/AttachmentTransferTests.swift", SwiftTest: "ios/DerbyCoreTests/AttachmentTransferTests.swift"},
	{ID: "stage11-attachment-submit", Category: "stage11_behavior", Key: "ios.attachments.submit-existing-upload-ids-and-clean-persisted-batch-only-after-202", Fixture: "contracts/fixtures/api/valid/create-job.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
	{ID: "stage11-media-artifact-download", Category: "stage11_behavior", Key: "ios.media-and-artifacts.authenticated-inline-bounded-single-range-download-and-redirect-refusal", Fixture: "contracts/openapi.yaml", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage11-transcript-attachments-media", Category: "stage11_behavior", Key: "ios.chat.authoritative-attachment-chips-and-bounded-media-reference-projection", Fixture: "contracts/ui-blocks.schema.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
}

var stage12BehaviorRows = []row{
	{ID: "stage12-work-project-read-projection", Category: "stage12_behavior", Key: "ios.work.project-status-ledger-tasks-source-and-git-read-projection", Fixture: "contracts/openapi.yaml", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-work-confined-source-requests", Category: "stage12_behavior", Key: "ios.work.confined-source-path-search-and-text-request-bounds", Fixture: "contracts/openapi.yaml", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-work-transport-contracts", Category: "stage12_behavior", Key: "ios.work.frozen-routes-bodies-statuses-fixtures-and-current-keychain-token", Fixture: "contracts/fixtures/api/valid/project-detail.json", Test: "ios/DerbyCoreTests/TransportFixtureTests.swift", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage12-work-owner-edit-stale-retention", Category: "stage12_behavior", Key: "ios.work.owner-direct-edit-conflict-retains-dirty-text", Fixture: "contracts/fixtures/api/shared/operation-status-error-matrix.json", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-work-owner-edit-success", Category: "stage12_behavior", Key: "ios.work.owner-direct-edit-result-identity-truncated-refusal-and-git-refresh", Fixture: "contracts/fixtures/api/valid/source-edit.json", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-work-approval-separate-execute", Category: "stage12_behavior", Key: "ios.work.exact-local-review-request-approve-and-explicit-execute-are-separate", Fixture: "contracts/fixtures/state-machines/v1/approval.json", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-work-approval-authoritative-refresh", Category: "stage12_behavior", Key: "ios.work.approval-failures-refresh-authoritative-state", Fixture: "contracts/fixtures/api/shared/operation-status-error-matrix.json", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-generated-ui-inert-bounded", Category: "stage12_behavior", Key: "ios.generated-ui.validated-bounded-action-preview-and-context-binding", Fixture: "contracts/ui-blocks.schema.json", Test: "ios/DerbyCoreTests/WorkTests.swift", SwiftTest: "ios/DerbyCoreTests/WorkTests.swift"},
	{ID: "stage12-generated-ui-historical-replay", Category: "stage12_behavior", Key: "ios.generated-ui.authoritative-history-and-sse-replay-remain-inert", Fixture: "contracts/fixtures/events/valid/ui_block_created.json", Test: "ios/DerbyCoreTests/ConversationStateTests.swift", SwiftTest: "ios/DerbyCoreTests/ConversationStateTests.swift"},
}

var stage13BehaviorRows = []row{
	{ID: "stage13-service-render-install", Category: "stage13_behavior", Key: "service.per-user-launchagent-and-systemd-user-render-activate-update-restart-drift-and-rollback", Fixture: "contracts/fixtures/platform/systemd/derby.service", Test: "bridge/cmd/derbyd/service_commands_test.go"},
	{ID: "stage13-service-runtime-path", Category: "stage13_behavior", Key: "service.verified-avenor-opencode-path-and-minimal-child-search-path", Fixture: "contracts/fixtures/platform/launchd/derby-agent.plist", Test: "bridge/cmd/derbyd/service_commands_test.go"},
	{ID: "stage13-service-network-inspection", Category: "stage13_behavior", Key: "network.tailscale-serve-target-rollback-reset-and-loopback-listener-inspection", Fixture: "docs/decisions/0001-deployment-baseline.md", Test: "bridge/cmd/derbyd/service_commands_test.go"},
	{ID: "stage13-token-durable-rotation", Category: "stage13_behavior", Key: "auth.owner-token-csprng-digest-restart-rollback-and-generation-invalidation", Fixture: "docs/operations/stage13-packaging-network.md", Test: "bridge/internal/api/stage8_test.go"},
	{ID: "stage13-token-terminal-output", Category: "stage13_behavior", Key: "auth.owner-token-plaintext-output-requires-os-terminal-before-mutation", Fixture: "docs/operations/stage13-packaging-network.md", Test: "bridge/cmd/derbyd/service_commands_test.go"},
	{ID: "stage13-token-child-environment", Category: "stage13_behavior", Key: "auth.owner-token-removed-from-service-avenor-and-opencode-child-environments", Fixture: "docs/operations/stage13-packaging-network.md", Test: "bridge/internal/platform/environment_test.go"},
}

var stage14BehaviorRows = []row{
	{ID: "stage14-backup-cli-dry-apply", Category: "stage14_behavior", Key: "backup.dry-run-nonmutation-and-verified-private-apply", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/cmd/derbyd/backup_restore_commands_test.go"},
	{ID: "stage14-backup-quiesce-timeout", Category: "stage14_behavior", Key: "backup.noisy-job-upload-artifact-timeout-aborts-and-reopens-admission", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/internal/store/safety_stage14_test.go"},
	{ID: "stage14-restore-atomic-activation", Category: "stage14_behavior", Key: "restore.verified-sibling-atomic-root-rename-and-epoch-increment", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/internal/store/safety_stage14_test.go"},
	{ID: "stage14-restore-bootstrap", Category: "stage14_behavior", Key: "restore.activated-target-is-valid-runtime-state-and-serves-api", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/api/stage14_restore_test.go"},
	{ID: "stage14-restore-fencing", Category: "stage14_behavior", Key: "restore.tailscale-source-default-https-port-backend-unavailable-absent-target-and-concurrent-publication-refusal", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/cmd/derbyd/backup_restore_commands_test.go"},
	{ID: "stage14-restore-approval-ownership", Category: "stage14_behavior", Key: "restore.activation-invalidates-unconsumed-approvals-and-source-process-ownership", Fixture: "contracts/fixtures/stores/v1/approvals.valid.json", Test: "bridge/internal/store/safety_stage14_test.go"},
	{ID: "stage14-restore-corruption-bounds", Category: "stage14_behavior", Key: "restore.hash-catalog-ndjson-wal-mode-symlink-and-resource-bounds-fail-before-target", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/internal/store/safety_stage14_test.go"},
	{ID: "stage14-restore-rollback", Category: "stage14_behavior", Key: "restore.copy-activation-and-cleanup-failures-rollback-or-return-restore-rollback", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/internal/store/safety_stage14_test.go"},
	{ID: "stage14-failure-job-recovery", Category: "stage14_failure", Key: "failure.bridge-kill-job-launch-working-cancelling-reconciles-without-replay", Fixture: "contracts/fixtures/state-machines/v1/job.json", Test: "bridge/internal/api/runtime_jobs_test.go"},
	{ID: "stage14-failure-upload-recovery", Category: "stage14_failure", Key: "failure.upload-short-long-interrupted-published-and-sweep-transitions-recover", Fixture: "contracts/fixtures/state-machines/v1/upload.json", Test: "bridge/internal/api/uploads_test.go"},
	{ID: "stage14-failure-store-atomic", Category: "stage14_failure", Key: "failure.atomic-store-and-ndjson-refuse-partial-or-interior-corrupt-state", Fixture: "contracts/fixtures/stores/v1/version.valid.json", Test: "bridge/internal/store/primitives_test.go"},
	{ID: "stage14-failure-journal-compaction", Category: "stage14_failure", Key: "failure.journal-compaction-rotation-limits-and-corruption-remain-recoverable", Fixture: "contracts/events.schema.json", Test: "bridge/internal/events/types_test.go"},
	{ID: "stage14-failure-disk-runtime", Category: "stage14_failure", Key: "failure.disk-full-read-only-and-ownership-persistence-errors-do-not-publish-partial-state", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/internal/store/safety_stage14_test.go"},
	{ID: "stage14-failure-network-avenor", Category: "stage14_failure", Key: "failure.network-flap-and-avenor-exit-converge-through-authoritative-recovery", Fixture: "docs/decisions/0002-avenor-runtime-boundary.md", Test: "bridge/internal/api/runtime_jobs_test.go", SwiftTest: "ios/DerbyCoreTests/TransportFixtureTests.swift"},
	{ID: "stage14-failure-clock-pressure", Category: "stage14_failure", Key: "failure.clock-rollback-and-bounded-stream-subscriber-pressure-remain-fail-closed", Fixture: "docs/operations/stage14-backup-restore.md", Test: "bridge/internal/store/safety_stage14_test.go", SwiftTest: "ios/DerbyCoreTests/AttachmentTransferTests.swift"},
}

var threatRows = []row{
	{ID: "threat-auth-bearer-required", Category: "threat", Key: "auth.bearer_required_on_api", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-network-loopback-only", Category: "threat", Key: "network.loopback_only_bind", Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-network-tailnet-boundary", Category: "threat", Key: "network.tailnet_https_proxy_boundary", Fixture: "docs/decisions/0001-deployment-baseline.md", Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-filesystem-registered-roots", Category: "threat", Key: "filesystem.registered_project_roots_only", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/api/source_git_test.go"},
	{ID: "threat-filesystem-no-symlink-escape", Category: "threat", Key: "filesystem.no_symlink_escape", Fixture: "contracts/config.schema.json", Test: "bridge/internal/source/browser_test.go"},
	{ID: "threat-filesystem-blocked-sensitive-paths", Category: "threat", Key: "filesystem.block_dotgit_credentials_and_build_dirs", Fixture: "contracts/config.schema.json", Test: "bridge/internal/api/source_git_test.go"},
	{ID: "threat-git-sanitized-runner", Category: "threat", Key: "git.no_shell_alias_hooks_or_helpers", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/git/runner_test.go"},
	{ID: "threat-approval-separate-execute", Category: "threat", Key: "approval.separate_approve_and_execute", Fixture: "contracts/fixtures/state-machines/v1/approval.json", Test: "bridge/internal/api/stage8_test.go"},
	{ID: "threat-uploads-exact-private-bounded", Category: "threat", Key: "uploads.exact_length_private_and_single_claim", Fixture: contractmatrix.APITupleFixturePath, Test: "bridge/internal/contracts/matrix_test.go"},
	{ID: "threat-reasoning-hidden-forbidden", Category: "threat", Key: "reasoning.hidden_chain_of_thought_forbidden", Fixture: "contracts/events.schema.json", Test: "bridge/internal/contracts/contracts_test.go"},
	{ID: "threat-ui-inert-only", Category: "threat", Key: "generated_ui.inert_action_requests_only", Fixture: "contracts/ui-blocks.schema.json", Test: "bridge/internal/contracts/contracts_test.go"},
}

func main() {
	spec, err := contractmatrix.LoadSpec("contracts/openapi.yaml")
	if err != nil {
		panic(err)
	}
	if err := writeFixture(contractmatrix.APITupleFixturePath, contractmatrix.BuildAPITupleFixture(spec)); err != nil {
		panic(err)
	}
	idempotencyFixture, err := contractmatrix.BuildIdempotencyFixture(spec)
	if err != nil {
		panic(err)
	}
	if err := writeFixture(contractmatrix.IdempotencyFixturePath, idempotencyFixture); err != nil {
		panic(err)
	}

	rows := make([]row, 0)
	rows = append(rows, apiRows(spec)...)
	rows = append(rows, stage2APIRows(spec)...)
	rows = append(rows, stage2BehaviorRows...)
	rows = append(rows, stage3BehaviorRows...)
	rows = append(rows, stage4BehaviorRows...)
	rows = append(rows, stage5APIRows(spec)...)
	rows = append(rows, stage5BehaviorRows...)
	rows = append(rows, stage6APIRows(spec)...)
	rows = append(rows, stage6BehaviorRows...)
	rows = append(rows, stage7APIRows(spec)...)
	rows = append(rows, stage7BehaviorRows...)
	rows = append(rows, stage8APIRows(spec)...)
	rows = append(rows, stage8BehaviorRows...)
	rows = append(rows, stage9BehaviorRows...)
	rows = append(rows, stage10BehaviorRows...)
	rows = append(rows, stage11BehaviorRows...)
	rows = append(rows, stage12BehaviorRows...)
	rows = append(rows, stage13BehaviorRows...)
	rows = append(rows, stage14BehaviorRows...)
	rows = append(rows, stateRows()...)
	rows = append(rows, configRows()...)
	rows = append(rows, idempotencyRows(idempotencyFixture)...)
	rows = append(rows, fixtureRows("event", []string{"contracts/fixtures/events/valid/*.json", "contracts/fixtures/events/invalid/*.json"}, "bridge/internal/contracts/contracts_test.go", swiftContractTests)...)
	rows = append(rows, fixtureRows("ui", []string{"contracts/fixtures/ui-blocks/valid/*.json", "contracts/fixtures/ui-blocks/invalid/*.json"}, "bridge/internal/contracts/contracts_test.go", swiftContractTests)...)
	rows = append(rows, fixtureRows("config_fixture", []string{"contracts/fixtures/config/valid/*.json", "contracts/fixtures/config/invalid/*.json"}, "bridge/internal/contracts/contracts_test.go", swiftContractTests)...)
	rows = append(rows, fixtureRows("store", []string{"contracts/fixtures/stores/v1/*.json"}, "bridge/internal/store/types_test.go", swiftStoreTests)...)
	rows = append(rows, threatRows...)
	rows = append(rows,
		row{ID: "derby-addendum-schema", Category: "derby_v2", Key: "strict-addendum-schema", Fixture: "contracts/derby/derby-addendum-v1.schema.json", Test: "scripts/validate_contract_schemas.py"},
		row{ID: "derby-addendum-valid", Category: "derby_v2", Key: "method-results-typed-failures-replay-and-pages", Fixture: "contracts/derby/fixtures/valid.ndjson", Test: "scripts/validate_contract_schemas.py"},
		row{ID: "derby-addendum-invalid", Category: "derby_v2", Key: "malformed-exchanges-rejected-by-method", Fixture: "contracts/derby/fixtures/invalid.ndjson", Test: "scripts/validate_contract_schemas.py"},
		row{ID: "derby-blobs-openapi", Category: "derby_v2", Key: "https-blob-transfer-contract", Fixture: "contracts/derby/blobs.openapi.yaml", Test: "scripts/validate_contract_schemas.py"},
		row{ID: "derby-blobs-reserve-media-type", Category: "derby_v2", Key: "reservation-accepts-mixed-case-mime-and-returns-normalized-media-type", Fixture: "contracts/derby/fixtures/reserve-mixed-case-media.json", Test: "scripts/validate_contract_schemas.py"},
	)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })

	payload, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		panic(err)
	}
	fmt.Println("# Derby Contract and Implementation Test Matrix")
	fmt.Println()
	fmt.Println("Stage 1 freezes Derby's wire semantics, shared state transitions, limits, and security boundaries before bridge and iOS implementation diverge into parallel lanes. Later stages add implementation evidence without weakening those frozen contracts. Any incompatible contract change requires a synchronization checkpoint, regenerated fixtures and matrix rows, and green Go and Swift contract suites before either lane resumes.")
	fmt.Println()
	fmt.Println("Each object below is one traceability row. `key` is the frozen operation/status/error tuple, fixture case, configured default, idempotency outcome, or threat boundary; `fixture`, `test`, and optional `swift_test` identify its executable evidence.")
	fmt.Println()
	fmt.Println("```json")
	fmt.Println(string(payload))
	fmt.Println("```")
}

func writeFixture(path string, fixture any) error {
	payload, err := contractmatrix.MarshalFixture(fixture)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, payload, 0o644)
}

func apiRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0, len(fixture.Rows))
	for _, tuple := range fixture.Rows {
		rows = append(rows, row{
			ID:        fmt.Sprintf("api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)),
			Category:  "api",
			Key:       fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome),
			Fixture:   contractmatrix.APITupleFixturePath,
			Test:      "bridge/internal/contracts/matrix_test.go",
			SwiftTest: swiftStoreTests,
		})
	}
	return rows
}

func stage2APIRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0)
	for _, tuple := range fixture.Rows {
		test := ""
		if stage2ReadOperations[tuple.OperationID] {
			test = "bridge/internal/api/catalog_handlers_test.go"
		} else {
			test = stage2MutationTests[fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome)]
		}
		if test == "" {
			continue
		}
		rows = append(rows, row{
			ID:       fmt.Sprintf("stage2-api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)),
			Category: "stage2_api",
			Key:      fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome),
			Fixture:  contractmatrix.APITupleFixturePath,
			Test:     test,
		})
	}
	return rows
}

func stage5APIRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0)
	for _, tuple := range fixture.Rows {
		test := stage5OperationTests[tuple.OperationID]
		if test == "" {
			continue
		}
		rows = append(rows, row{
			ID:       fmt.Sprintf("stage5-api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)),
			Category: "stage5_api",
			Key:      fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome),
			Fixture:  contractmatrix.APITupleFixturePath,
			Test:     test,
		})
	}
	return rows
}

func stage6APIRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0)
	for _, tuple := range fixture.Rows {
		test := stage6OperationTests[tuple.OperationID]
		if test == "" {
			continue
		}
		rows = append(rows, row{ID: fmt.Sprintf("stage6-api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)), Category: "stage6_api", Key: fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome), Fixture: contractmatrix.APITupleFixturePath, Test: test})
	}
	return rows
}

func stage7APIRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0)
	for _, tuple := range fixture.Rows {
		test := stage7OperationTests[tuple.OperationID]
		if test == "" {
			continue
		}
		rows = append(rows, row{ID: fmt.Sprintf("stage7-api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)), Category: "stage7_api", Key: fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome), Fixture: contractmatrix.APITupleFixturePath, Test: test})
	}
	return rows
}

func stage8APIRows(spec *contractmatrix.Spec) []row {
	fixture := contractmatrix.BuildAPITupleFixture(spec)
	rows := make([]row, 0)
	for _, tuple := range fixture.Rows {
		test := stage8OperationTests[tuple.OperationID]
		if test == "" {
			continue
		}
		rows = append(rows, row{ID: fmt.Sprintf("stage8-api-%s-%d-%s", slug(tuple.OperationID), tuple.Status, slug(tuple.Outcome)), Category: "stage8_api", Key: fmt.Sprintf("%s|%d|%s", tuple.OperationID, tuple.Status, tuple.Outcome), Fixture: contractmatrix.APITupleFixturePath, Test: test})
	}
	return rows
}

func idempotencyRows(fixture contractmatrix.IdempotencyFixture) []row {
	rows := make([]row, 0, len(fixture.Rows))
	for _, c := range fixture.Rows {
		rows = append(rows, row{
			ID:        fmt.Sprintf("idem-%s-%s", slug(c.OperationID), slug(c.Case)),
			Category:  "idempotency",
			Key:       fmt.Sprintf("%s|%s|%d|%s|replayed=%t", c.OperationID, c.Case, c.Status, c.Outcome, c.IdempotencyReplayed),
			Fixture:   contractmatrix.IdempotencyFixturePath,
			Test:      "bridge/internal/contracts/matrix_test.go",
			SwiftTest: swiftStoreTests,
		})
	}
	return rows
}

func fixtureRows(category string, patterns []string, goTest, swiftTest string) []row {
	var paths []string
	for _, pattern := range patterns {
		matched, err := filepath.Glob(pattern)
		if err != nil {
			panic(err)
		}
		paths = append(paths, matched...)
	}
	sort.Strings(paths)
	rows := make([]row, 0, len(paths))
	for _, path := range paths {
		relative := strings.TrimPrefix(filepath.ToSlash(path), "contracts/fixtures/")
		rows = append(rows, row{
			ID:        fmt.Sprintf("%s-%s", slug(category), slug(relative)),
			Category:  category,
			Key:       relative,
			Fixture:   filepath.ToSlash(path),
			Test:      goTest,
			SwiftTest: swiftTest,
		})
	}
	return rows
}

func stateRows() []row {
	paths, err := filepath.Glob("contracts/fixtures/state-machines/v1/*.json")
	if err != nil {
		panic(err)
	}
	var rows []row
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			panic(err)
		}
		var raw rawStateFixture
		if err := json.Unmarshal(data, &raw); err != nil {
			panic(err)
		}
		var machine string
		if err := json.Unmarshal(raw["machine"], &machine); err != nil {
			panic(err)
		}
		for key, value := range raw {
			if !strings.HasSuffix(key, "_rows") {
				continue
			}
			var cases []namedCase
			if err := json.Unmarshal(value, &cases); err != nil {
				panic(err)
			}
			for _, c := range cases {
				rows = append(rows, row{
					ID:        fmt.Sprintf("state-%s-%s-%s", slug(machine), slug(key), slug(c.Name)),
					Category:  "state",
					Key:       fmt.Sprintf("%s|%s|%s", machine, key, c.Name),
					Fixture:   filepath.ToSlash(path),
					Test:      stateTests[machine],
					SwiftTest: swiftStateTests,
				})
			}
		}
	}
	return rows
}

func configRows() []row {
	data, err := os.ReadFile("contracts/config.schema.json")
	if err != nil {
		panic(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		panic(err)
	}
	props := schema["properties"].(map[string]any)
	roots := []string{"limits", "pagination", "validation"}
	var rows []row
	for _, root := range roots {
		walkConfig(root, props[root].(map[string]any), &rows)
	}
	return rows
}

func walkConfig(path string, node map[string]any, rows *[]row) {
	if value, ok := node["default"]; ok {
		*rows = append(*rows, row{ID: fmt.Sprintf("config-%s", slug(path)), Category: "config", Key: fmt.Sprintf("%s=%s", path, canonical(value)), Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go", SwiftTest: swiftContractTests})
	}
	if value, ok := node["const"]; ok {
		*rows = append(*rows, row{ID: fmt.Sprintf("config-%s", slug(path)), Category: "config", Key: fmt.Sprintf("%s=%s", path, canonical(value)), Fixture: "contracts/config.schema.json", Test: "bridge/internal/contracts/matrix_test.go", SwiftTest: swiftContractTests})
	}
	childProps, ok := node["properties"].(map[string]any)
	if !ok {
		return
	}
	keys := make([]string, 0, len(childProps))
	for key := range childProps {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		child, ok := childProps[key].(map[string]any)
		if !ok {
			continue
		}
		walkConfig(path+"."+key, child, rows)
	}
}

func canonical(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func slug(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(strings.ReplaceAll(strings.ReplaceAll(b.String(), "--", "-"), "--", "-"), "-")
}
