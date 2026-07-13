public struct DerbyStatus: Equatable, Sendable {
    public let stage: String

    public init(stage: String) {
        self.stage = stage
    }

    public var displayText: String {
        "Derby \(stage) scaffold"
    }
}
