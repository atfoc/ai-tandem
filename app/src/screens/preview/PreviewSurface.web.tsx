import { useEffect, useRef, type KeyboardEvent, type PointerEvent } from "react";

import { keyAction, viewportPoint } from "./interaction.ts";
import type { PreviewSurfaceProps } from "./PreviewSurface.types.ts";

export function PreviewSurface({ src, title, displayed, viewport, touch, interactive, send }: PreviewSurfaceProps) {
  const element = useRef<HTMLDivElement>(null);
  const contact = useRef<{ id: number; input: "touch" | "mouse"; button: string } | null>(null);
  const current = useRef({ displayed, viewport, send });
  current.current = { displayed, viewport, send };

  useEffect(() => {
    const el = element.current;
    if (!interactive || !el) return;
    const scroll = (event: WheelEvent) => {
      event.preventDefault();
      const { displayed, viewport, send } = current.current;
      const rect = el.getBoundingClientRect();
      const origin = viewportPoint(event.clientX - rect.x, event.clientY - rect.y, displayed, viewport);
      const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? viewport.height : 1;
      send({ action: "scroll", ...origin,
        deltaX: event.deltaX * unit * viewport.width / displayed.width,
        deltaY: event.deltaY * unit * viewport.height / displayed.height });
    };
    el.addEventListener("wheel", scroll, { passive: false });
    return () => el.removeEventListener("wheel", scroll);
  }, [interactive]);

  const pointer = (kind: string, event: PointerEvent<HTMLDivElement>) => {
    if (!interactive || !event.isPrimary) return;
    const el = event.currentTarget;
    if (kind === "down") {
      contact.current = { id: event.pointerId, input: touch && event.button <= 0 ? "touch" : "mouse",
        button: event.button === 2 ? "right" : event.button === 1 ? "middle" : "left" };
      el.focus({ preventScroll: true });
      el.setPointerCapture(event.pointerId);
    }
    const active = contact.current?.id === event.pointerId ? contact.current : null;
    if (!active && (touch || kind !== "move")) return;
    if (kind === "up" || kind === "cancel") contact.current = null;
    const rect = el.getBoundingClientRect();
    const point = viewportPoint(event.clientX - rect.x, event.clientY - rect.y, displayed, viewport);
    send({ action: "pointer", kind, ...point, button: active?.button ?? "left", input: active?.input ?? "mouse" });
  };
  const keyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (!interactive || event.nativeEvent.isComposing || event.key === "Tab") return;
    const input = keyAction(event);
    if (!input) return;
    event.preventDefault();
    event.stopPropagation();
    send(input);
  };
  return (
    <div role="region" aria-label={title} tabIndex={interactive ? 0 : undefined}
      style={{ width: displayed.width, height: displayed.height, position: "relative", touchAction: interactive ? "none" : "auto", cursor: interactive ? "crosshair" : undefined }}
      ref={element} onPointerDown={(e) => pointer("down", e)} onPointerMove={(e) => pointer("move", e)}
      onPointerUp={(e) => pointer("up", e)} onPointerCancel={(e) => pointer("cancel", e)}
      onLostPointerCapture={(e) => pointer("cancel", e)}
      onContextMenu={(e) => { if (interactive) e.preventDefault(); }} onKeyDown={keyDown}>
      <img src={src} alt="" draggable={false} style={{ width: "100%", height: "100%", display: "block", objectFit: "fill", pointerEvents: "none" }} />
    </div>
  );
}
