import Foundation

enum WorkflowKind: String, Decodable {
    case chat
    case explore
    case execute
}

enum BackendKind: String, Decodable {
    case pi
    case opencodeHTTP = "opencode-http"
    case direct
}

enum Availability: String, Decodable {
    case available
    case unavailable
}

enum RefreshState: String, Decodable {
    case fresh
}

enum SwitchPolicy: String, Decodable {
    case allowed
    case requiresFork = "requires-fork"
}

enum FallbackPolicy: String, Decodable {
    case forbidden
    case automatic
}

enum ProfileStatus: String, Decodable {
    case available
}

enum ModelValidationState: String, Decodable {
    case implicitDefault = "implicit-default"
    case validated
}

enum RequestedChange: String, Decodable {
    case none
    case model
    case reasoning
}

enum CompatibilityErrorCode: String, Decodable {
    case backendUnavailable = "backend_unavailable"
    case capabilitiesStale = "capabilities_stale"
    case projectInstanceMismatch = "project_instance_mismatch"
    case profileUnavailable = "profile_unavailable"
    case modelUnsupported = "model_unsupported"
    case modelSwitchUnsupported = "model_switch_unsupported"
    case reasoningSwitchUnsupported = "reasoning_switch_unsupported"
    case workflowUnsupported = "workflow_unsupported"
}

struct AgentProfileChoice: Decodable, Equatable, Validatable {
    let profileID: String
    let label: String
    let status: ProfileStatus

    enum CodingKeys: String, CodingKey {
        case profileID = "profile_id"
        case label
        case status
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "profile_id", value: profileID, prefix: "profile")
    }
}

struct ModelChoice: Decodable, Equatable, Validatable {
    let modelID: String
    let label: String
    let validationState: ModelValidationState

    enum CodingKeys: String, CodingKey {
        case modelID = "model_id"
        case label
        case validationState = "validation_state"
    }

    func validate() throws {
        guard !modelID.isEmpty else {
            throw ValidationError.issue(field: "model_id", code: "invalid_value", message: "required")
        }
    }
}

struct CapabilityDescriptor: Decodable, Equatable, Validatable {
    let sessionResume: Bool
    let attachments: Bool
    let supportsAgentProfiles: Bool
    let safeInSessionModelSwitch: Bool
    let safeInSessionReasoningSwitch: Bool
    let permissionRelay: Bool
    let supportedWorkflows: [WorkflowKind]
    let availableAgentProfiles: [AgentProfileChoice]
    let modelChoices: [ModelChoice]

    enum CodingKeys: String, CodingKey {
        case sessionResume = "session_resume"
        case attachments
        case supportsAgentProfiles = "supports_agent_profiles"
        case safeInSessionModelSwitch = "safe_in_session_model_switch"
        case safeInSessionReasoningSwitch = "safe_in_session_reasoning_switch"
        case permissionRelay = "permission_relay"
        case supportedWorkflows = "supported_workflows"
        case availableAgentProfiles = "available_agent_profiles"
        case modelChoices = "model_choices"
    }

    func validate() throws {
        try availableAgentProfiles.forEach { try $0.validate() }
        try modelChoices.forEach { try $0.validate() }
        if !supportsAgentProfiles && !availableAgentProfiles.isEmpty {
            throw ValidationError.issue(field: "available_agent_profiles", code: "invalid_value", message: "profiles advertised while supports_agent_profiles=false")
        }
    }
}

struct BackendAvailabilityRecord: Decodable, Equatable, Validatable {
    let backendKind: BackendKind
    let availability: Availability
    let refreshState: RefreshState
    let checkedAt: String
    let capabilities: CapabilityDescriptor

    enum CodingKeys: String, CodingKey {
        case backendKind = "backend_kind"
        case availability
        case refreshState = "refresh_state"
        case checkedAt = "checked_at"
        case capabilities
    }

    func validate() throws {
        try Validators.validateTimestamp(field: "checked_at", value: checkedAt)
        try capabilities.validate()
    }
}

struct BackendInstanceRecord: Decodable, Equatable, Validatable {
    let backendInstanceID: String
    let backendKind: BackendKind
    let projectID: String
    let projectRootHash: String
    let serverURL: String
    let lastVerifiedAt: String
    let availability: Availability

