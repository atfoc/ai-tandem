import ExpoModulesCore
import UIKit
import UniformTypeIdentifiers

// The iOS side of `aiwb-paste`: a paste of an image into the composer's text box. The contract is ../src/AiwbPaste.ts; how it is used
// is ../README.md and app/src/platform/chipinput/imagepaste.ts.
//
// Why it is done this way. The box is React Native's TextInput, whose Fabric view (RCTTextInputComponentView) holds a UITextView
// (RCTUITextView). A UITextView that does not edit rich text offers Paste only when the clipboard holds a text, and its `paste:` puts
// nothing in for a picture. React Native has no hook for either, so the module exchanges RCTUITextView's own `canPerformAction:withSender:`
// and `paste:` (it defines both) for the two below, once, when the module is made; UITextView's own methods are not touched. For a text
// view whose host component view's tag JS named (`setImagePaste`) and a clipboard whose images are the paste (`imagesArePaste`), Paste
// is offered, and a paste writes each image to a file in the cache and emits `onImages` with the files' addresses; every other text
// view, and every other paste, goes to React Native's methods as before. Fabric recycles component views and sets their `tag` to the
// new React tag (0 while unused), so the tag is read from the host at each call: a recycled view takes images only if its new tag was
// named.
//
// The clipboard is read only inside `paste:`, which the edit menu, ⌘V and the keyboard's paste call: the system takes that as the
// person's paste and shows no "pasted from" prompt. `canPerformAction` only asks `hasImages` and the types, which do not prompt either.
//
// Everything here runs on the main thread (`setImagePaste` runs on the main queue; UIKit calls the text view there), except the
// writing of the files, which goes to a background queue with the data already read.

/// The tags of the TextInputs that take pasted images, each with its `maxBytes`. Main thread only.
private var takers: [Int: Int] = [:]

/// The module, for the methods of the text view to emit through.
private weak var current: AiwbPasteModule?

/// The folder of the pasted images' files, in the cache (emptied when the module is made: no upload runs then).
private var pasteFolder: URL {
  FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0].appendingPathComponent("aiwb-paste", isDirectory: true)
}

/// The image types handed over as they are, in the order they are preferred (a GIF first, so it keeps its frames), with the file's
/// extension. Any other image type (HEIC, TIFF, ...) and a form over `maxBytes` is drawn and written as a JPEG.
private let directTypes: [(UTType, String)] = [(.gif, "gif"), (.png, "png"), (.jpeg, "jpg"), (.webP, "webp")]

/// The types of a rich text: a copy out of a page or a document (with `hasStrings`, its text is the paste).
private let richTypes: [String] = [UTType.html, .rtf, .rtfd, .flatRTFD].map(\.identifier)

/// The React tag of the TextInput a text view belongs to: the first ancestor with a tag (the RCTTextInputComponentView; 0 while recycled).
private func hostTag(_ view: UIView) -> Int {
  var v = view.superview
  while let s = v {
    if s.tag != 0 { return s.tag }
    v = s.superview
  }
  return 0
}

/// The contract's `imagesArePaste` (src/AiwbPaste.ts), over the general pasteboard.
private func clipboardImagesArePaste() -> Bool {
  let pb = UIPasteboard.general
  guard pb.hasImages else { return false }
  let plain = pb.hasStrings
  let rich = pb.contains(pasteboardTypes: richTypes)
  return !(plain && rich)
}

/// The images of the general pasteboard as data and the extension of their file, one per item that holds an image.
private func readImages(maxBytes: Int) -> [(Data, String)] {
  let pb = UIPasteboard.general
  var out: [(Data, String)] = []
  for i in 0..<pb.numberOfItems {
    let set = IndexSet(integer: i)
    let types = pb.types(forItemSet: set)?.first ?? []
    let images = types.filter { UTType($0)?.conforms(to: .image) == true }
    if images.isEmpty { continue }
    var picked: (Data, String)?
    for (type, ext) in directTypes where types.contains(type.identifier) {
      if let d = pb.data(forPasteboardType: type.identifier, inItemSet: set)?.first as? Data, d.count <= maxBytes {
        picked = (d, ext)
        break
      }
    }
    if picked == nil {
      // (no form of the types above, or each over maxBytes: the item's picture drawn again as a JPEG; its first image form that draws)
      for type in images {
        if let d = pb.data(forPasteboardType: type, inItemSet: set)?.first as? Data, let image = UIImage(data: d), let jpeg = image.jpegData(compressionQuality: 0.9) {
          picked = (jpeg, "jpg")
          break
        }
      }
    }
    if let p = picked { out.append(p) }
  }
  return out
}

