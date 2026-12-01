// Question cards: what an ask item asks, what the person has picked or typed so far, and the answer that goes back. DOM-free.
import type { Item } from "../types.ts";

export type AskOption = { label: string; description?: string };
/** One question of an ask (the item's `input` is an array of these). */
export type AskQuestion = { id?: string; header?: string; question: string; options: AskOption[]; multiSelect: boolean; isSecret: boolean };
/** What the person has chosen for one question so far. */
export type Draft = { picked: string[]; own: string };
/** POST /api/chats/{id}/ask. */
export type AskBody = { requestId: string; subagent?: string; skip: boolean; answers: { picked: string[]; own: string }[] };

type ItemAnswer = NonNullable<Item["answers"]>[number];

export const NO_DRAFT: Draft = { picked: [], own: "" };

/** The questions of an ask item, whatever the server sent (a malformed entry becomes a bare question). */
export function questionsOf(item: Item): AskQuestion[] {
  const raw = Array.isArray(item.input) ? item.input : [];
  return raw.map((q: Record<string, unknown>) => ({
    id: typeof q?.id === "string" ? q.id : undefined,
    header: typeof q?.header === "string" ? q.header : "",
    question: String(q?.question ?? ""),
    options: Array.isArray(q?.options) ? (q.options as AskOption[]).filter((o) => o && typeof o.label === "string") : [],
    multiSelect: !!q?.multiSelect,
    isSecret: !!q?.isSecret,
  }));
}

/** Taps a suggestion. Single choice: it is the one picked and the own answer is cleared; multiple: it toggles. */
export function pick(q: AskQuestion, d: Draft, label: string): Draft {
  if (!q.multiSelect) return { picked: [label], own: "" };
  return { ...d, picked: d.picked.includes(label) ? d.picked.filter((x) => x !== label) : [...d.picked, label] };
}

/** Types in the own-answer field. Single choice: text clears the picked suggestion; multiple: the text is added to the picked ones. */
export function typeOwn(q: AskQuestion, d: Draft, own: string): Draft {
  return q.multiSelect || !own.trim() ? { ...d, own } : { picked: [], own };
}

export const hasAnswer = (d: Draft): boolean => d.picked.length > 0 || d.own.trim() !== "";

/** Send is enabled once every question has an answer. */
export const canSend = (qs: readonly AskQuestion[], drafts: readonly (Draft | undefined)[]): boolean =>
  qs.length > 0 && qs.every((_, i) => hasAnswer(drafts[i] ?? NO_DRAFT));

/** The body that answers an ask card, or skips it (no answers). An ask is named by who asked and its id, as a permission is. */
export function askBody(item: Item, drafts: readonly (Draft | undefined)[], skip = false): AskBody {
  const b: AskBody = { requestId: item.requestId ?? "", skip, answers: [] };
  if (!skip) b.answers = questionsOf(item).map((_, i) => { const d = drafts[i] ?? NO_DRAFT; return { picked: d.picked, own: d.own.trim() }; });
  if (item.subagent) b.subagent = item.subagent;
  return b;
}

/** The asks of a thread that still wait: `ask` items with no answer at or after `end` (the part copied from another chat is closed). */
export function pendingAsks(items: readonly (Item | null | undefined)[], end: number): { item: Item; index: number }[] {
  const out: { item: Item; index: number }[] = [];
  items.forEach((item, index) => { if (item && item.kind === "ask" && !item.decided && index >= end) out.push({ item, index }); });
  return out;
}

/** An answer given, in words: the picked ones and the own answer in quotes, joined with commas. A secret one is not kept. */
export function answerText(a: ItemAnswer | undefined): string {
  if (!a) return "";
  if (a.hidden) return "••••••";
  const own = (a.own ?? "").trim();
  return [...(a.picked ?? []), ...(own ? [`“${own}”`] : [])].join(", ");
}

/** The folded card: one line per question, its header (or the question) and the answer given. */
export function foldedLines(item: Item): { head: string; answer: string }[] {
  return questionsOf(item).map((q, i) => ({ head: q.header || q.question, answer: answerText(item.answers?.[i]) }));
}

/** What an ask that is not pending says in place of its controls. "Closed" has the words of a closed permission card. */
export function askNote(decided: Item["decided"]): string {
  switch (decided) {
    case "skipped": return "Skipped";
    case "replied": return "Skipped: you replied in the chat";
    case "closed": return CLOSED;
    default: return "";
  }
}

export const CLOSED = "Closed: it was asked in the thread this was copied from";

/** The first question of a waiting ask, as the dock shows it. */
export const firstQuestion = (item: Item): { header: string; question: string } => {
  const q = questionsOf(item)[0];
  return { header: q?.header || "", question: q?.question || "" };
};
