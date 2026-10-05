import Foundation

public struct DerbyCapabilityReason: Codable, Equatable, Sendable {
    public let code: String
    public let message: String

    public init(code: String, message: String) {
        self.code = code
        self.message = message
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["code", "message"])
        code = try object.required("code")
        message = try object.required("message")
        guard DerbyWireValidation.bounded(code, min: 1, max: 128), DerbyWireValidation.bounded(message, min: 1, max: 8_192) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyModelChoiceView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let label: String
    public let validationState: String

    enum CodingKeys: String, CodingKey {
        case id
        case label
        case validationState = "validation_state"
    }

    public init(id: String, label: String, validationState: String) {
        self.id = id
        self.label = label
        self.validationState = validationState
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["id", "label", "validation_state"])
        id = try object.required("id")
        label = try object.required("label")
        validationState = try object.required("validation_state")
        guard DerbyWireValidation.bounded(id, min: 1, max: 256), DerbyWireValidation.bounded(label, min: 1, max: 256), ["implicit-default", "validated"].contains(validationState) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyAgentProfileChoiceView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let label: String
    public let available: Bool
    public let reason: DerbyCapabilityReason?

    public init(id: String, label: String, available: Bool, reason: DerbyCapabilityReason? = nil) {
        self.id = id
        self.label = label
        self.available = available
        self.reason = reason
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["id", "label", "available"], optional: ["reason"])
        id = try object.required("id")
        label = try object.required("label")
        available = try object.required("available")
        reason = try object.optional("reason")
        guard DerbyWireValidation.matches(id, "^profile_[a-z0-9]{16,32}$"), DerbyWireValidation.bounded(label, min: 1, max: 128) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyRuntimeSupportsView: Codable, Equatable, Sendable {
    public let agentProfileSelection: Bool
    public let modelOverride: Bool
    public let reasoningOverride: Bool
    public let inSessionModelSwitch: Bool
    public let inSessionReasoningSwitch: Bool
    public let sessionResume: Bool
    public let permissionRelay: Bool
    public let attachments: Bool

    enum CodingKeys: String, CodingKey {
        case agentProfileSelection = "agent_profile_selection"
        case modelOverride = "model_override"
        case reasoningOverride = "reasoning_override"
        case inSessionModelSwitch = "in_session_model_switch"
        case inSessionReasoningSwitch = "in_session_reasoning_switch"
        case sessionResume = "session_resume"
        case permissionRelay = "permission_relay"
        case attachments
    }

    public init(
        agentProfileSelection: Bool,
        modelOverride: Bool,
        reasoningOverride: Bool,
        inSessionModelSwitch: Bool,
        inSessionReasoningSwitch: Bool,
        sessionResume: Bool,
        permissionRelay: Bool,
        attachments: Bool
    ) {
        self.agentProfileSelection = agentProfileSelection
        self.modelOverride = modelOverride
        self.reasoningOverride = reasoningOverride
        self.inSessionModelSwitch = inSessionModelSwitch
        self.inSessionReasoningSwitch = inSessionReasoningSwitch
        self.sessionResume = sessionResume
        self.permissionRelay = permissionRelay
        self.attachments = attachments
    }

    public init(from decoder: Decoder) throws {
        let required: Set<String> = ["agent_profile_selection", "model_override", "reasoning_override", "in_session_model_switch", "in_session_reasoning_switch", "session_resume", "permission_relay", "attachments"]
        let object = try DerbyWireObject(from: decoder, required: required)
        agentProfileSelection = try object.required("agent_profile_selection")
        modelOverride = try object.required("model_override")
        reasoningOverride = try object.required("reasoning_override")
        inSessionModelSwitch = try object.required("in_session_model_switch")
        inSessionReasoningSwitch = try object.required("in_session_reasoning_switch")
        sessionResume = try object.required("session_resume")
        permissionRelay = try object.required("permission_relay")
        attachments = try object.required("attachments")
    }
}

public struct DerbyRuntimeConcurrencyView: Codable, Equatable, Sendable {
    public let scope: String
    public let maxActiveRuns: Int

    enum CodingKeys: String, CodingKey {
        case scope
        case maxActiveRuns = "max_active_runs"
    }

