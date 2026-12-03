import { useEffect, useRef, useState } from "react";
import { ActivityIndicator, ScrollView, StyleSheet, View } from "react-native";

import type { ChatImage } from "@aiwb/core/types.ts";

import { Button } from "../../ui/Button.tsx";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import { previewAPI, type BrowserPreview, type PreviewAction, type PreviewReply, type PreviewScope, type PreviewTool } from "./api.ts";
import { PreviewApprovalCard } from "./PreviewApprovalCard.tsx";
import { PreviewGrants } from "./PreviewGrants.tsx";
import { PreviewPage } from "./PreviewPage.tsx";
import { PreviewScreenshot } from "./PreviewScreenshot.tsx";
import { PreviewSetup, type Device } from "./PreviewSetup.tsx";
import { errorText, usePreviewInventory } from "./session.ts";

type Page = "browser" | "setup" | "logs" | "tools";
type LogKey = "logs" | "console" | "errors";
const LOGS: Array<{ action: LogKey; label: string }> = [
  { action: "logs", label: "Server output" }, { action: "console", label: "Browser console" }, { action: "errors", label: "Browser errors" },
];

export function PreviewPanel({ scope, onClose }: { scope: PreviewScope; onClose(): void }) {
  const t = useTokens();
  const phone = usePhone();
  const size = phone ? "touch" : "sm";
  const { inventory, error: loadError, refresh, foreground } = usePreviewInventory(scope);
  const [page, setPage] = useState<Page>("browser");
  const [selected, setSelected] = useState("");
  const [device, setDevice] = useState<Device>(phone ? "phone" : "desktop");
  const [busy, setBusy] = useState(false);
  const [operationError, setOperationError] = useState("");
  const [capture, setCapture] = useState<ChatImage>();
  const [logs, setLogs] = useState<{ previewId?: string; action: LogKey; text: string }>();
  const task = useRef<AbortController | null>(null);
  const held = useRef(new Set<string>());
  const seen = useRef<BrowserPreview[]>([]);
  seen.current = inventory?.previews ?? [];
  const previews = inventory?.previews ?? [];
  const preview = previews.find((p) => p.id === selected) ?? previews.find((p) => p.state === "ready" || p.state === "attached") ?? previews[0];
  const visible = !preview && page === "browser" ? "setup" : page;
  const approvals = inventory?.approvals ?? [];
  const locked = busy || !!loadError || !inventory;

  const release = useRef(() => {});
  release.current = () => {
    const ids = new Set([...held.current, ...seen.current.filter((p) => p.controller === "you").map((p) => p.id)]);
    held.current.clear();
    for (const previewId of ids) void previewAPI.action(scope, { action: "release", previewId }).catch(() => {});
  };
  useEffect(() => () => { task.current?.abort(); release.current(); }, []);
  useEffect(() => { if (!foreground) release.current(); }, [foreground]);

  const act = async (action: PreviewAction) => {
    if (task.current || loadError) return;
    const controller = new AbortController();
    task.current = controller;
    setBusy(true);
    setOperationError("");
    try {
      const result = await previewAPI.action(scope, action, controller.signal);
      if (controller.signal.aborted) return;
      if (result?.id && (action.action === "start" || action.action === "restart" || action.action === "approve")) {
        setSelected(result.id);
        setPage("browser");
      }
      if (action.action === "take" && action.previewId) held.current.add(action.previewId);
      if ((action.action === "release" || action.action === "stop") && action.previewId) held.current.delete(action.previewId);
      if (result?.image) setCapture(result.image);
      const log = LOGS.find((entry) => entry.action === action.action);
      if (log) setLogs({ previewId: action.previewId, action: log.action, text: formatLog(result) });
    } catch (error) {
      if (!controller.signal.aborted) setOperationError(errorText(error));
    } finally {
      if (!controller.signal.aborted) { task.current = null; setBusy(false); refresh(); }
    }
  };
  const changePage = (next: Page) => {
    setPage(next);
    if (next === "logs" && preview?.id && logs?.previewId !== preview.id) void act({ action: "logs", previewId: preview.id });
  };

  return (
    <View testID="preview-panel" style={[styles.root, { backgroundColor: t.bg }]} accessibilityLabel="Browser Preview">
      <View style={[styles.header, { borderColor: t.line }]}>
        <View style={styles.heading}>
          <Text size={17} weight="600" accessibilityRole="header">Browser Preview</Text>
          {preview?.name && <Text size={13} tone="muted" numberOfLines={1}>{preview.name}{preview.state ? ` · ${preview.state.replaceAll("_", " ")}` : ""}</Text>}
        </View>
        {busy && <ActivityIndicator size="small" color={t.muted} />}
        {preview && (preview.state === "ready" || preview.state === "starting") && <Button label={preview.pinned ? "📌 Keep running" : "Keep running"} size={size}
          tone="ghost" on={preview.pinned} title="Keep this preview running instead of stopping it when idle" disabled={locked}
          onPress={() => void act({ action: preview.pinned ? "unkeep" : "keep", previewId: preview.id })} />}
        {!!preview?.stopsIn && !preview.pinned && <Text size={12} tone="muted">Stops in {Math.max(1, Math.ceil(preview.stopsIn / 60))} min</Text>}
        <Button label="×" title="Close Browser Preview" testID="preview-close" size={size} tone="ghost" onPress={onClose} />
      </View>
      <View style={[styles.toolbar, { borderColor: t.line }]}>
        <Button label="Browser" size={size} tone="ghost" on={visible === "browser"} disabled={!preview} onPress={() => changePage("browser")} />
        <Button label="Setup" size={size} tone="ghost" on={visible === "setup"} onPress={() => changePage("setup")} />
        <Button label="Logs" size={size} tone="ghost" on={visible === "logs"} disabled={!preview} onPress={() => changePage("logs")} />
        <Button label="Tools" size={size} tone="ghost" on={visible === "tools"} onPress={() => changePage("tools")} />
      </View>
      {previews.length > 1 && <ScrollView horizontal style={styles.choices} contentContainerStyle={styles.toolbar} showsHorizontalScrollIndicator={false}>
        {previews.map((p) => <Button key={p.id} label={p.name || p.url || "Preview"} size={size} tone={p.id === preview?.id ? "primary" : "ghost"}
          style={styles.choice} onPress={() => setSelected(p.id)} />)}
      </ScrollView>}
      {loadError ? <View style={styles.message}>
        <Text size={13} tone="danger" accessibilityRole="alert">{loadError}</Text>
        <Button label="Retry" size={size} onPress={refresh} />
      </View> : !inventory ? <View style={styles.message}><Text size={13} tone="muted" accessibilityLiveRegion="polite">Checking preview tools…</Text></View> : null}
      {operationError && <View style={styles.message}><Text size={13} tone="danger" accessibilityRole="alert" selectable>{operationError}</Text></View>}
      {approvals.map((pending) => <View key={pending.id} style={styles.approval}>
        <PreviewApprovalCard approval={pending} disabled={locked}
          who={pending.sid && pending.sid !== scope.sid ? "subagent" : undefined}
          onAnswer={(mode) => void act(mode === "deny" ? { action: "deny", approvalId: pending.id } : { action: "approve", approvalId: pending.id, mode })} />
      </View>)}

      {visible === "browser" && preview && <PreviewPage key={preview.id} scope={scope} preview={preview} busy={locked} enabled={foreground && !loadError}
        act={act} onError={(error) => { setOperationError(error); refresh(); }} />}
      {visible === "setup" && <PreviewSetup inventory={inventory} preview={preview} device={device} chooseDevice={setDevice} busy={locked} act={act}
        extra={<PreviewGrants scope={scope} />} />}
      {visible === "logs" && <ScrollView contentContainerStyle={styles.scroll}>
        <View style={styles.actions}>
          {LOGS.map(({ action, label }) => <Button key={action} label={label} size={size} on={logs?.action === action}
            disabled={locked || !preview} tone="ghost" onPress={() => void act({ action, previewId: preview?.id })} />)}
        </View>
        {logs?.previewId === preview?.id && <Text size={13} mono selectable>{logs?.text}</Text>}
      </ScrollView>}
      {visible === "tools" && <ScrollView contentContainerStyle={styles.scroll}>
        <View style={[styles.tool, { borderColor: t.line }]}>
          <ToolStatus name="Chromium" state={inventory?.runtime?.state ?? "unknown"} reason={inventory?.runtime?.reason} recovery={inventory?.runtime?.recovery} />
          <Button label={inventory?.runtime?.state === "installing" ? "Installing Chromium…" : "Install managed Chromium"} size={size}
            disabled={locked || inventory?.runtime?.state === "installing"} onPress={() => void act({ action: "install_browser" })} />
        </View>
        {inventory?.tools?.map((tool) => <View key={tool.name} style={[styles.tool, { borderColor: t.line }]}><ToolStatus {...tool} /></View>)}
      </ScrollView>}
      {capture && <View style={[styles.capture, { borderColor: t.line }]}>
        <PreviewScreenshot key={capture.id} chat={scope.chat} image={capture} />
        <Button label="×" title="Dismiss captured screenshot" size={size} tone="ghost" onPress={() => setCapture(undefined)} />
      </View>}
    </View>
  );
}

