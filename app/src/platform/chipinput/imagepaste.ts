// Images pasted into the native box (ChipInput.native.tsx), its JS side: React Native's TextInput takes only text from the clipboard, and
// the local module `aiwb-paste` (app/modules/aiwb-paste, contract in src/AiwbPaste.ts) lets a box take images too. This file is the
// controller that tells the module which view takes them (the TextInput's React tag, while the box has an `onImages`) and hands the
// files of each paste into it back; it imports nothing of react-native, so the tests run it over the module's fake in Node
// (app/test/imagepaste.test.ts).
//
// As for the hanging indent (hang.ts), the field gives its tag at each onLayout (the view is mounted by then; Android looks it up), and
// while the module answered false the next layout asks again. A new tag is a new native view: the old one is told first that it takes
// no images any more. A build without the module (`imagePasteOver(null)`) behaves as before: no call, no image by a paste.
import type { AiwbPasteModule, Subscription } from "../../../modules/aiwb-paste/src/AiwbPaste.ts";

/** What the field tells its controller: its TextInput's tag at each onLayout (null when there is none), and whether the box takes pasted
 *  images (it has an `onImages`). After `dispose` nothing it is told does anything. */
export type ImagePaste = {
  layout(tag: number | null): void;
  set(on: boolean): void;
  dispose(): void;
};

/** The controllers over `module` (null: none, every method does nothing). Each one is made with `onUris`: the files of a paste of images
 *  into its box. `maxBytes` is the module's (AiwbPasteModule.setImagePaste). */
export function imagePasteOver(module: AiwbPasteModule | null, maxBytes: number): (onUris: (uris: string[]) => void) => ImagePaste {
  return (onUris) => {
    let tag: number | null = null;
    let on = false;
    let applied: { tag: number; on: boolean } | null = null;
    let busy = false;
    let gone = false;
    const sub: Subscription | null = module
      ? module.addListener("onImages", (e) => {
        if (!gone && on && applied?.on && e.tag === applied.tag && e.uris.length) onUris(e.uris);
      })
      : null;

    // One call in flight at a time; when it answers, again if what is wanted changed meanwhile. An answer of false applies nothing: the
    // next layout asks again (not at once, which would spin while the view is not there).
    const sync = (): void => {
      if (!module || gone || busy) return;
      if (applied?.on && applied.tag !== tag) {
        const old = applied.tag;
        applied = null;
        busy = true;
        void module.setImagePaste(old, 0).then(() => { busy = false; sync(); });
        return;
      }
      if (tag === null || (applied ? applied.tag === tag && applied.on === on : !on)) return;
      const asked = { tag, on };
      busy = true;
      void module.setImagePaste(asked.tag, asked.on ? maxBytes : 0).then((found) => {
        busy = false;
        if (gone) {
          // (disposed while the call was on its way: a view it made take images takes none again)
          if (found && asked.on) void module.setImagePaste(asked.tag, 0);
          return;
        }
        if (found) {
          applied = asked;
          sync();
        }
      });
    };

    return {
      layout: (t) => {
        if (gone) return;
        tag = t;
        sync();
      },
      set: (o) => {
        if (gone || o === on) return;
        on = o;
        sync();
      },
      dispose: () => {
        if (gone) return;
        gone = true;
        sub?.remove();
        if (module && applied?.on && !busy) void module.setImagePaste(applied.tag, 0);
      },
    };
  };
}
