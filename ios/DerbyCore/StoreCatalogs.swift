import Foundation

enum StoreSchemas {
    static let version = "derby.version.v1"
    static let backends = "derby.backends.v1"
    static let runPresets = "derby.run-presets.v1"
    static let conversations = "derby.conversations.v1"
    static let work = "derby.work.v1"
    static let projects = "derby.projects.v1"
    static let tasks = "derby.tasks.v1"
    static let automations = "derby.automations.v1"
    static let approvals = "derby.approvals.v1"
}

struct VersionStoreModel: Decodable, Equatable, Validatable {
    let schemaVersion: String
    let deploymentID: String
    let activationEpoch: Int
    let activatedAt: String
    let ownerCredentialGeneration: Int

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case deploymentID = "deployment_id"
        case activationEpoch = "activation_epoch"
        case activatedAt = "activated_at"
        case ownerCredentialGeneration = "owner_credential_generation"
    }

    func validate() throws {
        try Validators.validateSchemaVersion(field: "schema_version", actual: schemaVersion, expected: StoreSchemas.version)
        try Validators.validatePrefixedID(field: "deployment_id", value: deploymentID, prefix: "dep")
        try Validators.validatePositiveInt(field: "activation_epoch", value: activationEpoch)
        try Validators.validateTimestamp(field: "activated_at", value: activatedAt)
        try Validators.validatePositiveInt(field: "owner_credential_generation", value: ownerCredentialGeneration)
    }
}

struct BackendCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let capabilityRevision: Int
    let backends: [BackendAvailabilityRecord]
    let instances: [BackendInstanceRecord]

    enum CodingKeys: String, CodingKey {
        case capabilityRevision = "capability_revision"
        case backends
        case instances
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.capabilityRevision = try container.decode(Int.self, forKey: .capabilityRevision)
        self.backends = try container.decode([BackendAvailabilityRecord].self, forKey: .backends)
        self.instances = try container.decode([BackendInstanceRecord].self, forKey: .instances)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.backends)
        try Validators.validatePositiveInt(field: "capability_revision", value: capabilityRevision)
        try backends.forEach { try $0.validate() }
        try instances.forEach { try $0.validate() }
    }
}

struct RunPresetCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let presets: [RunPresetRecord]

    enum CodingKeys: String, CodingKey {
        case presets
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.presets = try container.decode([RunPresetRecord].self, forKey: .presets)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.runPresets)
        try presets.forEach { try $0.validate() }
    }
}

struct ConversationCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let conversations: [ConversationRecord]

    enum CodingKeys: String, CodingKey {
        case conversations
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.conversations = try container.decode([ConversationRecord].self, forKey: .conversations)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.conversations)
        try conversations.forEach { try $0.validate() }
    }
}

struct WorkCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let jobs: [JobRecord]
    let uploads: [UploadRecord]

    enum CodingKeys: String, CodingKey {
        case jobs
        case uploads
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.jobs = try container.decode([JobRecord].self, forKey: .jobs)
        self.uploads = try container.decode([UploadRecord].self, forKey: .uploads)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.work)
        try jobs.forEach { try $0.validate() }
        try uploads.forEach { try $0.validate() }
    }
}

enum TaskState: String, Decodable {
    case queued
    case open
    case inProgress = "in_progress"
    case blocked
    case done
}

enum TaskPriority: String, Decodable {
    case low
    case medium
    case high
}

enum AutomationMode: String, Decodable {
    case running
    case enabled
    case disabled
    case paused
}

struct ProjectRecord: Decodable, Equatable, Validatable {
    let projectID: String
    let name: String
    let rootPath: String
    let rootHash: String
    let createdAt: String
    let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case projectID = "project_id"
        case name
        case rootPath = "root_path"
        case rootHash = "root_hash"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    func validate() throws {
        try Validators.validateProjectID(field: "project_id", value: projectID)
        guard !name.isEmpty else {
            throw ValidationError.issue(field: "name", code: "invalid_value", message: "required")
        }
        try Validators.validateAbsolutePath(field: "root_path", value: rootPath)
        try Validators.validateHex64(field: "root_hash", value: rootHash)
        try Validators.validateTimestamp(field: "created_at", value: createdAt)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
    }
}

struct TaskRecord: Decodable, Equatable, Validatable {
    let taskID: String
    let projectID: String
    let title: String
    let state: TaskState
    let priority: TaskPriority
    let createdAt: String
    let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case taskID = "task_id"
        case projectID = "project_id"
        case title
        case state
        case priority
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "task_id", value: taskID, prefix: "task")
        try Validators.validateProjectID(field: "project_id", value: projectID)
        guard !title.isEmpty else {
            throw ValidationError.issue(field: "title", code: "invalid_value", message: "required")
        }
        guard state != .queued else {
            throw ValidationError.issue(field: "state", code: "invalid_value", message: "queued is not a task state")
        }
        try Validators.validateTimestamp(field: "created_at", value: createdAt)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
    }
}

struct AutomationRecord: Decodable, Equatable, Validatable {
    let automationID: String
    let projectID: String
    let name: String
    let mode: AutomationMode
    let createdAt: String
    let updatedAt: String

    enum CodingKeys: String, CodingKey {
        case automationID = "automation_id"
        case projectID = "project_id"
        case name
        case mode
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "automation_id", value: automationID, prefix: "auto")
        try Validators.validateProjectID(field: "project_id", value: projectID)
        guard !name.isEmpty else {
            throw ValidationError.issue(field: "name", code: "invalid_value", message: "required")
        }
        guard mode != .running else {
            throw ValidationError.issue(field: "mode", code: "invalid_value", message: "running is not a display-only automation mode")
        }
        try Validators.validateTimestamp(field: "created_at", value: createdAt)
        try Validators.validateTimestamp(field: "updated_at", value: updatedAt)
    }
}

struct ProjectCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let projects: [ProjectRecord]

    enum CodingKeys: String, CodingKey {
        case projects
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.projects = try container.decode([ProjectRecord].self, forKey: .projects)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.projects)
        try projects.forEach { try $0.validate() }
    }
}

struct TaskCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let tasks: [TaskRecord]

    enum CodingKeys: String, CodingKey {
        case tasks
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.tasks = try container.decode([TaskRecord].self, forKey: .tasks)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.tasks)
        try tasks.forEach { try $0.validate() }
    }
}

struct AutomationCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let automations: [AutomationRecord]

    enum CodingKeys: String, CodingKey {
        case automations
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.automations = try container.decode([AutomationRecord].self, forKey: .automations)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.automations)
        try automations.forEach { try $0.validate() }
    }
}

struct ApprovalCatalog: Decodable, Equatable, Validatable {
    let header: StoreHeader
    let ownerCredentialGeneration: Int
    let approvals: [ApprovalRecord]

    enum CodingKeys: String, CodingKey {
        case ownerCredentialGeneration = "owner_credential_generation"
        case approvals
    }

    init(from decoder: Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.header = try StoreHeader(from: decoder)
        self.ownerCredentialGeneration = try container.decode(Int.self, forKey: .ownerCredentialGeneration)
        self.approvals = try container.decode([ApprovalRecord].self, forKey: .approvals)
    }

    func validate() throws {
        try header.validate(expectedSchema: StoreSchemas.approvals)
        try Validators.validatePositiveInt(field: "owner_credential_generation", value: ownerCredentialGeneration)
        try approvals.forEach { try $0.validate() }
    }
}
