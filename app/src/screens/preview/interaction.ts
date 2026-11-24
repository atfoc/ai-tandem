import type { PreviewAction, Size } from "./api.ts";

export type BrowserInput = Omit<PreviewAction, "previewId"> & { action: string };
export type Point = { x: number; y: number };

/** Scale the visible image rectangle to CSS pixels, including a drag leaving its edges. */
export function viewportPoint(x: number, y: number, displayed: Size, viewport: Size): Point {
  const coordinate = (value: number, from: number, to: number) => Number.isFinite(value) ? Math.max(0, Math.min(to - 1, Math.floor(value * to / Math.max(1, from)))) : 0;
  return { x: coordinate(x, displayed.width, viewport.width), y: coordinate(y, displayed.height, viewport.height) };
}

export function frameURI(mimeType: string, data: string): string | undefined {
  if (!["image/jpeg", "image/png", "image/webp"].includes(mimeType) || !data || data.length > 2_000_000) return undefined;
  return `data:${mimeType};base64,${data}`;
}

export function keyAction(e: { key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean; shiftKey: boolean }): BrowserInput | undefined {
  if (["Escape", "Control", "Alt", "Shift", "Meta", "Dead", "Unidentified", "Process"].includes(e.key)) return;
  if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) return { action: "insert_text", text: e.key };
  const key = [e.ctrlKey && "Control", e.metaKey && "Meta", e.altKey && "Alt", e.shiftKey && "Shift", e.key === " " ? "Space" : e.key].filter(Boolean).join("+");
  return { action: "key", key };
}
