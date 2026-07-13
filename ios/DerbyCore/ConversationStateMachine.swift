import Foundation

enum ConversationLockState: String, Decodable {
    case configurable
    case locked
}

enum ConversationChangeKind: String, Decodable {
    case initialSubmission = "initial_submission"
    case backendKind = "backend_kind"
    case project
    case agentProfile = "agent_profile"
    case model
    case reasoning
}

struct ConversationTransitionOutcome: Equatable {
    let kind: String
    let toLockState: ConversationLockState?
    let childLockState: ConversationLockState?
    let idempotent: Bool
}

struct ConversationTransitionError: Error, Equatable {
    let code: String
}

func applyConversationChange(from lockState: ConversationLockState, changeKind: ConversationChangeKind, canSafeSwitch: Bool) throws -> ConversationTransitionOutcome {
    if lockState == .configurable {
        if changeKind == .initialSubmission {
            return ConversationTransitionOutcome(kind: "transition", toLockState: .locked, childLockState: nil, idempotent: false)
        }
        return ConversationTransitionOutcome(kind: "no_change", toLockState: .configurable, childLockState: nil, idempotent: false)
    }
    switch changeKind {
    case .model where canSafeSwitch, .reasoning where canSafeSwitch:
        return ConversationTransitionOutcome(kind: "no_change", toLockState: .locked, childLockState: nil, idempotent: false)
    default:
        throw ConversationTransitionError(code: "fork_required")
    }
}

func validateConversationFork(sourceLockState: ConversationLockState) throws -> ConversationTransitionOutcome {
    guard sourceLockState == .locked else {
        throw ConversationTransitionError(code: "fork_not_required")
    }
    return ConversationTransitionOutcome(kind: "valid", toLockState: nil, childLockState: .configurable, idempotent: false)
}

func validatePromotion(sourceLockState: ConversationLockState, sourceWorkflow: WorkflowKind, targetWorkflow: WorkflowKind, sourceBackend: BackendKind) throws -> ConversationTransitionOutcome {
    guard sourceLockState == .locked else {
        throw ConversationTransitionError(code: "promotion_requires_locked_source")
    }
    guard sourceBackend == .pi else {
        throw ConversationTransitionError(code: "promotion_requires_pi_source")
    }
    guard sourceWorkflow == .chat || sourceWorkflow == .explore else {
        throw ConversationTransitionError(code: "promotion_requires_chat_or_explore_source")
    }
    guard targetWorkflow == .execute else {
        throw ConversationTransitionError(code: "promotion_target_must_be_execute")
    }
    return ConversationTransitionOutcome(kind: "valid", toLockState: nil, childLockState: .configurable, idempotent: false)
}

struct ConversationLock: Decodable, Equatable, Validatable {
    let state: ConversationLockState
    let lockedAt: String?
    let backendKind: BackendKind?
    let projectID: String?
    let agentProfile: String?
    let modelSwitchPolicy: SwitchPolicy?
    let reasoningSwitchPolicy: SwitchPolicy?

    enum CodingKeys: String, CodingKey {
        case state
        case lockedAt = "locked_at"
        case backendKind = "backend_kind"
        case projectID = "project_id"
        case agentProfile = "agent_profile"
        case modelSwitchPolicy = "model_switch_policy"
        case reasoningSwitchPolicy = "reasoning_switch_policy"
    }

    func validate() throws {
        switch state {
        case .configurable:
            if lockedAt != nil || backendKind != nil || projectID != nil || agentProfile != nil || modelSwitchPolicy != nil || reasoningSwitchPolicy != nil {
                throw ValidationError.issue(field: "lock", code: "invalid_value", message: "configurable lock cannot contain latched fields")
            }
        case .locked:
            guard lockedAt != nil, backendKind != nil, modelSwitchPolicy != nil, reasoningSwitchPolicy != nil else {
                throw ValidationError.issue(field: "lock", code: "invalid_value", message: "locked conversations require latched fields")
            }
            try Validators.validateTimestamp(field: "locked_at", value: lockedAt!)
            if let projectID {
                try Validators.validateProjectID(field: "project_id", value: projectID)
            }
            if let agentProfile {
                try Validators.validatePrefixedID(field: "agent_profile", value: agentProfile, prefix: "profile")
            }
        }
    }
}

