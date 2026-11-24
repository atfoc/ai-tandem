import { pictureShare, type SharedPicture } from "../images/pictureshare";

export const previewShare = {
  canShare: pictureShare.canShare,
  share: (image: SharedPicture, _type: string) => pictureShare.share(image),
  save: (image: SharedPicture, _type: string) => pictureShare.save(image),
};