function ToolStatus({ name, state, reason, recovery }: PreviewTool) {
  return <View style={styles.heading}>
    <Text size={14} weight="600">{name}</Text>
    <Text size={13} tone="muted">{state.replaceAll("_", " ")}</Text>
    {!!reason && <Text size={13} selectable>{reason}</Text>}
    {!!recovery && <Text size={13} tone="muted" selectable>{recovery}</Text>}
  </View>;
}

function formatLog(reply: PreviewReply | undefined): string {
  if (reply?.logs) return reply.logs;
  if (!reply?.entries?.length) return "No messages.";
  return reply.entries.map((entry) => {
    const time = Number.isFinite(entry.time) ? new Date(entry.time).toLocaleTimeString() : "";
    return [time, entry.level || entry.kind, entry.status, entry.message, entry.url].filter(Boolean).join(" · ");
  }).join("\n");
}

const styles = StyleSheet.create({
  root: { flex: 1, minWidth: 0, minHeight: 0 },
  header: { flexDirection: "row", alignItems: "center", gap: 8, borderBottomWidth: 1, paddingHorizontal: 12, minHeight: 48 },
  heading: { flex: 1, minWidth: 0, gap: 2 },
  toolbar: { flexDirection: "row", alignItems: "center", gap: 2, paddingHorizontal: 8, paddingVertical: 4, borderBottomWidth: 1 },
  choices: { flexGrow: 0, flexShrink: 0 },
  choice: { maxWidth: 190 },
  scroll: { padding: 12, gap: 12 },
  message: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", paddingHorizontal: 12, paddingVertical: 6, gap: 8 },
  approval: { marginHorizontal: 10, marginTop: 8 },
  actions: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 5 },
  tool: { borderBottomWidth: 1, paddingBottom: 8, alignItems: "flex-start", gap: 6 },
  capture: { flexDirection: "row", alignItems: "center", borderTopWidth: 1, paddingHorizontal: 8, justifyContent: "space-between" },
});
