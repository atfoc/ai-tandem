import { Platform } from "react-native";
import { EncodingType, readAsStringAsync, StorageAccessFramework } from "expo-file-system/legacy";

import AiwbNetModule from "../../../modules/aiwb-net/src/AiwbNetModule.ts";
import { pictureAddress } from "../../platform/picturecommon.tsx";
import { pictureShare, type SharedPicture } from "../images/pictureshare";

export const previewShare = {
  canShare: () => Platform.OS === "android" ? typeof AiwbNetModule.shareCachedPicture === "function" : pictureShare.canShare(),
  async share(image: SharedPicture, type: string) {
    if (Platform.OS !== "android") return pictureShare.share(image);
    if (!AiwbNetModule.shareCachedPicture) throw new Error("This Android app needs an update to share screenshots.");
    await pictureAddress(image.server, image.chat, image.id);
    await AiwbNetModule.shareCachedPicture(image.server, image.id, image.name, type);
  },
  async save(image: SharedPicture, type: string) {
    if (Platform.OS !== "android") return pictureShare.save(image);
    const folder = await StorageAccessFramework.requestDirectoryPermissionsAsync();
    if (!folder.granted) return;
    const source = await pictureAddress(image.server, image.chat, image.id);
    const bytes = await readAsStringAsync(source, { encoding: EncodingType.Base64 });
    const destination = await StorageAccessFramework.createFileAsync(folder.directoryUri, image.name.replace(/[\\/]/g, "_"), type);
    await StorageAccessFramework.writeAsStringAsync(destination, bytes, { encoding: EncodingType.Base64 });
  },
};
