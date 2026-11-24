import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createServer } from "node:http";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { OriginProxy, webOrigin } from "../origins.mjs";

test("origin grants are scheme and port scoped, with Tandem blocks taking precedence", () => {
  assert.equal(webOrigin("ws://localhost:5173/hmr"), "http://localhost:5173");
  assert.equal(webOrigin("https://EXAMPLE.COM:443/path"), "https://example.com");
  assert.equal(webOrigin("http://APP.LOCALHOST.:5173/path"), "http://app.localhost:5173");
  assert.throws(() => webOrigin("http://name:password@localhost/a"), /credentials/);
  assert.throws(() => webOrigin("file:///tmp/example"), /HTTP/);
  const proxy = new OriginProxy({ blockedOrigins: ["http://localhost:4000"], blockedPorts: [6006] });
  assert.deepEqual(proxy.setOrigins(["http://localhost:5173/", "http://localhost:4000", "http://127.0.0.1:6006"]), ["http://localhost:5173"]);
  assert.equal(proxy.permits("http://localhost:5173/path"), true);
  assert.equal(proxy.permits("ws://localhost:5173/hmr"), true);
  assert.equal(proxy.permits("https://localhost:5173/path"), false);
  assert.equal(proxy.permits("http://127.0.0.1:5173/"), false);
  assert.equal(proxy.permits("http://localhost:4000"), false);
  assert.equal(proxy.permits("http://127.0.0.1:6006"), false);
  proxy.setOrigins([]);
  assert.equal(proxy.permits("http://localhost:5173/path"), false);
  proxy.close();
});

function startWorker(t) {
  const worker = spawn(process.execPath, [fileURLToPath(new URL("../worker.mjs", import.meta.url))], { stdio: ["pipe", "pipe", "pipe"] });
  let stderr = "";
  worker.stderr.on("data", chunk => { stderr += chunk; });
  const reader = createInterface({ input: worker.stdout });
  t.after(() => {
    worker.kill();
    reader.close();
  });
  const next = reader[Symbol.asyncIterator]();
  let serial = 0;
  async function ask(method, params) {
    const id = ++serial;
    worker.stdin.write(`${JSON.stringify({ id, method, params })}\n`);
    const response = await next.next();
    assert(!response.done, stderr || "The worker exited before replying");
    const data = JSON.parse(response.value);
    assert.equal(data.id, id);
    return data;
  }
  return {
    ask,
    async send(method, params) {
      const data = await ask(method, params);
      assert.equal(data.error, undefined, data.error?.message);
      return data.result;
    },
  };
}

test("worker protocol rejects unsupported requests and can close without a browser", async t => {
  const worker = startWorker(t);
  assert.deepEqual(await worker.send("probe", { kind: "ping" }), { value: "ready" });
  assert.equal((await worker.ask("probe", { kind: "port", value: "65536" })).error.code, "invalid_request");
  assert.equal((await worker.ask("unknown", {})).error.code, "invalid_request");
  assert.equal((await worker.ask("open", { device: { width: 1, height: 1 } })).error.code, "invalid_request");
  assert.equal((await worker.ask("open", { url: "http://localhost:6006/mcp", origins: ["http://localhost:6006"], blockedPorts: [6006] })).error.code, "origin_denied");
  assert.equal((await worker.ask("call", { action: "status" })).error.code, "browser_closed");
  assert.deepEqual(await worker.send("close"), {});
});

const fixture = `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1"><title>Preview fixture</title>
<h1>Preview fixture</h1><label>Name <input></label><button>Submit</button><a href="/redirect">Redirect</a><output></output>
<script>
  document.querySelector('button').addEventListener('click', () => {
    document.querySelector('output').textContent = 'Hello ' + document.querySelector('input').value;
    console.error('fixture console error');
    fetch('/missing').finally(() => { document.querySelector('output').dataset.requestComplete = 'true'; });
    throw new Error('fixture page error');
  });
  document.querySelector('h1').dataset.device = JSON.stringify([innerWidth, innerHeight, devicePixelRatio, navigator.maxTouchPoints]);
</script>`;

async function startServer(t, handler) {
  const server = createServer(handler);
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  return `http://127.0.0.1:${server.address().port}`;
}

test("packaged browser protocol drives the real top-level phone viewport, isolates origins, and records evidence", {
  skip: process.env.AIWB_TEST_BROWSER !== "1", timeout: 45_000,
}, async t => {
  let blockedRequests = 0;
  const denied = await startServer(t, (_req, res) => {
    blockedRequests++;
    res.end("This origin must never be reached");
  });
  const origin = await startServer(t, (req, res) => {
    if (req.url === "/redirect") return res.writeHead(302, { location: denied }).end();
    if (req.url === "/missing") return res.writeHead(404).end();
    res.writeHead(200, { "content-type": "text/html" }).end(fixture);
  });
  const worker = startWorker(t);
  const open = await worker.send("open", { device: "phone", origins: [origin], blockedOrigins: [denied], url: origin, allowScreenshotOnly: false });
  assert.equal(open.mode, "browser");
  assert.equal(open.title, "Preview fixture");
  assert.deepEqual(open.viewport, { width: 375, height: 812 });
  const call = (action, fields = {}) => worker.send("call", { action, ...fields });
  assert.match((await call("dom", { selector: "h1" })).html, /375,812,3,[1-9]/);
  const { snapshot } = await call("snapshot");
  const name = snapshot.match(/textbox "Name" \[ref=([\w-]+)\]/)?.[1];
  const submit = snapshot.match(/button "Submit" \[ref=([\w-]+)\]/)?.[1];
  assert(name && submit, snapshot);
  await call("type", { ref: name, text: "Tandem" });
  await call("tap", { ref: submit });
  assert.equal((await call("dom", { selector: "output" })).text, "Hello Tandem");
  await call("wait", { selector: 'output[data-request-complete="true"]' });
  const { entries } = await call("errors");
  assert(entries.some(event => event.kind === "exception" && event.message === "fixture page error"));
  assert(entries.some(event => event.kind === "console" && event.message === "fixture console error"));
  assert(entries.some(event => event.kind === "http" && event.status === 404));
  const screenshot = await call("screenshot", { scale: "device" });
  const bytes = Buffer.from(screenshot.data, "base64");
  assert.equal(screenshot.mimeType, "image/png");
  assert.equal(bytes.readUInt32BE(16), 1125);
  assert.equal(bytes.readUInt32BE(20), 2436);
  assert.equal((await worker.send("frame")).mimeType, "image/jpeg");
  assert.equal((await worker.ask("call", { action: "navigate", url: denied })).error.code, "origin_denied");
  await worker.ask("call", { action: "navigate", url: origin + "/redirect" });
  assert.equal(blockedRequests, 0);
  await worker.send("close");
});
