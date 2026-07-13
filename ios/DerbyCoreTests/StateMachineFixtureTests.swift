import XCTest
@testable import DerbyCore

final class StateMachineFixtureTests: XCTestCase {
    func testJobFixtureRows() throws {
        let fixture = try FixtureLoader.decode("state-machines/v1/job.json", as: JobFixture.self)
        XCTAssertEqual(fixture.schemaVersion, "derby.state-machine-fixture.v1")
        XCTAssertEqual(fixture.machine, "job")
        for row in fixture.transitionRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try applyJobTransition(from: row.fromState, action: row.action)) { error in
                    XCTAssertEqual((error as? JobTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try applyJobTransition(from: row.fromState, action: row.action)
                XCTAssertEqual(outcome.kind, row.expected.kind)
                XCTAssertEqual(outcome.toState, row.expected.toState)
                XCTAssertEqual(outcome.idempotent, row.expected.idempotent ?? false)
            }
        }
        for row in fixture.retryLinkRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try validateRetryLink(sourceState: row.sourceState, newJobState: row.newJobState, sourceJobID: row.sourceJobID, newJobID: row.newJobID)) { error in
                    XCTAssertEqual((error as? JobTransitionError)?.code, row.expected.code)
                }
            } else {
                XCTAssertNoThrow(try validateRetryLink(sourceState: row.sourceState, newJobState: row.newJobState, sourceJobID: row.sourceJobID, newJobID: row.newJobID))
            }
        }
    }

    func testConversationFixtureRows() throws {
        let fixture = try FixtureLoader.decode("state-machines/v1/conversation.json", as: ConversationFixture.self)
        XCTAssertEqual(fixture.schemaVersion, "derby.state-machine-fixture.v1")
        XCTAssertEqual(fixture.machine, "conversation")
        for row in fixture.changeRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try applyConversationChange(from: row.fromLockState, changeKind: row.changeKind, canSafeSwitch: row.capability == "safe_switch_allowed")) { error in
                    XCTAssertEqual((error as? ConversationTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try applyConversationChange(from: row.fromLockState, changeKind: row.changeKind, canSafeSwitch: row.capability == "safe_switch_allowed")
                XCTAssertEqual(outcome.kind, row.expected.kind)
                XCTAssertEqual(outcome.toLockState, row.expected.toLockState)
            }
        }
        for row in fixture.forkRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try validateConversationFork(sourceLockState: row.sourceLockState)) { error in
                    XCTAssertEqual((error as? ConversationTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try validateConversationFork(sourceLockState: row.sourceLockState)
                XCTAssertEqual(outcome.childLockState, row.expected.childLockState)
            }
        }
        for row in fixture.promotionRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try validatePromotion(sourceLockState: row.sourceLockState, sourceWorkflow: row.sourceWorkflowKind, targetWorkflow: row.targetWorkflowKind, sourceBackend: row.sourceBackendKind)) { error in
                    XCTAssertEqual((error as? ConversationTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try validatePromotion(sourceLockState: row.sourceLockState, sourceWorkflow: row.sourceWorkflowKind, targetWorkflow: row.targetWorkflowKind, sourceBackend: row.sourceBackendKind)
                XCTAssertEqual(outcome.childLockState, row.expected.childLockState)
            }
        }
    }

    func testUploadFixtureRows() throws {
        let fixture = try FixtureLoader.decode("state-machines/v1/upload.json", as: UploadFixture.self)
        XCTAssertEqual(fixture.schemaVersion, "derby.state-machine-fixture.v1")
        XCTAssertEqual(fixture.machine, "upload")
        for row in fixture.reservationRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try applyUploadTransition(from: row.fromState, action: row.action, sameJob: false)) { error in
                    XCTAssertEqual((error as? UploadTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try applyUploadTransition(from: row.fromState, action: row.action, sameJob: false)
                XCTAssertEqual(outcome.kind, row.expected.kind)
                XCTAssertEqual(outcome.toState, row.expected.toState)
                XCTAssertEqual(outcome.idempotent, row.expected.idempotent ?? false)
            }
        }
        for row in fixture.claimRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try applyUploadTransition(from: row.fromState, action: row.action, sameJob: row.sameJob)) { error in
                    XCTAssertEqual((error as? UploadTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try applyUploadTransition(from: row.fromState, action: row.action, sameJob: row.sameJob)
                XCTAssertEqual(outcome.kind, row.expected.kind)
                XCTAssertEqual(outcome.toState, row.expected.toState)
                XCTAssertEqual(outcome.idempotent, row.expected.idempotent ?? false)
            }
        }
    }

    func testApprovalFixtureRows() throws {
        let fixture = try FixtureLoader.decode("state-machines/v1/approval.json", as: ApprovalFixture.self)
        XCTAssertEqual(fixture.schemaVersion, "derby.state-machine-fixture.v1")
        XCTAssertEqual(fixture.machine, "approval")
        for row in fixture.transitionRows {
            if row.expected.kind == "error" {
                XCTAssertThrowsError(try applyApprovalTransition(from: row.fromState, action: row.action)) { error in
                    XCTAssertEqual((error as? ApprovalTransitionError)?.code, row.expected.code)
                }
            } else {
                let outcome = try applyApprovalTransition(from: row.fromState, action: row.action)
                XCTAssertEqual(outcome.kind, row.expected.kind)
                XCTAssertEqual(outcome.toState, row.expected.toState)
                XCTAssertEqual(outcome.idempotent, row.expected.idempotent ?? false)
                XCTAssertEqual(outcome.reason, row.expected.reason)
            }
        }
    }
}

