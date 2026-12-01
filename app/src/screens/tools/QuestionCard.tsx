// A question card (questions goal 3.2): an agent's ask in the thread. Pending, each question shows its header chip, the question, the suggested
// answers as rows (radio for single choice, checkbox for multiple; the description muted under the label) and an own-answer field; Send is
// enabled once every question has an answer, Skip is always there. Answered it folds to one line per question (a tap opens it, read-only);
// skipped or replied it says so; closed it has no controls and the words of a closed permission card. In a chat shown as it was (useOffWhy)
// there are no controls and the reason stands in their place. An answer that fails shows its error under the card and the card stays pending.
// On the web the number keys 1 to 4 pick the suggestion of the focused question and Enter sends when every question is answered.
import { useContext, useState } from "react";
import { Platform, Pressable, StyleSheet, TextInput, View, type TextStyle } from "react-native";

import { api } from "@aiwb/core/api.ts";
import { NO_DRAFT, askBody, askNote, canSend, foldedLines, answerText, pick, questionsOf, typeOwn, type AskQuestion, type Draft } from "@aiwb/core/logic/asks.ts";
import { isLegacy } from "@aiwb/core/state/store.ts";
import type { ChatView, Item } from "@aiwb/core/types.ts";

import { Button } from "../../ui/Button.tsx";
import { DisclosureChevron } from "../../ui/icons.tsx";
import { SecretInput } from "../../ui/SecretInput.tsx";
import { PHONE, TYPE } from "../../ui/metrics.ts";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { tid } from "../../ui/tid.ts";
import { usePhone } from "../../ui/useLayout.ts";
import { webStyle } from "../../ui/webstyle.ts";
import { useOffWhy } from "../chat/hooks.ts";
import { StepSub } from "./StepCard.tsx";
import { wrap } from "./webtext.ts";

type CardProps = { item: Item; chat: ChatView; branch: string; closed?: boolean };

export function QuestionCard({ item, chat, branch, closed }: CardProps) {
  const t = useTokens();
  const phone = usePhone();
  const off = useOffWhy(chat.id);
  const inSub = !!useContext(StepSub); // a subagent's own thread: its ask went to its orchestrator, not to the person
  const qs = questionsOf(item);
  const [drafts, setDrafts] = useState<Draft[]>([]);
  const [focus, setFocus] = useState(0);
  const [open, setOpen] = useState(false);
  const [err, setErr] = useState("");
  const draft = (i: number) => drafts[i] ?? NO_DRAFT;
  const set = (i: number, d: Draft) => setDrafts((all) => { const n = qs.map((_, k) => all[k] ?? NO_DRAFT); n[i] = d; return n; });
  const send = (skip: boolean) => api.answerAsk(chat.id, branch, askBody(item, drafts, skip)).then(() => setErr(""), (e: Error) => setErr(e.message));
  const ready = canSend(qs, drafts);
  const decided = item.decided || (closed ? "closed" : "");
  const note = askNote(decided as Item["decided"]);
  const answerable = !decided && !inSub && !chat.archived && !isLegacy(chat) && !off;

  if (item.decided === "answered" && !open) {
    return (
      <View {...tid("ask", { state: "answered" })} style={[styles.card, { borderColor: t.line, backgroundColor: t.panel }]}>
        <Pressable {...tid("ask-folded")} role="button" accessibilityLabel="Show the answers" onPress={() => setOpen(true)} style={styles.folded}>
          {foldedLines(item).map((l, i) => (
            <Text key={i} size={phone ? TYPE.control : 13} numberOfLines={1}><Text tone="muted" size={phone ? TYPE.control : 13}>{l.head}: </Text>{l.answer || "—"}</Text>
          ))}
        </Pressable>
      </View>
    );
  }
  // read-only: answered and opened again
  const given = item.decided === "answered";
  const keys = answerable && Platform.OS === "web" ? {
    onKeyDown: (e: { key: string; target?: { tagName?: string }; preventDefault(): void }) => {
      const typing = e.target?.tagName === "INPUT" || e.target?.tagName === "TEXTAREA";
      if (e.key === "Enter" && ready && typing) { e.preventDefault(); send(false); return; }
      const n = Number(e.key);
      const q = qs[focus];
      if (!typing && q && n >= 1 && n <= Math.min(4, q.options.length)) { e.preventDefault(); set(focus, pick(q, draft(focus), q.options[n - 1].label)); }
    },
  } : undefined;
  return (
    <View {...tid("ask", { state: decided || "pending", closed: closed && !item.decided ? true : undefined })} {...(keys as object | undefined)}
      style={[styles.card, phone && styles.cardPhone, { borderColor: decided ? t.line : t.warn, backgroundColor: decided ? t.panel : t.warnSoft }]}>
      {given ? (
        <Pressable role="button" accessibilityLabel="Hide the answers" onPress={() => setOpen(false)} style={styles.hide}><View style={styles.fold}><DisclosureChevron color={t.muted} /></View></Pressable>
      ) : null}
      {inSub ? <Text {...tid("ask-sub")} tone="muted" size={11} style={styles.sub}>Asked its orchestrator</Text> : null}
      {qs.map((q, i) => (
        <Question key={i} q={q} index={i} d={draft(i)} locked={!answerable} phone={phone} answer={given ? answerText(item.answers?.[i]) : undefined}
          onPick={(label) => { setFocus(i); set(i, pick(q, draft(i), label)); }} onType={(s) => set(i, typeOwn(q, draft(i), s))}
          onFocus={() => setFocus(i)} onSubmit={() => { if (ready) send(false); }} />
      ))}
      {note ? <Text {...tid("ask-done")} tone="muted" size={phone ? TYPE.secondary : 12} style={styles.done}>{note}</Text> : null}
      {!decided && !inSub && !chat.archived && !isLegacy(chat) && off ? <Text {...tid("ask-done")} tone="muted" size={phone ? TYPE.secondary : 12} style={styles.done}>{off}</Text> : null}
      {answerable ? (
        <View {...tid("ask-actions")} style={styles.actions}>
          <Button testID="ask-skip" size={phone ? "touch" : "sm"} label="Skip" style={phone ? styles.big : undefined} onPress={() => send(true)} />
          <Button testID="ask-send" size={phone ? "touch" : "sm"} tone="primary" label="Send" disabled={!ready} style={phone ? styles.big : undefined} onPress={() => send(false)} />
        </View>
      ) : null}
      {err ? <Text {...tid("ask-error")} size={phone ? TYPE.secondary : 11.5} tone="danger" style={styles.err}>{err}</Text> : null}
    </View>
  );
}

