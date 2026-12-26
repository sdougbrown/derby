import XCTest

final class DerbyRuneUITests: XCTestCase {
    override func setUpWithError() throws {
        continueAfterFailure = false
    }

    private func element(_ app: XCUIApplication, key: String) -> XCUIElement {
        app.descendants(matching: .any).matching(identifier: key).firstMatch
    }

    func testFirstFrameAndHostChooserOrLiveConnection() {
        let app = XCUIApplication()
        app.launch()
        if ProcessInfo.processInfo.environment["DERBY_ENDPOINT"] != nil {
            XCTAssertTrue(
                element(app, key: "open-sessions").waitForExistence(timeout: 30),
                "Derby's Rune view did not connect"
            )
        } else {
            let add = app.descendants(matching: .any)
                .matching(NSPredicate(format: "label == %@", "Add a server"))
                .firstMatch
            XCTAssertTrue(add.waitForExistence(timeout: 30), "Derby's Rune view did not draw")
        }
    }

    private func openLiveSession(_ app: XCUIApplication) -> XCUIElement {
        let sessions = element(app, key: "open-sessions")
        XCTAssertTrue(
            sessions.waitForExistence(timeout: 20),
            "Derby's Rune view did not connect"
        )
        let attach = element(app, key: "attach")
        if attach.waitForExistence(timeout: 5) {
            return attach
        }
        sessions.tap()
        let sessionPredicate = NSPredicate(
            format: "identifier BEGINSWITH %@ AND NOT (identifier BEGINSWITH %@) AND NOT (identifier IN %@)",
            "session-",
            "session-filter-",
            [
                "session-actions",
                "session-add-agent",
                "session-title",
                "session-header",
                "session-body",
                "session-dialog",
            ]
        )
        let firstSession = app.descendants(matching: .any).matching(sessionPredicate).firstMatch
        if !firstSession.waitForExistence(timeout: 3) {
            let filterAll = element(app, key: "session-filter-all")
            if filterAll.exists {
                filterAll.tap()
            }
        }
        if firstSession.waitForExistence(timeout: 5) {
            firstSession.tap()
            XCTAssertTrue(attach.waitForExistence(timeout: 20), "selected session composer did not open")
            return attach
        }
        let closeDrawer = element(app, key: "close-sessions")
        if closeDrawer.exists {
            closeDrawer.tap()
        }
        let navNew = element(app, key: "nav-new")
        XCTAssertTrue(navNew.waitForExistence(timeout: 10), "new session tab did not appear")
        navNew.tap()
        let prompt = app.descendants(matching: .any)
            .matching(NSPredicate(format: "identifier == %@ AND label == %@", "input", "Prompt"))
            .firstMatch
        XCTAssertTrue(prompt.waitForExistence(timeout: 10), "new session prompt did not appear")
        prompt.tap()
        let keyH = app.keys["H"].firstMatch
        if keyH.waitForExistence(timeout: 5) && keyH.isHittable {
            keyH.tap()
            let keyI = app.keys["i"].firstMatch
            if keyI.exists && keyI.isHittable {
                keyI.tap()
            }
        } else {
            app.typeText("Hi")
        }
        let send = element(app, key: "new-session-send")
        XCTAssertTrue(send.waitForExistence(timeout: 10), "new session send button did not appear")
        send.tap()
        XCTAssertTrue(attach.waitForExistence(timeout: 20), "live session composer did not open")
        return attach
    }

    func testLiveSessionAttachmentDialogAndShare() throws {
        guard ProcessInfo.processInfo.environment["DERBY_ENDPOINT"] != nil else {
            throw XCTSkip("requires DERBY_ENDPOINT in the simulator environment")
        }
        let app = XCUIApplication()
        app.launch()
        let attach = openLiveSession(app)
        attach.tap()
        sleep(1)
        XCTAssertTrue(element(app, key: "attach-photos").waitForExistence(timeout: 10))
        XCTAssertTrue(element(app, key: "attach-files").exists)
        XCTAssertTrue(element(app, key: "attach-camera").exists)
        XCTAssertTrue(element(app, key: "attach-scanner").exists)
        let dialog = app.descendants(matching: .any).matching(NSPredicate(format: "label == %@", "Add attachment")).firstMatch
        XCTAssertTrue(dialog.exists)
        element(app, key: "close").tap()
        XCTAssertTrue(attach.waitForExistence(timeout: 10))

        XCTAssertTrue(element(app, key: "input").waitForExistence(timeout: 10))
        let actions = element(app, key: "session-actions")
        XCTAssertTrue(actions.waitForExistence(timeout: 10))
        actions.tap()
        let share = app.descendants(matching: .any).matching(NSPredicate(format: "label == %@", "Share transcript")).firstMatch
        XCTAssertTrue(share.waitForExistence(timeout: 10))
        share.tap()
        let sheet = app.descendants(matching: .any).matching(NSPredicate(format: "label CONTAINS[c] %@ OR label CONTAINS[c] %@", "AirDrop", "Copy")).firstMatch
        XCTAssertTrue(sheet.waitForExistence(timeout: 10), "share sheet did not present")
    }

    func testAttachmentPickersPresentAndCancelKeepComposer() throws {
        guard ProcessInfo.processInfo.environment["DERBY_ENDPOINT"] != nil else {
            throw XCTSkip("requires DERBY_ENDPOINT in the simulator environment")
        }
        let app = XCUIApplication()
        app.launch()
        let attach = openLiveSession(app)

        attach.tap()
        XCTAssertTrue(element(app, key: "attach-files").waitForExistence(timeout: 10))
        element(app, key: "attach-files").tap()
        sleep(2)
        let cancel = app.buttons["Cancel"].firstMatch
        XCTAssertTrue(cancel.waitForExistence(timeout: 10), "document picker did not present")
        cancel.tap()
        XCTAssertTrue(attach.waitForExistence(timeout: 10))
        XCTAssertTrue(element(app, key: "input").exists)

        attach.tap()
        XCTAssertTrue(element(app, key: "attach-photos").waitForExistence(timeout: 10))
        element(app, key: "attach-photos").tap()
        let photo = app.descendants(matching: .any)
            .matching(identifier: "PXGGridLayout-Info")
            .firstMatch
        XCTAssertTrue(photo.waitForExistence(timeout: 15), "photo picker did not present")
        photo.tap()
        let add = app.buttons["Add"].firstMatch
        XCTAssertTrue(add.waitForExistence(timeout: 5))
        if add.isEnabled {
            add.tap()
            let tray = app.descendants(matching: .any)
                .matching(NSPredicate(format: "identifier BEGINSWITH %@ OR label CONTAINS[c] %@", "attachment-", "Ready"))
                .firstMatch
            XCTAssertTrue(tray.waitForExistence(timeout: 30), "picked photo did not reach the attachment tray")
            let ready = app.descendants(matching: .any)
                .matching(NSPredicate(format: "label CONTAINS[c] %@", "Ready"))
                .firstMatch
            XCTAssertTrue(ready.waitForExistence(timeout: 30), "picked photo did not finish uploading")
        } else {
            app.buttons["Cancel"].firstMatch.tap()
        }
        XCTAssertTrue(attach.waitForExistence(timeout: 10))
    }
}
