import { useSyncExternalStore } from "react";

import { previewStateOf, subscribePreviewState, type PreviewSummary } from "@aiwb/core/state/previewstate.ts";

/** The chat's pushed Browser Preview state: pending approvals and live previews, subagents included. */
export function usePreviewSummary(chat: string): PreviewSummary {
  return useSyncExternalStore(subscribePreviewState, () => previewStateOf(chat), () => previewStateOf(chat));
}
