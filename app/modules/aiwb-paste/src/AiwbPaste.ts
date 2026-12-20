// The contract of `aiwb-paste`: a paste of an image into the composer's text box on iOS and Android. React Native's TextInput takes
// only text from the clipboard (iOS does not even offer Paste when the clipboard holds just a picture), so the module lets the boxes
// JS names take images too: the images are written to files in the app's cache and their addresses emitted, and the box's JS reads
// them as the picker's files are read (platform/imagepickcore.ts readPastedWith). README.md says how each platform does it.

/** The images of one paste into the box of `tag`: the files (file:// addresses in the app's cache), in the clipboard's order. */
export type PastedEvent = { tag: number; uris: string[] };

export type AiwbPasteEvents = { onImages(e: PastedEvent): void };

/** The handle `addListener` answers; Expo's EventSubscription. */
export type Subscription = { remove(): void };

/** The module: the native one (AiwbPasteModule.ts), the fake (fake.ts) and the stand-in of the web build. */
export interface AiwbPasteModule {
  /** The TextInput of React tag `tag` takes pasted images from now on (`maxBytes` > 0: an image the clipboard holds in several forms is
   *  handed over in the first one that is not larger) or no longer does (`maxBytes` 0: its paste is the platform's own again). True when
   *  that is now so; false when the view was not found (Android, before it is mounted): the caller asks again at its next layout. Never
   *  rejects. */
  setImagePaste(tag: number, maxBytes: number): Promise<boolean>;
  addListener<E extends keyof AiwbPasteEvents>(name: E, listener: AiwbPasteEvents[E]): Subscription;
}

/** A paste is images when the clipboard has any, unless it also has a text in both its plain and its rich form (html, rtf): that is a
 *  copy out of a page or a document, and its text is the paste (the web box's rule, core logic/chatimage.ts pastedImages). Both native
 *  sides decide by it (checked by app/test/imagepaste.test.ts). */
export const imagesArePaste = (c: { images: boolean; plain: boolean; rich: boolean }): boolean => c.images && !(c.plain && c.rich);
