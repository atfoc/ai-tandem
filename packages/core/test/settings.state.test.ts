// The server's switches in the state (src/settingsapi.ts, src/state/settings.ts), over the fake transport: what a snapshot gives
// (one that lacks a switch means it is off), the call that sets one (its body, the value shown at once), and a refusal that puts
// back what the server had.
import { test, beforeEach } from "node:test";
import assert from "node:assert/strict";
import { installFake, ok, refuse } from "./fixtures/faketransport.ts";
import { setBoardSide } from "../src/state/ports.ts";
import { connect } from "../src/state/conn.ts";
import { getState, setState } from "../src/state/store.ts";
import { DEFAULT_SETTINGS, settingsOf } from "../src/settingsapi.ts";
import { applySettings, setCodexWorkerNetwork, setRemoveWorkerClones, settingsFor } from "../src/state/settings.ts";
import { LOCAL_SERVER } from "../src/types.ts";

setBoardSide({ runTool: async () => ({}) as any, flushAll: async () => {}, boardLost() {}, granted() {}, handOver: async () => {}, streamOpened() {}, afterSnapshot() {}, sectionBack() {},
  forgetBoard() {}, boardUnsaved: () => false } as any);

const fake = installFake();
let answer: ReturnType<typeof ok> | undefined;
fake.handler = () => answer;
connect();

beforeEach(() => {
  fake.reset();
  answer = ok();
  setState({ settings: {} });
});

test("a snapshot without the switch, or with it not on, has it off", () => {
  assert.deepEqual(settingsOf(undefined), DEFAULT_SETTINGS);
  assert.deepEqual(settingsOf({}), DEFAULT_SETTINGS);
  assert.deepEqual(settingsOf({ removeWorkerClones: "yes" }), DEFAULT_SETTINGS);
  assert.deepEqual(settingsOf({ removeWorkerClones: true }), { removeWorkerClones: true, codexWorkerNetwork: "never" });
  assert.equal(settingsOf({ codexWorkerNetwork: "any" }).codexWorkerNetwork, "any");
  assert.equal(settingsOf({ codexWorkerNetwork: "everything" }).codexWorkerNetwork, "never");
});

test("setting the Codex worker network patches the server and is put back when refused", async () => {
  await setCodexWorkerNetwork("any");
  assert.equal(settingsFor(LOCAL_SERVER).codexWorkerNetwork, "any");
  assert.deepEqual(fake.calls.at(-1)?.body, { codexWorkerNetwork: "any" });
  answer = refuse(500, { error: "no" });
  await assert.rejects(setCodexWorkerNetwork("never"));
  assert.equal(settingsFor(LOCAL_SERVER).codexWorkerNetwork, "any");
});

test("a server's switches are kept by its entry id, and every switch is off until its snapshot says", () => {
  assert.deepEqual(settingsFor(LOCAL_SERVER), DEFAULT_SETTINGS);
  applySettings(LOCAL_SERVER, { removeWorkerClones: true });
  applySettings("remote-1", {});
  assert.equal(settingsFor(LOCAL_SERVER).removeWorkerClones, true);
  assert.equal(settingsFor("remote-1").removeWorkerClones, false);
});

test("setting the switch sends PATCH /api/settings with the value, and shows it at once", async () => {
  applySettings(LOCAL_SERVER, {});
  await setRemoveWorkerClones(true);
  assert.deepEqual(fake.calls.map((c) => [c.server, c.method, c.path, c.body]), [[LOCAL_SERVER, "PATCH", "/api/settings", { removeWorkerClones: true }]]);
  assert.equal(settingsFor(LOCAL_SERVER).removeWorkerClones, true);
});

test("a refused change puts back what the server had and tells the caller", async () => {
  applySettings(LOCAL_SERVER, { removeWorkerClones: false });
  answer = refuse(500, { error: "the state could not be written" });
  await assert.rejects(setRemoveWorkerClones(true));
  assert.equal(settingsFor(LOCAL_SERVER).removeWorkerClones, false);
  assert.equal(getState().settings[LOCAL_SERVER]?.removeWorkerClones, false);
});
