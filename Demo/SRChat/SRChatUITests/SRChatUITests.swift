import XCTest

/// Drives the app against a real sr server.
///
///     TEST_RUNNER_SR_PAIR_LINK="$(sr daemon pair | grep '^sr://')" xcodebuild test …
///
/// Skipped when no pairing link is given. Screenshots go to
/// TEST_RUNNER_SR_SHOT_DIR if set.
@MainActor final class SRChatUITests: XCTestCase {
    private func shot(_ name: String) {
        guard let dir = ProcessInfo.processInfo.environment["SR_SHOT_DIR"] else { return }
        // The app window, not XCUIScreen.main: on a Duo that is the cover display.
        let data = XCUIApplication().screenshot().pngRepresentation
        try? data.write(to: URL(fileURLWithPath: dir).appendingPathComponent(name + ".png"))
    }

    func testPairChatUsageAndServers() throws {
        guard let link = ProcessInfo.processInfo.environment["SR_PAIR_LINK"], !link.isEmpty else {
            throw XCTSkip("Set TEST_RUNNER_SR_PAIR_LINK to run against a server.")
        }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["SR_PAIR_LINK"] = link
        app.launch()

        // Pair: the link pre-fills the form; connecting verifies the server and key.
        let connect = app.buttons["Connect"]
        XCTAssertTrue(connect.waitForExistence(timeout: 15), "the pairing form did not appear")
        shot("1-connect")
        connect.tap()
        XCTAssertTrue(app.staticTexts["What can I help with?"].waitForExistence(timeout: 90), "pairing did not finish")
        shot("2-empty-chat")

        // Choose a model from the server's list.
        let menu = app.buttons.matching(NSPredicate(format: "label BEGINSWITH 'Model:'")).firstMatch
        XCTAssertTrue(menu.waitForExistence(timeout: 10))
        menu.tap()
        let haiku = app.buttons["claude/haiku"]
        XCTAssertTrue(haiku.waitForExistence(timeout: 10), "the server's models were not listed")
        shot("3-models")
        haiku.tap()

        // Send a message and wait for the streamed reply.
        let field = app.textFields["Message"].exists ? app.textFields["Message"] : app.textViews["Message"]
        XCTAssertTrue(field.waitForExistence(timeout: 10))
        field.tap()
        field.typeText("Reply with exactly: pineapple-42. Then, on a new line, a Swift code block that prints it.")
        app.buttons["Send"].tap()
        let reply = app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'pineapple-42' AND NOT label CONTAINS 'Reply with exactly'")).firstMatch
        XCTAssertTrue(reply.waitForExistence(timeout: 120), "no reply arrived")
        XCTAssertTrue(app.buttons["Regenerate"].waitForExistence(timeout: 60), "the reply never finished")
        sleep(3)
        shot("4-reply")

        // A second turn must see the first (history is sent).
        field.tap()
        field.typeText("What exact word did I ask you to reply with? Answer in upper case.")
        app.buttons["Send"].tap()
        let recall = app.staticTexts.containing(NSPredicate(format: "label CONTAINS 'PINEAPPLE-42'")).firstMatch
        XCTAssertTrue(recall.waitForExistence(timeout: 120), "the model did not see the earlier turn")
        XCTAssertTrue(app.buttons["Regenerate"].waitForExistence(timeout: 60))
        sleep(3)
        shot("5-second-turn")

        // Tapping the conversation dismisses the keyboard, which covers the sidebar's bottom bar.
        recall.tap()
        XCTAssertTrue(app.keyboards.firstMatch.waitForNonExistence(timeout: 5), "the keyboard did not go away")

        // The thread is listed under its first message; on a narrow window the list is one level back.
        let usage = app.buttons["Usage"]
        if !usage.waitForExistence(timeout: 3) {
            app.navigationBars.buttons.element(boundBy: 0).tap()
        }
        XCTAssertTrue(usage.waitForExistence(timeout: 10), "the chat list is not reachable")
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH 'Reply with exactly'")).firstMatch.exists,
                      "the thread is missing from the list")
        shot("6-threads")

        usage.tap()
        let done = app.buttons["Done"]
        XCTAssertTrue(done.waitForExistence(timeout: 10), "the usage sheet did not open")
        XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH[c] 'Claude'")).firstMatch.waitForExistence(timeout: 30),
                      "no account usage was shown")
        sleep(3)  // leave the sheet up long enough to be captured from the host
        done.tap()

        // Servers: the paired one is listed, and tailnet discovery finishes.
        XCTAssertTrue(done.waitForNonExistence(timeout: 10))
        app.buttons["Servers"].tap()
        XCTAssertTrue(done.waitForExistence(timeout: 10), "the servers sheet did not open")
        XCTAssertTrue(app.staticTexts["Looking for sr servers…"].waitForNonExistence(timeout: 40), "discovery never finished")
        XCTAssertTrue(app.buttons["Add a Server"].exists)
        sleep(3)
        done.tap()
    }
}

extension XCUIElement {
    func tapIfExists() { if exists { tap() } }
}
