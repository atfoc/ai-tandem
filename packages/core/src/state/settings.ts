// The switches of each server (settingsapi.ts) in the state: what its snapshot says, what the Settings screen sets. Kept by entry id
// (LOCAL_SERVER for this computer). A server whose snapshot has not come has every switch off.
import { DEFAULT_SETTINGS, setSettings, settingsOf, type CodexWorkerNetwork, type ServerSettings } from "../settingsapi.ts";
import { LOCAL_SERVER } from "../types.ts";
import { getState, setState } from "./store.ts";

/** The switches a server's snapshot gives (its `settings`). */
export function applySettings(server: string, raw: unknown): void {
  setState({ settings: { ...getState().settings, [server]: settingsOf(raw) } });
}

/** The switches of a server as the state has them. */
export function settingsFor(server: string = LOCAL_SERVER): ServerSettings {
  return getState().settings[server] ?? DEFAULT_SETTINGS;
}

/** Sets whether a Git worker's clone is removed once its chat is deleted. The state shows the new value at once; a refusal from the
 *  server puts back what it was, and the refusal is thrown to the caller. */
export async function setRemoveWorkerClones(on: boolean, server: string = LOCAL_SERVER): Promise<void> {
  const before = settingsFor(server);
  setState({ settings: { ...getState().settings, [server]: { ...before, removeWorkerClones: on } } });
  try {
    await setSettings({ removeWorkerClones: on }, server);
  } catch (e) {
    setState({ settings: { ...getState().settings, [server]: before } });
    throw e;
  }
}

/** Sets whether Codex subagents may be given network access (workers started after it). Shown at once, put back when refused. */
export async function setCodexWorkerNetwork(v: CodexWorkerNetwork, server: string = LOCAL_SERVER): Promise<void> {
  const before = settingsFor(server);
  setState({ settings: { ...getState().settings, [server]: { ...before, codexWorkerNetwork: v } } });
  try {
    await setSettings({ codexWorkerNetwork: v }, server);
  } catch (e) {
    setState({ settings: { ...getState().settings, [server]: before } });
    throw e;
  }
}
