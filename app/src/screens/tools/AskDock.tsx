// The question dock (questions goal 3.3, the phone only): while an ask waits and its card has scrolled out of view, its header and first question
// stand above the composer with Show, which scrolls the thread to the card. The ask is answered on the card, not here. Like PermDock, it shows
// the first waiting ask whose card is not in view, and leaves when the card is back in view or nothing waits.
import { Pressable, StyleSheet, View } from "react-native";

import { firstQuestion, pendingAsks } from "@aiwb/core/logic/asks.ts";
import { isLegacy, shownBranch, shownView, threadOf } from "@aiwb/core/state/store.ts";

import { useStore } from "../../state/useStore.ts";
import { AgentGlyph, DisclosureChevron } from "../../ui/icons.tsx";
import { PHONE, TYPE } from "../../ui/metrics.ts";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { tid } from "../../ui/tid.ts";
import { usePhone } from "../../ui/useLayout.ts";
import { useOffWhy, usePrefixEnd } from "../chat/hooks.ts";
import { threadScroller } from "../chat/threadscroll.ts";
import { useViewable } from "../chat/threadview.ts";

export function AskDock({ chat }: { chat: string }) {
  return usePhone() ? <Dock chat={chat} /> : null;
}

function Dock({ chat }: { chat: string }) {
  const t = useTokens();
  const c = useStore((s) => shownView(s, chat));
  const loaded = useStore((s) => threadOf(s, chat));
  const branch = useStore((s) => shownBranch(s, chat));
  const cut = useStore((s) => s.moves[chat]?.at);
  const end = usePrefixEnd(chat);
  const off = useOffWhy(chat);
  const viewable = useViewable(chat);
  const all = loaded?.items;
  const items = all && cut !== undefined ? all.slice(0, cut) : all;
  const waiting = items ? pendingAsks(items, end).filter((p) => !p.item.subagent) : [];
  if (!c || c.archived || isLegacy(c) || off || !viewable) return null;
  const at = waiting.findIndex((p) => !viewable.has(`${branch}:${p.index}`));
  if (at < 0) return null;
  const shown = waiting[at];
  const { header, question } = firstQuestion(shown.item);
  return (
    <View {...tid("ask-dock", { count: waiting.length, at: shown.index })} style={[styles.dock, { borderColor: t.warn, backgroundColor: t.warnSoft }]}>
      <View style={styles.head}>
        <AgentGlyph agent={c.agent ?? ""} size={14} />
        <Text size={15} weight="600" numberOfLines={1} style={styles.title}>{header || "Question"}</Text>
        {waiting.length >= 2 ? <Text tone="muted" size={TYPE.secondary}>{at + 1} of {waiting.length}</Text> : null}
        <Pressable {...tid("ask-dock-show")} role="button" accessibilityLabel="Show the question" onPress={() => { threadScroller(chat)?.toItem(shown.index, true); }} style={styles.show}>
          <Text tone="accent" size={TYPE.control}>Show</Text>
          <View style={styles.chevron}><DisclosureChevron color={t.accent} /></View>
        </Pressable>
      </View>
      {question ? <Text {...tid("ask-dock-question")} size={TYPE.control} numberOfLines={2} style={styles.question}>{question}</Text> : null}
    </View>
  );
}

const styles = StyleSheet.create({
  dock: { marginHorizontal: PHONE.margin, marginBottom: 8, borderWidth: 1, borderRadius: 12, paddingTop: 2, paddingBottom: 12, paddingHorizontal: 12 },
  head: { flexDirection: "row", alignItems: "center", gap: 8, minHeight: PHONE.target },
  title: { flexShrink: 1, minWidth: 0 },
  show: { marginLeft: "auto", flexDirection: "row", alignItems: "center", gap: 6, minHeight: PHONE.target, paddingLeft: 8 },
  chevron: { transform: [{ rotate: "90deg" }] },
  question: { marginTop: -2 },
});
