import { StyleSheet, TextInput, View, type TextInputProps } from "react-native";

import { Text } from "../../ui/Text.tsx";
import { useTokens } from "../../ui/theme.tsx";
import { usePhone } from "../../ui/useLayout.ts";

export function Field({ label, compact, style, ...props }: TextInputProps & { label: string; compact?: boolean }) {
  const t = useTokens();
  const phone = usePhone();
  return (
    <View style={[styles.box, compact && styles.compact]}>
      {!compact && <Text size={13} tone="muted">{label}</Text>}
      <TextInput accessibilityLabel={label} autoCapitalize="none" autoCorrect={false} placeholderTextColor={t.faint} {...props}
        style={[styles.field, phone && styles.touch, props.multiline && styles.multiline, { color: t.text, backgroundColor: t.bg, borderColor: t.line2 }, style]} />
    </View>
  );
}

const styles = StyleSheet.create({
  box: { gap: 4, minWidth: 0 },
  compact: { flex: 1 },
  field: { minHeight: 30, borderWidth: 1, borderRadius: 6, paddingHorizontal: 8, paddingVertical: 4, fontSize: 13 },
  touch: { minHeight: 44, fontSize: 16 },
  multiline: { minHeight: 62, textAlignVertical: "top" },
});
