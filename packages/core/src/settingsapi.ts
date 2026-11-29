// The server's switches (model.Settings in internal/model, PATCH /api/settings): what its snapshot carries (`settings`) and what
// the call takes. Each server answers for its own switches; the Settings screen shows this computer's (state/settings.ts).
import { call } from "./api.ts";

/** A server's switches. removeWorkerClones: a Git worker's clone is removed once its chat is deleted and its branches are imported. */
export type ServerSettings = { removeWorkerClones: boolean; codexWorkerNetwork: CodexWorkerNetwork };

/** Whether a Codex subagent may be given network access when its orchestrator asks: never (the default) or any host. */
export type CodexWorkerNetwork = "never" | "any";

/** Every switch off: what a server means by a snapshot without them. */
export const DEFAULT_SETTINGS: ServerSettings = { removeWorkerClones: false, codexWorkerNetwork: "never" };

/** A server's switches as its snapshot gives them; one that is missing or not on is off. */
export function settingsOf(raw: unknown): ServerSettings {
  const r = raw && typeof raw === "object" ? raw as Record<string, unknown> : {};
  return { removeWorkerClones: r.removeWorkerClones === true, codexWorkerNetwork: r.codexWorkerNetwork === "any" ? "any" : "never" };
}

/** PATCH /api/settings: sets the switches the patch names. The answer is nothing; the caller keeps what it set. */
export const setSettings = (patch: Partial<ServerSettings>, server: string) => call<void>(server, "PATCH", "/api/settings", patch);
