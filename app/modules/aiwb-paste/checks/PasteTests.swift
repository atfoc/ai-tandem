// The image paste of aiwb-paste on the iOS simulator, against the installed Release build made with EXPO_PUBLIC_AIWB_GALLERY=1 (the
// gallery: its chip box has an onImages that shows the names it got in "gallery-chip-images", and its text in "gallery-chip-value").
import XCTest
import UIKit

final class PasteUITests: XCTestCase {
    let app = XCUIApplication(bundleIdentifier: "local.aiwhiteboard.app")

    override func setUp() {
        continueAfterFailure = false
        app.terminate()
        app.launch()
    }

    func el(_ id: String) -> XCUIElement { app.descendants(matching: .any)[id] }

    /// The chip box, scrolled into view and cleared.
    func box() -> XCUIElement {
        let b = app.textViews["composer-input"]
        XCTAssert(b.waitForExistence(timeout: 60), "the gallery's chip box is not up: \(app.debugDescription)")
        var n = 0
        while !el("gallery-chip-clear").isHittable && n < 25 { app.swipeUp(velocity: .slow); n += 1 }
        el("gallery-chip-clear").tap()
        return b
    }

    func redSquare() -> UIImage {
        UIGraphicsImageRenderer(size: CGSize(width: 40, height: 40)).image { c in
            UIColor.red.setFill(); c.fill(CGRect(x: 0, y: 0, width: 40, height: 40))
        }
    }

    /// The edit menu's Paste, after a tap and a second tap in the focused box (UIKit's callout), else a long press.
    func menuPaste(_ b: XCUIElement) -> XCUIElement {
        b.tap()
        Thread.sleep(forTimeInterval: 0.6)
        b.tap()
        let paste = app.menuItems["Paste"]
        if paste.waitForExistence(timeout: 3) { return paste }
        b.press(forDuration: 1.2)
        _ = paste.waitForExistence(timeout: 3)
        return paste
    }

    func noPastePrompt() {
        // (iOS asks "Allow Paste" when it does not take the read as the person's paste; SpringBoard shows it)
        let springboard = XCUIApplication(bundleIdentifier: "com.apple.springboard")
        XCTAssertFalse(springboard.buttons["Allow Paste"].exists || app.buttons["Allow Paste"].exists, "iOS asked to allow the paste")
    }

    func testMenuPasteOfAnImage() {
        let b = box()
        UIPasteboard.general.image = redSquare()
        let paste = menuPaste(b)
        XCTAssert(paste.exists, "no Paste in the edit menu for a picture: \(app.debugDescription)")
        paste.tap()
        Thread.sleep(forTimeInterval: 1.0)
        noPastePrompt()
        let images = el("gallery-chip-images")
        let got = NSPredicate(format: "label CONTAINS 'Pasted image'")
        expectation(for: got, evaluatedWith: images)
        waitForExpectations(timeout: 10)
        XCTAssertEqual(el("gallery-chip-value").label, "", "a paste of images puts no text in the box")
    }

    func testCommandVOfAnImage() {
        let b = box()
        UIPasteboard.general.image = redSquare()
        b.tap()
        Thread.sleep(forTimeInterval: 0.5)
        b.typeKey("v", modifierFlags: .command)
        Thread.sleep(forTimeInterval: 1.0)
        noPastePrompt()
        let got = NSPredicate(format: "label CONTAINS 'Pasted image'")
        expectation(for: got, evaluatedWith: el("gallery-chip-images"))
        waitForExpectations(timeout: 10)
    }

    func testTextPasteIsStillText() {
        let b = box()
        UIPasteboard.general.string = "hello paste"
        let paste = menuPaste(b)
        XCTAssert(paste.exists, "no Paste for a text")
        paste.tap()
        Thread.sleep(forTimeInterval: 1.0)
        let got = NSPredicate(format: "label CONTAINS 'hello paste'")
        expectation(for: got, evaluatedWith: el("gallery-chip-value"))
        waitForExpectations(timeout: 10)
        XCTAssertEqual(el("gallery-chip-images").label, "", "a text is not an image")
    }
}