extension UITextView {
  /// RCTUITextView's `canPerformAction:withSender:` after the exchange: Paste is offered too when the clipboard's images are the paste
  /// into a box that takes them.
  @objc func aiwbPaste_canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
    if action == #selector(UIResponderStandardEditActions.paste(_:)), takers[hostTag(self)] != nil, clipboardImagesArePaste() {
      return true
    }
    return aiwbPaste_canPerformAction(action, withSender: sender) // (React Native's own, after the exchange)
  }

  /// RCTUITextView's `paste:` after the exchange: the clipboard's images go to JS, and the box gets no text from this paste.
  @objc func aiwbPaste_paste(_ sender: Any?) {
    let tag = hostTag(self)
    guard let maxBytes = takers[tag], clipboardImagesArePaste() else {
      aiwbPaste_paste(sender) // (React Native's own, after the exchange)
      return
    }
    let images = readImages(maxBytes: maxBytes)
    if images.isEmpty {
      aiwbPaste_paste(sender)
      return
    }
    DispatchQueue.global(qos: .userInitiated).async {
      let folder = pasteFolder
      try? FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
      var uris: [String] = []
      for (data, ext) in images {
        let file = folder.appendingPathComponent("\(UUID().uuidString).\(ext)")
        if (try? data.write(to: file)) != nil { uris.append(file.absoluteString) }
      }
      if uris.isEmpty { return }
      current?.sendEvent("onImages", ["tag": tag, "uris": uris])
    }
  }
}

/// Puts `replacement` (a method of the UITextView extension) in the place of `cls`'s own `original`, and `original` where the
/// replacement was, on `cls` alone: `cls` is given its own copy of the replacement first, so UITextView's methods stay as they are.
private func exchange(_ cls: AnyClass, _ original: Selector, _ replacement: Selector) -> Bool {
  guard let r = class_getInstanceMethod(cls, replacement), class_getInstanceMethod(cls, original) != nil else { return false }
  class_addMethod(cls, replacement, method_getImplementation(r), method_getTypeEncoding(r))
  // (a class that does not define `original` itself is given one that calls its superclass's, so the exchange stays on `cls`)
  if let o = class_getInstanceMethod(cls, original) {
    class_addMethod(cls, original, method_getImplementation(o), method_getTypeEncoding(o))
  }
  guard let mine = class_getInstanceMethod(cls, original), let theirs = class_getInstanceMethod(cls, replacement) else { return false }
  method_exchangeImplementations(mine, theirs)
  return true
}

/// The exchange, done once (a second module made, by a reload of JS, must not exchange them back).
private let exchanged: Bool = {
  guard let cls = NSClassFromString("RCTUITextView") else { return false }
  let a = exchange(cls, #selector(UIResponder.canPerformAction(_:withSender:)), #selector(UITextView.aiwbPaste_canPerformAction(_:withSender:)))
  let b = exchange(cls, #selector(UIResponderStandardEditActions.paste(_:)), #selector(UITextView.aiwbPaste_paste(_:)))
  return a && b
}()

public class AiwbPasteModule: Module {
  public func definition() -> ModuleDefinition {
    Name("AiwbPaste")

    Events("onImages")

    OnCreate {
      current = self
      try? FileManager.default.removeItem(at: pasteFolder)
    }

    // The contract is src/AiwbPaste.ts `setImagePaste`. iOS needs no view for it (the tag is read from the host at each paste), so it
    // answers true, unless React Native's text view class was not found (a build whose React Native has none by that name).
    AsyncFunction("setImagePaste") { (tag: Int, maxBytes: Int) -> Bool in
      guard exchanged else { return false }
      if maxBytes > 0 { takers[tag] = maxBytes } else { takers.removeValue(forKey: tag) }
      return true
    }.runOnQueue(.main)
  }
}
