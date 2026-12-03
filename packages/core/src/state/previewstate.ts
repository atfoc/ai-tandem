// What the server pushes about Browser Preview (`preview_state`): a chat's pending approvals and live previews, whole, after
// every change. Clients show the approval card in the thread and a badge on the Preview button from it.

export type PreviewApprovalNote = {
  id: string; kind?: "launch" | "origin"; description?: string; origin?: string; url?: string; sid?: string; branch?: string;
  adHoc?: boolean; loopback?: boolean; changed?: string[];
  launch?: { name: string; url?: string; cwd?: string; executable?: string; args?: string[]; envKeys?: string[]; attached?: boolean };
};
export type PreviewNote = { id: string; name?: string; state: string; sid?: string; branch?: string; pinned?: boolean; stopsIn?: number };
export type PreviewSummary = { approvals: PreviewApprovalNote[]; previews: PreviewNote[] };

const EMPTY: PreviewSummary = { approvals: [], previews: [] };
const byChat = new Map<string, PreviewSummary>();
const listeners = new Set<() => void>();

export function setPreviewState(chat: string, summary: Partial<PreviewSummary>) {
  const next = { approvals: summary.approvals ?? [], previews: summary.previews ?? [] };
  if (!next.approvals.length && !next.previews.length) byChat.delete(chat); else byChat.set(chat, next);
  listeners.forEach((read) => read());
}

export function previewStateOf(chat: string): PreviewSummary { return byChat.get(chat) ?? EMPTY; }

export function subscribePreviewState(read: () => void) {
  listeners.add(read);
  return () => { listeners.delete(read); };
}
