import XCTest

final class DerbyRuneTests: XCTestCase {
    func testHostApplicationIsInstalled() {
        XCTAssertNotNil(Bundle.main.bundleIdentifier)
    }
}
