import XCTest
@testable import DerbyCore

final class DerbyCoreTests: XCTestCase {
    func testDisplayTextIncludesStage() {
        XCTAssertEqual(DerbyStatus(stage: "Stage 0").displayText, "Derby Stage 0 scaffold")
    }
}
