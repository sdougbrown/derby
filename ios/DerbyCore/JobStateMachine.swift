import Foundation

enum JobState: String, Decodable {
    case queued
    case working
    case cancelling
    case completed
    case failed
    case cancelled
    case recovered

    var isTerminal: Bool {
        switch self {
        case .completed, .failed, .cancelled, .recovered:
            true
        default:
            false
        }
    }
}

enum JobAction: String, Decodable {
    case start
    case complete
    case fail
    case requestCancel = "request_cancel"
    case finalizeCancel = "finalize_cancel"
    case recoverInterrupted = "recover_interrupted"
}

struct JobTransitionOutcome: Equatable {
    let kind: String
    let toState: JobState
    let idempotent: Bool
}

struct JobTransitionError: Error, Equatable {
    let code: String
}

func applyJobTransition(from state: JobState, action: JobAction) throws -> JobTransitionOutcome {
    switch action {
    case .start:
        if state.isTerminal { throw JobTransitionError(code: "terminal_immutable") }
        guard state == .queued else { throw JobTransitionError(code: "invalid_transition") }
        return JobTransitionOutcome(kind: "transition", toState: .working, idempotent: false)
    case .complete:
        if state.isTerminal { throw JobTransitionError(code: "terminal_immutable") }
        guard state == .working else { throw JobTransitionError(code: "invalid_transition") }
        return JobTransitionOutcome(kind: "transition", toState: .completed, idempotent: false)
    case .fail:
        if state.isTerminal { throw JobTransitionError(code: "terminal_immutable") }
        guard state == .working else { throw JobTransitionError(code: "invalid_transition") }
        return JobTransitionOutcome(kind: "transition", toState: .failed, idempotent: false)
    case .requestCancel:
        switch state {
        case .queued, .working:
            return JobTransitionOutcome(kind: "transition", toState: .cancelling, idempotent: false)
        case .cancelling:
            return JobTransitionOutcome(kind: "no_change", toState: .cancelling, idempotent: true)
        case .completed, .failed, .cancelled, .recovered:
            return JobTransitionOutcome(kind: "no_change", toState: state, idempotent: true)
        }
    case .finalizeCancel:
        if state.isTerminal { throw JobTransitionError(code: "terminal_immutable") }
        guard state == .cancelling else { throw JobTransitionError(code: "invalid_transition") }
        return JobTransitionOutcome(kind: "transition", toState: .cancelled, idempotent: false)
    case .recoverInterrupted:
        if state.isTerminal { throw JobTransitionError(code: "terminal_immutable") }
        guard state == .working || state == .cancelling else { throw JobTransitionError(code: "invalid_transition") }
        return JobTransitionOutcome(kind: "transition", toState: .recovered, idempotent: false)
    }
}

func validateRetryLink(sourceState: JobState, newJobState: JobState, sourceJobID: String, newJobID: String) throws {
    guard sourceState.isTerminal else {
        throw JobTransitionError(code: "retry_source_not_terminal")
    }
    guard newJobState == .queued else {
        throw JobTransitionError(code: "retry_target_must_start_queued")
    }
    try Validators.validatePrefixedID(field: "source_job_id", value: sourceJobID, prefix: "job")
    try Validators.validatePrefixedID(field: "new_job_id", value: newJobID, prefix: "job")
    guard sourceJobID != newJobID else {
        throw JobTransitionError(code: "retry_cycle")
    }
}

struct JobRecord: Decodable, Equatable, Validatable {
    let jobID: String
    let conversationID: String
    let state: JobState
    let createdAt: String
    let updatedAt: String
    let retryOf: String?
    let resolvedRunConfig: ResolvedRunConfig

    enum CodingKeys: String, CodingKey {
        case jobID = "job_id"
        case conversationID = "conversation_id"
        case state
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case retryOf = "retry_of"
        case resolvedRunConfig = "resolved_run_config"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "job_id", value: jobID, prefix: "job")
        try Validators.validatePrefixedID(field: "conversation_id", value: conversationID, prefix: "conv")
        try Validators.validateTimestamp(field: "created_at", value: createdAt)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
        if let retryOf {
            try Validators.validatePrefixedID(field: "retry_of", value: retryOf, prefix: "job")
            guard retryOf != jobID else {
                throw JobTransitionError(code: "retry_cycle")
            }
        }
        try resolvedRunConfig.validate()
    }
}