    enum CodingKeys: String, CodingKey {
        case backendInstanceID = "backend_instance_id"
        case backendKind = "backend_kind"
        case projectID = "project_id"
        case projectRootHash = "project_root_hash"
        case serverURL = "server_url"
        case lastVerifiedAt = "last_verified_at"
        case availability
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "backend_instance_id", value: backendInstanceID, prefix: "bki")
        try Validators.validateProjectID(field: "project_id", value: projectID)
        try Validators.validateHex64(field: "project_root_hash", value: projectRootHash)
        try Validators.validateLoopbackURL(field: "server_url", value: serverURL)
        try Validators.validateTimestamp(field: "last_verified_at", value: lastVerifiedAt)
    }
}

struct CapabilitySnapshot: Decodable, Equatable, Validatable {
    let revision: Int
    let checkedAt: String
    let sessionResume: Bool
    let attachments: Bool
    let supportsAgentProfiles: Bool
    let safeInSessionModelSwitch: Bool
    let safeInSessionReasoningSwitch: Bool
    let permissionRelay: Bool
    let supportedWorkflows: [WorkflowKind]

    enum CodingKeys: String, CodingKey {
        case revision
        case checkedAt = "checked_at"
        case sessionResume = "session_resume"
        case attachments
        case supportsAgentProfiles = "supports_agent_profiles"
        case safeInSessionModelSwitch = "safe_in_session_model_switch"
        case safeInSessionReasoningSwitch = "safe_in_session_reasoning_switch"
        case permissionRelay = "permission_relay"
        case supportedWorkflows = "supported_workflows"
    }

    func validate() throws {
        try Validators.validatePositiveInt(field: "revision", value: revision)
        try Validators.validateTimestamp(field: "checked_at", value: checkedAt)
    }
}

struct ResolvedRunConfig: Decodable, Equatable, Validatable {
    let presetID: String
    let backendKind: BackendKind
    let backendInstanceID: String?
    let agentProfile: String?
    let model: String?
    let workflowKind: WorkflowKind
    let reasoningLevel: String?
    let timeoutSeconds: Int
    let permissionMode: String
    let projectID: String?
    let projectRootHash: String?
    let capabilitySnapshot: CapabilitySnapshot
    let configRevision: Int
    let fallbackPolicy: FallbackPolicy

    enum CodingKeys: String, CodingKey {
        case presetID = "preset_id"
        case backendKind = "backend_kind"
        case backendInstanceID = "backend_instance_id"
        case agentProfile = "agent_profile"
        case model
        case workflowKind = "workflow_kind"
        case reasoningLevel = "reasoning_level"
        case timeoutSeconds = "timeout_seconds"
        case permissionMode = "permission_mode"
        case projectID = "project_id"
        case projectRootHash = "project_root_hash"
        case capabilitySnapshot = "capability_snapshot"
        case configRevision = "config_revision"
        case fallbackPolicy = "fallback_policy"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "preset_id", value: presetID, prefix: "preset")
        if let backendInstanceID {
            try Validators.validatePrefixedID(field: "backend_instance_id", value: backendInstanceID, prefix: "bki")
        }
        if let agentProfile {
            try Validators.validatePrefixedID(field: "agent_profile", value: agentProfile, prefix: "profile")
        }
        try Validators.validateReasoningLevel(field: "reasoning_level", value: reasoningLevel)
        try Validators.validatePositiveInt(field: "timeout_seconds", value: timeoutSeconds)
        guard timeoutSeconds <= 3600 else {
            throw ValidationError.issue(field: "timeout_seconds", code: "invalid_value", message: "must not exceed 3600")
        }
        try Validators.validatePermissionMode(field: "permission_mode", value: permissionMode)
        if let projectID {
            try Validators.validateProjectID(field: "project_id", value: projectID)
        }
        try Validators.validateHex64(field: "project_root_hash", value: projectRootHash)
        try capabilitySnapshot.validate()
        guard fallbackPolicy == .forbidden else {
            throw ValidationError.issue(field: "fallback_policy", code: "invalid_value", message: "fallback is forbidden")
        }
        try Validators.validatePositiveInt(field: "config_revision", value: configRevision)
        if workflowKind == .execute && projectID == nil {
            throw ValidationError.issue(field: "project_id", code: "invalid_value", message: "execute workflows require a project")
        }
    }
}

