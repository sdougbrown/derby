import XCTest
@testable import DerbyCore

final class StoreFixtureTests: XCTestCase {
    func testValidStoreFixturesValidate() throws {
        try validateFixture("stores/v1/version.valid.json", as: VersionStoreModel.self)
        try validateFixture("stores/v1/backends.valid.json", as: BackendCatalog.self)
        try validateFixture("stores/v1/run-presets.valid.json", as: RunPresetCatalog.self)
        try validateFixture("stores/v1/conversations.valid.json", as: ConversationCatalog.self)
        try validateFixture("stores/v1/work.valid.json", as: WorkCatalog.self)
        try validateFixture("stores/v1/projects.valid.json", as: ProjectCatalog.self)
        try validateFixture("stores/v1/tasks.valid.json", as: TaskCatalog.self)
        try validateFixture("stores/v1/automations.valid.json", as: AutomationCatalog.self)
        try validateFixture("stores/v1/approvals.valid.json", as: ApprovalCatalog.self)
    }

    func testStoreRefusals() throws {
        let unsupported = try FixtureLoader.decode("stores/v1/version.refuse-unsupported-schema.json", as: VersionStoreModel.self)
        XCTAssertThrowsError(try unsupported.validate()) { error in
            XCTAssertEqual((error as? ValidationError)?.code, "unsupported_schema_version")
        }

        XCTAssertThrowsError(try FixtureLoader.decode("stores/v1/conversations.refuse-unknown-lock-state.json", as: ConversationCatalog.self))

        let lockMismatch = try FixtureLoader.decode("stores/v1/conversations.refuse-lock-selection-mismatch.json", as: ConversationCatalog.self)
        XCTAssertThrowsError(try lockMismatch.validate())

        let badFallback = try FixtureLoader.decode("stores/v1/work.refuse-invalid-fallback-policy.json", as: WorkCatalog.self)
        XCTAssertThrowsError(try badFallback.validate())

        let ownerlessClaim = try FixtureLoader.decode("stores/v1/work.refuse-ownerless-claim.json", as: WorkCatalog.self)
        XCTAssertThrowsError(try ownerlessClaim.validate())

        let oversizedUpload = try FixtureLoader.decode("stores/v1/work.refuse-oversized-upload.json", as: WorkCatalog.self)
        XCTAssertThrowsError(try oversizedUpload.validate())

        let relativeRoot = try FixtureLoader.decode("stores/v1/projects.refuse-relative-root.json", as: ProjectCatalog.self)
        XCTAssertThrowsError(try relativeRoot.validate())

        let noncanonicalRoot = try FixtureLoader.decode("stores/v1/projects.refuse-noncanonical-root.json", as: ProjectCatalog.self)
        XCTAssertThrowsError(try noncanonicalRoot.validate())

        let badTask = try FixtureLoader.decode("stores/v1/tasks.refuse-invalid-state.json", as: TaskCatalog.self)
        XCTAssertThrowsError(try badTask.validate())

        let badAutomation = try FixtureLoader.decode("stores/v1/automations.refuse-invalid-mode.json", as: AutomationCatalog.self)
        XCTAssertThrowsError(try badAutomation.validate())
    }

    func testCompatibilityFixtures() throws {
        let fixture = try FixtureLoader.decode("stores/v1/compatibility-cases.json", as: CompatibilityFixture.self)
        XCTAssertEqual(fixture.schemaVersion, "derby.compatibility-fixture.v1")
        for testCase in fixture.cases {
            if testCase.expected.kind == "valid" {
                XCTAssertNoThrow(try validateCompatibility(testCase.asInput()))
            } else {
                XCTAssertThrowsError(try validateCompatibility(testCase.asInput())) { error in
                    let compatibilityError = error as? CompatibilityError
                    XCTAssertEqual(compatibilityError?.code, testCase.expected.code)
                    XCTAssertEqual(compatibilityError?.fallbackPolicy, testCase.expected.fallbackPolicy)
                }
            }
        }
    }

    func testSharedAPIMatrixFixturesAreCompleteAndInternallyConsistent() throws {
        let fixture = try FixtureLoader.decode("api/shared/operation-status-error-matrix.json", as: OperationStatusErrorMatrixFixture.self)
        XCTAssertEqual(fixture.schemaVersion, "derby.operation-status-error-matrix.v1")
        XCTAssertFalse(fixture.rows.isEmpty)
        let tupleKeys = fixture.rows.map { "\($0.operationID)|\($0.status)|\($0.outcome)" }
        XCTAssertEqual(Set(tupleKeys).count, tupleKeys.count)
        for row in fixture.rows {
            XCTAssertEqual(row.status / 100 == 2, row.outcome == "success", "\(row.operationID)|\(row.status)")
        }

        let idempotency = try FixtureLoader.decode("api/shared/idempotency-matrix.json", as: IdempotencyMatrixFixture.self)
        XCTAssertEqual(idempotency.schemaVersion, "derby.idempotency-matrix.v1")
        let grouped = Dictionary(grouping: idempotency.rows, by: \.operationID)
        XCTAssertFalse(grouped.isEmpty)
        for (operationID, rows) in grouped {
            XCTAssertEqual(Set(rows.map(\.caseName)), ["first_execution", "same_key_same_payload_replay", "same_key_different_payload_conflict"], operationID)
            XCTAssertEqual(rows.first(where: { $0.caseName == "same_key_same_payload_replay" })?.idempotencyReplayed, true, operationID)
            let conflict = rows.first(where: { $0.caseName == "same_key_different_payload_conflict" })
            XCTAssertEqual(conflict?.status, 409, operationID)
            XCTAssertEqual(conflict?.outcome, "idempotency_key_conflict", operationID)
        }
    }

