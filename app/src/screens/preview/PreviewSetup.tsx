import { useState, type ReactNode } from "react";
import { ScrollView, StyleSheet, Switch, View } from "react-native";

import { Button } from "../../ui/Button.tsx";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import type { BrowserPreview, DevicePreset, PreviewAction, PreviewConfig, PreviewDevice, PreviewInventory } from "./api.ts";
import { Field } from "./fields.tsx";

export type Device = DevicePreset | PreviewDevice;

type Props = {
  inventory?: PreviewInventory;
  preview?: BrowserPreview;
  device: Device;
  chooseDevice(value: Device): void;
  busy: boolean;
  act(action: PreviewAction): Promise<void>;
  extra?: ReactNode;
};

export function PreviewSetup({ inventory, preview, device, chooseDevice, busy, act, extra }: Props) {
  const t = useTokens();
  const size = usePhone() ? "touch" : "sm";
  const [url, setURL] = useState("");
  const [origin, setOrigin] = useState("");
  const [showCommand, setShowCommand] = useState(false);
  const [showCustom, setShowCustom] = useState(false);
  const [executable, setExecutable] = useState("");
  const [args, setArgs] = useState("");
  const [port, setPort] = useState("3000");
  const [cwd, setCwd] = useState("");
  const [width, setWidth] = useState("375");
  const [height, setHeight] = useState("812");
  const [dpr, setDpr] = useState("3");
  const [screenWidth, setScreenWidth] = useState("");
  const [screenHeight, setScreenHeight] = useState("");
  const [mobile, setMobile] = useState(true);
  const [touch, setTouch] = useState(true);
  const dimensions = [width, height, screenWidth || width, screenHeight || height].map(Number);
  const landscape = dimensions[2]! > dimensions[3]!;
  const resizeOK = dimensions.every((n, i) => Number.isInteger(n) && n >= (i % 2 === 0 ? 160 : 120) && n <= 3840) && Number(dpr) >= 1 && Number(dpr) <= 4;
  const commandOK = executable.trim() && Number.isInteger(Number(port)) && Number(port) >= 1 && Number(port) <= 65535;
  const run = (action: PreviewAction) => { void act(action); };
  const choose = (next: Device) => {
    chooseDevice(next);
    if (preview?.controller === "you") run({ action: "resize", previewId: preview.id, device: next });
  };
  const connect = () => {
    if (url.trim()) run({ action: "start", url: url.trim(), device });
  };
  const orient = (next: boolean) => {
    if (next === landscape) return;
    setWidth(height);
    setHeight(width);
    setScreenWidth(screenHeight);
    setScreenHeight(screenWidth);
  };
  return (
    <ScrollView keyboardShouldPersistTaps="handled" contentContainerStyle={styles.root}>
      <View style={styles.group}>
        <Text size={15} weight="600" accessibilityRole="header">Launch configurations</Text>
        {inventory?.configError && <Text size={13} tone="danger" selectable>{inventory.configError}</Text>}
        {inventory && !inventory.configs?.length && !inventory.configError && <Text size={13} tone="muted">No named configurations in this checkout.</Text>}
        {inventory?.configs?.map((config) => (
          <View key={config.name} style={[styles.config, { borderColor: t.line }]}>
            <View style={styles.configName}>
              <Text size={14} weight="600">{config.name}</Text>
              <Text size={13} tone="muted" mono numberOfLines={2}>{launchCommand(config) || config.url}</Text>
              {!!config.error && <Text size={13} tone="danger" selectable>{config.error}</Text>}
            </View>
            <Button label={config.attached ? "Connect" : "Start"} size={size} disabled={busy || !!config.error} onPress={() => run({ action: "start", name: config.name, device })} />
          </View>
        ))}
        <View style={styles.row}>
          <Field label="Running server URL" compact placeholder="Include the scheme and port" value={url} onChangeText={setURL}
            onSubmitEditing={connect} keyboardType="url" returnKeyType="go" />
          <Button label="Connect" size={size} disabled={busy || !url.trim()} onPress={connect} />
        </View>
        <Button label={showCommand ? "Hide custom command" : "Use custom command"} size={size} tone="ghost" onPress={() => setShowCommand(!showCommand)} />
        {showCommand && <View style={styles.group}>
          <Field label="Executable" placeholder="npm" value={executable} onChangeText={setExecutable} />
          <Field label="Arguments, one per line" placeholder={"run\ndev"} multiline value={args} onChangeText={setArgs} />
          <Field label="Directory within this workspace" placeholder="apps/web" value={cwd} onChangeText={setCwd} />
          <Field label="Port" value={port} onChangeText={setPort} keyboardType="number-pad" />
          <Button label="Start command" size={size} disabled={busy || !commandOK} onPress={() => run({ action: "start", executable: executable.trim(),
            args: args.split("\n").filter((arg) => arg.length), cwd: cwd.trim() || undefined, port: Number(port), device })} />
        </View>}
      </View>
      <View style={[styles.group, styles.section, { borderColor: t.line }]}>
        <Text size={15} weight="600" accessibilityRole="header">Device</Text>
        {preview?.browser?.device && <Text size={13} tone="muted">
          {preview.controller === "you" ? "Changing emulation may reset the page and sign-in." : "Take control in Browser to change a running preview’s device."}
        </Text>}
        <View style={styles.controls}>
          {(["desktop", "tablet", "phone"] as const).map((preset) => (
            <Button key={preset} label={preset === "phone" ? "Phone · 375 × 812" : preset === "tablet" ? "Tablet" : "Desktop"}
              size={size} tone={device === preset ? "primary" : "default"} disabled={busy} onPress={() => choose(preset)} />
          ))}
          <Button label="Custom" size={size} on={showCustom} onPress={() => setShowCustom(!showCustom)} />
        </View>
        {showCustom && <View style={styles.group}>
          <View style={styles.columns}>
            <Field label="Viewport width" value={width} onChangeText={setWidth} keyboardType="number-pad" />
            <Field label="Viewport height" value={height} onChangeText={setHeight} keyboardType="number-pad" />
            <Field label="DPR" value={dpr} onChangeText={setDpr} keyboardType="decimal-pad" />
          </View>
          <View style={styles.columns}>
            <Field label="Screen width" value={screenWidth} onChangeText={setScreenWidth} placeholder={width} keyboardType="number-pad" />
            <Field label="Screen height" value={screenHeight} onChangeText={setScreenHeight} placeholder={height} keyboardType="number-pad" />
          </View>
          <View style={styles.controls}>
            <DeviceSwitch label="Touch" value={touch} onChange={setTouch} />
            <DeviceSwitch label="Mobile" value={mobile} onChange={setMobile} />
            {mobile && <DeviceSwitch label="Landscape" value={landscape} onChange={orient} />}
          </View>
          <Button label="Apply device" size={size} disabled={busy || !resizeOK} onPress={() => choose({ width: Number(width), height: Number(height), dpr: Number(dpr),
            touch, mobile, orientation: !mobile || landscape ? "landscape" : "portrait", screenWidth: Number(screenWidth || width), screenHeight: Number(screenHeight || height) })} />
        </View>}
      </View>
      {preview?.id && <View style={[styles.group, styles.section, { borderColor: t.line }]}>
        <Text size={15} weight="600" accessibilityRole="header">Additional origin</Text>
        <View style={styles.row}>
          <Field label="Origin to allow" compact placeholder="https://accounts.example.test" value={origin} onChangeText={setOrigin} keyboardType="url" returnKeyType="go" />
          <Button label="Allow origin" size={size} disabled={busy || !origin.trim()} onPress={() => run({ action: "grant_origin", previewId: preview.id, url: origin.trim() })} />
        </View>
      </View>}
      {extra}
    </ScrollView>
  );
}

export function launchCommand(config: PreviewConfig) {
  return [config.executable, ...(config.args ?? [])].filter(Boolean).map((value) => /\s/.test(value!) ? JSON.stringify(value) : value).join(" ");
}

function DeviceSwitch({ label, value, onChange }: { label: string; value: boolean; onChange(next: boolean): void }) {
  return <View style={styles.row}><Text size={13}>{label}</Text><Switch accessibilityLabel={label} value={value} onValueChange={onChange} /></View>;
}

const styles = StyleSheet.create({
  root: { padding: 12, gap: 14 },
  group: { gap: 8 },
  config: { borderWidth: 1, borderRadius: 8, padding: 8, flexDirection: "row", alignItems: "center", gap: 8 },
  configName: { flex: 1, minWidth: 0, gap: 2 },
  row: { flexDirection: "row", alignItems: "center", gap: 6 },
  columns: { flexDirection: "row", flexWrap: "wrap", gap: 8 },
  controls: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", gap: 6 },
  section: { paddingTop: 12, borderTopWidth: 1 },
});
