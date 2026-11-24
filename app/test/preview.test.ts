import assert from "node:assert/strict";
import { afterEach, test } from "node:test";

import { useTransport, type CallRequest, type Transport } from "@aiwb/core/transport/index.ts";

import { previewAPI } from "../src/screens/preview/api.ts";
import { frameURI, keyAction, viewportPoint } from "../src/screens/preview/interaction.ts";

afterEach(() => useTransport(null));

function calls(status = 200, text = "{}") {
  const requests: CallRequest[] = [];
  useTransport({ way: "ipc", call: async (request: CallRequest) => {
    requests.push(request);
    return { status, text, sceneRev: null };
  } } as Transport);
  return requests;
}

test("preview calls use the chat's authenticated transport and smallest scope", async () => {
  const requests = calls();
  const scope = { chat: "s_test~sameChat", branch: "feature/preview", sid: "s & 1" };
  const abort = new AbortController();
  await previewAPI.list(scope);
  await previewAPI.action(scope, { action: "take", previewId: "p1" });
  await previewAPI.frame(scope, "p1", abort.signal);
  const path = "/api/chats/sameChat/preview";
  const query = "branch=feature%2Fpreview&sid=s%20%26%201";
  assert.deepEqual(requests.map(({ server, method, path }) => [server, method, path]), [
    ["s_test", "GET", `${path}?${query}`],
    ["s_test", "POST", `${path}?${query}`],
    ["s_test", "GET", `${path}/frame?${query}&previewId=p1`],
  ]);
  assert.deepEqual(requests[1]?.body, { json: '{"action":"take","previewId":"p1"}' });
  assert.equal(requests[2]?.signal, abort.signal);
});

test("a preview request on an older Tandem server explains the required update", async () => {
  calls(404, '{"error":"not found"}');
  await assert.rejects(previewAPI.list({ chat: "sameChat", branch: "main" }), /needs an update/);
});

test("frames use CSS viewport coordinates independent of device pixel ratio", () => {
  const phone = { width: 375, height: 812 };
  const displayed = { width: 187.5, height: 406 };
  assert.deepEqual(viewportPoint(50, 170, displayed, phone), { x: 100, y: 340 });
  assert.deepEqual(viewportPoint(-40, 800, displayed, phone), { x: 0, y: 811 });
  assert.match(frameURI("image/jpeg", "YQ==")!, /^data:image\/jpeg;base64,/);
  assert.equal(frameURI("image/svg+xml", "YQ=="), undefined);
});

test("normal keyboard input preserves characters and forwards editing keys", () => {
  const event = { ctrlKey: false, metaKey: false, altKey: false, shiftKey: false };
  assert.deepEqual(keyAction({ ...event, key: "é" }), { action: "insert_text", text: "é" });
  assert.deepEqual(keyAction({ ...event, key: "ArrowLeft", shiftKey: true }), { action: "key", key: "Shift+ArrowLeft" });
  assert.equal(keyAction({ ...event, key: "Escape" }), undefined);
});
