import { useSyncExternalStore } from "react";

import { getState, shownBranch } from "@aiwb/core/state/store.ts";

import type { PreviewScope } from "./api.ts";

let selection: PreviewScope | null = null;
const listeners = new Set<() => void>();
const subscribe = (read: () => void) => { listeners.add(read); return () => { listeners.delete(read); }; };

export function openPreview(chat: string, sid?: string, branch = shownBranch(getState(), chat)) {
  selection = { chat, branch, sid };
  listeners.forEach((read) => read());
}

export function closePreview() {
  selection = null;
  listeners.forEach((read) => read());
}

export function usePreviewSelection() {
  return useSyncExternalStore(subscribe, () => selection, () => null);
}