type QProps = {
  q: AskQuestion; index: number; d: Draft; locked: boolean; phone: boolean; answer?: string;
  onPick(label: string): void; onType(text: string): void; onFocus(): void; onSubmit(): void;
};

function Question({ q, index, d, locked, phone, answer, onPick, onType, onFocus, onSubmit }: QProps) {
  const t = useTokens();
  const size = phone ? TYPE.control : 13;
  const input = [styles.input, { color: t.text, borderColor: t.line, backgroundColor: t.bg }, phone && styles.inputPhone, webStyle({ outlineStyle: "none" }) as TextStyle | undefined];
  const props = { value: d.own, onChangeText: onType, onFocus, placeholder: "Your own answer", placeholderTextColor: t.faint, editable: !locked, onSubmitEditing: onSubmit, accessibilityLabel: "Your own answer", style: input };
  return (
    <View {...tid("ask-question", { index })} style={styles.question}>
      {q.header ? <View style={[styles.chip, { backgroundColor: t.accentSoft }]}><Text {...tid("ask-header")} tone="accent" size={11} weight="600">{q.header}</Text></View> : null}
      <Text {...tid("ask-text")} size={phone ? TYPE.body : 13.5} weight="600" style={[styles.text, wrap]}>{q.question}</Text>
      {answer !== undefined ? <Text {...tid("ask-answer")} size={size} style={wrap}>{answer || "—"}</Text> : (
        <>
          {q.options.map((o, k) => {
            const on = d.picked.includes(o.label);
            return (
              <Pressable key={k} {...tid("ask-option", { on, n: k + 1 })} role={q.multiSelect ? "checkbox" : "radio"} accessibilityState={{ checked: on, disabled: locked }}
                accessibilityLabel={o.label} disabled={locked} onPress={() => onPick(o.label)}
                style={[styles.option, phone && styles.optionPhone, { borderColor: on ? t.accent : t.line }, webStyle({ cursor: "pointer" })]}>
                <View style={[styles.mark, q.multiSelect ? styles.box : styles.radio, { borderColor: on ? t.accent : t.muted, backgroundColor: on ? t.accent : "transparent" }]} />
                <View style={styles.optionText}>
                  <Text size={size} style={wrap}>{o.label}</Text>
                  {o.description ? <Text tone="muted" size={phone ? TYPE.secondary : 12} style={wrap}>{o.description}</Text> : null}
                </View>
              </Pressable>
            );
          })}
          {q.isSecret ? <SecretInput {...tid("ask-own")} {...props} autoCorrect={false} autoCapitalize="none" /> : <TextInput {...tid("ask-own")} {...props} />}
        </>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  card: { borderWidth: 1, borderRadius: 9, paddingVertical: 10, paddingHorizontal: 12, alignSelf: "stretch", minWidth: 0 },
  cardPhone: { borderRadius: 12, paddingVertical: 14, paddingHorizontal: 14 },
  folded: { minHeight: PHONE.target, justifyContent: "center", paddingVertical: 6, gap: 2 },
  hide: { alignSelf: "flex-end", minHeight: 24 },
  fold: { transform: [{ rotate: "-90deg" }], paddingHorizontal: 4 },
  sub: { marginBottom: 2 },
  question: { marginBottom: 12, gap: 6 },
  chip: { alignSelf: "flex-start", borderRadius: 6, paddingVertical: 2, paddingHorizontal: 8 },
  text: { marginBottom: 2 },
  option: { flexDirection: "row", alignItems: "flex-start", gap: 10, borderWidth: 1, borderRadius: 8, paddingVertical: 8, paddingHorizontal: 10 },
  optionPhone: { minHeight: PHONE.target, paddingVertical: 10 },
  optionText: { flex: 1, minWidth: 0, gap: 1 },
  mark: { width: 16, height: 16, borderWidth: 1.5, marginTop: 2 },
  radio: { borderRadius: 8 },
  box: { borderRadius: 4 },
  input: { borderWidth: 1, borderRadius: 8, paddingVertical: 7, paddingHorizontal: 10, fontSize: 13.5 },
  inputPhone: { minHeight: PHONE.target, fontSize: 17 },
  actions: { flexDirection: "row", justifyContent: "flex-end", columnGap: 8, marginTop: 2 },
  big: { minHeight: 48, flex: 1 },
  done: { marginTop: 2 },
  err: { paddingHorizontal: 4, paddingTop: 4 },
});
