// Picking the files of an image (AD-26), iOS and Android: the device's picker (the transport's `pickImages`: expo-image-picker's library, each file
// read, its type taken from its bytes, 5 MB and the count checked, imagepickcore.ts). The files stay bytes, not Blobs (a Blob cannot be made from
// bytes here), with the file the picker left as their thumbnail while they upload.
import { fromDesktop, type Refused } from "@aiwb/core/logic/chatimage.ts";
import type { Picked } from "@aiwb/core/state/uploads.ts";
import { transport } from "@aiwb/core/transport/index.ts";

export async function pickImageFiles(): Promise<{ files: Picked[]; skipped: Refused[] }> {
  const pick = transport().pickImages;
  if (!pick) throw new Error("this device has no picker for images");
  return fromDesktop(await pick(), { asBytes: true });
}

/** Take photo (the "+" sheet): the camera's picture, answered as the picker answers. The camera is the app's own (expo-image-picker), not the transport's. */
export async function takePhotoFiles(): Promise<{ files: Picked[]; skipped: Refused[] }> {
  const { takePhoto } = await import("./imagepick.native.ts"); // (loaded when used: the module reaches the native modules, which a Node test has none of)
  return fromDesktop(await takePhoto(), { asBytes: true });
}

/** A paste of images into the box (ChipInput.native.tsx, over the `aiwb-paste` module): the files it wrote, answered as the picker answers. */
export async function pastedImageFiles(uris: readonly string[]): Promise<{ files: Picked[]; skipped: Refused[] }> {
  const { readPasted } = await import("./imagepick.native.ts"); // (loaded when used, as takePhotoFiles's)
  return fromDesktop(await readPasted(uris), { asBytes: true });
}