    private func validateFixture<T: Decodable & Validatable>(_ path: String, as type: T.Type) throws {
        let decoded = try FixtureLoader.decode(path, as: type)
        try decoded.validate()
    }
}

private struct CompatibilityFixture: Decodable {
    let schemaVersion: String
    let cases: [CompatibilityCase]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case cases
    }
}

private struct CompatibilityCase: Decodable {
    let name: String
    let selectedBackendKind: BackendKind
    let selectedBackendAvailability: Availability
    let requiredCapabilityRevision: Int
    let actualCapabilityRevision: Int
    let workflowKind: WorkflowKind
    let agentProfile: String?
    let model: String?
    let projectID: String?
    let instanceProjectID: String?
    let supportsAgentProfiles: Bool
    let safeInSessionModelSwitch: Bool
    let safeInSessionReasoningSwitch: Bool
    let availableProfiles: [String]
    let availableModels: [String]
    let supportedWorkflows: [WorkflowKind]
    let requestedChange: RequestedChange
    let fallbackPolicy: FallbackPolicy
    let expected: CompatibilityExpectation

    enum CodingKeys: String, CodingKey {
        case name
        case selectedBackendKind = "selected_backend_kind"
        case selectedBackendAvailability = "selected_backend_availability"
        case requiredCapabilityRevision = "required_capability_revision"
        case actualCapabilityRevision = "actual_capability_revision"
        case workflowKind = "workflow_kind"
        case agentProfile = "agent_profile"
        case model
        case projectID = "project_id"
        case instanceProjectID = "instance_project_id"
        case supportsAgentProfiles = "supports_agent_profiles"
        case safeInSessionModelSwitch = "safe_in_session_model_switch"
        case safeInSessionReasoningSwitch = "safe_in_session_reasoning_switch"
        case availableProfiles = "available_profiles"
        case availableModels = "available_models"
        case supportedWorkflows = "supported_workflows"
        case requestedChange = "requested_change"
        case fallbackPolicy = "fallback_policy"
        case expected
    }

    func asInput() -> CompatibilityInput {
        CompatibilityInput(
            selectedBackendKind: selectedBackendKind,
            selectedBackendAvailability: selectedBackendAvailability,
            requiredCapabilityRevision: requiredCapabilityRevision,
            actualCapabilityRevision: actualCapabilityRevision,
            workflowKind: workflowKind,
            agentProfile: agentProfile,
            model: model,
            projectID: projectID,
            instanceProjectID: instanceProjectID,
            supportsAgentProfiles: supportsAgentProfiles,
            safeInSessionModelSwitch: safeInSessionModelSwitch,
            safeInSessionReasoningSwitch: safeInSessionReasoningSwitch,
            availableProfiles: availableProfiles,
            availableModels: availableModels,
            supportedWorkflows: supportedWorkflows,
            requestedChange: requestedChange,
            fallbackPolicy: fallbackPolicy
        )
    }
}

private struct CompatibilityExpectation: Decodable {
    let kind: String
    let code: CompatibilityErrorCode?
    let fallbackPolicy: FallbackPolicy?

    enum CodingKeys: String, CodingKey {
        case kind
        case code
        case fallbackPolicy = "fallback_policy"
    }
}

private struct OperationStatusErrorMatrixFixture: Decodable {
    let schemaVersion: String
    let rows: [OperationStatusErrorRow]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case rows
    }
}

private struct IdempotencyMatrixFixture: Decodable {
    let schemaVersion: String
    let rows: [IdempotencyMatrixRow]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case rows
    }
}

private struct IdempotencyMatrixRow: Decodable {
    let operationID: String
    let caseName: String
    let status: Int
    let outcome: String
    let idempotencyReplayed: Bool

    enum CodingKeys: String, CodingKey {
        case operationID = "operation_id"
        case caseName = "case"
        case status
        case outcome
        case idempotencyReplayed = "idempotency_replayed"
    }
}

private struct OperationStatusErrorRow: Decodable {
    let operationID: String
    let status: Int
    let outcome: String

    enum CodingKeys: String, CodingKey {
        case operationID = "operation_id"
        case status
        case outcome
    }
}
