# aiwb-paste

A paste of an image into the composer's text box on iOS and Android. React Native's TextInput takes only text from the clipboard: on
iOS a UITextView does not even offer Paste when the clipboard holds just a picture, and on Android a pasted image puts nothing in. The
module lets the boxes JS names take images too. It writes each pasted image to a file in the app's cache (`aiwb-paste/`, emptied when
the module is made) and emits the files' addresses. The box's JS reads them as the picker's files are read, and the composer's checks
(count, 5 MB, type, the chat's server and model) apply as for every way in. The web box takes pasted images from the browser's paste
event (`ChipInput.web.tsx`); there the module is null.

The images are the paste when the clipboard has any, unless it also has a text in both plain and rich form (html, rtf): that is a copy
out of a page or a document, and its text is the paste, as on the web (`imagesArePaste`, core `pastedImages`). A paste of images puts
no text in the box.

| File | What |
|---|---|
| `src/AiwbPaste.ts` | the contract: `setImagePaste(tag, maxBytes): Promise<boolean>`, the event `onImages {tag, uris}`, and the rule `imagesArePaste` both native sides follow |
| `src/AiwbPasteModule.ts` | the native module, `requireOptionalNativeModule("AiwbPaste")` (null in a build made before the module: images come through the picker only) |
| `src/AiwbPasteModule.web.ts` | null: the web box takes its own paste |
| `src/fake.ts` | the module in JS, for the tests of `imagepaste.ts` |
| `ios/AiwbPasteModule.swift` | React Native's text view's `canPerformAction:withSender:` and `paste:`, exchanged (below) |
| `android/.../AiwbPasteModule.kt` | an `OnReceiveContentListener` for `image/*` on the EditText (below) |
| `../../src/platform/chipinput/imagepaste.ts` | the JS side: attaches at the field's layout (`findNodeHandle`) while the box has an `onImages`, asks again when the view was not found, hands the files of a paste back |
| `../../src/platform/imagepickcore.ts` `readPastedWith` | the files read and checked as the picker's (type from the bytes, 5 MB), named "Pasted image" |
| `../../test/imagepaste.test.ts` | the controller over the fake, the reading of the files, the rule against the web's, and the Swift and Kotlin read as text |

## What `setImagePaste` does

`setImagePaste(tag, maxBytes)` with `maxBytes` > 0 makes the TextInput of React tag `tag` take pasted images; `0` gives its paste back
to the platform. It answers `true` when that is now so, `false` when the view was not found (Android, before the view is mounted):
the caller asks again at the view's next layout. It never rejects. A paste of images into a box that takes them emits `onImages` with
the box's tag and the files' `file://` addresses, in the clipboard's order.

## How, per platform

- **iOS.** The box's Fabric view (`RCTTextInputComponentView`) holds a `RCTUITextView`, which defines `canPerformAction:withSender:` and
  `paste:`. When the module is made, it exchanges those two, on that class alone and once, for its own (in a `UITextView`
  extension). For a text view whose host's tag was named, and a clipboard whose images are the paste, Paste is offered and a paste
  takes the images: for each pasteboard item, the first of GIF, PNG, JPEG, WebP that is not over `maxBytes` as it is, else the
  item's picture drawn again as a JPEG (HEIC, TIFF, a large PNG). Every other text view, and every other paste, goes to React
  Native's methods. The tag is read from the host at each call, so a component view Fabric recycled for another TextInput takes
  images only if its new tag was named; `setImagePaste` needs no view, and answers true. The clipboard's data is read only inside
  `paste:` (the edit menu, ⌘V), which iOS counts as the person's paste: no "pasted from" prompt. `canPerformAction` only asks
  `hasImages` and the types, which do not prompt either. The files are written on a background queue.
- **Android.** The box is React Native's `ReactEditText`, an `AppCompatEditText`. AndroidX routes all content put into it through
  its `OnReceiveContentListener`: the context menu's Paste (React Native turns it into "paste as plain text", which goes the same way),
  a drag and drop, and an image a keyboard commits (Gboard's clipboard and stickers: `AppCompatEditText.onCreateInputConnection`,
  which `ReactEditText` calls first, offers the listener's MIME types to the keyboard). `setImagePaste` puts a listener for `image/*`
  on the tag's EditText (found as `aiwb-indent` finds it). When the content's images are the paste, the listener copies each to a
  file (inside the listener: a keyboard's grant to read the image may end when it returns), emits, and gives nothing back to the
  view; anything else is the platform's. A view whose id is no longer the listener's tag (recycled) is left alone. `maxBytes` is not
  used: the image is handed over as it is, and JS refuses one that is too large.

## Checked

- Unit tests: `app/test/imagepaste.test.ts`.
- iOS simulator (iPhone 17 Pro, iOS 26.2), the XCUITest of `checks/` against a Release build made with `EXPO_PUBLIC_AIWB_GALLERY=1` (the
  gallery's chip box shows the names its `onImages` got): a picture on the clipboard, the edit menu offers Paste and the paste hands
  over "Pasted image" with no text put in and no "Allow Paste" prompt; the same by ⌘V; a text on the clipboard is still pasted as
  text. To run it: build and install as `scripts/install-app-device.sh --platform ios --device "<simulator>"` does, with
  `EXPO_PUBLIC_AIWB_GALLERY=1` set; then `GEM_PATH=$(ls -d $(brew --prefix cocoapods)/libexec) ruby checks/make-project.rb <folder>` on a
  folder holding a copy of `checks/PasteTests.swift`, and `xcodebuild test -project <folder>/PasteUITests.xcodeproj -scheme PasteUITests
  -destination "platform=iOS Simulator,id=<udid>"`.
- Not verified: Android (it was not built: no emulator run), a real iPhone or iPad, the real composer with a chat open (the gallery's
  box is the same ChipInput), a paste of several images at once, a keyboard's image on Android.
