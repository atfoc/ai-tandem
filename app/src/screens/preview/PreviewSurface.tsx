import { useRef } from "react";
import { Image, View, type GestureResponderEvent } from "react-native";

import { viewportPoint, type Point } from "./interaction.ts";
import type { PreviewSurfaceProps } from "./PreviewSurface.types.ts";

export function PreviewSurface({ src, title, displayed, viewport, touch, interactive, send }: PreviewSurfaceProps) {
  const contact = useRef<{ first: Point; last: Point; dragging: boolean } | undefined>(undefined);
  const pointer = (kind: "down" | "move" | "up" | "cancel", event: GestureResponderEvent) => {
    if (!interactive || (kind !== "down" && !contact.current)) return;
    if (event.nativeEvent.touches.length > 1) kind = "cancel";
    const point = viewportPoint(event.nativeEvent.locationX, event.nativeEvent.locationY, displayed, viewport);
    if (kind === "down") contact.current = { first: point, last: point, dragging: false };
    if (touch) {
      send({ action: "pointer", kind, ...point, input: "touch" });
    } else if (contact.current) {
      const gesture = contact.current;
      if (kind === "move") {
        gesture.dragging ||= Math.abs(point.x - gesture.first.x) + Math.abs(point.y - gesture.first.y) > 10;
        if (gesture.dragging) send({ action: "scroll", ...point, deltaX: gesture.last.x - point.x, deltaY: gesture.last.y - point.y });
        gesture.last = point;
      } else if (kind === "up" && !gesture.dragging) {
        send({ action: "pointer", kind: "click", ...point, input: "mouse" });
      }
    }
    if (kind === "up" || kind === "cancel") contact.current = undefined;
  };
  return (
    <View accessibilityLabel={title} style={displayed} onStartShouldSetResponder={() => interactive}
      onResponderGrant={(e) => pointer("down", e)} onResponderMove={(e) => pointer("move", e)}
      onResponderRelease={(e) => pointer("up", e)} onResponderTerminate={(e) => pointer("cancel", e)}>
      <View pointerEvents="none">
        <Image source={{ uri: src }} resizeMode="stretch" style={displayed} accessible={false} />
      </View>
    </View>
  );
}