private struct GenericExpectation<S: Decodable & Equatable, R: Decodable & Equatable>: Decodable {
    let kind: String
    let toState: S?
    let idempotent: Bool?
    let code: String?
    let reason: R?
    let childLockState: ConversationLockState?
    let toLockState: ConversationLockState?

    enum CodingKeys: String, CodingKey {
        case kind
        case toState = "to_state"
        case idempotent
        case code
        case reason
        case childLockState = "child_lock_state"
        case toLockState = "to_lock_state"
    }
}

private struct JobFixture: Decodable {
    let schemaVersion: String
    let machine: String
    let transitionRows: [JobTransitionRow]
    let retryLinkRows: [JobRetryLinkRow]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case machine
        case transitionRows = "transition_rows"
        case retryLinkRows = "retry_link_rows"
    }
}

private struct JobTransitionRow: Decodable {
    let name: String
    let fromState: JobState
    let action: JobAction
    let expected: GenericExpectation<JobState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case fromState = "from_state"
        case action
        case expected
    }
}

private struct JobRetryLinkRow: Decodable {
    let name: String
    let sourceState: JobState
    let newJobState: JobState
    let sourceJobID: String
    let newJobID: String
    let expected: GenericExpectation<JobState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case sourceState = "source_state"
        case newJobState = "new_job_state"
        case sourceJobID = "source_job_id"
        case newJobID = "new_job_id"
        case expected
    }
}

private struct ConversationFixture: Decodable {
    let schemaVersion: String
    let machine: String
    let changeRows: [ConversationChangeRow]
    let forkRows: [ConversationForkRow]
    let promotionRows: [ConversationPromotionRow]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case machine
        case changeRows = "change_rows"
        case forkRows = "fork_rows"
        case promotionRows = "promotion_rows"
    }
}

private struct ConversationChangeRow: Decodable {
    let name: String
    let fromLockState: ConversationLockState
    let changeKind: ConversationChangeKind
    let capability: String
    let expected: GenericExpectation<ConversationLockState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case fromLockState = "from_lock_state"
        case changeKind = "change_kind"
        case capability
        case expected
    }
}

private struct ConversationForkRow: Decodable {
    let name: String
    let sourceLockState: ConversationLockState
    let expected: GenericExpectation<ConversationLockState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case sourceLockState = "source_lock_state"
        case expected
    }
}

private struct ConversationPromotionRow: Decodable {
    let name: String
    let sourceLockState: ConversationLockState
    let sourceWorkflowKind: WorkflowKind
    let sourceBackendKind: BackendKind
    let targetWorkflowKind: WorkflowKind
    let expected: GenericExpectation<ConversationLockState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case sourceLockState = "source_lock_state"
        case sourceWorkflowKind = "source_workflow_kind"
        case sourceBackendKind = "source_backend_kind"
        case targetWorkflowKind = "target_workflow_kind"
        case expected
    }
}

private struct UploadFixture: Decodable {
    let schemaVersion: String
    let machine: String
    let reservationRows: [UploadRow]
    let claimRows: [UploadClaimRow]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case machine
        case reservationRows = "reservation_rows"
        case claimRows = "claim_rows"
    }
}

private struct UploadRow: Decodable {
    let name: String
    let fromState: UploadState
    let action: UploadAction
    let expected: GenericExpectation<UploadState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case fromState = "from_state"
        case action
        case expected
    }
}

private struct UploadClaimRow: Decodable {
    let name: String
    let fromState: UploadState
    let action: UploadAction
    let sameJob: Bool
    let expected: GenericExpectation<UploadState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case fromState = "from_state"
        case action
        case sameJob = "same_job"
        case expected
    }
}

private struct ApprovalFixture: Decodable {
    let schemaVersion: String
    let machine: String
    let transitionRows: [ApprovalRow]

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case machine
        case transitionRows = "transition_rows"
    }
}

private struct ApprovalRow: Decodable {
    let name: String
    let fromState: ApprovalState
    let action: ApprovalAction
    let expected: GenericExpectation<ApprovalState, ApprovalInvalidationReason>

    enum CodingKeys: String, CodingKey {
        case name
        case fromState = "from_state"
        case action
        case expected
    }
}
