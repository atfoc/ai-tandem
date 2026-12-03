import { useState } from "react";
import { StyleSheet, View } from "react-native";

import { Button } from "../../ui/Button.tsx";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import type { PreviewApproval } from "./api.ts";
import { launchCommand } from "./PreviewSetup.tsx";

export type AnswerMode = "once" | "always" | "deny";

/** One pending Browser Preview approval: what is asked, and Allow once / Always for this project / Deny. */
export function PreviewApprovalCard({ approval, who, disabled, onAnswer }: {
  approval: PreviewApproval; who?: string; disabled?: boolean; onAnswer(mode: AnswerMode): void;
}) {
  const t = useTokens();
  const phone = usePhone();
  const size = phone ? "touch" : "sm";
  const [more, setMore] = useState(false);
  const origin = approval.kind === "origin" || !!approval.origin;
  const launch = approval.launch;
  const attach = !origin && !!launch?.attached;
  const title = origin ? "Allow this origin?" : attach ? "Allow attaching to this server?" : "Allow this preview launch?";
  // An ad hoc command can only be allowed once; on a phone the wider grant sits behind a disclosure.
  const canAlways = !approval.adHoc;
  return (
    <View testID="preview-approval" style={[styles.card, { borderColor: t.line, backgroundColor: t.panel }]} accessibilityLabel="Browser Preview approval">
      <Text size={14} weight="600">{title}{who ? ` · ${who}` : ""}</Text>
      {!!approval.description && <Text size={13} selectable>{approval.description}</Text>}
      {!!approval.origin && <Text size={13} selectable mono>{approval.origin}</Text>}
      {origin && !!approval.url && approval.url !== approval.origin && <Text size={13} selectable mono>Wants to open {approval.url}</Text>}
      {launch && !launch.attached && <Text size={13} selectable mono>{launchCommand(launch)}{"\n"}{launch.cwd}</Text>}
      {launch?.attached && !!launch.url && <Text size={13} selectable mono>{launch.url}{approval.loopback ? " · loopback" : ""}</Text>}
      {!!launch?.envKeys?.length && <Text size={13} selectable>Environment variables · {launch.envKeys.join(", ")}</Text>}
      {!!approval.changed?.length && <Text size={13} tone="danger">Changed since you allowed it: {approval.changed.join(", ")}</Text>}
      {approval.adHoc && <Text size={13} tone="muted">This command is not in .claude/launch.json, so it can only be allowed once.</Text>}
      <View style={styles.actions}>
        <Button label="Allow once" size={size} tone="primary" disabled={disabled} onPress={() => onAnswer("once")} />
        {canAlways && (phone && !more
          ? <Button label="More" size={size} tone="ghost" disabled={disabled} onPress={() => setMore(true)} />
          : <Button label="Always for this project" size={size} disabled={disabled} onPress={() => onAnswer("always")} />)}
        <Button label="Deny" size={size} disabled={disabled} onPress={() => onAnswer("deny")} />
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  card: { borderWidth: 1, borderRadius: 8, padding: 8, gap: 5 },
  actions: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 5 },
});
