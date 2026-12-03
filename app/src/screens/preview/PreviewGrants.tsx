import { useCallback, useEffect, useState } from "react";
import { StyleSheet, View } from "react-native";

import { Button } from "../../ui/Button.tsx";
import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";
import { previewAPI, type PreviewGrant, type PreviewScope } from "./api.ts";
import { errorText } from "./session.ts";

/** The project's remembered approvals, each with Revoke. */
export function PreviewGrants({ scope }: { scope: PreviewScope }) {
  const t = useTokens();
  const size = usePhone() ? "touch" : "sm";
  const [grants, setGrants] = useState<PreviewGrant[]>([]);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      const reply = await previewAPI.action(scope, { action: "grants" }) as { grants?: PreviewGrant[] } | undefined;
      setGrants(reply?.grants ?? []);
      setError("");
    } catch (e) { setError(errorText(e)); }
  }, [scope]);
  useEffect(() => { void load(); }, [load]);
  const revoke = async (g: PreviewGrant) => {
    try { await previewAPI.action(scope, { action: "revoke", grantKind: g.kind, key: g.key }); await load(); } catch (e) { setError(errorText(e)); }
  };
  return (
    <View style={[styles.group, styles.section, { borderColor: t.line }]}>
      <Text size={15} weight="600" accessibilityRole="header">Remembered approvals</Text>
      <Text size={13} tone="muted">Allowed for this project until the launch command changes. launch.json entries and running loopback servers start without asking.</Text>
      {!!error && <Text size={13} tone="danger" selectable>{error}</Text>}
      {!grants.length && !error && <Text size={13} tone="muted">Nothing remembered yet.</Text>}
      {grants.map((g) => (
        <View key={`${g.kind}:${g.key}`} style={styles.row}>
          <View style={styles.name}>
            <Text size={13} weight="600">{g.kind === "launch" ? "Launch" : g.kind === "attach" ? "Attach" : "Origin"}</Text>
            <Text size={13} mono numberOfLines={1}>{g.key.replace("://loopback", "://localhost")}</Text>
          </View>
          <Button label="Revoke" size={size} onPress={() => void revoke(g)} />
        </View>
      ))}
    </View>
  );
}

const styles = StyleSheet.create({
  group: { gap: 8 },
  section: { paddingTop: 12, borderTopWidth: 1 },
  row: { flexDirection: "row", alignItems: "center", gap: 6 },
  name: { flex: 1, minWidth: 0 },
});