    public init(scope: String, maxActiveRuns: Int) {
        self.scope = scope
        self.maxActiveRuns = maxActiveRuns
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["scope", "max_active_runs"])
        scope = try object.required("scope")
        maxActiveRuns = try object.required("max_active_runs")
        guard ["global", "instance"].contains(scope), (1 ... 64).contains(maxActiveRuns) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyRuntimeCapabilityView: Codable, Equatable, Sendable, Identifiable {
    public let backendKind: String
    public let available: Bool
    public let unavailableReason: DerbyCapabilityReason?
    public let workflowKinds: [String]
    public let supports: DerbyRuntimeSupportsView
    public let projectDirectoryBehavior: String
    public let concurrency: DerbyRuntimeConcurrencyView
    public let discoveredProfiles: [DerbyAgentProfileChoiceView]
    public let modelChoices: [DerbyModelChoiceView]
    public let refreshedAt: String

    public var id: String { backendKind }

    enum CodingKeys: String, CodingKey {
        case backendKind = "backend_kind"
        case available
        case unavailableReason = "unavailable_reason"
        case workflowKinds = "workflow_kinds"
        case supports
        case projectDirectoryBehavior = "project_directory_behavior"
        case concurrency
        case discoveredProfiles = "discovered_profiles"
        case modelChoices = "model_choices"
        case refreshedAt = "refreshed_at"
    }

    public init(
        backendKind: String,
        available: Bool,
        unavailableReason: DerbyCapabilityReason? = nil,
        workflowKinds: [String],
        supports: DerbyRuntimeSupportsView,
        projectDirectoryBehavior: String,
        concurrency: DerbyRuntimeConcurrencyView,
        discoveredProfiles: [DerbyAgentProfileChoiceView] = [],
        modelChoices: [DerbyModelChoiceView] = [],
        refreshedAt: String
    ) {
        self.backendKind = backendKind
        self.available = available
        self.unavailableReason = unavailableReason
        self.workflowKinds = workflowKinds
        self.supports = supports
        self.projectDirectoryBehavior = projectDirectoryBehavior
        self.concurrency = concurrency
        self.discoveredProfiles = discoveredProfiles
        self.modelChoices = modelChoices
        self.refreshedAt = refreshedAt
    }

    public init(from decoder: Decoder) throws {
        let required: Set<String> = ["backend_kind", "available", "workflow_kinds", "supports", "project_directory_behavior", "concurrency", "refreshed_at"]
        let object = try DerbyWireObject(from: decoder, required: required, optional: ["unavailable_reason", "discovered_profiles", "model_choices"])
        backendKind = try object.required("backend_kind")
        available = try object.required("available")
        unavailableReason = try object.optional("unavailable_reason")
        workflowKinds = try object.required("workflow_kinds")
        supports = try object.required("supports")
        projectDirectoryBehavior = try object.required("project_directory_behavior")
        concurrency = try object.required("concurrency")
        discoveredProfiles = try object.optional("discovered_profiles") ?? []
        modelChoices = try object.optional("model_choices") ?? []
        refreshedAt = try object.required("refreshed_at")
        guard DerbyWireValidation.backends.contains(backendKind),
              !workflowKinds.isEmpty,
              Set(workflowKinds).count == workflowKinds.count,
              workflowKinds.allSatisfy(DerbyWireValidation.workflows.contains),
              ["none", "instance_bound"].contains(projectDirectoryBehavior),
              DerbyWireValidation.timestamp(refreshedAt) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyRunPresetView: Codable, Equatable, Sendable, Identifiable {
    public struct ExecutePlan: Codable, Equatable, Sendable {
        public let planID: String

        enum CodingKeys: String, CodingKey {
            case planID = "plan_id"
        }

        public init(planID: String) {
            self.planID = planID
        }

        public init(from decoder: Decoder) throws {
            let object = try DerbyWireObject(from: decoder, required: ["plan_id"])
            planID = try object.required("plan_id")
            guard DerbyWireValidation.matches(planID, "^plan_[a-z0-9._-]{3,64}$") else { throw DerbyTransportError.malformedResponse }
        }
    }

    public let id: String
    public let revision: Int
    public let name: String
    public let description: String?
    public let workflowKind: String
    public let backendKind: String
    public let requiresProject: Bool
    public let allowedAgentProfiles: [String]
    public let defaultAgentProfile: String?
    public let modelChoices: [DerbyModelChoiceView]
    public let defaultModelID: String?
    public let reasoningChoices: [String]
    public let defaultReasoningLevel: String?
    public let timeoutSeconds: Int
    public let permissionMode: String
    public let attachmentsAllowed: Bool
    public let executePlan: ExecutePlan?

    enum CodingKeys: String, CodingKey {
        case id
        case revision
        case name
        case description
        case workflowKind = "workflow_kind"
        case backendKind = "backend_kind"
        case requiresProject = "requires_project"
        case allowedAgentProfiles = "allowed_agent_profiles"
        case defaultAgentProfile = "default_agent_profile"
        case modelChoices = "model_choices"
        case defaultModelID = "default_model_id"
        case reasoningChoices = "reasoning_choices"
        case defaultReasoningLevel = "default_reasoning_level"
        case timeoutSeconds = "timeout_seconds"
        case permissionMode = "permission_mode"
        case attachmentsAllowed = "attachments_allowed"
        case executePlan = "execute_plan"
    }

    public init(
        id: String,
        revision: Int,
        name: String,
        description: String? = nil,
        workflowKind: String,
        backendKind: String,
        requiresProject: Bool,
        allowedAgentProfiles: [String] = [],
        defaultAgentProfile: String? = nil,
        modelChoices: [DerbyModelChoiceView],
        defaultModelID: String? = nil,
        reasoningChoices: [String] = [],
        defaultReasoningLevel: String? = nil,
        timeoutSeconds: Int,
        permissionMode: String,
        attachmentsAllowed: Bool,
        executePlan: ExecutePlan? = nil
    ) {
        self.id = id
        self.revision = revision
        self.name = name
        self.description = description
        self.workflowKind = workflowKind
        self.backendKind = backendKind
        self.requiresProject = requiresProject
        self.allowedAgentProfiles = allowedAgentProfiles
        self.defaultAgentProfile = defaultAgentProfile
        self.modelChoices = modelChoices
        self.defaultModelID = defaultModelID
        self.reasoningChoices = reasoningChoices
        self.defaultReasoningLevel = defaultReasoningLevel
        self.timeoutSeconds = timeoutSeconds
        self.permissionMode = permissionMode
        self.attachmentsAllowed = attachmentsAllowed
        self.executePlan = executePlan
    }

    public init(from decoder: Decoder) throws {
        let required: Set<String> = ["id", "revision", "name", "workflow_kind", "backend_kind", "timeout_seconds", "permission_mode", "attachments_allowed", "model_choices"]
        let optional: Set<String> = ["description", "requires_project", "allowed_agent_profiles", "default_agent_profile", "default_model_id", "reasoning_choices", "default_reasoning_level", "execute_plan"]
        let object = try DerbyWireObject(from: decoder, required: required, optional: optional)
        id = try object.required("id")
        revision = try object.required("revision")
        name = try object.required("name")
        description = try object.optional("description")
        workflowKind = try object.required("workflow_kind")
        backendKind = try object.required("backend_kind")
        requiresProject = try object.optional("requires_project") ?? false
        allowedAgentProfiles = try object.optional("allowed_agent_profiles") ?? []
        defaultAgentProfile = try object.optional("default_agent_profile")
        modelChoices = try object.required("model_choices")
        defaultModelID = try object.optional("default_model_id")
        reasoningChoices = try object.optional("reasoning_choices") ?? []
        defaultReasoningLevel = try object.optional("default_reasoning_level")
        timeoutSeconds = try object.required("timeout_seconds")
        permissionMode = try object.required("permission_mode")
        attachmentsAllowed = try object.required("attachments_allowed")
        executePlan = try object.optional("execute_plan")
        guard DerbyWireValidation.matches(id, "^preset_[a-z0-9]{16,32}$"), revision > 0,
              DerbyWireValidation.bounded(name, min: 1, max: 128),
              description.map({ DerbyWireValidation.bounded($0, max: 8_192) }) ?? true,
              DerbyWireValidation.workflows.contains(workflowKind), DerbyWireValidation.backends.contains(backendKind),
              Set(allowedAgentProfiles).count == allowedAgentProfiles.count,
              allowedAgentProfiles.allSatisfy({ DerbyWireValidation.matches($0, "^profile_[a-z0-9]{16,32}$") }),
              defaultAgentProfile.map({ DerbyWireValidation.matches($0, "^profile_[a-z0-9]{16,32}$") }) ?? true,
              !modelChoices.isEmpty,
              defaultModelID.map({ DerbyWireValidation.bounded($0, min: 1, max: 256) }) ?? true,
              Set(reasoningChoices).count == reasoningChoices.count,
              reasoningChoices.allSatisfy(DerbyWireValidation.reasoningLevels.contains),
              defaultReasoningLevel.map(DerbyWireValidation.reasoningLevels.contains) ?? true,
              (1 ... 3_600).contains(timeoutSeconds), ["read_only", "approval_required"].contains(permissionMode) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyConversationSelectionView: Codable, Equatable, Sendable {
    public let presetID: String
    public let projectID: String?
    public let agentProfile: String?
    public let model: String?
    public let reasoningLevel: String?

    enum CodingKeys: String, CodingKey {
        case presetID = "preset_id"
        case projectID = "project_id"
        case agentProfile = "agent_profile"
        case model
        case reasoningLevel = "reasoning_level"
    }

    public init(
        presetID: String,
        projectID: String? = nil,
        agentProfile: String? = nil,
        model: String? = nil,
        reasoningLevel: String? = nil
    ) {
        self.presetID = presetID
        self.projectID = projectID
        self.agentProfile = agentProfile
        self.model = model
        self.reasoningLevel = reasoningLevel
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["preset_id"], optional: ["project_id", "agent_profile", "model", "reasoning_level"])
        presetID = try object.required("preset_id")
        projectID = try object.optional("project_id")
        agentProfile = try object.optional("agent_profile")
        model = try object.optional("model")
        reasoningLevel = try object.optional("reasoning_level")
        guard DerbyWireValidation.matches(presetID, "^preset_[a-z0-9]{16,32}$"),
              projectID.map({ DerbyWireValidation.matches($0, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$") }) ?? true,
              agentProfile.map({ DerbyWireValidation.matches($0, "^profile_[a-z0-9]{16,32}$") }) ?? true,
              model.map({ DerbyWireValidation.bounded($0, min: 1, max: 256) }) ?? true,
              reasoningLevel.map(DerbyWireValidation.reasoningLevels.contains) ?? true else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyConversationLockView: Codable, Equatable, Sendable {
    public let status: String
    public let lockedFields: [String]
    public let modelSwitchAllowed: Bool
    public let reasoningSwitchAllowed: Bool

    enum CodingKeys: String, CodingKey {
        case status
        case lockedFields = "locked_fields"
        case modelSwitchAllowed = "model_switch_allowed"
        case reasoningSwitchAllowed = "reasoning_switch_allowed"
    }

    public init(status: String, lockedFields: [String], modelSwitchAllowed: Bool, reasoningSwitchAllowed: Bool) {
        self.status = status
        self.lockedFields = lockedFields
        self.modelSwitchAllowed = modelSwitchAllowed
        self.reasoningSwitchAllowed = reasoningSwitchAllowed
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["status", "locked_fields", "model_switch_allowed", "reasoning_switch_allowed"])
        status = try object.required("status")
        lockedFields = try object.required("locked_fields")
        modelSwitchAllowed = try object.required("model_switch_allowed")
        reasoningSwitchAllowed = try object.required("reasoning_switch_allowed")
        let validShape = status == "configurable"
            ? lockedFields.isEmpty && !modelSwitchAllowed && !reasoningSwitchAllowed
            : lockedFields.contains("backend_kind")
        guard ["configurable", "locked"].contains(status), Set(lockedFields).count == lockedFields.count,
              lockedFields.allSatisfy({ ["backend_kind", "project_id", "agent_profile"].contains($0) }), validShape else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyConversationLinkView: Codable, Equatable, Sendable {
    public let conversationID: String
    public let contextSHA256: String

    enum CodingKeys: String, CodingKey {
        case conversationID = "conversation_id"
        case contextSHA256 = "context_sha256"
    }

    public init(conversationID: String, contextSHA256: String) {
        self.conversationID = conversationID
        self.contextSHA256 = contextSHA256
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["conversation_id", "context_sha256"])
        conversationID = try object.required("conversation_id")
        contextSHA256 = try object.required("context_sha256")
        guard DerbyWireValidation.matches(conversationID, "^conv_[a-z0-9]{16,32}$"), DerbyWireValidation.matches(contextSHA256, "^[a-f0-9]{64}$") else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyConversationView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let title: String?
    public let createdAt: String
    public let updatedAt: String
    public var selection: DerbyConversationSelectionView
    public var lock: DerbyConversationLockView
    public var latestJobID: String?
    public var activeJobID: String?
    public var unreadCount: Int
    public let forkOf: DerbyConversationLinkView?
    public let promotedFrom: DerbyConversationLinkView?

    enum CodingKeys: String, CodingKey {
        case id
        case title
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case selection
        case lock
        case latestJobID = "latest_job_id"
        case activeJobID = "active_job_id"
        case unreadCount = "unread_count"
        case forkOf = "fork_of"
        case promotedFrom = "promoted_from"
    }

    public init(
        id: String,
        title: String? = nil,
        createdAt: String,
        updatedAt: String,
        selection: DerbyConversationSelectionView,
        lock: DerbyConversationLockView,
        latestJobID: String? = nil,
        activeJobID: String? = nil,
        unreadCount: Int,
        forkOf: DerbyConversationLinkView? = nil,
        promotedFrom: DerbyConversationLinkView? = nil
    ) {
        self.id = id
        self.title = title
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.selection = selection
        self.lock = lock
        self.latestJobID = latestJobID
        self.activeJobID = activeJobID
        self.unreadCount = unreadCount
        self.forkOf = forkOf
        self.promotedFrom = promotedFrom
    }

    public init(from decoder: Decoder) throws {
        let required: Set<String> = ["id", "created_at", "updated_at", "selection", "lock", "unread_count"]
        let object = try DerbyWireObject(from: decoder, required: required, optional: ["title", "latest_job_id", "active_job_id", "fork_of", "promoted_from"])
        id = try object.required("id")
        title = try object.optional("title")
        createdAt = try object.required("created_at")
        updatedAt = try object.required("updated_at")
        selection = try object.required("selection")
        lock = try object.required("lock")
        latestJobID = try object.optional("latest_job_id")
        activeJobID = try object.optional("active_job_id")
        unreadCount = try object.required("unread_count")
        forkOf = try object.optional("fork_of")
        promotedFrom = try object.optional("promoted_from")
        guard DerbyWireValidation.matches(id, "^conv_[a-z0-9]{16,32}$"),
              title.map({ DerbyWireValidation.bounded($0, max: 256) }) ?? true,
              DerbyWireValidation.timestamp(createdAt), DerbyWireValidation.timestamp(updatedAt),
              latestJobID.map({ DerbyWireValidation.matches($0, "^job_[a-z0-9]{16,32}$") }) ?? true,
              activeJobID.map({ DerbyWireValidation.matches($0, "^job_[a-z0-9]{16,32}$") }) ?? true,
              unreadCount >= 0,
              lock.status != "locked" || lock.lockedFields.contains("project_id") == (selection.projectID != nil),
              lock.status != "locked" || lock.lockedFields.contains("agent_profile") == (selection.agentProfile != nil) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyAttachmentSnapshot: Codable, Equatable, Sendable, Identifiable {
    public let uploadID: String
    public let filename: String
    public let mediaType: String
    public let sizeBytes: Int64

    public var id: String { uploadID }

    enum CodingKeys: String, CodingKey {
        case uploadID = "upload_id"
        case filename
        case mediaType = "media_type"
        case sizeBytes = "size_bytes"
    }

    public init(uploadID: String, filename: String, mediaType: String, sizeBytes: Int64) {
        self.uploadID = uploadID
        self.filename = filename
        self.mediaType = mediaType
        self.sizeBytes = sizeBytes
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["upload_id", "filename", "media_type", "size_bytes"])
        uploadID = try object.required("upload_id")
        filename = try object.required("filename")
        mediaType = try object.required("media_type")
        sizeBytes = try object.required("size_bytes")
        guard DerbyWireValidation.matches(uploadID, "^upl_[a-z0-9]{16,32}$"),
              DerbyWireValidation.bounded(filename, min: 1, max: 255),
              DerbyWireValidation.matches(mediaType, "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$"),
              (0 ... 26_214_400).contains(sizeBytes) else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyUploadView: Codable, Equatable, Sendable {
    public let id: String
    public let filename: String
    public let mediaType: String
    public let sizeBytes: Int64
    public let state: String
    public let createdAt: String
    public let expiresAt: String
    public let sha256: String?
    public let mediaID: String?
    public let claimedByJobID: String?

    enum CodingKeys: String, CodingKey {
        case id
        case filename
        case mediaType = "media_type"
        case sizeBytes = "size_bytes"
        case state
        case createdAt = "created_at"
        case expiresAt = "expires_at"
        case sha256
        case mediaID = "media_id"
        case claimedByJobID = "claimed_by_job_id"
    }

    public init(id: String, filename: String, mediaType: String, sizeBytes: Int64, state: String, createdAt: String, expiresAt: String, sha256: String? = nil, mediaID: String? = nil, claimedByJobID: String? = nil) {
        self.id = id
        self.filename = filename
        self.mediaType = mediaType
        self.sizeBytes = sizeBytes
        self.state = state
        self.createdAt = createdAt
        self.expiresAt = expiresAt
        self.sha256 = sha256
        self.mediaID = mediaID
        self.claimedByJobID = claimedByJobID
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["id", "filename", "media_type", "size_bytes", "state", "created_at", "expires_at"], optional: ["sha256", "media_id", "claimed_by_job_id"])
        id = try object.required("id")
        filename = try object.required("filename")
        mediaType = try object.required("media_type")
        sizeBytes = try object.required("size_bytes")
        state = try object.required("state")
        createdAt = try object.required("created_at")
        expiresAt = try object.required("expires_at")
        sha256 = try object.optional("sha256")
        mediaID = try object.optional("media_id")
        claimedByJobID = try object.optional("claimed_by_job_id")
        guard DerbyWireValidation.matches(id, "^upl_[a-z0-9]{16,32}$"),
              DerbyWireValidation.bounded(filename, min: 1, max: 255),
              DerbyWireValidation.matches(mediaType, "^[A-Za-z0-9!#$&^_.+-]+/[A-Za-z0-9!#$&^_.+-]+$"),
              (0 ... 26_214_400).contains(sizeBytes),
              ["reserved", "writing", "claimable", "claimed", "consumed", "write_failed", "expired", "swept"].contains(state),
              DerbyWireValidation.timestamp(createdAt),
              DerbyWireValidation.timestamp(expiresAt),
              sha256.map({ DerbyWireValidation.matches($0, "^[a-f0-9]{64}$") }) ?? true,
              mediaID.map({ DerbyWireValidation.matches($0, "^med_[a-z0-9]{16,32}$") }) ?? true,
              claimedByJobID.map({ DerbyWireValidation.matches($0, "^job_[a-z0-9]{16,32}$") }) ?? true else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

struct DerbyCreateUploadRequestBody: Encodable, Sendable {
    let filename: String
    let mediaType: String
    let sizeBytes: Int64

    enum CodingKeys: String, CodingKey {
        case filename
        case mediaType = "media_type"
        case sizeBytes = "size_bytes"
    }
}

public struct DerbyMessageView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let conversationID: String
    public let jobID: String?
    public let role: String
    public let createdAt: String
    public let text: String?
    public let statusCode: String?
    public let reasoningSummaryText: String?
    public let attachments: [DerbyAttachmentSnapshot]
    public let approvals: [String]
    public let artifacts: [String]
    public let ui: DerbyJSONValue?

    enum CodingKeys: String, CodingKey {
        case id
        case conversationID = "conversation_id"
        case jobID = "job_id"
        case role
        case createdAt = "created_at"
        case text
        case statusCode = "status_code"
        case reasoningSummaryText = "reasoning_summary_text"
        case attachments
        case approvals
        case artifacts
        case ui
    }

    public init(
        id: String,
        conversationID: String,
        jobID: String? = nil,
        role: String,
        createdAt: String,
        text: String? = nil,
        statusCode: String? = nil,
        reasoningSummaryText: String? = nil,
        attachments: [DerbyAttachmentSnapshot] = [],
        approvals: [String] = [],
        artifacts: [String] = [],
        ui: DerbyJSONValue? = nil
    ) {
        self.id = id
        self.conversationID = conversationID
        self.jobID = jobID
        self.role = role
        self.createdAt = createdAt
        self.text = text
        self.statusCode = statusCode
        self.reasoningSummaryText = reasoningSummaryText
        self.attachments = attachments
        self.approvals = approvals
        self.artifacts = artifacts
        self.ui = ui
    }

    public init(from decoder: Decoder) throws {
        let required: Set<String> = ["id", "conversation_id", "role", "created_at"]
        let object = try DerbyWireObject(from: decoder, required: required, optional: ["job_id", "text", "status_code", "reasoning_summary_text", "attachments", "approvals", "artifacts", "ui"])
        id = try object.required("id")
        conversationID = try object.required("conversation_id")
        jobID = try object.optional("job_id")
        role = try object.required("role")
        createdAt = try object.required("created_at")
        text = try object.optional("text")
        statusCode = try object.optional("status_code")
        reasoningSummaryText = try object.optional("reasoning_summary_text")
        attachments = try object.optional("attachments") ?? []
        approvals = try object.optional("approvals") ?? []
        artifacts = try object.optional("artifacts") ?? []
        ui = try object.optional("ui")
        guard DerbyWireValidation.matches(id, "^msg_[a-z0-9]{16,32}$"),
              DerbyWireValidation.matches(conversationID, "^conv_[a-z0-9]{16,32}$"),
              jobID.map({ DerbyWireValidation.matches($0, "^job_[a-z0-9]{16,32}$") }) ?? true,
              ["user", "assistant", "status"].contains(role), DerbyWireValidation.timestamp(createdAt),
              (text?.utf8.count ?? 0) <= 1_048_576,
              statusCode.map({ DerbyWireValidation.bounded($0, max: 128) }) ?? true,
              (reasoningSummaryText?.utf8.count ?? 0) <= 262_144,
              attachments.count <= 10, Set(attachments.map(\.uploadID)).count == attachments.count,
              Set(approvals).count == approvals.count,
              approvals.allSatisfy({ DerbyWireValidation.matches($0, "^apr_[a-z0-9]{16,32}$") }),
              Set(artifacts).count == artifacts.count,
              artifacts.allSatisfy({ DerbyWireValidation.matches($0, "^art_[a-z0-9]{16,32}$") }),
              try ui.map({ try $0.encoded().count <= 65_536 && DerbyWireValidation.noForbiddenReasoning($0) }) ?? true else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyJobView: Codable, Equatable, Sendable, Identifiable {
    public let id: String
    public let conversationID: String
    public let state: String
    public let createdAt: String
    public let updatedAt: String
    public let startedAt: String?
    public let endedAt: String?
    public let retryOf: String?
    public let prompt: String?
    public let attachments: [DerbyAttachmentSnapshot]
    public let resolvedRunConfig: DerbyJSONValue
    public let answerText: String?
    public let reasoningSummaryText: String?
    public let failureCode: String?
    public let approvalIDs: [String]
    public let artifactIDs: [String]

    enum CodingKeys: String, CodingKey {
        case id
        case conversationID = "conversation_id"
        case state
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case startedAt = "started_at"
        case endedAt = "ended_at"
        case retryOf = "retry_of"
        case prompt
        case attachments
        case resolvedRunConfig = "resolved_run_config"
        case answerText = "answer_text"
        case reasoningSummaryText = "reasoning_summary_text"
        case failureCode = "failure_code"
        case approvalIDs = "approval_ids"
        case artifactIDs = "artifact_ids"
    }

    public init(
        id: String,
        conversationID: String,
        state: String,
        createdAt: String,
        updatedAt: String,
        startedAt: String? = nil,
        endedAt: String? = nil,
        retryOf: String? = nil,
        prompt: String? = nil,
        attachments: [DerbyAttachmentSnapshot] = [],
        resolvedRunConfig: DerbyJSONValue,
        answerText: String? = nil,
        reasoningSummaryText: String? = nil,
        failureCode: String? = nil,
        approvalIDs: [String] = [],
        artifactIDs: [String] = []
    ) {
        self.id = id
        self.conversationID = conversationID
        self.state = state
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.startedAt = startedAt
        self.endedAt = endedAt
        self.retryOf = retryOf
        self.prompt = prompt
        self.attachments = attachments
        self.resolvedRunConfig = resolvedRunConfig
        self.answerText = answerText
        self.reasoningSummaryText = reasoningSummaryText
        self.failureCode = failureCode
        self.approvalIDs = approvalIDs
        self.artifactIDs = artifactIDs
    }

    public init(from decoder: Decoder) throws {
        let raw = try DerbyJSONValue(from: decoder)
        _ = try AuthoritativeJobSnapshot(job: raw)
        let required: Set<String> = ["id", "conversation_id", "state", "created_at", "updated_at", "resolved_run_config"]
        let optional: Set<String> = ["started_at", "ended_at", "retry_of", "prompt", "attachments", "answer_text", "reasoning_summary_text", "failure_code", "approval_ids", "artifact_ids", "active_tool"]
        let object = try DerbyWireObject(value: raw, required: required, optional: optional)
        id = try object.required("id")
        conversationID = try object.required("conversation_id")
        state = try object.required("state")
        createdAt = try object.required("created_at")
        updatedAt = try object.required("updated_at")
        startedAt = try object.optional("started_at")
        endedAt = try object.optional("ended_at")
        retryOf = try object.optional("retry_of")
        prompt = try object.optional("prompt")
        attachments = try object.optional("attachments") ?? []
        resolvedRunConfig = try object.required("resolved_run_config")
        answerText = try object.optional("answer_text")
        reasoningSummaryText = try object.optional("reasoning_summary_text")
        failureCode = try object.optional("failure_code")
        approvalIDs = try object.optional("approval_ids") ?? []
        artifactIDs = try object.optional("artifact_ids") ?? []
    }
}

public struct DerbyPageMeta: Codable, Equatable, Sendable {
    public let pageSize: Int
    public let nextPageToken: String?

    enum CodingKeys: String, CodingKey {
        case pageSize = "page_size"
        case nextPageToken = "next_page_token"
    }

    public init(pageSize: Int, nextPageToken: String? = nil) {
        self.pageSize = pageSize
        self.nextPageToken = nextPageToken
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["page_size"], optional: ["next_page_token"])
        pageSize = try object.required("page_size")
        nextPageToken = try object.optional("next_page_token")
        guard (1 ... 100).contains(pageSize), nextPageToken.map({ DerbyWireValidation.bounded($0, min: 1, max: 512) }) ?? true else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyItemsView<Item: Codable & Equatable & Sendable>: Codable, Equatable, Sendable {
    public let items: [Item]

    public init(items: [Item]) {
        self.items = items
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["items"])
        items = try object.required("items")
    }
}

public struct DerbyListView<Item: Codable & Equatable & Sendable>: Codable, Equatable, Sendable {
    public let items: [Item]
    public let page: DerbyPageMeta

    public init(items: [Item], page: DerbyPageMeta) {
        self.items = items
        self.page = page
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["items", "page"])
        items = try object.required("items")
        page = try object.required("page")
        guard items.count <= 100 else { throw DerbyTransportError.malformedResponse }
    }
}

public struct DerbyRenameConversationRequestBody: Encodable, Equatable, Sendable {
    public let title: String

    public init(title: String) {
        self.title = title
    }
}

struct DerbyCreateConversationRequestBody: Encodable, Equatable, Sendable {
    let title: String?
    let selection: DerbyConversationSelectionView
}

public struct DerbyCreateJobOverridesBody: Codable, Equatable, Sendable {
    public let model: String?
    public let reasoningLevel: String?

    enum CodingKeys: String, CodingKey {
        case model
        case reasoningLevel = "reasoning_level"
    }

    public init(model: String? = nil, reasoningLevel: String? = nil) {
        self.model = model
        self.reasoningLevel = reasoningLevel
    }
}

struct DerbyCreateJobRequestBody: Encodable, Equatable, Sendable {
    let prompt: String?
    let attachments: [String]
    let overrides: DerbyCreateJobOverridesBody?
}

public struct DerbyForkContextBody: Codable, Equatable, Sendable {
    public let mode: String
    public let messageIDs: [String]
    public let contextSHA256: String
    public let messageCount: Int
    public let excerptMarkdown: String?

    enum CodingKeys: String, CodingKey {
        case mode
        case messageIDs = "message_ids"
        case contextSHA256 = "context_sha256"
        case messageCount = "message_count"
        case excerptMarkdown = "excerpt_markdown"
    }

    public init(mode: String, messageIDs: [String], contextSHA256: String, messageCount: Int, excerptMarkdown: String? = nil) {
        self.mode = mode
        self.messageIDs = messageIDs
        self.contextSHA256 = contextSHA256
        self.messageCount = messageCount
        self.excerptMarkdown = excerptMarkdown
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["mode", "context_sha256", "message_count"], optional: ["message_ids", "excerpt_markdown"])
        mode = try object.required("mode")
        messageIDs = try object.optional("message_ids") ?? []
        contextSHA256 = try object.required("context_sha256")
        messageCount = try object.required("message_count")
        excerptMarkdown = try object.optional("excerpt_markdown")
        guard ["last_messages", "selected_messages", "summary"].contains(mode),
              (0 ... 100).contains(messageCount), messageCount == messageIDs.count || mode != "selected_messages",
              Set(messageIDs).count == messageIDs.count,
              messageIDs.allSatisfy({ DerbyWireValidation.matches($0, "^msg_[a-z0-9]{16,32}$") }),
              DerbyWireValidation.matches(contextSHA256, "^[a-f0-9]{64}$"),
              (excerptMarkdown?.utf8.count ?? 0) <= 65_536 else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyCreateForkRequestBody: Encodable, Equatable, Sendable {
    public let selection: DerbyConversationSelectionView
    public let context: DerbyForkContextBody

    public init(selection: DerbyConversationSelectionView, context: DerbyForkContextBody) {
        self.selection = selection
        self.context = context
    }
}

public struct DerbyForkResultView: Codable, Equatable, Sendable {
    public let conversation: DerbyConversationView
    public let context: DerbyForkContextBody

    public init(conversation: DerbyConversationView, context: DerbyForkContextBody) {
        self.conversation = conversation
        self.context = context
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["conversation", "context"])
        conversation = try object.required("conversation")
        context = try object.required("context")
    }
}

struct DerbyPromotionPreviewRequestBody: Encodable, Equatable, Sendable {
    let selection: DerbyConversationSelectionView
    let objective: String
    let messageIDs: [String]?

    enum CodingKeys: String, CodingKey {
        case selection
        case objective
        case messageIDs = "message_ids"
    }
}

public struct DerbyProjectSnapshotView: Codable, Equatable, Sendable {
    public let projectID: String
    public let projectRootHash: String
    public let gitHeadSHA: String?
    public let taskCount: Int?

    enum CodingKeys: String, CodingKey {
        case projectID = "project_id"
        case projectRootHash = "project_root_hash"
        case gitHeadSHA = "git_head_sha"
        case taskCount = "task_count"
    }

    public init(projectID: String, projectRootHash: String, gitHeadSHA: String? = nil, taskCount: Int? = nil) {
        self.projectID = projectID
        self.projectRootHash = projectRootHash
        self.gitHeadSHA = gitHeadSHA
        self.taskCount = taskCount
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["project_id", "project_root_hash"], optional: ["git_head_sha", "task_count"])
        projectID = try object.required("project_id")
        projectRootHash = try object.required("project_root_hash")
        gitHeadSHA = try object.optional("git_head_sha")
        taskCount = try object.optional("task_count")
        guard DerbyWireValidation.matches(projectID, "^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$"),
              DerbyWireValidation.matches(projectRootHash, "^[a-f0-9]{64}$"),
              gitHeadSHA.map({ DerbyWireValidation.matches($0, "^[a-f0-9]{40}$") }) ?? true,
              taskCount.map({ $0 >= 0 }) ?? true else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

public struct DerbyPromotionPreviewView: Codable, Equatable, Sendable {
    public let selection: DerbyConversationSelectionView
    public let objective: String
    public let sourceConversationID: String
    public let sourceJobIDs: [String]
    public let contextSHA256: String
    public let excerptMarkdown: String?
    public let projectSnapshot: DerbyProjectSnapshotView

    enum CodingKeys: String, CodingKey {
        case selection
        case objective
        case sourceConversationID = "source_conversation_id"
        case sourceJobIDs = "source_job_ids"
        case contextSHA256 = "context_sha256"
        case excerptMarkdown = "excerpt_markdown"
        case projectSnapshot = "project_snapshot"
    }

    public init(
        selection: DerbyConversationSelectionView,
        objective: String,
        sourceConversationID: String,
        sourceJobIDs: [String],
        contextSHA256: String,
        excerptMarkdown: String? = nil,
        projectSnapshot: DerbyProjectSnapshotView
    ) {
        self.selection = selection
        self.objective = objective
        self.sourceConversationID = sourceConversationID
        self.sourceJobIDs = sourceJobIDs
        self.contextSHA256 = contextSHA256
        self.excerptMarkdown = excerptMarkdown
        self.projectSnapshot = projectSnapshot
    }

    public init(from decoder: Decoder) throws {
        let required: Set<String> = ["selection", "objective", "source_conversation_id", "context_sha256", "project_snapshot"]
        let object = try DerbyWireObject(from: decoder, required: required, optional: ["source_job_ids", "excerpt_markdown"])
        selection = try object.required("selection")
        objective = try object.required("objective")
        sourceConversationID = try object.required("source_conversation_id")
        sourceJobIDs = try object.optional("source_job_ids") ?? []
        contextSHA256 = try object.required("context_sha256")
        excerptMarkdown = try object.optional("excerpt_markdown")
        projectSnapshot = try object.required("project_snapshot")
        guard DerbyWireValidation.bounded(objective, min: 1, max: 8_192),
              DerbyWireValidation.matches(sourceConversationID, "^conv_[a-z0-9]{16,32}$"),
              Set(sourceJobIDs).count == sourceJobIDs.count,
              sourceJobIDs.allSatisfy({ DerbyWireValidation.matches($0, "^job_[a-z0-9]{16,32}$") }),
              DerbyWireValidation.matches(contextSHA256, "^[a-f0-9]{64}$"),
              (excerptMarkdown?.utf8.count ?? 0) <= 65_536 else {
            throw DerbyTransportError.malformedResponse
        }
    }
}

struct DerbyCreatePromotionRequestBody: Encodable, Equatable, Sendable {
    let selection: DerbyConversationSelectionView
    let objective: String
    let contextSHA256: String

    enum CodingKeys: String, CodingKey {
        case selection
        case objective
        case contextSHA256 = "context_sha256"
    }
}

private struct DerbyWireObject {
    let fields: [String: DerbyJSONValue]

    init(from decoder: Decoder, required: Set<String>, optional: Set<String> = []) throws {
        let value = try DerbyJSONValue(from: decoder)
        try self.init(value: value, required: required, optional: optional)
    }

    init(value: DerbyJSONValue, required: Set<String>, optional _: Set<String> = []) throws {
        guard let fields = value.object,
              required.isSubset(of: Set(fields.keys)),
              DerbyWireValidation.noForbiddenReasoning(value) else {
            throw DerbyTransportError.malformedResponse
        }
        self.fields = fields
    }

    func required<T: Decodable>(_ key: String, as type: T.Type = T.self) throws -> T {
        guard let value = fields[key], value != .null else { throw DerbyTransportError.malformedResponse }
        return try JSONDecoder().decode(T.self, from: value.encoded())
    }

    func optional<T: Decodable>(_ key: String, as type: T.Type = T.self) throws -> T? {
        guard let value = fields[key] else { return nil }
        guard value != .null else { throw DerbyTransportError.malformedResponse }
        return try JSONDecoder().decode(T.self, from: value.encoded())
    }
}

enum DerbyWireValidation {
    static let jobStates: Set<String> = ["queued", "working", "cancelling", "completed", "failed", "cancelled", "recovered"]
    static let workflows: Set<String> = ["chat", "explore", "execute"]
    static let backends: Set<String> = ["pi", "opencode-http", "direct"]
    static let reasoningLevels: Set<String> = ["minimal", "standard", "deep"]

    static func matches(_ value: String, _ pattern: String) -> Bool {
        value.range(of: pattern, options: .regularExpression) != nil
    }

    static func timestamp(_ value: String) -> Bool {
        let formatter = ISO8601DateFormatter()
        if formatter.date(from: value) != nil { return true }
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter.date(from: value) != nil
    }

    static func bounded(_ value: String, min: Int = 0, max: Int) -> Bool {
        value.count >= min && value.count <= max
    }

    static func noForbiddenReasoning(_ value: DerbyJSONValue, depth: Int = 0) -> Bool {
        guard depth <= 32 else { return false }
        switch value {
        case .object(let fields):
            return fields.allSatisfy { key, nested in
                let normalized = key.lowercased().replacingOccurrences(of: "-", with: "_")
                return !["thinking", "chain_of_thought", "hidden_reasoning", "private_reasoning", "private_thinking", "raw_thinking", "raw_provider_reasoning"].contains(normalized)
                    && noForbiddenReasoning(nested, depth: depth + 1)
            }
        case .array(let values):
            return values.allSatisfy { noForbiddenReasoning($0, depth: depth + 1) }
        default:
            return true
        }
    }
}

public struct DerbyPromotionResultView: Codable, Equatable, Sendable {
    public let conversation: DerbyConversationView
    public let sourceConversationID: String
    public let contextSHA256: String
    public let objective: String?

    enum CodingKeys: String, CodingKey {
        case conversation
        case sourceConversationID = "source_conversation_id"
        case contextSHA256 = "context_sha256"
        case objective
    }

    public init(conversation: DerbyConversationView, sourceConversationID: String, contextSHA256: String, objective: String? = nil) {
        self.conversation = conversation
        self.sourceConversationID = sourceConversationID
        self.contextSHA256 = contextSHA256
        self.objective = objective
    }

    public init(from decoder: Decoder) throws {
        let object = try DerbyWireObject(from: decoder, required: ["conversation", "source_conversation_id", "context_sha256"], optional: ["objective"])
        conversation = try object.required("conversation")
        sourceConversationID = try object.required("source_conversation_id")
        contextSHA256 = try object.required("context_sha256")
        objective = try object.optional("objective")
        guard DerbyWireValidation.matches(sourceConversationID, "^conv_[a-z0-9]{16,32}$"),
              DerbyWireValidation.matches(contextSHA256, "^[a-f0-9]{64}$"),
              objective.map({ DerbyWireValidation.bounded($0, max: 8_192) }) ?? true else {
            throw DerbyTransportError.malformedResponse
        }
    }
}
