import Foundation

enum UploadState: String, Decodable {
    case reserved
    case writing
    case claimable
    case claimed
    case consumed
    case writeFailed = "write_failed"
    case expired
    case swept
}

enum UploadAction: String, Decodable {
    case beginPut = "begin_put"
    case publishSuccess = "publish_success"
    case failShortWrite = "fail_short_write"
    case failLongWrite = "fail_long_write"
    case markExpired = "mark_expired"
    case sweepExpired = "sweep_expired"
    case claimForJob = "claim_for_job"
    case releaseForRetry = "release_for_retry"
    case consumeClaim = "consume_claim"
}

struct UploadTransitionOutcome: Equatable {
    let kind: String
    let toState: UploadState
    let idempotent: Bool
}

struct UploadTransitionError: Error, Equatable {
    let code: String
}

func applyUploadTransition(from state: UploadState, action: UploadAction, sameJob: Bool) throws -> UploadTransitionOutcome {
    switch action {
    case .beginPut:
        guard state == .reserved else { throw UploadTransitionError(code: "duplicate_write") }
        return UploadTransitionOutcome(kind: "transition", toState: .writing, idempotent: false)
    case .publishSuccess:
        guard state == .writing else { throw UploadTransitionError(code: "invalid_transition") }
        return UploadTransitionOutcome(kind: "transition", toState: .claimable, idempotent: false)
    case .failShortWrite, .failLongWrite:
        guard state == .writing else { throw UploadTransitionError(code: "invalid_transition") }
        return UploadTransitionOutcome(kind: "transition", toState: .writeFailed, idempotent: false)
    case .markExpired:
        switch state {
        case .reserved, .claimable:
            return UploadTransitionOutcome(kind: "transition", toState: .expired, idempotent: false)
        case .writing:
            throw UploadTransitionError(code: "put_in_progress")
        case .claimed:
            throw UploadTransitionError(code: "claim_in_use")
        default:
            throw UploadTransitionError(code: "invalid_transition")
        }
    case .sweepExpired:
        guard state == .expired else { throw UploadTransitionError(code: "invalid_transition") }
        return UploadTransitionOutcome(kind: "transition", toState: .swept, idempotent: false)
    case .claimForJob:
        switch state {
        case .claimable:
            return UploadTransitionOutcome(kind: "transition", toState: .claimed, idempotent: false)
        case .claimed where sameJob:
            return UploadTransitionOutcome(kind: "no_change", toState: .claimed, idempotent: true)
        case .claimed:
            throw UploadTransitionError(code: "claim_already_attached")
        case .expired:
            throw UploadTransitionError(code: "reservation_expired")
        default:
            throw UploadTransitionError(code: "invalid_transition")
        }
    case .releaseForRetry:
        switch state {
        case .claimed:
            return UploadTransitionOutcome(kind: "transition", toState: .claimable, idempotent: false)
        case .consumed:
            throw UploadTransitionError(code: "claim_terminal_immutable")
        default:
            throw UploadTransitionError(code: "invalid_transition")
        }
    case .consumeClaim:
        switch state {
        case .claimed:
            return UploadTransitionOutcome(kind: "transition", toState: .consumed, idempotent: false)
        case .consumed:
            return UploadTransitionOutcome(kind: "no_change", toState: .consumed, idempotent: true)
        default:
            throw UploadTransitionError(code: "invalid_transition")
        }
    }
}

struct UploadRecord: Decodable, Equatable, Validatable {
    let uploadID: String
    let state: UploadState
    let createdAt: String
    let expiresAt: String
    let mediaType: String
    let filename: String
    let byteLength: Int64
    let sha256: String?
    let claimedJobID: String?
    let claimedAt: String?
    let consumedAt: String?

    enum CodingKeys: String, CodingKey {
        case uploadID = "upload_id"
        case state
        case createdAt = "created_at"
        case expiresAt = "expires_at"
        case mediaType = "media_type"
        case filename
        case byteLength = "byte_length"
        case sha256
        case claimedJobID = "claimed_job_id"
        case claimedAt = "claimed_at"
        case consumedAt = "consumed_at"
    }

    func validate() throws {
        try Validators.validatePrefixedID(field: "upload_id", value: uploadID, prefix: "upl")
        try Validators.validateTimestamp(field: "created_at", value: createdAt)
        try Validators.validateTimestamp(field: "expires_at", value: expiresAt)
        try Validators.validateMediaType(field: "media_type", value: mediaType)
        try Validators.validateFilename(field: "filename", value: filename)
        try Validators.validateNonNegativeInt64(field: "byte_length", value: byteLength)
        guard byteLength <= 26_214_400 else {
            throw ValidationError.issue(field: "byte_length", code: "invalid_value", message: "must not exceed 26214400 bytes")
        }
        try Validators.validateHex64(field: "sha256", value: sha256)
        if let claimedJobID {
            try Validators.validatePrefixedID(field: "claimed_job_id", value: claimedJobID, prefix: "job")
        }
        try Validators.validateOptionalTimestamp(field: "claimed_at", value: claimedAt)
        try Validators.validateOptionalTimestamp(field: "consumed_at", value: consumedAt)
        let claimMetadataComplete = claimedJobID != nil && claimedAt != nil
        if (claimedJobID == nil) != (claimedAt == nil) {
            throw ValidationError.issue(field: "claim", code: "invalid_value", message: "claimed_job_id and claimed_at must be set together")
        }
        switch state {
        case .reserved, .writing, .writeFailed:
            guard sha256 == nil, !claimMetadataComplete, consumedAt == nil else {
                throw ValidationError.issue(field: "claim", code: "invalid_value", message: "pre-claim upload metadata is contradictory")
            }
        case .claimable:
            guard sha256 != nil, !claimMetadataComplete, consumedAt == nil else {
                throw ValidationError.issue(field: "claimable", code: "invalid_value", message: "published upload metadata is incomplete")
            }
        case .claimed:
            guard sha256 != nil, claimMetadataComplete, consumedAt == nil else {
                throw ValidationError.issue(field: "claimed", code: "invalid_value", message: "claimed upload metadata is incomplete")
            }
        case .consumed:
            guard sha256 != nil, claimMetadataComplete, consumedAt != nil else {
                throw ValidationError.issue(field: "consumed", code: "invalid_value", message: "consumed upload metadata is incomplete")
            }
        case .expired, .swept:
            guard !claimMetadataComplete, consumedAt == nil else {
                throw ValidationError.issue(field: "claim", code: "invalid_value", message: "expired upload cannot retain claim metadata")
            }
        }
    }
}
