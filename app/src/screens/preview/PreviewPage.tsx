import { useEffect, useState } from "react";
import { ScrollView, StyleSheet, View, type LayoutChangeEvent } from "react-native";

import { Button } from "../../ui/Button.tsx";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import { fitInside } from "../images/shown.ts";
import type { BrowserPreview, PreviewAction, PreviewScope, Size } from "./api.ts";
import { Field } from "./fields.tsx";
import { frameURI, type BrowserInput } from "./interaction.ts";
import { PreviewSurface } from "./PreviewSurface";
import { usePreviewFrame, usePreviewInput } from "./session.ts";

export function PreviewPage({ scope, preview, busy, enabled, act, onError }: {
  scope: PreviewScope;
  preview: BrowserPreview;
  busy: boolean;
  enabled: boolean;
  act(action: PreviewAction): Promise<void>;
  onError(error: string): void;
}) {
  const t = useTokens();
  const size = usePhone() ? "touch" : "sm";
  const canView = preview.state === "ready" || preview.state === "attached";
  const screenshotOnly = preview.browser?.mode === "screenshot-only";
  const { frame, error } = usePreviewFrame(scope, preview.id, enabled && canView && !screenshotOnly, preview.browser);
  const browser = frame?.browser ?? (frame?.viewport ? frame : preview.browser);
  const controlling = enabled && canView && preview.controller === "you";
  const interactive = controlling && !screenshotOnly;
  const enqueue = usePreviewInput(scope, interactive ? preview.id : undefined, onError);
  const send = (input: BrowserInput) => enqueue({ ...input, tab: browser?.tab });
  const [area, setArea] = useState<Size>({ width: 0, height: 0 });
  const [address, setAddress] = useState("");
  const [writing, setWriting] = useState(false);
  const [text, setText] = useState("");
  const navigationError = browser?.navigationError ?? preview.browser?.navigationError;
  const url = navigationError && browser?.url === "about:blank" ? preview.url ?? "" : browser?.url || preview.url || "";
  useEffect(() => setAddress(url), [url]);
  useEffect(() => { if (!interactive) setWriting(false); }, [interactive]);
  const viewport = browser?.viewport;
  const shown = viewport && fitInside(viewport, area);
  const src = frame && frameURI(frame.mimeType, frame.data);
  const onLayout = ({ nativeEvent: { layout } }: LayoutChangeEvent) => {
    setArea({ width: layout.width, height: layout.height });
  };
  const run = (action: string, args?: Record<string, unknown>) => void act({ action, previewId: preview.id, ...args });
  const go = () => {
    if (controlling && !busy && address.trim()) run("navigate", { url: address.trim() });
  };
  const insert = () => {
    if (!text || !interactive) return;
    send({ action: "insert_text", text });
    setText("");
  };
  const off = !interactive || busy;

  return (
    <View style={styles.root}>
      <View style={styles.toolbar}>
        <View style={styles.row}>
          <Button label="‹" title="Go back" size={size} disabled={off} onPress={() => run("back")} />
          <Button label="›" title="Go forward" size={size} disabled={off} onPress={() => run("forward")} />
          <Button label="↻" title="Reload page" size={size} disabled={off} onPress={() => run("reload")} />
          <Field label="Preview address" compact placeholder="Page address" value={address} onChangeText={setAddress}
            editable={controlling && !busy} onSubmitEditing={go} keyboardType="url" returnKeyType="go" />
          <Button label="Go" size={size} disabled={!controlling || busy || !address.trim()} onPress={go} />
        </View>
        {canView && !screenshotOnly && <View style={styles.row}>
          <ScrollView horizontal keyboardShouldPersistTaps="handled" style={styles.tabs} contentContainerStyle={styles.row}>
            {browser?.tabs?.map((tab) => (
              <Button key={tab.id} label={tab.title || tab.url || "New tab"} size={size} tone={tab.id === browser.tab ? "primary" : "ghost"}
                disabled={off} style={styles.tab} onPress={() => run("select_tab", { tab: tab.id })} />
            ))}
          </ScrollView>
          <Button label="+" title="Open tab" size={size} disabled={off} onPress={() => run("new_tab")} />
          <Button label="×" title="Close current tab" size={size} disabled={off || !browser?.tab} onPress={() => run("close_tab", { tab: browser?.tab })} />
        </View>}
        {navigationError && <Text size={13} tone="danger" accessibilityRole="alert" selectable>{navigationError.message}</Text>}
      </View>

      <View testID="preview-frame" style={[styles.frame, { backgroundColor: t.panel, borderColor: t.line }]} onLayout={onLayout}>
        {src && viewport && shown && shown.width > 0 && shown.height > 0
          ? <PreviewSurface src={src} title={browser?.title || "Preview page"} displayed={shown} viewport={viewport} touch={!!browser?.device?.touch} interactive={interactive} send={send} />
          : <Text size={14} tone={error ? "danger" : "muted"} accessibilityLiveRegion="polite" style={styles.frameMessage}>
              {error || preview.error || (screenshotOnly ? browser?.reason || "This preview can only take a screenshot." : canView ? "Waiting for the browser…" : `Preview ${preview.state.replaceAll("_", " ")}`)}
            </Text>}
      </View>

      <View style={styles.toolbar}>
        {viewport && <Text size={13} tone="muted" numberOfLines={1}>
          {viewport.width} × {viewport.height}{browser?.device?.dpr ? ` · ${browser.device.dpr}×` : ""}{browser?.device?.touch ? " · Touch" : ""}
          {browser?.engine ? ` · ${browser.engine}${browser.version ? ` ${browser.version}` : ""}` : ""}
        </Text>}
        <View style={styles.actions}>
          <Button label={preview.controller === "you" ? "Release control" : preview.controller === "other" ? "Client in control" : "Take control"}
            size={size} tone={controlling ? "primary" : "default"} disabled={!enabled || !canView || busy || preview.controller === "other"}
            onPress={() => run(preview.controller === "you" ? "release" : "take")} />
          <Button label="Screenshot" title="Capture viewport screenshot" size={size} disabled={!enabled || !canView || busy} onPress={() => run("screenshot")} />
          <Button label="Type" title="Type text in the preview" size={size} on={writing} disabled={!interactive} onPress={() => setWriting(!writing)} />
          <Button label={preview.attached ? "Disconnect" : "Stop"} size={size} disabled={!enabled || busy || preview.state === "stopped"} onPress={() => run("stop")} />
          {!preview.attached && <Button label="Restart" size={size} disabled={!enabled || busy} onPress={() => run("restart")} />}
        </View>
        {writing && <>
          <View style={styles.row}>
            <Field label="Text for the preview" compact placeholder="Text for the preview" autoFocus value={text} onChangeText={setText} onSubmitEditing={insert} />
            <Button label="Type text" size={size} disabled={!text} onPress={insert} />
          </View>
          <View style={styles.actions}>
            {["Backspace", "Enter", "Tab"].map((key) => <Button key={key} label={key} size={size} onPress={() => send({ action: "key", key })} />)}
          </View>
        </>}
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, minHeight: 0, gap: 6, paddingHorizontal: 10, paddingTop: 8, paddingBottom: 10 },
  toolbar: { gap: 5 },
  row: { flexDirection: "row", alignItems: "center", gap: 4 },
  tabs: { flex: 1, minWidth: 0 },
  tab: { maxWidth: 185 },
  frame: { flex: 1, minHeight: 70, borderRadius: 8, borderWidth: 1, overflow: "hidden", justifyContent: "center", alignItems: "center" },
  frameMessage: { padding: 10, textAlign: "center" },
  actions: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", gap: 4 },
});
