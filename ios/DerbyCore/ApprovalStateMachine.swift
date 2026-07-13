import Foundation

enum ApprovalState: String, Decodable {
    case requested
    case approved
    case rejected
    case executed
    case expired
    case invalidated
}

enum ApprovalInvalidationReason: String, Decodable {
    case credentialGenerationMismatch = "credential_generation_mismatch"
    case activationEpochMismatch = "activation_epoch_mismatch"
}

enum ApprovalAction: String, Decodable {
    case approve
    case reject
    case execute
    case expire
    case invalidateCredentialGeneration = "invalidate_credential_generation"
    case invalidateActivationEpoch = "invalidate_activation_epoch"
}

struct ApprovalTransitionOutcome: Equatable {
    let kind: String
    let toState: ApprovalState
    let idempotent: Bool
    let reason: ApprovalInvalidationReason?
}

struct ApprovalTransitionError: Error, Equatable {
    let code: String
}

func applyApprovalTransition(from state: ApprovalState, action: ApprovalAction) throws -> ApprovalTransitionOutcome {
    switch action {
    case .approve:
        switch state {
        case .requested:
            return ApprovalTransitionOutcome(kind: "transition", toState: .approved, idempotent: false, reason: nil)
        case .approved:
            return ApprovalTransitionOutcome(kind: "no_change", toState: .approved, idempotent: true, reason: nil)
        case .expired, .invalidated:
            throw ApprovalTransitionError(code: "terminal_immutable")
        default:
            throw ApprovalTransitionError(code: "decision_immutable")
        }
    case .reject:
        switch state {
        case .requested:
            return ApprovalTransitionOutcome(kind: "transition", toState: .rejected, idempotent: false, reason: nil)
        case .rejected:
            return ApprovalTransitionOutcome(kind: "no_change", toState: .rejected, idempotent: true, reason: nil)
        case .approved:
            throw ApprovalTransitionError(code: "decision_immutable")
        case .expired, .invalidated:
            throw ApprovalTransitionError(code: "terminal_immutable")
        default:
            throw ApprovalTransitionError(code: "decision_immutable")
        }
    case .execute:
        switch state {
        case .approved:
            return ApprovalTransitionOutcome(kind: "transition", toState: .executed, idempotent: false, reason: nil)
        case .executed:
            return ApprovalTransitionOutcome(kind: "no_change", toState: .executed, idempotent: true, reason: nil)
        case .requested:
            throw ApprovalTransitionError(code: "approval_not_approved")
        case .expired, .invalidated:
            throw ApprovalTransitionError(code: "terminal_immutable")
        default:
            throw ApprovalTransitionError(code: "decision_immutable")
        }
    case .expire:
        switch state {
        case .requested, .approved:
            return ApprovalTransitionOutcome(kind: "transition", toState: .expired, idempotent: false, reason: nil)
        default:
            throw ApprovalTransitionError(code: "terminal_immutable")
        }
    case .invalidateCredentialGeneration:
        guard state == .requested || state == .approved else {
            throw ApprovalTransitionError(code: "terminal_immutable")
        }
        return ApprovalTransitionOutcome(kind: "transition", toState: .invalidated, idempotent: false, reason: .credentialGenerationMismatch)
    case .invalidateActivationEpoch:
        guard state == .requested || state == .approved else {
            throw ApprovalTransitionError(code: "terminal_immutable")
        }
        return ApprovalTransitionOutcome(kind: "transition", toState: .invalidated, idempotent: false, reason: .activationEpochMismatch)
    }
}

enum ApprovalOperationKind: String, Decodable {
    case sourceEdit = "source_edit"
    case gitStage = "git_stage"
    case gitUnstage = "git_unstage"
    case gitCommit = "git_commit"
}

enum ApprovalRequestSource: String, Decodable {
    case owner
    case job
    case generatedUI = "generated_ui"
}

struct ApprovalRecord: Decodable, Equatable, Validatable {
    let approvalID: String
    let state: ApprovalState
    let requestedAt: String
    let updatedAt: String
    let expiresAt: String
    let activationEpoch: Int
    let credentialGeneration: Int
    let projectID: String
    let operationKind: ApprovalOperationKind
    let requestSource: ApprovalRequestSource
    let requestJobID: String?
    let requestMessageID: String?
    let nonce: String
    let headSHA: String?
    let contentSHA256: String?
    let invalidationReason: ApprovalInvalidationReason?

    enum CodingKeys: String, CodingKey {
        case approvalID = "approval_id"
        case state
        case requestedAt = "requested_at"
        case updatedAt = "updated_at"
        case expiresAt = "expires_at"
        case activationEpoch = "activation_epoch"
        case credentialGeneration = "credential_generation"
        case projectID = "project_id"
        case operationKind = "operation_kind"
        case requestSource = "request_source"
        case requestJobID = "request_job_id"
        case requestMessageID = "request_message_id"
        case nonce
        case headSHA = "head_sha"
        case contentSHA256 = "content_sha256"
        case invalidationReason = "invalidation_reason"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "approval_id", value: approvalID, prefix: "apr")
        try Validators.validateTimestamp(field: "requested_at", value: requestedAt)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
        try Validators.validateTimestamp(field: "expires_at", value: expiresAt)
        try Validators.validatePositiveInt(field: "activation_epoch", value: activationEpoch)
        try Validators.validatePositiveInt(field: "credential_generation", value: credentialGeneration)
        try Validators.validateProjectID(field: "project_id", value: projectID)
        if let requestJobID {
            try Validators.validatePrefixedID(field: "request_job_id", value: requestJobID, prefix: "job")
        }
        if let requestMessageID {
            try Validators.validatePrefixedID(field: "request_message_id", value: requestMessageID, prefix: "msg")
        }
        switch requestSource {
        case .owner:
            guard requestJobID == nil, requestMessageID == nil else {
                throw ValidationError.issue(field: "request_source", code: "invalid_value", message: "owner requests cannot claim job or message context")
            }
        case .job:
            guard requestJobID != nil else {
                throw ValidationError.issue(field: "request_job_id", code: "invalid_value", message: "job requests require a job ID")
            }
        case .generatedUI:
            guard requestJobID != nil, requestMessageID != nil else {
                throw ValidationError.issue(field: "request_source", code: "invalid_value", message: "generated UI requests require job and message context")
            }
        }
        try Validators.validateNonce(field: "nonce", value: nonce)
        try Validators.validateHex40(field: "head_sha", value: headSHA)
        try Validators.validateHex64(field: "content_sha256", value: contentSHA256)
        if state == .invalidated && invalidationReason == nil {
            throw ValidationError.issue(field: "invalidation_reason", code: "invalid_value", message: "invalidated approvals require a reason")
        }
    }
}
