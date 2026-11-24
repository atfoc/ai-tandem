import { useMemo, useState } from "react";
import { StyleSheet, View } from "react-native";

import type { ChatImage } from "@aiwb/core/types.ts";

import { Button } from "../../ui/Button.tsx";
import { Text } from "../../ui/Text.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import { ImageLarge } from "../images/ImageLarge.tsx";
import { ImageThumb } from "../images/ImageThumb.tsx";
import { shownPictures } from "../images/shown.ts";
import { previewShare } from "./previewShare";
import { errorText } from "./session.ts";

export function PreviewScreenshot({ chat, image }: { chat: string; image: ChatImage }) {
  const phone = usePhone();
  const images = useMemo(() => shownPictures(chat, [image]), [chat, image]);
  const [open, setOpen] = useState(false);
  const [error, setError] = useState("");
  const picture = images[0]!;
  const run = async (action: "save" | "share") => {
    setError("");
    try { await previewShare[action](picture, image.type); }
    catch (error) { setError(errorText(error)); }
  };
  return (
    <View testID="preview-screenshot" style={styles.root}>
      <ImageThumb server={picture.server} chat={picture.chat} image={picture.id} name={picture.name} size={phone ? 72 : 60} onOpen={() => setOpen(true)} />
      <View style={styles.body}>
        <Text size={13} numberOfLines={1}>{image.name}</Text>
        <View style={styles.buttons}>
          <Button label="Open" size={phone ? "touch" : "sm"} onPress={() => setOpen(true)} />
          <Button label="Save" size={phone ? "touch" : "sm"} onPress={() => void run("save")} />
          {previewShare.canShare() && <Button label="Share" size={phone ? "touch" : "sm"} onPress={() => void run("share")} />}
        </View>
        {!!error && <Text size={13} tone="danger" accessibilityRole="alert">{error}</Text>}
      </View>
      {open && <ImageLarge images={images} at={0} onAt={() => {}} onClose={() => setOpen(false)} caption="Browser Preview screenshot" />}
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flexDirection: "row", gap: 10, marginTop: 6, paddingHorizontal: 8, paddingBottom: 8, alignItems: "flex-start" },
  body: { flex: 1, minWidth: 0, gap: 6 },
  buttons: { flexDirection: "row", flexWrap: "wrap", gap: 4 },
});
