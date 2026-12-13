# Derby Contract and Implementation Test Matrix

Stage 1 freezes Derby's wire semantics, shared state transitions, limits, and security boundaries before bridge and iOS implementation diverge into parallel lanes. Later stages add implementation evidence without weakening those frozen contracts. Any incompatible contract change requires a synchronization checkpoint, regenerated fixtures and matrix rows, and green Go and Swift contract suites before either lane resumes.

Each object below is one traceability row. `key` is the frozen operation/status/error tuple, fixture case, configured default, idempotency outcome, or threat boundary; `fixture`, `test`, and optional `swift_test` identify its executable evidence.

```json
[
  {
    "id": "api-approveapproval-200-success",
    "category": "api",
    "key": "approveApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-401-unauthenticated",
    "category": "api",
    "key": "approveApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-404-not-found",
    "category": "api",
    "key": "approveApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-409-idempotency-key-conflict",
    "category": "api",
    "key": "approveApproval|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-409-state-conflict",
    "category": "api",
    "key": "approveApproval|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-410-approval-expired",
    "category": "api",
    "key": "approveApproval|410|approval_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-422-approval-consumed",
    "category": "api",
    "key": "approveApproval|422|approval_consumed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-approveapproval-422-approval-stale",
    "category": "api",
    "key": "approveApproval|422|approval_stale",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-canceljob-200-success",
    "category": "api",
    "key": "cancelJob|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-canceljob-202-success",
    "category": "api",
    "key": "cancelJob|202|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-canceljob-401-unauthenticated",
    "category": "api",
    "key": "cancelJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-canceljob-404-not-found",
    "category": "api",
    "key": "cancelJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-canceljob-409-idempotency-key-conflict",
    "category": "api",
    "key": "cancelJob|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-201-success",
    "category": "api",
    "key": "createApprovalRequest|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-400-invalid-idempotency-key",
    "category": "api",
    "key": "createApprovalRequest|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-400-invalid-request",
    "category": "api",
    "key": "createApprovalRequest|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-401-unauthenticated",
    "category": "api",
    "key": "createApprovalRequest|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-404-not-found",
    "category": "api",
    "key": "createApprovalRequest|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-409-idempotency-key-conflict",
    "category": "api",
    "key": "createApprovalRequest|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-409-stale-content",
    "category": "api",
    "key": "createApprovalRequest|409|stale_content",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-409-stale-head",
    "category": "api",
    "key": "createApprovalRequest|409|stale_head",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-422-capability-unavailable",
    "category": "api",
    "key": "createApprovalRequest|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-422-content-too-large",
    "category": "api",
    "key": "createApprovalRequest|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createapprovalrequest-422-path-not-allowed",
    "category": "api",
    "key": "createApprovalRequest|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-201-success",
    "category": "api",
    "key": "createConversation|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-400-invalid-idempotency-key",
    "category": "api",
    "key": "createConversation|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-400-invalid-request",
    "category": "api",
    "key": "createConversation|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-401-unauthenticated",
    "category": "api",
    "key": "createConversation|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-409-idempotency-key-conflict",
    "category": "api",
    "key": "createConversation|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-422-capability-unavailable",
    "category": "api",
    "key": "createConversation|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-422-incompatible-selection",
    "category": "api",
    "key": "createConversation|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-503-backend-unavailable",
    "category": "api",
    "key": "createConversation|503|backend_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversation-503-service-unavailable",
    "category": "api",
    "key": "createConversation|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-201-success",
    "category": "api",
    "key": "createConversationFork|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-400-invalid-idempotency-key",
    "category": "api",
    "key": "createConversationFork|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-400-invalid-request",
    "category": "api",
    "key": "createConversationFork|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-401-unauthenticated",
    "category": "api",
    "key": "createConversationFork|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-404-not-found",
    "category": "api",
    "key": "createConversationFork|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-409-idempotency-key-conflict",
    "category": "api",
    "key": "createConversationFork|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-409-state-conflict",
    "category": "api",
    "key": "createConversationFork|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-422-capability-unavailable",
    "category": "api",
    "key": "createConversationFork|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationfork-422-incompatible-selection",
    "category": "api",
    "key": "createConversationFork|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-202-success",
    "category": "api",
    "key": "createConversationJob|202|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-400-invalid-idempotency-key",
    "category": "api",
    "key": "createConversationJob|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-400-invalid-request",
    "category": "api",
    "key": "createConversationJob|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-401-unauthenticated",
    "category": "api",
    "key": "createConversationJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-404-not-found",
    "category": "api",
    "key": "createConversationJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-409-conversation-locked",
    "category": "api",
    "key": "createConversationJob|409|conversation_locked",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-409-idempotency-key-conflict",
    "category": "api",
    "key": "createConversationJob|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-409-state-conflict",
    "category": "api",
    "key": "createConversationJob|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-413-request-too-large",
    "category": "api",
    "key": "createConversationJob|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-422-capability-unavailable",
    "category": "api",
    "key": "createConversationJob|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-422-incompatible-selection",
    "category": "api",
    "key": "createConversationJob|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-503-backend-unavailable",
    "category": "api",
    "key": "createConversationJob|503|backend_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationjob-503-service-unavailable",
    "category": "api",
    "key": "createConversationJob|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-201-success",
    "category": "api",
    "key": "createConversationPromotion|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-400-invalid-idempotency-key",
    "category": "api",
    "key": "createConversationPromotion|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-400-invalid-request",
    "category": "api",
    "key": "createConversationPromotion|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-401-unauthenticated",
    "category": "api",
    "key": "createConversationPromotion|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-404-not-found",
    "category": "api",
    "key": "createConversationPromotion|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-409-idempotency-key-conflict",
    "category": "api",
    "key": "createConversationPromotion|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-409-state-conflict",
    "category": "api",
    "key": "createConversationPromotion|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-422-capability-unavailable",
    "category": "api",
    "key": "createConversationPromotion|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-createconversationpromotion-422-incompatible-selection",
    "category": "api",
    "key": "createConversationPromotion|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-deleteconversation-204-success",
    "category": "api",
    "key": "deleteConversation|204|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-deleteconversation-401-unauthenticated",
    "category": "api",
    "key": "deleteConversation|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-deleteconversation-404-not-found",
    "category": "api",
    "key": "deleteConversation|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-deleteconversation-409-state-conflict",
    "category": "api",
    "key": "deleteConversation|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-200-success",
    "category": "api",
    "key": "executeApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-401-unauthenticated",
    "category": "api",
    "key": "executeApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-404-not-found",
    "category": "api",
    "key": "executeApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-409-idempotency-key-conflict",
    "category": "api",
    "key": "executeApproval|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-409-stale-content",
    "category": "api",
    "key": "executeApproval|409|stale_content",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-409-stale-head",
    "category": "api",
    "key": "executeApproval|409|stale_head",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-409-state-conflict",
    "category": "api",
    "key": "executeApproval|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-410-approval-expired",
    "category": "api",
    "key": "executeApproval|410|approval_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-422-approval-consumed",
    "category": "api",
    "key": "executeApproval|422|approval_consumed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-422-approval-stale",
    "category": "api",
    "key": "executeApproval|422|approval_stale",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-422-capability-unavailable",
    "category": "api",
    "key": "executeApproval|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-422-content-too-large",
    "category": "api",
    "key": "executeApproval|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-422-path-not-allowed",
    "category": "api",
    "key": "executeApproval|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-executeapproval-503-service-unavailable",
    "category": "api",
    "key": "executeApproval|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getapproval-200-success",
    "category": "api",
    "key": "getApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getapproval-401-unauthenticated",
    "category": "api",
    "key": "getApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getapproval-404-not-found",
    "category": "api",
    "key": "getApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getartifact-200-success",
    "category": "api",
    "key": "getArtifact|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getartifact-206-success",
    "category": "api",
    "key": "getArtifact|206|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getartifact-401-unauthenticated",
    "category": "api",
    "key": "getArtifact|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getartifact-404-not-found",
    "category": "api",
    "key": "getArtifact|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getartifact-416-range-not-satisfiable",
    "category": "api",
    "key": "getArtifact|416|range_not_satisfiable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getbackendinstance-200-success",
    "category": "api",
    "key": "getBackendInstance|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getbackendinstance-401-unauthenticated",
    "category": "api",
    "key": "getBackendInstance|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getbackendinstance-404-not-found",
    "category": "api",
    "key": "getBackendInstance|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getconversation-200-success",
    "category": "api",
    "key": "getConversation|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getconversation-401-unauthenticated",
    "category": "api",
    "key": "getConversation|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getconversation-404-not-found",
    "category": "api",
    "key": "getConversation|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-gethealth-200-success",
    "category": "api",
    "key": "getHealth|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-gethealth-503-service-unavailable",
    "category": "api",
    "key": "getHealth|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getjob-200-success",
    "category": "api",
    "key": "getJob|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getjob-401-unauthenticated",
    "category": "api",
    "key": "getJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getjob-404-not-found",
    "category": "api",
    "key": "getJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getmedia-200-success",
    "category": "api",
    "key": "getMedia|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getmedia-206-success",
    "category": "api",
    "key": "getMedia|206|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getmedia-401-unauthenticated",
    "category": "api",
    "key": "getMedia|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getmedia-404-not-found",
    "category": "api",
    "key": "getMedia|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getmedia-416-range-not-satisfiable",
    "category": "api",
    "key": "getMedia|416|range_not_satisfiable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getproject-200-success",
    "category": "api",
    "key": "getProject|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getproject-401-unauthenticated",
    "category": "api",
    "key": "getProject|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getproject-404-not-found",
    "category": "api",
    "key": "getProject|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitdiff-200-success",
    "category": "api",
    "key": "getProjectGitDiff|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitdiff-400-invalid-request",
    "category": "api",
    "key": "getProjectGitDiff|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitdiff-401-unauthenticated",
    "category": "api",
    "key": "getProjectGitDiff|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitdiff-404-not-found",
    "category": "api",
    "key": "getProjectGitDiff|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitdiff-422-capability-unavailable",
    "category": "api",
    "key": "getProjectGitDiff|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitdiff-422-path-not-allowed",
    "category": "api",
    "key": "getProjectGitDiff|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitstatus-200-success",
    "category": "api",
    "key": "getProjectGitStatus|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitstatus-401-unauthenticated",
    "category": "api",
    "key": "getProjectGitStatus|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitstatus-404-not-found",
    "category": "api",
    "key": "getProjectGitStatus|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectgitstatus-422-capability-unavailable",
    "category": "api",
    "key": "getProjectGitStatus|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectledgerentry-200-success",
    "category": "api",
    "key": "getProjectLedgerEntry|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectledgerentry-401-unauthenticated",
    "category": "api",
    "key": "getProjectLedgerEntry|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectledgerentry-404-not-found",
    "category": "api",
    "key": "getProjectLedgerEntry|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectsourcefile-200-success",
    "category": "api",
    "key": "getProjectSourceFile|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectsourcefile-400-invalid-request",
    "category": "api",
    "key": "getProjectSourceFile|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectsourcefile-401-unauthenticated",
    "category": "api",
    "key": "getProjectSourceFile|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectsourcefile-404-not-found",
    "category": "api",
    "key": "getProjectSourceFile|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectsourcefile-422-content-too-large",
    "category": "api",
    "key": "getProjectSourceFile|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectsourcefile-422-path-not-allowed",
    "category": "api",
    "key": "getProjectSourceFile|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectstatus-200-success",
    "category": "api",
    "key": "getProjectStatus|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectstatus-401-unauthenticated",
    "category": "api",
    "key": "getProjectStatus|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getprojectstatus-404-not-found",
    "category": "api",
    "key": "getProjectStatus|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getrunpreset-200-success",
    "category": "api",
    "key": "getRunPreset|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getrunpreset-401-unauthenticated",
    "category": "api",
    "key": "getRunPreset|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getrunpreset-404-not-found",
    "category": "api",
    "key": "getRunPreset|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getsystem-200-success",
    "category": "api",
    "key": "getSystem|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getsystem-401-unauthenticated",
    "category": "api",
    "key": "getSystem|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getsystem-503-service-unavailable",
    "category": "api",
    "key": "getSystem|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getupload-200-success",
    "category": "api",
    "key": "getUpload|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getupload-401-unauthenticated",
    "category": "api",
    "key": "getUpload|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getupload-404-not-found",
    "category": "api",
    "key": "getUpload|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-getupload-410-upload-expired",
    "category": "api",
    "key": "getUpload|410|upload_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listapprovals-200-success",
    "category": "api",
    "key": "listApprovals|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listapprovals-400-invalid-pagination",
    "category": "api",
    "key": "listApprovals|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listapprovals-400-invalid-request",
    "category": "api",
    "key": "listApprovals|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listapprovals-401-unauthenticated",
    "category": "api",
    "key": "listApprovals|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listbackendinstances-200-success",
    "category": "api",
    "key": "listBackendInstances|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listbackendinstances-400-invalid-pagination",
    "category": "api",
    "key": "listBackendInstances|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listbackendinstances-400-invalid-request",
    "category": "api",
    "key": "listBackendInstances|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listbackendinstances-401-unauthenticated",
    "category": "api",
    "key": "listBackendInstances|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationjobs-200-success",
    "category": "api",
    "key": "listConversationJobs|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationjobs-400-invalid-pagination",
    "category": "api",
    "key": "listConversationJobs|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationjobs-400-invalid-request",
    "category": "api",
    "key": "listConversationJobs|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationjobs-401-unauthenticated",
    "category": "api",
    "key": "listConversationJobs|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationjobs-404-not-found",
    "category": "api",
    "key": "listConversationJobs|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationmessages-200-success",
    "category": "api",
    "key": "listConversationMessages|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationmessages-400-invalid-pagination",
    "category": "api",
    "key": "listConversationMessages|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationmessages-400-invalid-request",
    "category": "api",
    "key": "listConversationMessages|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationmessages-401-unauthenticated",
    "category": "api",
    "key": "listConversationMessages|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversationmessages-404-not-found",
    "category": "api",
    "key": "listConversationMessages|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversations-200-success",
    "category": "api",
    "key": "listConversations|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversations-400-invalid-pagination",
    "category": "api",
    "key": "listConversations|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversations-400-invalid-request",
    "category": "api",
    "key": "listConversations|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listconversations-401-unauthenticated",
    "category": "api",
    "key": "listConversations|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobartifacts-200-success",
    "category": "api",
    "key": "listJobArtifacts|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobartifacts-400-invalid-pagination",
    "category": "api",
    "key": "listJobArtifacts|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobartifacts-400-invalid-request",
    "category": "api",
    "key": "listJobArtifacts|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobartifacts-401-unauthenticated",
    "category": "api",
    "key": "listJobArtifacts|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobartifacts-404-not-found",
    "category": "api",
    "key": "listJobArtifacts|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobs-200-success",
    "category": "api",
    "key": "listJobs|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobs-400-invalid-pagination",
    "category": "api",
    "key": "listJobs|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobs-400-invalid-request",
    "category": "api",
    "key": "listJobs|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listjobs-401-unauthenticated",
    "category": "api",
    "key": "listJobs|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectautomations-200-success",
    "category": "api",
    "key": "listProjectAutomations|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectautomations-400-invalid-pagination",
    "category": "api",
    "key": "listProjectAutomations|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectautomations-400-invalid-request",
    "category": "api",
    "key": "listProjectAutomations|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectautomations-401-unauthenticated",
    "category": "api",
    "key": "listProjectAutomations|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectautomations-404-not-found",
    "category": "api",
    "key": "listProjectAutomations|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitbranches-200-success",
    "category": "api",
    "key": "listProjectGitBranches|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitbranches-401-unauthenticated",
    "category": "api",
    "key": "listProjectGitBranches|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitbranches-404-not-found",
    "category": "api",
    "key": "listProjectGitBranches|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitlog-200-success",
    "category": "api",
    "key": "listProjectGitLog|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitlog-400-invalid-pagination",
    "category": "api",
    "key": "listProjectGitLog|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitlog-400-invalid-request",
    "category": "api",
    "key": "listProjectGitLog|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitlog-401-unauthenticated",
    "category": "api",
    "key": "listProjectGitLog|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectgitlog-404-not-found",
    "category": "api",
    "key": "listProjectGitLog|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectledgerentries-200-success",
    "category": "api",
    "key": "listProjectLedgerEntries|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectledgerentries-400-invalid-pagination",
    "category": "api",
    "key": "listProjectLedgerEntries|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectledgerentries-400-invalid-request",
    "category": "api",
    "key": "listProjectLedgerEntries|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectledgerentries-401-unauthenticated",
    "category": "api",
    "key": "listProjectLedgerEntries|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectledgerentries-404-not-found",
    "category": "api",
    "key": "listProjectLedgerEntries|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojects-200-success",
    "category": "api",
    "key": "listProjects|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojects-400-invalid-pagination",
    "category": "api",
    "key": "listProjects|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojects-400-invalid-request",
    "category": "api",
    "key": "listProjects|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojects-401-unauthenticated",
    "category": "api",
    "key": "listProjects|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectsourceentries-200-success",
    "category": "api",
    "key": "listProjectSourceEntries|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectsourceentries-400-invalid-pagination",
    "category": "api",
    "key": "listProjectSourceEntries|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectsourceentries-400-invalid-request",
    "category": "api",
    "key": "listProjectSourceEntries|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectsourceentries-401-unauthenticated",
    "category": "api",
    "key": "listProjectSourceEntries|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectsourceentries-404-not-found",
    "category": "api",
    "key": "listProjectSourceEntries|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojectsourceentries-422-path-not-allowed",
    "category": "api",
    "key": "listProjectSourceEntries|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojecttasks-200-success",
    "category": "api",
    "key": "listProjectTasks|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojecttasks-400-invalid-pagination",
    "category": "api",
    "key": "listProjectTasks|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojecttasks-400-invalid-request",
    "category": "api",
    "key": "listProjectTasks|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojecttasks-401-unauthenticated",
    "category": "api",
    "key": "listProjectTasks|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listprojecttasks-404-not-found",
    "category": "api",
    "key": "listProjectTasks|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listrunpresets-200-success",
    "category": "api",
    "key": "listRunPresets|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listrunpresets-400-invalid-pagination",
    "category": "api",
    "key": "listRunPresets|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listrunpresets-400-invalid-request",
    "category": "api",
    "key": "listRunPresets|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listrunpresets-401-unauthenticated",
    "category": "api",
    "key": "listRunPresets|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listruntimecapabilities-200-success",
    "category": "api",
    "key": "listRuntimeCapabilities|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listruntimecapabilities-401-unauthenticated",
    "category": "api",
    "key": "listRuntimeCapabilities|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-listruntimecapabilities-503-service-unavailable",
    "category": "api",
    "key": "listRuntimeCapabilities|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-200-success",
    "category": "api",
    "key": "patchProjectSourceFile|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-400-invalid-idempotency-key",
    "category": "api",
    "key": "patchProjectSourceFile|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-400-invalid-request",
    "category": "api",
    "key": "patchProjectSourceFile|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-401-unauthenticated",
    "category": "api",
    "key": "patchProjectSourceFile|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-404-not-found",
    "category": "api",
    "key": "patchProjectSourceFile|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-409-idempotency-key-conflict",
    "category": "api",
    "key": "patchProjectSourceFile|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-409-stale-content",
    "category": "api",
    "key": "patchProjectSourceFile|409|stale_content",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-413-request-too-large",
    "category": "api",
    "key": "patchProjectSourceFile|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-422-content-too-large",
    "category": "api",
    "key": "patchProjectSourceFile|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-patchprojectsourcefile-422-path-not-allowed",
    "category": "api",
    "key": "patchProjectSourceFile|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-200-success",
    "category": "api",
    "key": "previewConversationPromotion|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-400-invalid-request",
    "category": "api",
    "key": "previewConversationPromotion|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-401-unauthenticated",
    "category": "api",
    "key": "previewConversationPromotion|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-404-not-found",
    "category": "api",
    "key": "previewConversationPromotion|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-409-state-conflict",
    "category": "api",
    "key": "previewConversationPromotion|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-422-capability-unavailable",
    "category": "api",
    "key": "previewConversationPromotion|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-previewconversationpromotion-422-incompatible-selection",
    "category": "api",
    "key": "previewConversationPromotion|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-201-success",
    "category": "api",
    "key": "putUploadContent|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-401-unauthenticated",
    "category": "api",
    "key": "putUploadContent|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-404-not-found",
    "category": "api",
    "key": "putUploadContent|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-409-state-conflict",
    "category": "api",
    "key": "putUploadContent|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-410-upload-expired",
    "category": "api",
    "key": "putUploadContent|410|upload_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-413-request-too-large",
    "category": "api",
    "key": "putUploadContent|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-415-unsupported-media-type",
    "category": "api",
    "key": "putUploadContent|415|unsupported_media_type",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-putuploadcontent-422-upload-length-mismatch",
    "category": "api",
    "key": "putUploadContent|422|upload_length_mismatch",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-200-success",
    "category": "api",
    "key": "rejectApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-401-unauthenticated",
    "category": "api",
    "key": "rejectApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-404-not-found",
    "category": "api",
    "key": "rejectApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-409-idempotency-key-conflict",
    "category": "api",
    "key": "rejectApproval|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-409-state-conflict",
    "category": "api",
    "key": "rejectApproval|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-410-approval-expired",
    "category": "api",
    "key": "rejectApproval|410|approval_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-422-approval-consumed",
    "category": "api",
    "key": "rejectApproval|422|approval_consumed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-rejectapproval-422-approval-stale",
    "category": "api",
    "key": "rejectApproval|422|approval_stale",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-renameconversation-200-success",
    "category": "api",
    "key": "renameConversation|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-renameconversation-400-invalid-request",
    "category": "api",
    "key": "renameConversation|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-renameconversation-401-unauthenticated",
    "category": "api",
    "key": "renameConversation|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-renameconversation-404-not-found",
    "category": "api",
    "key": "renameConversation|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-201-success",
    "category": "api",
    "key": "reserveUpload|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-400-invalid-idempotency-key",
    "category": "api",
    "key": "reserveUpload|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-400-invalid-request",
    "category": "api",
    "key": "reserveUpload|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-401-unauthenticated",
    "category": "api",
    "key": "reserveUpload|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-409-idempotency-key-conflict",
    "category": "api",
    "key": "reserveUpload|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-413-request-too-large",
    "category": "api",
    "key": "reserveUpload|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-reserveupload-415-unsupported-media-type",
    "category": "api",
    "key": "reserveUpload|415|unsupported_media_type",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-retryjob-202-success",
    "category": "api",
    "key": "retryJob|202|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-retryjob-401-unauthenticated",
    "category": "api",
    "key": "retryJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-retryjob-404-not-found",
    "category": "api",
    "key": "retryJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-retryjob-409-idempotency-key-conflict",
    "category": "api",
    "key": "retryJob|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-retryjob-409-state-conflict",
    "category": "api",
    "key": "retryJob|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-retryjob-422-capability-unavailable",
    "category": "api",
    "key": "retryJob|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-searchprojectsource-200-success",
    "category": "api",
    "key": "searchProjectSource|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-searchprojectsource-400-invalid-request",
    "category": "api",
    "key": "searchProjectSource|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-searchprojectsource-401-unauthenticated",
    "category": "api",
    "key": "searchProjectSource|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-searchprojectsource-404-not-found",
    "category": "api",
    "key": "searchProjectSource|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-searchprojectsource-422-invalid-search-pattern",
    "category": "api",
    "key": "searchProjectSource|422|invalid_search_pattern",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-searchprojectsource-422-path-not-allowed",
    "category": "api",
    "key": "searchProjectSource|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-streamjobevents-200-success",
    "category": "api",
    "key": "streamJobEvents|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-streamjobevents-401-unauthenticated",
    "category": "api",
    "key": "streamJobEvents|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-streamjobevents-404-not-found",
    "category": "api",
    "key": "streamJobEvents|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "api-streamjobevents-503-service-unavailable",
    "category": "api",
    "key": "streamJobEvents|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "config-fixture-config-invalid-bad-limits-json",
    "category": "config_fixture",
    "key": "config/invalid/bad-limits.json",
    "fixture": "contracts/fixtures/config/invalid/bad-limits.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-fixture-config-invalid-journal-too-small-json",
    "category": "config_fixture",
    "key": "config/invalid/journal-too-small.json",
    "fixture": "contracts/fixtures/config/invalid/journal-too-small.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-fixture-config-valid-defaults-json",
    "category": "config_fixture",
    "key": "config/valid/defaults.json",
    "fixture": "contracts/fixtures/config/valid/defaults.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-artifacts-max-total-bytes-per-job",
    "category": "config",
    "key": "limits.artifacts.max_total_bytes_per_job=52428800",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-events-max-journal-bytes",
    "category": "config",
    "key": "limits.events.max_journal_bytes=20971520",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-events-max-stderr-bytes",
    "category": "config",
    "key": "limits.events.max_stderr_bytes=5242880",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-events-max-stdout-bytes",
    "category": "config",
    "key": "limits.events.max_stdout_bytes=5242880",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-idle-timeout-seconds",
    "category": "config",
    "key": "limits.http.idle_timeout_seconds=30",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-max-concurrent-requests",
    "category": "config",
    "key": "limits.http.max_concurrent_requests=64",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-max-json-body-bytes",
    "category": "config",
    "key": "limits.http.max_json_body_bytes=1048576",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-max-request-header-bytes",
    "category": "config",
    "key": "limits.http.max_request_header_bytes=32768",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-read-timeout-seconds",
    "category": "config",
    "key": "limits.http.read_timeout_seconds=30",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-sse-keepalive-seconds",
    "category": "config",
    "key": "limits.http.sse_keepalive_seconds=15",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-http-write-timeout-seconds",
    "category": "config",
    "key": "limits.http.write_timeout_seconds=30",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-jobs-max-attachments-per-job",
    "category": "config",
    "key": "limits.jobs.max_attachments_per_job=10",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-jobs-max-concurrent-jobs",
    "category": "config",
    "key": "limits.jobs.max_concurrent_jobs=2",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-source-max-search-matches",
    "category": "config",
    "key": "limits.source.max_search_matches=200",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-source-max-text-file-bytes",
    "category": "config",
    "key": "limits.source.max_text_file_bytes=1048576",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-uploads-max-single-upload-bytes",
    "category": "config",
    "key": "limits.uploads.max_single_upload_bytes=26214400",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-limits-uploads-unclaimed-retention-seconds",
    "category": "config",
    "key": "limits.uploads.unclaimed_retention_seconds=86400",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-pagination-default-page-size",
    "category": "config",
    "key": "pagination.default_page_size=50",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-pagination-max-page-size",
    "category": "config",
    "key": "pagination.max_page_size=100",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-auth-minimum-token-bits",
    "category": "config",
    "key": "validation.auth.minimum_token_bits=256",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-generated-ui-max-depth",
    "category": "config",
    "key": "validation.generated_ui.max_depth=8",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-generated-ui-max-nodes",
    "category": "config",
    "key": "validation.generated_ui.max_nodes=100",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-generated-ui-max-text-bytes-per-field",
    "category": "config",
    "key": "validation.generated_ui.max_text_bytes_per_field=8192",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-generated-ui-max-total-json-bytes",
    "category": "config",
    "key": "validation.generated_ui.max_total_json_bytes=65536",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-git-commit-message-max-bytes",
    "category": "config",
    "key": "validation.git.commit_message_max_bytes=4096",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-git-commit-message-min-bytes",
    "category": "config",
    "key": "validation.git.commit_message_min_bytes=1",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-project-forbidden-path-prefixes",
    "category": "config",
    "key": "validation.project.forbidden_path_prefixes=[\".env.\"]",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-project-forbidden-path-segments",
    "category": "config",
    "key": "validation.project.forbidden_path_segments=[\".git\",\"..\",\".\",\"node_modules\",\"dist\",\"build\",\"vendor\",\"Pods\",\"DerivedData\",\".build\",\".gradle\",\".ssh\",\".aws\",\".env\",\".npmrc\",\".pypirc\",\".netrc\"]",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-project-slug-pattern",
    "category": "config",
    "key": "validation.project.slug_pattern=\"^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$\"",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-source-allow-utf8-edits-only",
    "category": "config",
    "key": "validation.source.allow_utf8_edits_only=true",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "config-validation-source-require-original-sha256",
    "category": "config",
    "key": "validation.source.require_original_sha256=true",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "derby-addendum-invalid",
    "category": "derby_v2",
    "key": "malformed-exchanges-rejected-by-method",
    "fixture": "contracts/derby/fixtures/invalid.ndjson",
    "test": "scripts/validate_contract_schemas.py"
  },
  {
    "id": "derby-addendum-schema",
    "category": "derby_v2",
    "key": "strict-addendum-schema",
    "fixture": "contracts/derby/derby-addendum-v1.schema.json",
    "test": "scripts/validate_contract_schemas.py"
  },
  {
    "id": "derby-addendum-valid",
    "category": "derby_v2",
    "key": "method-results-typed-failures-replay-and-pages",
    "fixture": "contracts/derby/fixtures/valid.ndjson",
    "test": "scripts/validate_contract_schemas.py"
  },
  {
    "id": "derby-blobs-openapi",
    "category": "derby_v2",
    "key": "https-blob-transfer-contract",
    "fixture": "contracts/derby/blobs.openapi.yaml",
    "test": "scripts/validate_contract_schemas.py"
  },
  {
    "id": "derby-blobs-reserve-media-type",
    "category": "derby_v2",
    "key": "reservation-accepts-mixed-case-mime-and-returns-normalized-media-type",
    "fixture": "contracts/derby/fixtures/reserve-mixed-case-media.json",
    "test": "scripts/validate_contract_schemas.py"
  },
  {
    "id": "event-events-invalid-hidden-reasoning-json",
    "category": "event",
    "key": "events/invalid/hidden-reasoning.json",
    "fixture": "contracts/fixtures/events/invalid/hidden-reasoning.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-invalid-private-encrypted-content-json",
    "category": "event",
    "key": "events/invalid/private-encrypted-content.json",
    "fixture": "contracts/fixtures/events/invalid/private-encrypted-content.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-invalid-private-reasoning-json",
    "category": "event",
    "key": "events/invalid/private-reasoning.json",
    "fixture": "contracts/fixtures/events/invalid/private-reasoning.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-invalid-private-thinking-json",
    "category": "event",
    "key": "events/invalid/private-thinking.json",
    "fixture": "contracts/fixtures/events/invalid/private-thinking.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-invalid-unknown-type-json",
    "category": "event",
    "key": "events/invalid/unknown-type.json",
    "fixture": "contracts/fixtures/events/invalid/unknown-type.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-answer-delta-json",
    "category": "event",
    "key": "events/valid/answer_delta.json",
    "fixture": "contracts/fixtures/events/valid/answer_delta.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-answer-end-json",
    "category": "event",
    "key": "events/valid/answer_end.json",
    "fixture": "contracts/fixtures/events/valid/answer_end.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-answer-start-json",
    "category": "event",
    "key": "events/valid/answer_start.json",
    "fixture": "contracts/fixtures/events/valid/answer_start.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-approval-requested-json",
    "category": "event",
    "key": "events/valid/approval_requested.json",
    "fixture": "contracts/fixtures/events/valid/approval_requested.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-approval-resolved-json",
    "category": "event",
    "key": "events/valid/approval_resolved.json",
    "fixture": "contracts/fixtures/events/valid/approval_resolved.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-artifact-created-json",
    "category": "event",
    "key": "events/valid/artifact_created.json",
    "fixture": "contracts/fixtures/events/valid/artifact_created.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-job-snapshot-json",
    "category": "event",
    "key": "events/valid/job_snapshot.json",
    "fixture": "contracts/fixtures/events/valid/job_snapshot.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-job-state-json",
    "category": "event",
    "key": "events/valid/job_state.json",
    "fixture": "contracts/fixtures/events/valid/job_state.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-reasoning-summary-delta-json",
    "category": "event",
    "key": "events/valid/reasoning_summary_delta.json",
    "fixture": "contracts/fixtures/events/valid/reasoning_summary_delta.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-reasoning-summary-end-json",
    "category": "event",
    "key": "events/valid/reasoning_summary_end.json",
    "fixture": "contracts/fixtures/events/valid/reasoning_summary_end.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-reasoning-summary-start-json",
    "category": "event",
    "key": "events/valid/reasoning_summary_start.json",
    "fixture": "contracts/fixtures/events/valid/reasoning_summary_start.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-tool-end-json",
    "category": "event",
    "key": "events/valid/tool_end.json",
    "fixture": "contracts/fixtures/events/valid/tool_end.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-tool-start-json",
    "category": "event",
    "key": "events/valid/tool_start.json",
    "fixture": "contracts/fixtures/events/valid/tool_start.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-tool-update-json",
    "category": "event",
    "key": "events/valid/tool_update.json",
    "fixture": "contracts/fixtures/events/valid/tool_update.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "event-events-valid-ui-block-created-json",
    "category": "event",
    "key": "events/valid/ui_block_created.json",
    "fixture": "contracts/fixtures/events/valid/ui_block_created.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "idem-approveapproval-first-execution",
    "category": "idempotency",
    "key": "approveApproval|first_execution|200|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-approveapproval-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "approveApproval|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-approveapproval-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "approveApproval|same_key_same_payload_replay|200|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-canceljob-first-execution",
    "category": "idempotency",
    "key": "cancelJob|first_execution|202|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-canceljob-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "cancelJob|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-canceljob-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "cancelJob|same_key_same_payload_replay|202|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createapprovalrequest-first-execution",
    "category": "idempotency",
    "key": "createApprovalRequest|first_execution|201|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createapprovalrequest-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "createApprovalRequest|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createapprovalrequest-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "createApprovalRequest|same_key_same_payload_replay|201|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversation-first-execution",
    "category": "idempotency",
    "key": "createConversation|first_execution|201|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversation-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "createConversation|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversation-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "createConversation|same_key_same_payload_replay|201|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationfork-first-execution",
    "category": "idempotency",
    "key": "createConversationFork|first_execution|201|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationfork-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "createConversationFork|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationfork-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "createConversationFork|same_key_same_payload_replay|201|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationjob-first-execution",
    "category": "idempotency",
    "key": "createConversationJob|first_execution|202|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationjob-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "createConversationJob|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationjob-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "createConversationJob|same_key_same_payload_replay|202|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationpromotion-first-execution",
    "category": "idempotency",
    "key": "createConversationPromotion|first_execution|201|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationpromotion-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "createConversationPromotion|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-createconversationpromotion-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "createConversationPromotion|same_key_same_payload_replay|201|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-executeapproval-first-execution",
    "category": "idempotency",
    "key": "executeApproval|first_execution|200|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-executeapproval-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "executeApproval|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-executeapproval-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "executeApproval|same_key_same_payload_replay|200|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-patchprojectsourcefile-first-execution",
    "category": "idempotency",
    "key": "patchProjectSourceFile|first_execution|200|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-patchprojectsourcefile-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "patchProjectSourceFile|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-patchprojectsourcefile-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "patchProjectSourceFile|same_key_same_payload_replay|200|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-rejectapproval-first-execution",
    "category": "idempotency",
    "key": "rejectApproval|first_execution|200|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-rejectapproval-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "rejectApproval|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-rejectapproval-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "rejectApproval|same_key_same_payload_replay|200|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-reserveupload-first-execution",
    "category": "idempotency",
    "key": "reserveUpload|first_execution|201|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-reserveupload-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "reserveUpload|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-reserveupload-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "reserveUpload|same_key_same_payload_replay|201|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-retryjob-first-execution",
    "category": "idempotency",
    "key": "retryJob|first_execution|202|success|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-retryjob-same-key-different-payload-conflict",
    "category": "idempotency",
    "key": "retryJob|same_key_different_payload_conflict|409|idempotency_key_conflict|replayed=false",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "idem-retryjob-same-key-same-payload-replay",
    "category": "idempotency",
    "key": "retryJob|same_key_same_payload_replay|202|success|replayed=true",
    "fixture": "contracts/fixtures/api/shared/idempotency-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "stage10-conversation-active-unread",
    "category": "stage10_behavior",
    "key": "ios.conversation.per-conversation-active-and-unread-state",
    "fixture": "contracts/fixtures/api/valid/pagination-conversations.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-create-rollback",
    "category": "stage10_behavior",
    "key": "ios.conversation.provisional-create-success-and-rollback",
    "fixture": "contracts/fixtures/api/valid/create-conversation.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-empty-assistant",
    "category": "stage10_behavior",
    "key": "ios.conversation.answer-start-no-empty-assistant-bubble",
    "fixture": "contracts/fixtures/events/valid/answer_start.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-job-controls",
    "category": "stage10_behavior",
    "key": "ios.conversation.submit-cancel-retry-lane-state",
    "fixture": "contracts/fixtures/api/valid/create-job.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-model-compatibility",
    "category": "stage10_behavior",
    "key": "ios.api.additive-response-fields-strict-enums-and-hidden-reasoning-refusal",
    "fixture": "contracts/fixtures/api/valid/create-conversation.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-notification-long-message",
    "category": "stage10_behavior",
    "key": "ios.conversation.foreground-notification-deferral-terminal-transition-and-long-markdown",
    "fixture": "contracts/fixtures/api/valid/get-job.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-post-boundaries",
    "category": "stage10_behavior",
    "key": "ios.api.auth-idempotency-body-exact-status-and-bounded-post-response",
    "fixture": "contracts/fixtures/api/valid/create-job.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-promotion-context",
    "category": "stage10_behavior",
    "key": "ios.conversation.pi-promotion-preview-and-confirmation-context",
    "fixture": "contracts/fixtures/api/valid/promotion-preview.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-selection-guard",
    "category": "stage10_behavior",
    "key": "ios.conversation.authoritative-history-selection-generation-guard",
    "fixture": "contracts/fixtures/api/valid/pagination-conversations.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-selectors-fork",
    "category": "stage10_behavior",
    "key": "ios.conversation.capability-selectors-locked-settings-and-fork",
    "fixture": "contracts/fixtures/api/valid/runtime-capabilities.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage10-conversation-stream-poll",
    "category": "stage10_behavior",
    "key": "ios.conversation.stream-poll-convergence-no-duplicate-assistant",
    "fixture": "contracts/fixtures/events/valid/answer_delta.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage11-attachment-durability",
    "category": "stage11_behavior",
    "key": "ios.attachments.bounded-retry-relaunch-status-reconciliation-and-redacted-state",
    "fixture": "docs/operations/stage5-content.md",
    "test": "ios/DerbyCoreTests/AttachmentTransferTests.swift",
    "swift_test": "ios/DerbyCoreTests/AttachmentTransferTests.swift"
  },
  {
    "id": "stage11-attachment-sources",
    "category": "stage11_behavior",
    "key": "ios.attachments.document-photo-camera-scanner-file-backed-private-preparation",
    "fixture": "contracts/openapi.yaml",
    "test": "ios/DerbyApp/AttachmentSources.swift"
  },
  {
    "id": "stage11-attachment-submit",
    "category": "stage11_behavior",
    "key": "ios.attachments.submit-existing-upload-ids-and-clean-persisted-batch-only-after-202",
    "fixture": "contracts/fixtures/api/valid/create-job.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage11-media-artifact-download",
    "category": "stage11_behavior",
    "key": "ios.media-and-artifacts.authenticated-inline-bounded-single-range-download-and-redirect-refusal",
    "fixture": "contracts/openapi.yaml",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage11-transcript-attachments-media",
    "category": "stage11_behavior",
    "key": "ios.chat.authoritative-attachment-chips-and-bounded-media-reference-projection",
    "fixture": "contracts/ui-blocks.schema.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage12-generated-ui-historical-replay",
    "category": "stage12_behavior",
    "key": "ios.generated-ui.authoritative-history-and-sse-replay-remain-inert",
    "fixture": "contracts/fixtures/events/valid/ui_block_created.json",
    "test": "ios/DerbyCoreTests/ConversationStateTests.swift",
    "swift_test": "ios/DerbyCoreTests/ConversationStateTests.swift"
  },
  {
    "id": "stage12-generated-ui-inert-bounded",
    "category": "stage12_behavior",
    "key": "ios.generated-ui.validated-bounded-action-preview-and-context-binding",
    "fixture": "contracts/ui-blocks.schema.json",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-approval-authoritative-refresh",
    "category": "stage12_behavior",
    "key": "ios.work.approval-failures-refresh-authoritative-state",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-approval-separate-execute",
    "category": "stage12_behavior",
    "key": "ios.work.exact-local-review-request-approve-and-explicit-execute-are-separate",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-confined-source-requests",
    "category": "stage12_behavior",
    "key": "ios.work.confined-source-path-search-and-text-request-bounds",
    "fixture": "contracts/openapi.yaml",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-owner-edit-stale-retention",
    "category": "stage12_behavior",
    "key": "ios.work.owner-direct-edit-conflict-retains-dirty-text",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-owner-edit-success",
    "category": "stage12_behavior",
    "key": "ios.work.owner-direct-edit-result-identity-truncated-refusal-and-git-refresh",
    "fixture": "contracts/fixtures/api/valid/source-edit.json",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-project-read-projection",
    "category": "stage12_behavior",
    "key": "ios.work.project-status-ledger-tasks-source-and-git-read-projection",
    "fixture": "contracts/openapi.yaml",
    "test": "ios/DerbyCoreTests/WorkTests.swift",
    "swift_test": "ios/DerbyCoreTests/WorkTests.swift"
  },
  {
    "id": "stage12-work-transport-contracts",
    "category": "stage12_behavior",
    "key": "ios.work.frozen-routes-bodies-statuses-fixtures-and-current-keychain-token",
    "fixture": "contracts/fixtures/api/valid/project-detail.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage13-service-network-inspection",
    "category": "stage13_behavior",
    "key": "network.tailscale-serve-target-rollback-reset-and-loopback-listener-inspection",
    "fixture": "docs/decisions/0001-deployment-baseline.md",
    "test": "bridge/cmd/derbyd/service_commands_test.go"
  },
  {
    "id": "stage13-service-render-install",
    "category": "stage13_behavior",
    "key": "service.per-user-launchagent-and-systemd-user-render-activate-update-restart-drift-and-rollback",
    "fixture": "contracts/fixtures/platform/systemd/derby.service",
    "test": "bridge/cmd/derbyd/service_commands_test.go"
  },
  {
    "id": "stage13-service-runtime-path",
    "category": "stage13_behavior",
    "key": "service.verified-avenor-opencode-path-and-minimal-child-search-path",
    "fixture": "contracts/fixtures/platform/launchd/derby-agent.plist",
    "test": "bridge/cmd/derbyd/service_commands_test.go"
  },
  {
    "id": "stage13-token-child-environment",
    "category": "stage13_behavior",
    "key": "auth.owner-token-removed-from-service-avenor-and-opencode-child-environments",
    "fixture": "docs/operations/stage13-packaging-network.md",
    "test": "bridge/internal/platform/environment_test.go"
  },
  {
    "id": "stage13-token-durable-rotation",
    "category": "stage13_behavior",
    "key": "auth.owner-token-csprng-digest-restart-rollback-and-generation-invalidation",
    "fixture": "docs/operations/stage13-packaging-network.md",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage13-token-terminal-output",
    "category": "stage13_behavior",
    "key": "auth.owner-token-plaintext-output-requires-os-terminal-before-mutation",
    "fixture": "docs/operations/stage13-packaging-network.md",
    "test": "bridge/cmd/derbyd/service_commands_test.go"
  },
  {
    "id": "stage14-backup-cli-dry-apply",
    "category": "stage14_behavior",
    "key": "backup.dry-run-nonmutation-and-verified-private-apply",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/cmd/derbyd/backup_restore_commands_test.go"
  },
  {
    "id": "stage14-backup-quiesce-timeout",
    "category": "stage14_behavior",
    "key": "backup.noisy-job-upload-artifact-timeout-aborts-and-reopens-admission",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/internal/store/safety_stage14_test.go"
  },
  {
    "id": "stage14-failure-clock-pressure",
    "category": "stage14_failure",
    "key": "failure.clock-rollback-and-bounded-stream-subscriber-pressure-remain-fail-closed",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/internal/store/safety_stage14_test.go",
    "swift_test": "ios/DerbyCoreTests/AttachmentTransferTests.swift"
  },
  {
    "id": "stage14-failure-disk-runtime",
    "category": "stage14_failure",
    "key": "failure.disk-full-read-only-and-ownership-persistence-errors-do-not-publish-partial-state",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/internal/store/safety_stage14_test.go"
  },
  {
    "id": "stage14-failure-job-recovery",
    "category": "stage14_failure",
    "key": "failure.bridge-kill-job-launch-working-cancelling-reconciles-without-replay",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage14-failure-journal-compaction",
    "category": "stage14_failure",
    "key": "failure.journal-compaction-rotation-limits-and-corruption-remain-recoverable",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/events/types_test.go"
  },
  {
    "id": "stage14-failure-network-avenor",
    "category": "stage14_failure",
    "key": "failure.network-flap-and-avenor-exit-converge-through-authoritative-recovery",
    "fixture": "docs/decisions/0002-avenor-runtime-boundary.md",
    "test": "bridge/internal/api/runtime_jobs_test.go",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage14-failure-store-atomic",
    "category": "stage14_failure",
    "key": "failure.atomic-store-and-ndjson-refuse-partial-or-interior-corrupt-state",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/primitives_test.go"
  },
  {
    "id": "stage14-failure-upload-recovery",
    "category": "stage14_failure",
    "key": "failure.upload-short-long-interrupted-published-and-sweep-transitions-recover",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage14-restore-approval-ownership",
    "category": "stage14_behavior",
    "key": "restore.activation-invalidates-unconsumed-approvals-and-source-process-ownership",
    "fixture": "contracts/fixtures/stores/v1/approvals.valid.json",
    "test": "bridge/internal/store/safety_stage14_test.go"
  },
  {
    "id": "stage14-restore-atomic-activation",
    "category": "stage14_behavior",
    "key": "restore.verified-sibling-atomic-root-rename-and-epoch-increment",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/internal/store/safety_stage14_test.go"
  },
  {
    "id": "stage14-restore-bootstrap",
    "category": "stage14_behavior",
    "key": "restore.activated-target-is-valid-runtime-state-and-serves-api",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/api/stage14_restore_test.go"
  },
  {
    "id": "stage14-restore-corruption-bounds",
    "category": "stage14_behavior",
    "key": "restore.hash-catalog-ndjson-wal-mode-symlink-and-resource-bounds-fail-before-target",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/internal/store/safety_stage14_test.go"
  },
  {
    "id": "stage14-restore-fencing",
    "category": "stage14_behavior",
    "key": "restore.tailscale-source-default-https-port-backend-unavailable-absent-target-and-concurrent-publication-refusal",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/cmd/derbyd/backup_restore_commands_test.go"
  },
  {
    "id": "stage14-restore-rollback",
    "category": "stage14_behavior",
    "key": "restore.copy-activation-and-cleanup-failures-rollback-or-return-restore-rollback",
    "fixture": "docs/operations/stage14-backup-restore.md",
    "test": "bridge/internal/store/safety_stage14_test.go"
  },
  {
    "id": "stage2-api-canceljob-200-success",
    "category": "stage2_api",
    "key": "cancelJob|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-canceljob-202-success",
    "category": "stage2_api",
    "key": "cancelJob|202|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-canceljob-401-unauthenticated",
    "category": "stage2_api",
    "key": "cancelJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-canceljob-404-not-found",
    "category": "stage2_api",
    "key": "cancelJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-canceljob-409-idempotency-key-conflict",
    "category": "stage2_api",
    "key": "cancelJob|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversation-201-success",
    "category": "stage2_api",
    "key": "createConversation|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversation-400-invalid-idempotency-key",
    "category": "stage2_api",
    "key": "createConversation|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversation-400-invalid-request",
    "category": "stage2_api",
    "key": "createConversation|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversation-401-unauthenticated",
    "category": "stage2_api",
    "key": "createConversation|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversation-409-idempotency-key-conflict",
    "category": "stage2_api",
    "key": "createConversation|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversation-422-capability-unavailable",
    "category": "stage2_api",
    "key": "createConversation|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-createconversation-422-incompatible-selection",
    "category": "stage2_api",
    "key": "createConversation|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-createconversation-503-backend-unavailable",
    "category": "stage2_api",
    "key": "createConversation|503|backend_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-createconversation-503-service-unavailable",
    "category": "stage2_api",
    "key": "createConversation|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-202-success",
    "category": "stage2_api",
    "key": "createConversationJob|202|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-400-invalid-idempotency-key",
    "category": "stage2_api",
    "key": "createConversationJob|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-400-invalid-request",
    "category": "stage2_api",
    "key": "createConversationJob|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-401-unauthenticated",
    "category": "stage2_api",
    "key": "createConversationJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-404-not-found",
    "category": "stage2_api",
    "key": "createConversationJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-409-conversation-locked",
    "category": "stage2_api",
    "key": "createConversationJob|409|conversation_locked",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-409-idempotency-key-conflict",
    "category": "stage2_api",
    "key": "createConversationJob|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-409-state-conflict",
    "category": "stage2_api",
    "key": "createConversationJob|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-413-request-too-large",
    "category": "stage2_api",
    "key": "createConversationJob|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-422-capability-unavailable",
    "category": "stage2_api",
    "key": "createConversationJob|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-422-incompatible-selection",
    "category": "stage2_api",
    "key": "createConversationJob|422|incompatible_selection",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-503-backend-unavailable",
    "category": "stage2_api",
    "key": "createConversationJob|503|backend_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-createconversationjob-503-service-unavailable",
    "category": "stage2_api",
    "key": "createConversationJob|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-getbackendinstance-200-success",
    "category": "stage2_api",
    "key": "getBackendInstance|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getbackendinstance-401-unauthenticated",
    "category": "stage2_api",
    "key": "getBackendInstance|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getbackendinstance-404-not-found",
    "category": "stage2_api",
    "key": "getBackendInstance|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getconversation-200-success",
    "category": "stage2_api",
    "key": "getConversation|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getconversation-401-unauthenticated",
    "category": "stage2_api",
    "key": "getConversation|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getconversation-404-not-found",
    "category": "stage2_api",
    "key": "getConversation|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-gethealth-200-success",
    "category": "stage2_api",
    "key": "getHealth|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-gethealth-503-service-unavailable",
    "category": "stage2_api",
    "key": "getHealth|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getjob-200-success",
    "category": "stage2_api",
    "key": "getJob|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getjob-401-unauthenticated",
    "category": "stage2_api",
    "key": "getJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getjob-404-not-found",
    "category": "stage2_api",
    "key": "getJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getrunpreset-200-success",
    "category": "stage2_api",
    "key": "getRunPreset|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getrunpreset-401-unauthenticated",
    "category": "stage2_api",
    "key": "getRunPreset|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getrunpreset-404-not-found",
    "category": "stage2_api",
    "key": "getRunPreset|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getsystem-200-success",
    "category": "stage2_api",
    "key": "getSystem|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getsystem-401-unauthenticated",
    "category": "stage2_api",
    "key": "getSystem|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-getsystem-503-service-unavailable",
    "category": "stage2_api",
    "key": "getSystem|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listbackendinstances-200-success",
    "category": "stage2_api",
    "key": "listBackendInstances|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listbackendinstances-400-invalid-pagination",
    "category": "stage2_api",
    "key": "listBackendInstances|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listbackendinstances-400-invalid-request",
    "category": "stage2_api",
    "key": "listBackendInstances|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listbackendinstances-401-unauthenticated",
    "category": "stage2_api",
    "key": "listBackendInstances|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationjobs-200-success",
    "category": "stage2_api",
    "key": "listConversationJobs|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationjobs-400-invalid-pagination",
    "category": "stage2_api",
    "key": "listConversationJobs|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationjobs-400-invalid-request",
    "category": "stage2_api",
    "key": "listConversationJobs|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationjobs-401-unauthenticated",
    "category": "stage2_api",
    "key": "listConversationJobs|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationjobs-404-not-found",
    "category": "stage2_api",
    "key": "listConversationJobs|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationmessages-200-success",
    "category": "stage2_api",
    "key": "listConversationMessages|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationmessages-400-invalid-pagination",
    "category": "stage2_api",
    "key": "listConversationMessages|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationmessages-400-invalid-request",
    "category": "stage2_api",
    "key": "listConversationMessages|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationmessages-401-unauthenticated",
    "category": "stage2_api",
    "key": "listConversationMessages|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversationmessages-404-not-found",
    "category": "stage2_api",
    "key": "listConversationMessages|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversations-200-success",
    "category": "stage2_api",
    "key": "listConversations|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversations-400-invalid-pagination",
    "category": "stage2_api",
    "key": "listConversations|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversations-400-invalid-request",
    "category": "stage2_api",
    "key": "listConversations|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listconversations-401-unauthenticated",
    "category": "stage2_api",
    "key": "listConversations|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listjobs-200-success",
    "category": "stage2_api",
    "key": "listJobs|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listjobs-400-invalid-pagination",
    "category": "stage2_api",
    "key": "listJobs|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listjobs-400-invalid-request",
    "category": "stage2_api",
    "key": "listJobs|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listjobs-401-unauthenticated",
    "category": "stage2_api",
    "key": "listJobs|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listrunpresets-200-success",
    "category": "stage2_api",
    "key": "listRunPresets|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listrunpresets-400-invalid-pagination",
    "category": "stage2_api",
    "key": "listRunPresets|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listrunpresets-400-invalid-request",
    "category": "stage2_api",
    "key": "listRunPresets|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listrunpresets-401-unauthenticated",
    "category": "stage2_api",
    "key": "listRunPresets|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listruntimecapabilities-200-success",
    "category": "stage2_api",
    "key": "listRuntimeCapabilities|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listruntimecapabilities-401-unauthenticated",
    "category": "stage2_api",
    "key": "listRuntimeCapabilities|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-listruntimecapabilities-503-service-unavailable",
    "category": "stage2_api",
    "key": "listRuntimeCapabilities|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-retryjob-202-success",
    "category": "stage2_api",
    "key": "retryJob|202|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-api-retryjob-401-unauthenticated",
    "category": "stage2_api",
    "key": "retryJob|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-retryjob-404-not-found",
    "category": "stage2_api",
    "key": "retryJob|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-retryjob-409-idempotency-key-conflict",
    "category": "stage2_api",
    "key": "retryJob|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-retryjob-409-state-conflict",
    "category": "stage2_api",
    "key": "retryJob|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-api-retryjob-422-capability-unavailable",
    "category": "stage2_api",
    "key": "retryJob|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/catalog_matrix_test.go"
  },
  {
    "id": "stage2-auth-bearer",
    "category": "stage2_behavior",
    "key": "auth.constant-time-bearer-and-minimum-strength",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/auth/bearer_test.go"
  },
  {
    "id": "stage2-config-strict-load",
    "category": "stage2_behavior",
    "key": "config.strict-json-and-loopback-only",
    "fixture": "contracts/fixtures/config/valid/defaults.json",
    "test": "bridge/internal/config/config_test.go"
  },
  {
    "id": "stage2-http-limits",
    "category": "stage2_behavior",
    "key": "http.body-framing-timeouts-and-concurrency",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/api/server_test.go"
  },
  {
    "id": "stage2-http-redaction",
    "category": "stage2_behavior",
    "key": "http.structured-logs-redact-authorization",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/server_test.go"
  },
  {
    "id": "stage2-http-request-id",
    "category": "stage2_behavior",
    "key": "http.request-id-and-stable-envelopes",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/server_test.go"
  },
  {
    "id": "stage2-http-shutdown",
    "category": "stage2_behavior",
    "key": "http.graceful-shutdown-retains-lock-until-drained",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/api/server_test.go"
  },
  {
    "id": "stage2-presets-owner-cli",
    "category": "stage2_behavior",
    "key": "presets.local-owner-exclusive-cli",
    "fixture": "contracts/fixtures/stores/v1/run-presets.valid.json",
    "test": "bridge/cmd/derbyd/main_test.go"
  },
  {
    "id": "stage2-store-atomic-json",
    "category": "stage2_behavior",
    "key": "store.atomic-json-rmw-and-private-modes",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/primitives_test.go"
  },
  {
    "id": "stage2-store-catalog-transaction",
    "category": "stage2_behavior",
    "key": "store.catalog-wal-roll-forward-and-idempotency-replay",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage2-store-exclusive-lock",
    "category": "stage2_behavior",
    "key": "store.exclusive-state-root-lock",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/primitives_test.go"
  },
  {
    "id": "stage2-store-ndjson",
    "category": "stage2_behavior",
    "key": "store.ndjson-partial-tail-recovery-midfile-refusal",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/primitives_test.go"
  },
  {
    "id": "stage2-store-permissions",
    "category": "stage2_behavior",
    "key": "store.permission-dry-run-snapshot-and-idempotent-apply",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/safety_test.go"
  },
  {
    "id": "stage2-store-restore",
    "category": "stage2_behavior",
    "key": "store.quiesced-verified-nondestructive-restore",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/safety_test.go"
  },
  {
    "id": "stage2-store-snapshot",
    "category": "stage2_behavior",
    "key": "store.drain-lock-order-manifest-and-hash-verification",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/safety_test.go"
  },
  {
    "id": "stage2-store-startup-validation",
    "category": "stage2_behavior",
    "key": "store.startup-schema-validation-before-serving",
    "fixture": "contracts/fixtures/stores/v1/version.refuse-unsupported-schema.json",
    "test": "bridge/internal/api/catalog_handlers_test.go"
  },
  {
    "id": "stage3-runtime-bounded-drains",
    "category": "stage3_behavior",
    "key": "runtime.noisy-stdout-stderr-and-event-drains-remain-bounded",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/lifecycle/lifecycle_test.go"
  },
  {
    "id": "stage3-runtime-cancellation",
    "category": "stage3_behavior",
    "key": "runtime.terminate-grace-kill-and-reap-sigterm-ignoring-process",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/avenor/adapter_test.go"
  },
  {
    "id": "stage3-runtime-cancellation-api",
    "category": "stage3_behavior",
    "key": "runtime.idempotent-queued-and-active-cancel",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage3-runtime-cross-project-refusal",
    "category": "stage3_behavior",
    "key": "runtime.opencode-cross-project-instance-reuse-refused",
    "fixture": "contracts/fixtures/stores/v1/backends.valid.json",
    "test": "bridge/internal/lifecycle/lifecycle_test.go"
  },
  {
    "id": "stage3-runtime-fork-context",
    "category": "stage3_behavior",
    "key": "runtime.linked-fork-transfers-only-hash-matched-context",
    "fixture": "contracts/fixtures/api/valid/fork.json",
    "test": "bridge/internal/api/linked_conversations_test.go"
  },
  {
    "id": "stage3-runtime-journal-append",
    "category": "stage3_behavior",
    "key": "runtime.append-only-journal-terminal-reserve-and-partial-tail-refusal",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/events/types_test.go"
  },
  {
    "id": "stage3-runtime-journal-projection",
    "category": "stage3_behavior",
    "key": "runtime.bounded-journal-answer-projection-and-authoritative-polling",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage3-runtime-no-fallback",
    "category": "stage3_behavior",
    "key": "runtime.unverified-controls-and-runtime-fallback-fail-closed",
    "fixture": "docs/decisions/0002-avenor-runtime-boundary.md",
    "test": "bridge/internal/avenor/adapter_test.go"
  },
  {
    "id": "stage3-runtime-opencode-binding",
    "category": "stage3_behavior",
    "key": "runtime.project-bound-opencode-instance-health-reuse-and-idle-stop",
    "fixture": "docs/evidence/avenor/2026-07-12-opencode-http-smokes.txt",
    "test": "bridge/internal/lifecycle/lifecycle_test.go"
  },
  {
    "id": "stage3-runtime-persist-before-launch",
    "category": "stage3_behavior",
    "key": "runtime.submission-and-process-ownership-persist-before-launch",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage3-runtime-pi-segments",
    "category": "stage3_behavior",
    "key": "runtime.actual-session-id-segments-and-resume",
    "fixture": "docs/evidence/avenor/2026-07-12-pi-resume.ndjson",
    "test": "bridge/internal/lifecycle/lifecycle_test.go"
  },
  {
    "id": "stage3-runtime-promotion-context",
    "category": "stage3_behavior",
    "key": "runtime.promotion-preview-and-create-recompute-exact-context",
    "fixture": "contracts/fixtures/api/valid/promotion-preview.json",
    "test": "bridge/internal/api/linked_conversations_test.go"
  },
  {
    "id": "stage3-runtime-real-opencode-smoke",
    "category": "stage3_behavior",
    "key": "runtime.real-macos-opencode-adapter-health-answer-and-shutdown",
    "fixture": "docs/evidence/avenor/2026-07-12-derby-stage3-runtime-smoke.txt",
    "test": "bridge/internal/avenor/real_runtime_test.go"
  },
  {
    "id": "stage3-runtime-reconciliation",
    "category": "stage3_behavior",
    "key": "runtime.restart-reconciles-without-prompt-replay",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage3-runtime-structured-boundary",
    "category": "stage3_behavior",
    "key": "runtime.structured-ndjson-jsonrpc-and-hidden-reasoning-refusal",
    "fixture": "docs/evidence/avenor/2026-07-12-control-and-backend-probes.txt",
    "test": "bridge/internal/avenor/adapter_test.go"
  },
  {
    "id": "stage3-scheduler-fifo-global-fairness",
    "category": "stage3_behavior",
    "key": "scheduler.per-conversation-fifo-global-limit-and-round-robin",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/scheduler/scheduler_test.go"
  },
  {
    "id": "stage4-events-frozen-sanitized-payloads",
    "category": "stage4_behavior",
    "key": "events.frozen-answer-summary-tool-approval-artifact-and-inert-ui-payloads",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/events/types_test.go"
  },
  {
    "id": "stage4-journal-compaction-concurrency",
    "category": "stage4_behavior",
    "key": "journal.atomic-compaction-partial-tail-recovery-and-multi-instance-serialization",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/events/types_test.go"
  },
  {
    "id": "stage4-projection-throttle-terminal-flush",
    "category": "stage4_behavior",
    "key": "projection.at-most-four-hz-and-terminal-flush",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage4-sse-auth-snapshot-live-terminal",
    "category": "stage4_behavior",
    "key": "sse.authenticated-initial-snapshot-live-update-and-terminal-close",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/job_events_test.go"
  },
  {
    "id": "stage4-sse-cancel-convergence",
    "category": "stage4_behavior",
    "key": "sse.queued-and-active-cancel-terminal-snapshots",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/api/job_events_test.go"
  },
  {
    "id": "stage4-sse-keepalive-write-bound",
    "category": "stage4_behavior",
    "key": "sse.keepalive-refreshes-bounded-per-write-deadline",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/api/job_events_test.go"
  },
  {
    "id": "stage4-sse-recovery-convergence",
    "category": "stage4_behavior",
    "key": "sse.restart-recovery-persists-terminal-snapshot",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/api/runtime_jobs_test.go"
  },
  {
    "id": "stage4-sse-replay-reset-rotation",
    "category": "stage4_behavior",
    "key": "sse.retained-cursor-replay-stale-reset-and-stream-rotation",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/events/types_test.go"
  },
  {
    "id": "stage4-sse-slow-client-bounds",
    "category": "stage4_behavior",
    "key": "sse.global-subscriber-cap-bounded-queues-and-overflow-disconnect",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/events/hub_test.go"
  },
  {
    "id": "stage4-transport-oracle-drop-reconnect-poll",
    "category": "stage4_behavior",
    "key": "transport.intentional-drop-reconnect-and-authoritative-poll-fallback",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/cmd/derby-oracle/main_test.go"
  },
  {
    "id": "stage5-api-getartifact-200-success",
    "category": "stage5_api",
    "key": "getArtifact|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-getartifact-206-success",
    "category": "stage5_api",
    "key": "getArtifact|206|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-getartifact-401-unauthenticated",
    "category": "stage5_api",
    "key": "getArtifact|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-getartifact-404-not-found",
    "category": "stage5_api",
    "key": "getArtifact|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-getartifact-416-range-not-satisfiable",
    "category": "stage5_api",
    "key": "getArtifact|416|range_not_satisfiable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-getmedia-200-success",
    "category": "stage5_api",
    "key": "getMedia|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getmedia-206-success",
    "category": "stage5_api",
    "key": "getMedia|206|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getmedia-401-unauthenticated",
    "category": "stage5_api",
    "key": "getMedia|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getmedia-404-not-found",
    "category": "stage5_api",
    "key": "getMedia|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getmedia-416-range-not-satisfiable",
    "category": "stage5_api",
    "key": "getMedia|416|range_not_satisfiable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getupload-200-success",
    "category": "stage5_api",
    "key": "getUpload|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getupload-401-unauthenticated",
    "category": "stage5_api",
    "key": "getUpload|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getupload-404-not-found",
    "category": "stage5_api",
    "key": "getUpload|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-getupload-410-upload-expired",
    "category": "stage5_api",
    "key": "getUpload|410|upload_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-listjobartifacts-200-success",
    "category": "stage5_api",
    "key": "listJobArtifacts|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-listjobartifacts-400-invalid-pagination",
    "category": "stage5_api",
    "key": "listJobArtifacts|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-listjobartifacts-400-invalid-request",
    "category": "stage5_api",
    "key": "listJobArtifacts|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-listjobartifacts-401-unauthenticated",
    "category": "stage5_api",
    "key": "listJobArtifacts|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-listjobartifacts-404-not-found",
    "category": "stage5_api",
    "key": "listJobArtifacts|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-201-success",
    "category": "stage5_api",
    "key": "putUploadContent|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-401-unauthenticated",
    "category": "stage5_api",
    "key": "putUploadContent|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-404-not-found",
    "category": "stage5_api",
    "key": "putUploadContent|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-409-state-conflict",
    "category": "stage5_api",
    "key": "putUploadContent|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-410-upload-expired",
    "category": "stage5_api",
    "key": "putUploadContent|410|upload_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-413-request-too-large",
    "category": "stage5_api",
    "key": "putUploadContent|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-415-unsupported-media-type",
    "category": "stage5_api",
    "key": "putUploadContent|415|unsupported_media_type",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-putuploadcontent-422-upload-length-mismatch",
    "category": "stage5_api",
    "key": "putUploadContent|422|upload_length_mismatch",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-201-success",
    "category": "stage5_api",
    "key": "reserveUpload|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-400-invalid-idempotency-key",
    "category": "stage5_api",
    "key": "reserveUpload|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-400-invalid-request",
    "category": "stage5_api",
    "key": "reserveUpload|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-401-unauthenticated",
    "category": "stage5_api",
    "key": "reserveUpload|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-409-idempotency-key-conflict",
    "category": "stage5_api",
    "key": "reserveUpload|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-413-request-too-large",
    "category": "stage5_api",
    "key": "reserveUpload|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-api-reserveupload-415-unsupported-media-type",
    "category": "stage5_api",
    "key": "reserveUpload|415|unsupported_media_type",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-artifact-api-event",
    "category": "stage5_behavior",
    "key": "artifacts.authenticated-pagination-range-and-durable-live-created-event",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/api/artifacts_test.go"
  },
  {
    "id": "stage5-artifact-private-bounded-recovery",
    "category": "stage5_behavior",
    "key": "artifacts.per-job-private-streaming-limit-idempotency-and-fail-closed-recovery",
    "fixture": "contracts/fixtures/events/valid/artifact_created.json",
    "test": "bridge/internal/artifacts/store_test.go"
  },
  {
    "id": "stage5-attachment-avenor-boundary",
    "category": "stage5_behavior",
    "key": "attachments.installed-avenor-contract-absence-fails-before-process-launch",
    "fixture": "docs/evidence/avenor/2026-07-12-stage5-attachment-boundary.txt",
    "test": "bridge/internal/avenor/adapter_test.go"
  },
  {
    "id": "stage5-attachment-claim-retry-consume",
    "category": "stage5_behavior",
    "key": "attachments.atomic-claim-internal-path-preparation-retry-and-terminal-consumption",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/api/attachments_test.go"
  },
  {
    "id": "stage5-media-auth-range-identity",
    "category": "stage5_behavior",
    "key": "media.authenticated-full-single-range-etag-disposition-and-hash-identity",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-upload-private-publish-restart-sweep",
    "category": "stage5_behavior",
    "key": "uploads.private-fsync-publish-interruption-reconciliation-expiry-and-sweep",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-upload-reservation-idempotency-normalization",
    "category": "stage5_behavior",
    "key": "uploads.idempotent-reservation-and-safe-filename-media-normalization",
    "fixture": "contracts/fixtures/api/valid/reserve-upload.json",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage5-upload-stream-exact-length-mime-bounds",
    "category": "stage5_behavior",
    "key": "uploads.chunked-streaming-exact-short-long-duplicate-and-mime-validation",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/uploads_test.go"
  },
  {
    "id": "stage6-api-getproject-200-success",
    "category": "stage6_api",
    "key": "getProject|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getproject-401-unauthenticated",
    "category": "stage6_api",
    "key": "getProject|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getproject-404-not-found",
    "category": "stage6_api",
    "key": "getProject|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getprojectledgerentry-200-success",
    "category": "stage6_api",
    "key": "getProjectLedgerEntry|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getprojectledgerentry-401-unauthenticated",
    "category": "stage6_api",
    "key": "getProjectLedgerEntry|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getprojectledgerentry-404-not-found",
    "category": "stage6_api",
    "key": "getProjectLedgerEntry|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getprojectstatus-200-success",
    "category": "stage6_api",
    "key": "getProjectStatus|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getprojectstatus-401-unauthenticated",
    "category": "stage6_api",
    "key": "getProjectStatus|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-getprojectstatus-404-not-found",
    "category": "stage6_api",
    "key": "getProjectStatus|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectautomations-200-success",
    "category": "stage6_api",
    "key": "listProjectAutomations|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectautomations-400-invalid-pagination",
    "category": "stage6_api",
    "key": "listProjectAutomations|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectautomations-400-invalid-request",
    "category": "stage6_api",
    "key": "listProjectAutomations|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectautomations-401-unauthenticated",
    "category": "stage6_api",
    "key": "listProjectAutomations|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectautomations-404-not-found",
    "category": "stage6_api",
    "key": "listProjectAutomations|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectledgerentries-200-success",
    "category": "stage6_api",
    "key": "listProjectLedgerEntries|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectledgerentries-400-invalid-pagination",
    "category": "stage6_api",
    "key": "listProjectLedgerEntries|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectledgerentries-400-invalid-request",
    "category": "stage6_api",
    "key": "listProjectLedgerEntries|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectledgerentries-401-unauthenticated",
    "category": "stage6_api",
    "key": "listProjectLedgerEntries|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojectledgerentries-404-not-found",
    "category": "stage6_api",
    "key": "listProjectLedgerEntries|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojects-200-success",
    "category": "stage6_api",
    "key": "listProjects|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojects-400-invalid-pagination",
    "category": "stage6_api",
    "key": "listProjects|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojects-400-invalid-request",
    "category": "stage6_api",
    "key": "listProjects|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojects-401-unauthenticated",
    "category": "stage6_api",
    "key": "listProjects|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojecttasks-200-success",
    "category": "stage6_api",
    "key": "listProjectTasks|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojecttasks-400-invalid-pagination",
    "category": "stage6_api",
    "key": "listProjectTasks|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojecttasks-400-invalid-request",
    "category": "stage6_api",
    "key": "listProjectTasks|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojecttasks-401-unauthenticated",
    "category": "stage6_api",
    "key": "listProjectTasks|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-api-listprojecttasks-404-not-found",
    "category": "stage6_api",
    "key": "listProjectTasks|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-ledger-concurrent-restart",
    "category": "stage6_behavior",
    "key": "ledger.concurrent-append-reindex-and-restart-convergence",
    "fixture": "contracts/fixtures/stores/v1/tasks.valid.json",
    "test": "bridge/internal/ledger/ledger_test.go"
  },
  {
    "id": "stage6-ledger-corruption-refusal",
    "category": "stage6_behavior",
    "key": "ledger.symlink-mode-hash-and-unknown-entry-refusal",
    "fixture": "contracts/fixtures/stores/v1/projects.valid.json",
    "test": "bridge/internal/ledger/ledger_test.go"
  },
  {
    "id": "stage6-ledger-private-append-reindex",
    "category": "stage6_behavior",
    "key": "ledger.private-status-same-day-append-and-generated-metadata",
    "fixture": "contracts/fixtures/stores/v1/projects.valid.json",
    "test": "bridge/internal/ledger/ledger_test.go"
  },
  {
    "id": "stage6-project-collision-refusal",
    "category": "stage6_behavior",
    "key": "projects.slug-case-and-canonical-root-collisions-refused",
    "fixture": "contracts/fixtures/stores/v1/projects.refuse-noncanonical-root.json",
    "test": "bridge/internal/api/project_admin_test.go"
  },
  {
    "id": "stage6-project-context-exact",
    "category": "stage6_behavior",
    "key": "projects.job-linked-hashed-context-persisted-and-launched-exactly",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-project-context-retry",
    "category": "stage6_behavior",
    "key": "projects.retry-snapshots-fresh-authoritative-context",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-project-cross-reference-startup",
    "category": "stage6_behavior",
    "key": "projects.startup-validates-ledger-task-and-automation-references",
    "fixture": "contracts/fixtures/stores/v1/automations.valid.json",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-project-git-context",
    "category": "stage6_behavior",
    "key": "projects.bounded-sanitized-read-only-git-context",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/projects_test.go"
  },
  {
    "id": "stage6-project-owner-cli",
    "category": "stage6_behavior",
    "key": "projects.local-owner-canonical-add-list-remove",
    "fixture": "contracts/fixtures/stores/v1/projects.valid.json",
    "test": "bridge/cmd/derbyd/project_commands_test.go"
  },
  {
    "id": "stage6-project-remove-nondestructive",
    "category": "stage6_behavior",
    "key": "projects.removal-archives-ledger-and-preserves-source",
    "fixture": "contracts/fixtures/stores/v1/projects.valid.json",
    "test": "bridge/internal/api/project_admin_test.go"
  },
  {
    "id": "stage7-api-getprojectgitdiff-200-success",
    "category": "stage7_api",
    "key": "getProjectGitDiff|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitdiff-400-invalid-request",
    "category": "stage7_api",
    "key": "getProjectGitDiff|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitdiff-401-unauthenticated",
    "category": "stage7_api",
    "key": "getProjectGitDiff|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitdiff-404-not-found",
    "category": "stage7_api",
    "key": "getProjectGitDiff|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitdiff-422-capability-unavailable",
    "category": "stage7_api",
    "key": "getProjectGitDiff|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitdiff-422-path-not-allowed",
    "category": "stage7_api",
    "key": "getProjectGitDiff|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitstatus-200-success",
    "category": "stage7_api",
    "key": "getProjectGitStatus|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitstatus-401-unauthenticated",
    "category": "stage7_api",
    "key": "getProjectGitStatus|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitstatus-404-not-found",
    "category": "stage7_api",
    "key": "getProjectGitStatus|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectgitstatus-422-capability-unavailable",
    "category": "stage7_api",
    "key": "getProjectGitStatus|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectsourcefile-200-success",
    "category": "stage7_api",
    "key": "getProjectSourceFile|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectsourcefile-400-invalid-request",
    "category": "stage7_api",
    "key": "getProjectSourceFile|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectsourcefile-401-unauthenticated",
    "category": "stage7_api",
    "key": "getProjectSourceFile|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectsourcefile-404-not-found",
    "category": "stage7_api",
    "key": "getProjectSourceFile|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectsourcefile-422-content-too-large",
    "category": "stage7_api",
    "key": "getProjectSourceFile|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-getprojectsourcefile-422-path-not-allowed",
    "category": "stage7_api",
    "key": "getProjectSourceFile|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitbranches-200-success",
    "category": "stage7_api",
    "key": "listProjectGitBranches|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitbranches-401-unauthenticated",
    "category": "stage7_api",
    "key": "listProjectGitBranches|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitbranches-404-not-found",
    "category": "stage7_api",
    "key": "listProjectGitBranches|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitlog-200-success",
    "category": "stage7_api",
    "key": "listProjectGitLog|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitlog-400-invalid-pagination",
    "category": "stage7_api",
    "key": "listProjectGitLog|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitlog-400-invalid-request",
    "category": "stage7_api",
    "key": "listProjectGitLog|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitlog-401-unauthenticated",
    "category": "stage7_api",
    "key": "listProjectGitLog|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectgitlog-404-not-found",
    "category": "stage7_api",
    "key": "listProjectGitLog|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectsourceentries-200-success",
    "category": "stage7_api",
    "key": "listProjectSourceEntries|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectsourceentries-400-invalid-pagination",
    "category": "stage7_api",
    "key": "listProjectSourceEntries|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectsourceentries-400-invalid-request",
    "category": "stage7_api",
    "key": "listProjectSourceEntries|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectsourceentries-401-unauthenticated",
    "category": "stage7_api",
    "key": "listProjectSourceEntries|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectsourceentries-404-not-found",
    "category": "stage7_api",
    "key": "listProjectSourceEntries|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-listprojectsourceentries-422-path-not-allowed",
    "category": "stage7_api",
    "key": "listProjectSourceEntries|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-searchprojectsource-200-success",
    "category": "stage7_api",
    "key": "searchProjectSource|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-searchprojectsource-400-invalid-request",
    "category": "stage7_api",
    "key": "searchProjectSource|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-searchprojectsource-401-unauthenticated",
    "category": "stage7_api",
    "key": "searchProjectSource|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-searchprojectsource-404-not-found",
    "category": "stage7_api",
    "key": "searchProjectSource|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-searchprojectsource-422-invalid-search-pattern",
    "category": "stage7_api",
    "key": "searchProjectSource|422|invalid_search_pattern",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-api-searchprojectsource-422-path-not-allowed",
    "category": "stage7_api",
    "key": "searchProjectSource|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-git-malicious-names-output-bounds",
    "category": "stage7_behavior",
    "key": "git.malicious-names-and-bounded-status-diff-log-output",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/git/runner_test.go"
  },
  {
    "id": "stage7-git-read-api",
    "category": "stage7_behavior",
    "key": "git.authenticated-status-diff-branches-log-frozen-shapes",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-git-sanitized-runner",
    "category": "stage7_behavior",
    "key": "git.fixed-executable-no-shell-pager-hook-helper-textconv-or-submodule",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/git/runner_test.go"
  },
  {
    "id": "stage7-source-component-swap",
    "category": "stage7_behavior",
    "key": "source.component-swap-never-escapes-open-root",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/source/browser_test.go"
  },
  {
    "id": "stage7-source-descriptor-confinement",
    "category": "stage7_behavior",
    "key": "source.descriptor-rooted-no-symlink-list-and-read",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/source/browser_test.go"
  },
  {
    "id": "stage7-source-search-bounds",
    "category": "stage7_behavior",
    "key": "source.literal-regex-glob-time-file-and-match-bounds",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage7-source-sensitive-and-content-limits",
    "category": "stage7_behavior",
    "key": "source.credentials-build-binary-and-oversized-content-refused",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "stage8-api-approveapproval-200-success",
    "category": "stage8_api",
    "key": "approveApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-401-unauthenticated",
    "category": "stage8_api",
    "key": "approveApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-404-not-found",
    "category": "stage8_api",
    "key": "approveApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-409-idempotency-key-conflict",
    "category": "stage8_api",
    "key": "approveApproval|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-409-state-conflict",
    "category": "stage8_api",
    "key": "approveApproval|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-410-approval-expired",
    "category": "stage8_api",
    "key": "approveApproval|410|approval_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-422-approval-consumed",
    "category": "stage8_api",
    "key": "approveApproval|422|approval_consumed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-approveapproval-422-approval-stale",
    "category": "stage8_api",
    "key": "approveApproval|422|approval_stale",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-201-success",
    "category": "stage8_api",
    "key": "createApprovalRequest|201|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-400-invalid-idempotency-key",
    "category": "stage8_api",
    "key": "createApprovalRequest|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-400-invalid-request",
    "category": "stage8_api",
    "key": "createApprovalRequest|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-401-unauthenticated",
    "category": "stage8_api",
    "key": "createApprovalRequest|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-404-not-found",
    "category": "stage8_api",
    "key": "createApprovalRequest|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-409-idempotency-key-conflict",
    "category": "stage8_api",
    "key": "createApprovalRequest|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-409-stale-content",
    "category": "stage8_api",
    "key": "createApprovalRequest|409|stale_content",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-409-stale-head",
    "category": "stage8_api",
    "key": "createApprovalRequest|409|stale_head",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-422-capability-unavailable",
    "category": "stage8_api",
    "key": "createApprovalRequest|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-422-content-too-large",
    "category": "stage8_api",
    "key": "createApprovalRequest|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-createapprovalrequest-422-path-not-allowed",
    "category": "stage8_api",
    "key": "createApprovalRequest|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-200-success",
    "category": "stage8_api",
    "key": "executeApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-401-unauthenticated",
    "category": "stage8_api",
    "key": "executeApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-404-not-found",
    "category": "stage8_api",
    "key": "executeApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-409-idempotency-key-conflict",
    "category": "stage8_api",
    "key": "executeApproval|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-409-stale-content",
    "category": "stage8_api",
    "key": "executeApproval|409|stale_content",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-409-stale-head",
    "category": "stage8_api",
    "key": "executeApproval|409|stale_head",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-409-state-conflict",
    "category": "stage8_api",
    "key": "executeApproval|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-410-approval-expired",
    "category": "stage8_api",
    "key": "executeApproval|410|approval_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-422-approval-consumed",
    "category": "stage8_api",
    "key": "executeApproval|422|approval_consumed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-422-approval-stale",
    "category": "stage8_api",
    "key": "executeApproval|422|approval_stale",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-422-capability-unavailable",
    "category": "stage8_api",
    "key": "executeApproval|422|capability_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-422-content-too-large",
    "category": "stage8_api",
    "key": "executeApproval|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-422-path-not-allowed",
    "category": "stage8_api",
    "key": "executeApproval|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-executeapproval-503-service-unavailable",
    "category": "stage8_api",
    "key": "executeApproval|503|service_unavailable",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-getapproval-200-success",
    "category": "stage8_api",
    "key": "getApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-getapproval-401-unauthenticated",
    "category": "stage8_api",
    "key": "getApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-getapproval-404-not-found",
    "category": "stage8_api",
    "key": "getApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-listapprovals-200-success",
    "category": "stage8_api",
    "key": "listApprovals|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-listapprovals-400-invalid-pagination",
    "category": "stage8_api",
    "key": "listApprovals|400|invalid_pagination",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-listapprovals-400-invalid-request",
    "category": "stage8_api",
    "key": "listApprovals|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-listapprovals-401-unauthenticated",
    "category": "stage8_api",
    "key": "listApprovals|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-200-success",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-400-invalid-idempotency-key",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|400|invalid_idempotency_key",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-400-invalid-request",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|400|invalid_request",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-401-unauthenticated",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-404-not-found",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-409-idempotency-key-conflict",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-409-stale-content",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|409|stale_content",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-413-request-too-large",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|413|request_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-422-content-too-large",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|422|content_too_large",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-patchprojectsourcefile-422-path-not-allowed",
    "category": "stage8_api",
    "key": "patchProjectSourceFile|422|path_not_allowed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-200-success",
    "category": "stage8_api",
    "key": "rejectApproval|200|success",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-401-unauthenticated",
    "category": "stage8_api",
    "key": "rejectApproval|401|unauthenticated",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-404-not-found",
    "category": "stage8_api",
    "key": "rejectApproval|404|not_found",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-409-idempotency-key-conflict",
    "category": "stage8_api",
    "key": "rejectApproval|409|idempotency_key_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-409-state-conflict",
    "category": "stage8_api",
    "key": "rejectApproval|409|state_conflict",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-410-approval-expired",
    "category": "stage8_api",
    "key": "rejectApproval|410|approval_expired",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-422-approval-consumed",
    "category": "stage8_api",
    "key": "rejectApproval|422|approval_consumed",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-api-rejectapproval-422-approval-stale",
    "category": "stage8_api",
    "key": "rejectApproval|422|approval_stale",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-approval-separate-execute",
    "category": "stage8_behavior",
    "key": "approvals.request-approve-explicit-execute-separation",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-approval-terminal-stale-expiry",
    "category": "stage8_behavior",
    "key": "approvals.reject-expire-credential-rotate-stale-and-consumed-no-write",
    "fixture": "contracts/fixtures/stores/v1/approvals.valid.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-git-approved-commit",
    "category": "stage8_behavior",
    "key": "git.approved-unsigned-local-commit-fixed-message-and-stale-head",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-git-safe-index-mutations",
    "category": "stage8_behavior",
    "key": "git.stage-unstage-atomic-index-no-clean-filter-or-partial-publish",
    "fixture": "contracts/openapi.yaml",
    "test": "bridge/internal/git/mutations_test.go"
  },
  {
    "id": "stage8-ledger-outcomes",
    "category": "stage8_behavior",
    "key": "mutations.outcomes-appended-once-to-project-ledger",
    "fixture": "contracts/fixtures/stores/v1/projects.valid.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage8-owner-edit-optimistic-atomic-audit",
    "category": "stage8_behavior",
    "key": "source.owner-direct-original-sha-atomic-mode-preserving-audited-edit",
    "fixture": "contracts/fixtures/api/valid/source-edit.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "stage9-auth-rotation",
    "category": "stage9_behavior",
    "key": "ios.bearer-auth-read-per-request-and-rotation",
    "fixture": "contracts/fixtures/api/valid/get-job.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-authoritative-reconciliation",
    "category": "stage9_behavior",
    "key": "ios.snapshot-before-sse-and-duplicate-suppression",
    "fixture": "contracts/fixtures/events/valid/job_snapshot.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-backoff-cancellation",
    "category": "stage9_behavior",
    "key": "ios.bounded-backoff-and-cancellation",
    "fixture": "contracts/openapi.yaml",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-endpoint-keychain",
    "category": "stage9_behavior",
    "key": "ios.https-endpoint-and-device-only-keychain-enrollment",
    "fixture": "contracts/fixtures/api/valid/health.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-error-redaction",
    "category": "stage9_behavior",
    "key": "ios.typed-errors-request-id-and-redacted-details",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-event-contract",
    "category": "stage9_behavior",
    "key": "ios.frozen-event-fixtures-strictly-decoded",
    "fixture": "contracts/events.schema.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-long-stream",
    "category": "stage9_behavior",
    "key": "ios.long-stream-retains-only-bounded-pending-state",
    "fixture": "contracts/fixtures/events/valid/job_snapshot.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-reachability-foreground",
    "category": "stage9_behavior",
    "key": "ios.network-and-foreground-snapshot-reconciliation",
    "fixture": "contracts/fixtures/events/valid/job_snapshot.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-redirect-content-type",
    "category": "stage9_behavior",
    "key": "ios.redirect-refusal-and-content-type-validation",
    "fixture": "contracts/openapi.yaml",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-sse-parser",
    "category": "stage9_behavior",
    "key": "ios.sse-comments-multiline-eof-cursors-and-bounds",
    "fixture": "contracts/fixtures/events/valid/job_snapshot.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "stage9-stale-stream",
    "category": "stage9_behavior",
    "key": "ios.stale-stream-resets-to-authoritative-polling",
    "fixture": "contracts/fixtures/events/valid/job_state.json",
    "test": "ios/DerbyCoreTests/TransportFixtureTests.swift",
    "swift_test": "ios/DerbyCoreTests/TransportFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-activation-epoch-change-invalidates-approved-approval",
    "category": "state",
    "key": "approval|transition_rows|activation_epoch_change_invalidates_approved_approval",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-approve-does-not-execute",
    "category": "state",
    "key": "approval|transition_rows|approve_does_not_execute",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-approve-is-idempotent-after-approval",
    "category": "state",
    "key": "approval|transition_rows|approve_is_idempotent_after_approval",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-approved-approval-can-expire",
    "category": "state",
    "key": "approval|transition_rows|approved_approval_can_expire",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-approved-decision-is-immutable-except-execute-expire-or-invalidate",
    "category": "state",
    "key": "approval|transition_rows|approved_decision_is_immutable_except_execute_expire_or_invalidate",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-approved-request-can-execute",
    "category": "state",
    "key": "approval|transition_rows|approved_request_can_execute",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-credential-generation-change-invalidates-requested-approval",
    "category": "state",
    "key": "approval|transition_rows|credential_generation_change_invalidates_requested_approval",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-execute-is-idempotent-after-consumption",
    "category": "state",
    "key": "approval|transition_rows|execute_is_idempotent_after_consumption",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-expired-approval-stays-terminal",
    "category": "state",
    "key": "approval|transition_rows|expired_approval_stays_terminal",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-invalidated-approval-stays-terminal",
    "category": "state",
    "key": "approval|transition_rows|invalidated_approval_stays_terminal",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-reject-is-idempotent-after-rejection",
    "category": "state",
    "key": "approval|transition_rows|reject_is_idempotent_after_rejection",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-request-can-be-approved",
    "category": "state",
    "key": "approval|transition_rows|request_can_be_approved",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-request-can-be-rejected",
    "category": "state",
    "key": "approval|transition_rows|request_can_be_rejected",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-approval-transition-rows-requested-approval-can-expire",
    "category": "state",
    "key": "approval|transition_rows|requested_approval_can_expire",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/approvals/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-first-submission-locks-backend-project-and-profile",
    "category": "state",
    "key": "conversation|change_rows|first_submission_locks_backend_project_and_profile",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-backend-change-requires-fork",
    "category": "state",
    "key": "conversation|change_rows|locked_backend_change_requires_fork",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-model-change-requires-safe-switch-capability",
    "category": "state",
    "key": "conversation|change_rows|locked_model_change_requires_safe_switch_capability",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-model-change-without-capability-requires-fork",
    "category": "state",
    "key": "conversation|change_rows|locked_model_change_without_capability_requires_fork",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-profile-change-requires-fork",
    "category": "state",
    "key": "conversation|change_rows|locked_profile_change_requires_fork",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-project-change-requires-fork",
    "category": "state",
    "key": "conversation|change_rows|locked_project_change_requires_fork",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-reasoning-change-requires-safe-switch-capability",
    "category": "state",
    "key": "conversation|change_rows|locked_reasoning_change_requires_safe_switch_capability",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-locked-reasoning-change-without-capability-requires-fork",
    "category": "state",
    "key": "conversation|change_rows|locked_reasoning_change_without_capability_requires_fork",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-change-rows-settings-are-mutable-before-first-submission",
    "category": "state",
    "key": "conversation|change_rows|settings_are_mutable_before_first_submission",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-fork-rows-fork-creates-linked-configurable-child",
    "category": "state",
    "key": "conversation|fork_rows|fork_creates_linked_configurable_child",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-fork-rows-fork-is-not-required-before-first-submission",
    "category": "state",
    "key": "conversation|fork_rows|fork_is_not_required_before_first_submission",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-promotion-rows-pi-chat-can-promote-to-work",
    "category": "state",
    "key": "conversation|promotion_rows|pi_chat_can_promote_to_work",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-promotion-rows-pi-explore-can-promote-to-work",
    "category": "state",
    "key": "conversation|promotion_rows|pi_explore_can_promote_to_work",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-promotion-rows-promotion-requires-chat-or-explore-source",
    "category": "state",
    "key": "conversation|promotion_rows|promotion_requires_chat_or_explore_source",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-promotion-rows-promotion-requires-locked-source",
    "category": "state",
    "key": "conversation|promotion_rows|promotion_requires_locked_source",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-promotion-rows-promotion-requires-pi-source",
    "category": "state",
    "key": "conversation|promotion_rows|promotion_requires_pi_source",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-conversation-promotion-rows-promotion-target-must-be-execute",
    "category": "state",
    "key": "conversation|promotion_rows|promotion_target_must_be_execute",
    "fixture": "contracts/fixtures/state-machines/v1/conversation.json",
    "test": "bridge/internal/conversations/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-retry-link-rows-retry-link-cannot-self-reference",
    "category": "state",
    "key": "job|retry_link_rows|retry_link_cannot_self_reference",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-retry-link-rows-retry-link-from-failed-job",
    "category": "state",
    "key": "job|retry_link_rows|retry_link_from_failed_job",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-retry-link-rows-retry-link-from-recovered-job",
    "category": "state",
    "key": "job|retry_link_rows|retry_link_from_recovered_job",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-retry-link-rows-retry-source-must-be-terminal",
    "category": "state",
    "key": "job|retry_link_rows|retry_source_must_be_terminal",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-retry-link-rows-retry-target-must-start-queued",
    "category": "state",
    "key": "job|retry_link_rows|retry_target_must_start_queued",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cancel-request-from-queue",
    "category": "state",
    "key": "job|transition_rows|cancel_request_from_queue",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cancel-request-from-working",
    "category": "state",
    "key": "job|transition_rows|cancel_request_from_working",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cancel-request-is-idempotent-while-cancelling",
    "category": "state",
    "key": "job|transition_rows|cancel_request_is_idempotent_while_cancelling",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cancel-request-on-terminal-job-returns-snapshot",
    "category": "state",
    "key": "job|transition_rows|cancel_request_on_terminal_job_returns_snapshot",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cannot-complete-before-start",
    "category": "state",
    "key": "job|transition_rows|cannot_complete_before_start",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cannot-finalize-cancel-after-completion",
    "category": "state",
    "key": "job|transition_rows|cannot_finalize_cancel_after_completion",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-cannot-start-terminal-job",
    "category": "state",
    "key": "job|transition_rows|cannot_start_terminal_job",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-complete-from-working",
    "category": "state",
    "key": "job|transition_rows|complete_from_working",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-fail-from-working",
    "category": "state",
    "key": "job|transition_rows|fail_from_working",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-finalize-cancel-from-cancelling",
    "category": "state",
    "key": "job|transition_rows|finalize_cancel_from_cancelling",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-reconcile-cancelling-job-to-recovered",
    "category": "state",
    "key": "job|transition_rows|reconcile_cancelling_job_to_recovered",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-reconcile-working-job-to-recovered",
    "category": "state",
    "key": "job|transition_rows|reconcile_working_job_to_recovered",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-job-transition-rows-start-from-queue",
    "category": "state",
    "key": "job|transition_rows|start_from_queue",
    "fixture": "contracts/fixtures/state-machines/v1/job.json",
    "test": "bridge/internal/jobs/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-claimable-upload-can-be-claimed",
    "category": "state",
    "key": "upload|claim_rows|claimable_upload_can_be_claimed",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-completed-claim-is-immutable",
    "category": "state",
    "key": "upload|claim_rows|completed_claim_is_immutable",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-completed-submission-consumes-claim",
    "category": "state",
    "key": "upload|claim_rows|completed_submission_consumes_claim",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-consume-claim-is-idempotent-after-success",
    "category": "state",
    "key": "upload|claim_rows|consume_claim_is_idempotent_after_success",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-different-job-cannot-steal-claim",
    "category": "state",
    "key": "upload|claim_rows|different_job_cannot_steal_claim",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-expired-upload-cannot-be-claimed",
    "category": "state",
    "key": "upload|claim_rows|expired_upload_cannot_be_claimed",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-failed-submission-releases-claim-retry-safely",
    "category": "state",
    "key": "upload|claim_rows|failed_submission_releases_claim_retry_safely",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-claim-rows-same-job-claim-is-idempotent",
    "category": "state",
    "key": "upload|claim_rows|same_job_claim_is_idempotent",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-active-put-cannot-expire-under-sweeper",
    "category": "state",
    "key": "upload|reservation_rows|active_put_cannot_expire_under_sweeper",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-begin-put-from-reserved",
    "category": "state",
    "key": "upload|reservation_rows|begin_put_from_reserved",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-cannot-publish-without-active-put",
    "category": "state",
    "key": "upload|reservation_rows|cannot_publish_without_active_put",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-claimable-upload-can-expire",
    "category": "state",
    "key": "upload|reservation_rows|claimable_upload_can_expire",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-claimed-upload-cannot-expire",
    "category": "state",
    "key": "upload|reservation_rows|claimed_upload_cannot_expire",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-duplicate-put-is-rejected",
    "category": "state",
    "key": "upload|reservation_rows|duplicate_put_is_rejected",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-expired-upload-can-be-swept",
    "category": "state",
    "key": "upload|reservation_rows|expired_upload_can_be_swept",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-long-write-fails-reservation",
    "category": "state",
    "key": "upload|reservation_rows|long_write_fails_reservation",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-publish-success-after-exact-write",
    "category": "state",
    "key": "upload|reservation_rows|publish_success_after_exact_write",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-reserved-upload-can-expire",
    "category": "state",
    "key": "upload|reservation_rows|reserved_upload_can_expire",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "state-upload-reservation-rows-short-write-fails-reservation",
    "category": "state",
    "key": "upload|reservation_rows|short_write_fails_reservation",
    "fixture": "contracts/fixtures/state-machines/v1/upload.json",
    "test": "bridge/internal/uploads/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StateMachineFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-approvals-valid-json",
    "category": "store",
    "key": "stores/v1/approvals.valid.json",
    "fixture": "contracts/fixtures/stores/v1/approvals.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-automations-refuse-invalid-mode-json",
    "category": "store",
    "key": "stores/v1/automations.refuse-invalid-mode.json",
    "fixture": "contracts/fixtures/stores/v1/automations.refuse-invalid-mode.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-automations-valid-json",
    "category": "store",
    "key": "stores/v1/automations.valid.json",
    "fixture": "contracts/fixtures/stores/v1/automations.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-backends-valid-json",
    "category": "store",
    "key": "stores/v1/backends.valid.json",
    "fixture": "contracts/fixtures/stores/v1/backends.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-compatibility-cases-json",
    "category": "store",
    "key": "stores/v1/compatibility-cases.json",
    "fixture": "contracts/fixtures/stores/v1/compatibility-cases.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-conversations-refuse-lock-selection-mismatch-json",
    "category": "store",
    "key": "stores/v1/conversations.refuse-lock-selection-mismatch.json",
    "fixture": "contracts/fixtures/stores/v1/conversations.refuse-lock-selection-mismatch.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-conversations-refuse-unknown-lock-state-json",
    "category": "store",
    "key": "stores/v1/conversations.refuse-unknown-lock-state.json",
    "fixture": "contracts/fixtures/stores/v1/conversations.refuse-unknown-lock-state.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-conversations-valid-json",
    "category": "store",
    "key": "stores/v1/conversations.valid.json",
    "fixture": "contracts/fixtures/stores/v1/conversations.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-projects-refuse-noncanonical-root-json",
    "category": "store",
    "key": "stores/v1/projects.refuse-noncanonical-root.json",
    "fixture": "contracts/fixtures/stores/v1/projects.refuse-noncanonical-root.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-projects-refuse-relative-root-json",
    "category": "store",
    "key": "stores/v1/projects.refuse-relative-root.json",
    "fixture": "contracts/fixtures/stores/v1/projects.refuse-relative-root.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-projects-valid-json",
    "category": "store",
    "key": "stores/v1/projects.valid.json",
    "fixture": "contracts/fixtures/stores/v1/projects.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-run-presets-valid-json",
    "category": "store",
    "key": "stores/v1/run-presets.valid.json",
    "fixture": "contracts/fixtures/stores/v1/run-presets.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-tasks-refuse-invalid-state-json",
    "category": "store",
    "key": "stores/v1/tasks.refuse-invalid-state.json",
    "fixture": "contracts/fixtures/stores/v1/tasks.refuse-invalid-state.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-tasks-valid-json",
    "category": "store",
    "key": "stores/v1/tasks.valid.json",
    "fixture": "contracts/fixtures/stores/v1/tasks.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-version-refuse-unsupported-schema-json",
    "category": "store",
    "key": "stores/v1/version.refuse-unsupported-schema.json",
    "fixture": "contracts/fixtures/stores/v1/version.refuse-unsupported-schema.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-version-valid-json",
    "category": "store",
    "key": "stores/v1/version.valid.json",
    "fixture": "contracts/fixtures/stores/v1/version.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-work-refuse-invalid-fallback-policy-json",
    "category": "store",
    "key": "stores/v1/work.refuse-invalid-fallback-policy.json",
    "fixture": "contracts/fixtures/stores/v1/work.refuse-invalid-fallback-policy.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-work-refuse-oversized-upload-json",
    "category": "store",
    "key": "stores/v1/work.refuse-oversized-upload.json",
    "fixture": "contracts/fixtures/stores/v1/work.refuse-oversized-upload.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-work-refuse-ownerless-claim-json",
    "category": "store",
    "key": "stores/v1/work.refuse-ownerless-claim.json",
    "fixture": "contracts/fixtures/stores/v1/work.refuse-ownerless-claim.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "store-stores-v1-work-valid-json",
    "category": "store",
    "key": "stores/v1/work.valid.json",
    "fixture": "contracts/fixtures/stores/v1/work.valid.json",
    "test": "bridge/internal/store/types_test.go",
    "swift_test": "ios/DerbyCoreTests/StoreFixtureTests.swift"
  },
  {
    "id": "threat-approval-separate-execute",
    "category": "threat",
    "key": "approval.separate_approve_and_execute",
    "fixture": "contracts/fixtures/state-machines/v1/approval.json",
    "test": "bridge/internal/api/stage8_test.go"
  },
  {
    "id": "threat-auth-bearer-required",
    "category": "threat",
    "key": "auth.bearer_required_on_api",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go"
  },
  {
    "id": "threat-filesystem-blocked-sensitive-paths",
    "category": "threat",
    "key": "filesystem.block_dotgit_credentials_and_build_dirs",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "threat-filesystem-no-symlink-escape",
    "category": "threat",
    "key": "filesystem.no_symlink_escape",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/source/browser_test.go"
  },
  {
    "id": "threat-filesystem-registered-roots",
    "category": "threat",
    "key": "filesystem.registered_project_roots_only",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/api/source_git_test.go"
  },
  {
    "id": "threat-git-sanitized-runner",
    "category": "threat",
    "key": "git.no_shell_alias_hooks_or_helpers",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/git/runner_test.go"
  },
  {
    "id": "threat-network-loopback-only",
    "category": "threat",
    "key": "network.loopback_only_bind",
    "fixture": "contracts/config.schema.json",
    "test": "bridge/internal/contracts/matrix_test.go"
  },
  {
    "id": "threat-network-tailnet-boundary",
    "category": "threat",
    "key": "network.tailnet_https_proxy_boundary",
    "fixture": "docs/decisions/0001-deployment-baseline.md",
    "test": "bridge/internal/contracts/matrix_test.go"
  },
  {
    "id": "threat-reasoning-hidden-forbidden",
    "category": "threat",
    "key": "reasoning.hidden_chain_of_thought_forbidden",
    "fixture": "contracts/events.schema.json",
    "test": "bridge/internal/contracts/contracts_test.go"
  },
  {
    "id": "threat-ui-inert-only",
    "category": "threat",
    "key": "generated_ui.inert_action_requests_only",
    "fixture": "contracts/ui-blocks.schema.json",
    "test": "bridge/internal/contracts/contracts_test.go"
  },
  {
    "id": "threat-uploads-exact-private-bounded",
    "category": "threat",
    "key": "uploads.exact_length_private_and_single_claim",
    "fixture": "contracts/fixtures/api/shared/operation-status-error-matrix.json",
    "test": "bridge/internal/contracts/matrix_test.go"
  },
  {
    "id": "ui-ui-blocks-invalid-credential-path-action-request-json",
    "category": "ui",
    "key": "ui-blocks/invalid/credential-path-action-request.json",
    "fixture": "contracts/fixtures/ui-blocks/invalid/credential-path-action-request.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "ui-ui-blocks-invalid-depth-nine-json",
    "category": "ui",
    "key": "ui-blocks/invalid/depth-nine.json",
    "fixture": "contracts/fixtures/ui-blocks/invalid/depth-nine.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "ui-ui-blocks-invalid-oversized-action-request-json",
    "category": "ui",
    "key": "ui-blocks/invalid/oversized-action-request.json",
    "fixture": "contracts/fixtures/ui-blocks/invalid/oversized-action-request.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "ui-ui-blocks-invalid-url-media-json",
    "category": "ui",
    "key": "ui-blocks/invalid/url-media.json",
    "fixture": "contracts/fixtures/ui-blocks/invalid/url-media.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  },
  {
    "id": "ui-ui-blocks-valid-complete-tree-json",
    "category": "ui",
    "key": "ui-blocks/valid/complete-tree.json",
    "fixture": "contracts/fixtures/ui-blocks/valid/complete-tree.json",
    "test": "bridge/internal/contracts/contracts_test.go",
    "swift_test": "ios/DerbyCoreTests/DerbyCoreTests.swift"
  }
]
```