struct RunPresetRecord: Decodable, Equatable, Validatable {
    let presetID: String
    let name: String
    let configRevision: Int
    let workflowKind: WorkflowKind
    let backendKind: BackendKind
    let agentProfile: String?
    let model: String?
    let reasoningLevel: String?
    let timeoutSeconds: Int
    let permissionMode: String
    let projectRequired: Bool
    let fallbackPolicy: FallbackPolicy

    enum CodingKeys: String, CodingKey {
        case presetID = "preset_id"
        case name
        case configRevision = "config_revision"
        case workflowKind = "workflow_kind"
        case backendKind = "backend_kind"
        case agentProfile = "agent_profile"
        case model
        case reasoningLevel = "reasoning_level"
        case timeoutSeconds = "timeout_seconds"
        case permissionMode = "permission_mode"
        case projectRequired = "project_required"
        case fallbackPolicy = "fallback_policy"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "preset_id", value: presetID, prefix: "preset")
        try Validators.validatePositiveInt(field: "config_revision", value: configRevision)
        if let agentProfile {
            try Validators.validatePrefixedID(field: "agent_profile", value: agentProfile, prefix: "profile")
        }
        try Validators.validateReasoningLevel(field: "reasoning_level", value: reasoningLevel)
        try Validators.validatePositiveInt(field: "timeout_seconds", value: timeoutSeconds)
        guard timeoutSeconds <= 3600 else {
            throw ValidationError.issue(field: "timeout_seconds", code: "invalid_value", message: "must not exceed 3600")
        }
        try Validators.validatePermissionMode(field: "permission_mode", value: permissionMode)
        guard fallbackPolicy == .forbidden else {
            throw ValidationError.issue(field: "fallback_policy", code: "invalid_value", message: "fallback is forbidden")
        }
        if workflowKind == .execute && !projectRequired {
            throw ValidationError.issue(field: "project_required", code: "invalid_value", message: "execute preset must require a project")
        }
    }
}

struct CompatibilityInput {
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
}

struct CompatibilityError: Error, Equatable {
    let code: CompatibilityErrorCode
    let fallbackPolicy: FallbackPolicy
}

func validateCompatibility(_ input: CompatibilityInput) throws {
    try Validators.validatePositiveInt(field: "required_capability_revision", value: input.requiredCapabilityRevision)
    try Validators.validatePositiveInt(field: "actual_capability_revision", value: input.actualCapabilityRevision)
    guard input.selectedBackendAvailability == .available else {
        throw CompatibilityError(code: .backendUnavailable, fallbackPolicy: input.fallbackPolicy)
    }
    guard input.requiredCapabilityRevision == input.actualCapabilityRevision else {
        throw CompatibilityError(code: .capabilitiesStale, fallbackPolicy: input.fallbackPolicy)
    }
    guard input.supportedWorkflows.contains(input.workflowKind) else {
        throw CompatibilityError(code: .workflowUnsupported, fallbackPolicy: input.fallbackPolicy)
    }
    if let projectID = input.projectID, let instanceProjectID = input.instanceProjectID, projectID != instanceProjectID {
        throw CompatibilityError(code: .projectInstanceMismatch, fallbackPolicy: input.fallbackPolicy)
    }
    if let agentProfile = input.agentProfile, (!input.supportsAgentProfiles || !input.availableProfiles.contains(agentProfile)) {
        throw CompatibilityError(code: .profileUnavailable, fallbackPolicy: input.fallbackPolicy)
    }
    if let model = input.model, !input.availableModels.contains(model) {
        throw CompatibilityError(code: .modelUnsupported, fallbackPolicy: input.fallbackPolicy)
    }
    if input.requestedChange == .model && !input.safeInSessionModelSwitch {
        throw CompatibilityError(code: .modelSwitchUnsupported, fallbackPolicy: input.fallbackPolicy)
    }
    if input.requestedChange == .reasoning && !input.safeInSessionReasoningSwitch {
        throw CompatibilityError(code: .reasoningSwitchUnsupported, fallbackPolicy: input.fallbackPolicy)
    }
}