struct ForkLink: Decodable, Equatable, Validatable {
    let conversationID: String
    let jobID: String
    let reason: String
    let contextHash: String

    enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case jobID = "job_id"
        case reason
        case contextHash = "context_hash"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "conversation_id", value: conversationID, prefix: "conv")
        try Validators.validatePrefixedID(field: "job_id", value: jobID, prefix: "job")
        try Validators.validateHex64(field: "context_hash", value: contextHash)
    }
}

struct PromotionLink: Decodable, Equatable, Validatable {
    let sourceConversationID: String
    let sourceJobID: String
    let objectiveHash: String
    let transcriptExcerptHash: String
    let projectContextHash: String

    enum CodingKeys: String, CodingKey {
        case sourceConversationID = "source_conversation_id"
        case sourceJobID = "source_job_id"
        case objectiveHash = "objective_hash"
        case transcriptExcerptHash = "transcript_excerpt_hash"
        case projectContextHash = "project_context_hash"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "source_conversation_id", value: sourceConversationID, prefix: "conv")
        try Validators.validatePrefixedID(field: "source_job_id", value: sourceJobID, prefix: "job")
        try Validators.validateHex64(field: "objective_hash", value: objectiveHash)
        try Validators.validateHex64(field: "transcript_excerpt_hash", value: transcriptExcerptHash)
        try Validators.validateHex64(field: "project_context_hash", value: projectContextHash)
    }
}

struct ConversationRecord: Decodable, Equatable, Validatable {
    let conversationID: String
    let createdAt: String
    let updatedAt: String
    let workflowKind: WorkflowKind
    let title: String
    let presetID: String
    let projectID: String?
    let selectedBackendKind: BackendKind
    let selectedAgentProfile: String?
    let selectedModel: String?
    let selectedReasoningLevel: String?
    let lock: ConversationLock
    let forkedFrom: ForkLink?
    let promotion: PromotionLink?

    enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case workflowKind = "workflow_kind"
        case title
        case presetID = "preset_id"
        case projectID = "project_id"
        case selectedBackendKind = "selected_backend_kind"
        case selectedAgentProfile = "selected_agent_profile"
        case selectedModel = "selected_model"
        case selectedReasoningLevel = "selected_reasoning_level"
        case lock
        case forkedFrom = "forked_from"
        case promotion
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "conversation_id", value: conversationID, prefix: "conv")
        try Validators.validateTimestamp(field: "created_at", value: createdAt)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
        try Validators.validatePrefixedID(field: "preset_id", value: presetID, prefix: "preset")
        if let projectID {
            try Validators.validateProjectID(field: "project_id", value: projectID)
        }
        if let selectedAgentProfile {
            try Validators.validatePrefixedID(field: "selected_agent_profile", value: selectedAgentProfile, prefix: "profile")
        }
        try Validators.validateReasoningLevel(field: "selected_reasoning_level", value: selectedReasoningLevel)
        try lock.validate()
        if lock.state == .locked {
            guard selectedBackendKind == lock.backendKind else {
                throw ValidationError.issue(field: "selected_backend_kind", code: "invalid_value", message: "selection differs from latched lock")
            }
            guard projectID == lock.projectID else {
                throw ValidationError.issue(field: "project_id", code: "invalid_value", message: "selection differs from latched lock")
            }
            guard selectedAgentProfile == lock.agentProfile else {
                throw ValidationError.issue(field: "selected_agent_profile", code: "invalid_value", message: "selection differs from latched lock")
            }
        }
        try forkedFrom?.validate()
        try promotion?.validate()
        if promotion != nil && workflowKind != .execute {
            throw ValidationError.issue(field: "promotion", code: "invalid_value", message: "promotion links require execute workflow")
        }
    }
}
