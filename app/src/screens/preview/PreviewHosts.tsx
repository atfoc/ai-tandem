import { useEffect } from "react";
import { KeyboardAvoidingView, Platform, StyleSheet, View, useWindowDimensions } from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";

import { shownBranch } from "@aiwb/core/state/store.ts";

import { useStore } from "../../state/useStore.ts";
import { Button } from "../../ui/Button.tsx";
import { Modal } from "../../ui/modal";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import { useOverlayClose } from "../../ui/useOverlayClose";
import { PreviewPanel } from "./PreviewPanel.tsx";
import { usePreviewSummary } from "./usePreviewSummary.ts";
import { closePreview, openPreview, usePreviewSelection } from "./selection.ts";

export function dockWidth(width: number, phone: boolean): number {
  return phone || width < 1_200 ? 0 : Math.round(Math.min(560, Math.max(360, width * 0.33)));
}

function useScope() {
  const scope = usePreviewSelection();
  const current = useStore((state) => !!scope && state.sel.chat === scope.chat && shownBranch(state, scope.chat) === scope.branch);
  return current ? scope : null;
}

export function usePreviewDockWidth() {
  const { width } = useWindowDimensions();
  const phone = usePhone();
  const scope = useScope();
  return scope ? dockWidth(width, phone) : 0;
}

function keyOf(chat: string, branch: string, sid?: string) {
  return `${chat}:${branch}:${sid ?? ""}`;
}

export function PreviewButton({ chat, sid, branch }: { chat: string; sid?: string; branch?: string }) {
  const phone = usePhone();
  const { approvals, previews } = usePreviewSummary(chat);
  // A parent's button counts its subagents' approvals too; a subagent's button only its own.
  const mine = (x: { sid?: string }) => sid ? x.sid === sid : true;
  const pending = approvals.filter(mine).length;
  const live = previews.filter(mine).filter((p) => p.state === "ready" || p.state === "starting");
  const soon = live.find((p) => p.stopsIn && !p.pinned);
  const detail = pending ? `${pending} to approve` : soon ? `stops in ${Math.max(1, Math.ceil((soon.stopsIn ?? 0) / 60))} min` : "";
  const label = ["Preview", live.some((p) => p.pinned) ? "📌" : live.length ? "●" : "", pending ? `· ${pending}` : ""].filter(Boolean).join(" ");
  return <Button label={label} title={detail ? `Open Browser Preview · ${detail}` : "Open Browser Preview"} testID="open-browser-preview"
    size={phone ? "touch" : "sm"} tone={pending ? "primary" : "ghost"} onPress={() => openPreview(chat, sid, branch)} />;
}

export function PreviewDock({ width }: { width: number }) {
  const t = useTokens();
  const scope = useScope();
  useOverlayClose(!!scope && width > 0, closePreview);
  if (!scope || width === 0) return null;
  return <View style={[styles.dock, { width, borderLeftColor: t.line }]}>
    <PreviewPanel key={keyOf(scope.chat, scope.branch, scope.sid)} scope={scope} onClose={closePreview} />
  </View>;
}

export function PreviewOverlay() {
  const t = useTokens();
  const selected = usePreviewSelection();
  const scope = useScope();
  const { width } = useWindowDimensions();
  const phone = usePhone();
  const open = !!scope && !dockWidth(width, phone);
  const requestClose = useOverlayClose(open, closePreview);
  useEffect(() => { if (selected && !scope) closePreview(); }, [selected, scope]);
  if (!open || !scope) return null;
  return (
    <Modal visible animationType="none" onRequestClose={requestClose} statusBarTranslucent aria-label="Browser Preview">
      <SafeAreaView style={[styles.mobile, { backgroundColor: t.bg }]}>
        <KeyboardAvoidingView style={styles.mobile} behavior={Platform.OS === "ios" ? "padding" : undefined}>
          <PreviewPanel key={keyOf(scope.chat, scope.branch, scope.sid)} scope={scope} onClose={closePreview} />
        </KeyboardAvoidingView>
      </SafeAreaView>
    </Modal>
  );
}

const styles = StyleSheet.create({
  dock: { minHeight: 0, flexShrink: 0, borderLeftWidth: 1, zIndex: 46 },
  mobile: { flex: 1, minHeight: 0 },
});
