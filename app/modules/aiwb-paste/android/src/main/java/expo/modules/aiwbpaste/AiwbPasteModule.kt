package expo.modules.aiwbpaste

import android.content.ClipDescription
import android.content.Context
import android.net.Uri
import android.view.View
import android.webkit.MimeTypeMap
import android.widget.EditText
import androidx.core.view.ContentInfoCompat
import androidx.core.view.OnReceiveContentListener
import androidx.core.view.ViewCompat
import expo.modules.kotlin.functions.Queues
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition
import java.io.File
import java.util.UUID

// The Android side of `aiwb-paste`: a paste of an image into the composer's text box. The contract is ../../../../../../src/AiwbPaste.ts;
// how it is used is the module's README.md and app/src/platform/chipinput/imagepaste.ts.
//
// Why it is done this way. The box is React Native's ReactEditText, an AppCompatEditText. AndroidX routes everything that puts content
// into it through the view's OnReceiveContentListener: the context menu's Paste (ReactEditText turns it into "paste as plain text",
// which goes the same way), a drag and drop, and an image the keyboard commits (Gboard's clipboard and stickers: AppCompatEditText's
// onCreateInputConnection, which ReactEditText calls first, offers the listener's MIME types to the keyboard). `setImagePaste` puts a
// listener for `image/*` on the EditText of the tag: when the content's images are the paste (`imagesArePaste`), each is copied to a
// file in the cache and `onImages` emitted with the files' addresses, and nothing is put in the box; anything else goes on to the
// platform's own handling. The copy is made inside the listener: a keyboard's grant to read the image may end when it returns.
// A view that React Native recycles for another TextInput gets another id (the React tag): the listener does nothing for a view whose
// id is no longer its tag.

/** The folder of the pasted images' files, in the cache (emptied when the module is made: no upload runs then). */
private fun pasteFolder(context: Context) = File(context.cacheDir, "aiwb-paste")

/** The contract's `imagesArePaste` (src/AiwbPaste.ts). */
internal fun imagesArePaste(images: Boolean, plain: Boolean, rich: Boolean): Boolean = images && !(plain && rich)

private class ImagePasteListener(private val module: AiwbPasteModule, private val tag: Int) : OnReceiveContentListener {
  override fun onReceiveContent(view: View, payload: ContentInfoCompat): ContentInfoCompat? {
    if (view.id != tag) return payload
    val resolver = view.context.contentResolver
    val isImage = { uri: Uri? -> uri != null && (resolver.getType(uri) ?: "").startsWith("image/") }
    val split = payload.partition { isImage(it.uri) }
    val images = split.first ?: return payload
    val desc = payload.clip.description
    val plain = desc.hasMimeType(ClipDescription.MIMETYPE_TEXT_PLAIN) || (0 until payload.clip.itemCount).any { payload.clip.getItemAt(it).text != null }
    val rich = desc.hasMimeType(ClipDescription.MIMETYPE_TEXT_HTML) || desc.hasMimeType("text/rtf")
    if (!imagesArePaste(true, plain, rich)) return payload
    val folder = pasteFolder(view.context)
    folder.mkdirs()
    val uris = mutableListOf<String>()
    for (i in 0 until images.clip.itemCount) {
      val uri = images.clip.getItemAt(i).uri ?: continue
      try {
        val type = resolver.getType(uri) ?: ""
        val ext = MimeTypeMap.getSingleton().getExtensionFromMimeType(type) ?: "img"
        val file = File(folder, "${UUID.randomUUID()}.$ext")
        val input = resolver.openInputStream(uri) ?: continue
        input.use { src -> file.outputStream().use { src.copyTo(it) } }
        uris.add(Uri.fromFile(file).toString())
      } catch (_: Exception) {
        // (an image that cannot be read is left out; JS reads the others)
      }
    }
    if (uris.isEmpty()) return payload
    module.sendEvent("onImages", mapOf("tag" to tag, "uris" to uris))
    return null
  }
}

class AiwbPasteModule : Module() {
  override fun definition() = ModuleDefinition {
    Name("AiwbPaste")

    Events("onImages")

    OnCreate {
      appContext.reactContext?.let { pasteFolder(it).deleteRecursively() }
    }

    // The contract is src/AiwbPaste.ts `setImagePaste`: true when the tag's EditText was found (the listener is now on it, or off it
    // for 0), false when it was not. Never throws (a tag no surface knows makes Fabric's resolveView throw: that is "not found").
    // (`maxBytes` is not used here: a clipboard's image is one file, handed over as it is, and JS refuses one that is too large.)
    AsyncFunction("setImagePaste") { tag: Int, maxBytes: Int ->
      val edit = try {
        appContext.findView<View>(tag) as? EditText
      } catch (e: Exception) {
        null
      } ?: return@AsyncFunction false
      if (maxBytes > 0) {
        ViewCompat.setOnReceiveContentListener(edit, arrayOf("image/*"), ImagePasteListener(this@AiwbPasteModule, tag))
      } else {
        ViewCompat.setOnReceiveContentListener(edit, null, null)
      }
      true
    }.runOnQueue(Queues.MAIN)
  }
}
