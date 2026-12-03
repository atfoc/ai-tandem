import { useState } from "react";
import { StyleSheet, View } from "react-native";

import { Text } from "../../ui/Text.tsx";
import { previewAPI } from "./api.ts";
import { PreviewApprovalCard, type AnswerMode } from "./PreviewApprovalCard.tsx";
import { errorText } from "./session.ts";
import { usePreviewSummary } from "./usePreviewSummary.ts";
import { shownBranch, getState } from "@aiwb/core/state/store.ts";

/** Pending Browser Preview approvals, in the thread above the composer: answered here without opening Preview. */
export function PreviewApprovals({ chat }: { chat: string }) {
  const { approvals } = usePreviewSummary(chat);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  if (!approvals.length) return null;
  const answer = async (id: string, branch: string | undefined, mode: AnswerMode) => {
    setBusy(id);
    setError("");
    try {
      // No sid: the chat's own scope may answer its subagents' approvals, because only a person can.
      await previewAPI.action({ chat, branch: branch || shownBranch(getState(), chat) },
        mode === "deny" ? { action: "deny", approvalId: id } : { action: "approve", approvalId: id, mode });
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
    }
  };
  return (
    <View testID="preview-approvals" style={styles.root}>
      {approvals.map((a) => <PreviewApprovalCard key={a.id} approval={a} who={a.sid ? "subagent" : undefined} disabled={busy === a.id}
        onAnswer={(mode) => void answer(a.id, a.branch, mode)} />)}
      {!!error && <Text size={13} tone="danger" accessibilityRole="alert" selectable>{error}</Text>}
    </View>
  );
}

const styles = StyleSheet.create({ root: { gap: 6, paddingHorizontal: 12, paddingBottom: 6 } });
