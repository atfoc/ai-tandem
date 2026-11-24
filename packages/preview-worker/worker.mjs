import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm, stat } from "node:fs/promises";
import { createRequire } from "node:module";
import { createInterface } from "node:readline";
import { once } from "node:events";
import http from "node:http";
import https from "node:https";
import net from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { lookupPreviewHost, OriginProxy, webOrigin } from "./origins.mjs";

const require = createRequire(import.meta.url);
const ACTION_TIMEOUT = 8_000;
const MAX_TABS = 12;
const MAX_EVENTS = 200;
const MAX_IMAGE_BYTES = 5 * 1024 * 1024; // Match the chat image store.
const MAX_FRAME_BYTES = 1_500_000;
const MAX_IMAGE_PIXELS = 16_000_000;
const MAX_TEXT = 32_000;
const MAX_LINE = 256 * 1024;
const PRESETS = {
  desktop: { width: 1280, height: 800, dpr: 1, touch: false, mobile: false },
  tablet: { width: 834, height: 1194, dpr: 2, touch: true, mobile: true },
  phone: { width: 375, height: 812, dpr: 3, touch: true, mobile: true },
};

class WorkerError extends Error {
  constructor(code, message) {
    super(message);
    this.code = code;
  }
}

function invalid(message) {
  return new WorkerError("invalid_request", message);
}

function integer(value, min, max, label) {
  if (!Number.isInteger(value) || value < min || value > max) throw invalid(`${label} must be between ${min} and ${max}`);
  return value;
}

function boundedString(value, label, max = 2048) {
  if (typeof value !== "string" || value.length > max) throw invalid(`Provide ${label} of up to ${max} characters`);
  return value;
}

function normalizedDevice(value = "desktop") {
  const preset = typeof value === "string" ? value : "";
  const device = preset ? PRESETS[preset] : value;
  if (!device || typeof device !== "object") throw invalid("Choose a desktop, tablet, phone, or custom device");
  const width = integer(device.width, 160, 3840, "Viewport width");
  const height = integer(device.height, 120, 3840, "Viewport height");
  const dpr = device.dpr ?? device.devicePixelRatio ?? 1;
  if (!Number.isFinite(dpr) || dpr < 1 || dpr > 4) throw invalid("Device pixel ratio must be between 1 and 4");
  const touch = device.touch ?? device.hasTouch ?? false;
  const mobile = device.mobile ?? device.isMobile ?? touch;
  if (typeof mobile !== "boolean" || typeof touch !== "boolean") throw invalid("Touch and mobile settings must be booleans");
  const screenWidth = integer(device.screenWidth ?? width, 160, 3840, "Screen width");
  const screenHeight = integer(device.screenHeight ?? height, 120, 3840, "Screen height");
  const orientation = mobile && screenWidth <= screenHeight ? "portrait" : "landscape";
  if (device.orientation && device.orientation !== orientation) throw invalid("Choose screen dimensions that match the requested orientation");
  return { ...(preset ? { preset } : {}), width, height, dpr, touch, mobile, orientation, screenWidth, screenHeight };
}

function installedBrowserPaths() {
  const candidates = {
    darwin: ["/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"],
    linux: ["/usr/bin/google-chrome-stable", "/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/microsoft-edge-stable"],
  };
  if (process.platform === "win32") {
    const dirs = [process.env.PROGRAMFILES, process.env["PROGRAMFILES(X86)"], process.env.LOCALAPPDATA].filter(Boolean);
    const executables = ["Google/Chrome/Application/chrome.exe", "Microsoft/Edge/Application/msedge.exe", "Chromium/Application/chrome.exe"];
    return dirs.flatMap(dir => executables.map(file => path.join(dir, file)));
  }
  return candidates[process.platform] ?? [];
}

async function launchChromium(chromium, proxy, params) {
  const options = { headless: true, chromiumSandbox: true, proxy: { server: proxy, bypass: "<-loopback>" } };
  options.args = ["--disable-quic", "--force-webrtc-ip-handling-policy=disable_non_proxied_udp"];
  const env = { ...process.env };
  delete env.ELECTRON_RUN_AS_NODE;
  options.env = env;

  const choices = [];
  if (params.executablePath || params.channel) {
    const choicesByName = ["chromium", "chrome", "msedge", "chrome-beta", "msedge-beta"];
    if (params.channel && !choicesByName.includes(params.channel)) throw invalid("Use a supported Chromium browser channel");
    choices.push({ source: "configured", executablePath: params.executablePath, channel: params.channel });
  } else {
    choices.push({ source: "managed", channel: "chromium" }, { source: "managed" });
    choices.push(...["chrome", "msedge"].map(channel => ({ source: "installed", channel })));
    choices.push(...installedBrowserPaths().filter(existsSync).map(executablePath => ({ source: "installed", executablePath })));
  }

  const errors = new Set();
  const deadline = Date.now() + 20_000;
  for (const { source, ...choice } of choices) {
    if (Date.now() >= deadline) break;
    try {
      const browser = await chromium.launch({ ...options, ...choice, timeout: Math.min(6500, deadline - Date.now()) });
      return { browser, source };
    } catch (err) {
      errors.add(String(err.message).split("\n").find(Boolean)?.slice(0, 280));
    }
  }
  throw new WorkerError("browser_unavailable", `A sandboxed Chromium browser could not start. Install or repair managed Chromium, or configure a compatible installed Chrome, Chromium, or Edge. ${[...errors].filter(Boolean).slice(0, 4).join(". ")}`);
}

function imageResult(buffer, mimeType) {
  if (buffer.length > MAX_IMAGE_BYTES) throw new WorkerError("screenshot_too_large", "The screenshot is too large. Choose an element or capture at CSS scale.");
  return { data: buffer.toString("base64"), mimeType };
}

// These probes are available on the private process channel before Chromium opens.
// A Docker worker can probe the account's network even when its image has no Node.
async function probeNetwork({ kind, value }) {
  if (kind === "ping") return { value: "ready" };
  if (kind === "http") {
    webOrigin(boundedString(value, "a preview URL"));
    const url = new URL(value);
    if (url.protocol !== "http:" && url.protocol !== "https:") throw invalid("Choose an HTTP or HTTPS preview URL");
    await new Promise((resolve, reject) => {
      const transport = url.protocol === "https:" ? https : http;
      const request = transport.get(url, { agent: false, lookup: lookupPreviewHost }, response => {
        response.destroy();
        resolve();
      });
      const timer = setTimeout(() => request.destroy(new Error("The development server did not answer yet")), 1200);
      request.once("close", () => clearTimeout(timer));
      request.once("error", reject);
    });
    return { value: "ready" };
  }
  if (kind !== "port") throw invalid("Choose a network probe");
  const port = integer(Number(value), 0, 65535, "Port");
  if (port === 0) {
    const server = net.createServer();
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    const { port } = server.address();
    server.close();
    return { value: String(port) };
  }
  async function occupied(host) {
    return new Promise(resolve => {
      const socket = net.createConnection({ port, host });
      socket.once("connect", () => { socket.destroy(); resolve(true); });
      socket.once("error", () => resolve(false));
      socket.setTimeout(350, () => { socket.destroy(); resolve(false); });
    });
  }
  const listeners = await Promise.all(["127.0.0.1", "::1"].map(occupied));
  return { value: listeners.some(Boolean) ? "taken" : "free" };
}

async function runBrowserCommand(executable, args, timeout, profile) {
  const env = { ...process.env };
  delete env.ELECTRON_RUN_AS_NODE;
  const child = spawn(executable, args, { stdio: ["ignore", "pipe", "pipe"], windowsHide: true, env, cwd: profile });
  let output = "";
  child.stdout.on("data", data => { output = (output + data).slice(-600); });
  child.stderr.resume();
  const timer = setTimeout(() => child.kill(), timeout);
  try {
    const [code] = await once(child, "close");
    if (code !== 0) throw new WorkerError("browser_unavailable", "The sandboxed Chrome screenshot command failed or timed out");
    return output.trim();
  } finally {
    clearTimeout(timer);
  }
}

function errorReply(error) {
  if (error instanceof WorkerError) return { code: error.code, message: error.message.slice(0, 1800) };
  const message = String(error?.message ?? error).slice(0, 1800);
  if (/aria-ref=.*|aria ref/i.test(message)) return { code: "stale_element", message: "The element reference is stale. Take a fresh snapshot." };
  if (error?.name === "TimeoutError") return { code: "browser_timeout", message };
  return { code: "browser_action_failed", message };
}

class PreviewWorker {
  tabs = new Map();
  selected = "";
  serial = 0;
  eventSerial = 0;
  events = [];
  fallback = "";

  async open(params) {
    if (this.browser || this.fallback) throw invalid("A preview browser is already open");
    this.device = normalizedDevice(params.device);
    this.proxy = new OriginProxy({ ...params, onDenied: url => this.record("blocked", { url, message: "Origin is outside the preview grant" }) });
    try {
      this.proxy.setOrigins(params.origins ?? []);
      if (params.url) this.checkURL(params.url);
      this.proxyURL = await this.proxy.listen();
      try {
        const { chromium } = await import("playwright-core");
        const { browser, source } = await launchChromium(chromium, this.proxyURL, params);
        this.browser = browser;
        this.source = source;
        this.version = browser.version();
      } catch (error) {
        if (params.allowScreenshotOnly === false) throw error;
        const choices = params.executablePath ? [params.executablePath] : installedBrowserPaths();
        const fallback = choices.find(existsSync);
        if (!fallback) throw error;
        this.fallback = fallback;
        try {
          this.fallbackURL = "about:blank";
          await this.captureFallback();
        } catch {
          throw error;
        }
        this.version = await runBrowserCommand(fallback, ["--version"], 3000, tmpdir()).catch(() => "");
        this.source = "installed";
        this.fallbackURL = params.url ?? "about:blank";
        return this.fallbackState();
      }
      this.context = await this.newContext();
      const page = await this.context.newPage();
      if (params.url) {
        try {
          await this.navigate(page, params.url);
        } catch (error) {
          const navigationError = errorReply(error);
          this.record("navigation", { tab: this.selected, url: params.url, message: navigationError.message });
          return this.state(this.selected, { navigationError });
        }
      }
      return this.state();
    } catch (err) {
      await this.close();
      if (err?.code === "ERR_MODULE_NOT_FOUND") throw new WorkerError("browser_unavailable", "The pinned Playwright worker dependency is missing. Repair the Tandem browser installation.");
      if (["EPERM", "EACCES"].includes(err?.code)) throw new WorkerError("browser_unavailable", `The preview worker could not bind its private browser proxy. ${err.message}`);
      throw err;
    }
  }

  async newContext() {
    const device = this.device;
    const proxy = this.proxy;
    const context = await this.browser.newContext({
      viewport: { width: device.width, height: device.height },
      screen: { width: device.screenWidth, height: device.screenHeight },
      deviceScaleFactor: device.dpr, isMobile: device.mobile, hasTouch: device.touch,
      ...(device.mobile ? { userAgent: `Mozilla/5.0 (Linux; Android 14; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/${this.version.split('.')[0]}.0.0.0 Mobile Safari/537.36` } : {}),
      acceptDownloads: false, serviceWorkers: "block",
    });
    context.setDefaultTimeout(ACTION_TIMEOUT);
    context.setDefaultNavigationTimeout(ACTION_TIMEOUT);
    await context.route("**/*", route => {
      const url = route.request().url();
      if (proxy.permits(url)) return route.continue();
      this.record("blocked", { url, message: "Origin is outside the preview grant" });
      return route.abort("blockedbyclient");
    });
    await context.routeWebSocket("**/*", route => {
      if (proxy.permits(route.url())) return route.connectToServer();
      this.record("blocked", { url: route.url(), message: "WebSocket origin is outside the preview grant" });
      return route.close({ code: 1008, reason: "Preview origin is outside the grant" });
    });
    context.on("page", page => this.register(page, context));
    return context;
  }

  record(kind, fields) {
    const message = typeof fields.message === "string" ? fields.message.slice(0, 1200) : undefined;
    const url = typeof fields.url === "string" ? fields.url.slice(0, 1200) : undefined;
    this.events.push({ ...fields, message, url, kind, id: ++this.eventSerial, time: Date.now() });
    if (this.events.length > MAX_EVENTS) this.events.shift();
  }

  register(page, context) {
    if (this.tabs.size >= MAX_TABS) {
      void page.close().catch(() => {});
      return;
    }
    const id = String(++this.serial);
    const tab = { id, page, context, refs: new Set(), title: "" };
    this.tabs.set(id, tab);
    this.selected = id;
    page.on("close", () => {
      this.tabs.delete(id);
      if (this.selected === id) this.selected = [...this.tabs.keys()].at(-1) ?? "";
    });
    page.on("framenavigated", frame => {
      if (frame === page.mainFrame()) tab.refs.clear();
    });
    page.on("console", message => this.record("console", { tab: id, level: message.type(), message: message.text(), url: message.location().url }));
    page.on("pageerror", error => this.record("exception", { tab: id, message: error.message, url: page.url() }));
    page.on("requestfailed", request => this.record("request", { tab: id, url: request.url(), message: request.failure()?.errorText }));
    page.on("response", response => {
      if (response.status() >= 400) this.record("http", { tab: id, status: response.status(), url: response.url(), message: response.statusText() });
    });
    page.on("dialog", dialog => {
      this.record("dialog", { tab: id, level: dialog.type(), message: dialog.message(), url: page.url() });
      void dialog.dismiss().catch(() => {});
    });
  }

  tab(id = this.selected) {
    const tab = this.tabs.get(String(id));
    if (!tab) throw new WorkerError("tab_unavailable", "Choose an open preview tab");
    return tab;
  }

  async state(id = this.selected, extra = {}) {
    const tab = this.tabs.get(String(id));
    if (tab) tab.title = await tab.page.title().catch(() => tab.title);
    const { width, height } = this.device;
    return {
      url: tab?.page.url() ?? "", title: tab?.title ?? "", tab: tab?.id ?? "",
      tabs: [...this.tabs.values()].map(({ id, page, title }) => ({ id, url: page.url(), title })),
      viewport: { width, height }, device: this.device, engine: "chromium", version: this.version, source: this.source, mode: "browser", ...extra,
    };
  }

  checkURL(url) {
    boundedString(url, "an HTTP or HTTPS URL");
    if (!/^https?:\/\//i.test(url) || !this.proxy.permits(url)) {
      throw new WorkerError("origin_denied", "This URL is outside the preview grant. Approve its origin in Tandem first.");
    }
  }

  navigate(page, url) {
    this.checkURL(url);
    return page.goto(url, { waitUntil: "domcontentloaded" });
  }

  fallbackState(extra = {}) {
    const { width, height } = this.device;
    return {
      url: this.fallbackURL, title: "", tab: "1", tabs: [{ id: "1", url: this.fallbackURL, title: "" }],
      viewport: { width, height }, device: this.device, engine: "chromium", version: this.version, source: this.source,
      mode: "screenshot-only", reason: "Chrome can take a standalone screenshot. Interactive actions, logs, and touch emulation are unavailable.", ...extra,
    };
  }

  async captureFallback() {
    const profile = await mkdtemp(path.join(tmpdir(), "tandem-preview-"));
    const output = path.join(profile, "picture.png");
    const { width, height } = this.device;
    try {
      await runBrowserCommand(this.fallback, [
        "--headless", "--disable-background-networking", "--disable-extensions", "--disable-quic",
        "--force-webrtc-ip-handling-policy=disable_non_proxied_udp", "--force-device-scale-factor=1",
        `--user-data-dir=${profile}`, `--proxy-server=${this.proxyURL}`, "--proxy-bypass-list=<-loopback>",
        `--window-size=${width},${height}`, `--screenshot=${output}`, this.fallbackURL,
      ], 12_000, profile);
      if ((await stat(output)).size > MAX_IMAGE_BYTES) throw new WorkerError("screenshot_too_large", "The standalone screenshot is too large");
      const bytes = await readFile(output);
      const measuredViewport = { width: bytes.readUInt32BE(16), height: bytes.readUInt32BE(20) };
      return { ...imageResult(bytes, "image/png"), measuredViewport, measuredDPR: 1 };
    } finally {
      await rm(profile, { recursive: true, force: true }).catch(() => {});
    }
  }

  async fallbackCall(params) {
    switch (params.action) {
      case "status":
      case "tabs": return this.fallbackState();
      case "origins": return this.fallbackState({ origins: this.proxy.setOrigins(params.origins) });
      case "navigate": this.checkURL(params.url); this.fallbackURL = params.url; return this.fallbackState();
      case "resize":
      case "emulate": this.device = normalizedDevice(params.device ?? params); return this.fallbackState();
      case "screenshot": {
        if (params.fullPage || params.selector || params.ref || params.scale === "device") throw invalid("Standalone Chrome can only capture the visible viewport at CSS scale");
        if (this.fallbackURL !== "about:blank") this.checkURL(this.fallbackURL);
        return this.fallbackState(await this.captureFallback());
      }
      default: throw new WorkerError("screenshot_only", "This browser can take a standalone screenshot. Interactive browser verification is blocked.");
    }
  }

  locator(tab, params, optional = false) {
    if (params.ref !== undefined) {
      if (!tab.refs.has(params.ref)) throw new WorkerError("stale_element", "The element reference is stale. Take a fresh snapshot.");
      return tab.page.locator(`aria-ref=${params.ref}`);
    }
    if (params.selector) return tab.page.locator(boundedString(params.selector, "a selector", 512));
    if (optional) return undefined;
    throw invalid("Provide a selector or an element reference from the latest snapshot");
  }

  async resize(value) {
    const before = this.device;
    const after = normalizedDevice(value);
    const viewportIsScreen = [before, after].every(device => device.width === device.screenWidth && device.height === device.screenHeight);
    const recreate = !viewportIsScreen || ["dpr", "touch", "mobile", "orientation"].some(key => before[key] !== after[key]);
    this.device = after;
    if (!recreate) {
      await Promise.all([...this.tabs.values()].map(({ page }) => page.setViewportSize({ width: after.width, height: after.height })));
      return {};
    }
    let context;
    try {
      context = await this.newContext();
    } catch (err) {
      this.device = before;
      throw err;
    }
    const active = this.selected;
    const restore = [...this.tabs.values()].map(({ id, page }) => ({ id, url: page.url() }));
    await this.context.close();
    this.context = context;
    const newTabs = [];
    for (const previous of restore) {
      const page = await context.newPage();
      newTabs.push({ id: this.selected, page, previous });
    }
    this.selected = newTabs.find(tab => tab.previous.id === active)?.id ?? this.selected;
    const reloads = await Promise.allSettled(newTabs.map(({ page, previous }) => previous.url === "about:blank" ? null : this.navigate(page, previous.url)));
    const reloadErrors = reloads.filter(result => result.status === "rejected").map(result => errorReply(result.reason));
    return { reset: true, ...(reloadErrors.length ? { reloadErrors } : {}) };
  }

  async screenshot(tab, params, frame = false) {
    const target = this.locator(tab, params, true);
    if (params.fullPage && target) throw invalid("Choose either a full-page or an element screenshot");
    let width = this.device.width;
    let height = this.device.height;
    const scale = !frame && params.scale === "device" ? "device" : "css";
    if (params.fullPage) {
      [width, height] = await tab.page.evaluate(() => [document.documentElement.scrollWidth, document.documentElement.scrollHeight]);
    } else if (target) {
      const box = await target.boundingBox();
      if (box) ({ width, height } = box);
    }
    if (width * height * (scale === "device" ? this.device.dpr ** 2 : 1) > MAX_IMAGE_PIXELS) {
      throw new WorkerError("screenshot_too_large", "The screenshot is too large. Choose an element or capture at CSS scale.");
    }
    if (frame) {
      const options = { scale, timeout: 2500, type: "jpeg", quality: 52 };
      let picture = await tab.page.screenshot(options);
      if (picture.length > MAX_FRAME_BYTES) picture = await tab.page.screenshot({ ...options, quality: 12 });
      if (picture.length > MAX_FRAME_BYTES) throw new WorkerError("frame_too_large", "This live frame is too large to display. Use a smaller viewport or capture a screenshot.");
      return imageResult(picture, "image/jpeg");
    }
    const options = { scale, timeout: ACTION_TIMEOUT, type: "png" };
    const data = await (target ? target.screenshot(options) : tab.page.screenshot({ ...options, fullPage: params.fullPage === true }));
    return imageResult(data, "image/png");
  }

  coordinates(params) {
    const { x, y } = params;
    if (!Number.isFinite(x) || !Number.isFinite(y) || x < 0 || y < 0 || x >= this.device.width || y >= this.device.height) {
      throw invalid("Coordinates must be inside the preview viewport");
    }
    return { x, y };
  }

  async pointer(tab, params) {
    const { page } = tab;
    const kind = params.kind ?? params.phase;
    const point = this.coordinates(params);
    if (kind === "tap") return page.touchscreen.tap(point.x, point.y);
    if (params.input === "touch") {
      if (!this.device.touch) throw invalid("Choose a touch-enabled device");
      const types = { down: "touchStart", move: "touchMove", up: "touchEnd", cancel: "touchCancel" };
      const type = types[kind];
      if (!type) throw invalid("Use a touch down, move, up, or cancel event");
      tab.cdp ??= await tab.context.newCDPSession(page);
      return tab.cdp.send("Input.dispatchTouchEvent", { type, touchPoints: kind === "down" || kind === "move" ? [{ ...point, id: 0 }] : [] });
    }
    const button = params.button ?? "left";
    if (!["left", "right", "middle"].includes(button)) throw invalid("Use a left, right, or middle mouse button");
    if (kind === "click") return page.mouse.click(point.x, point.y, { button });
    await page.mouse.move(point.x, point.y);
    if (kind === "move") return;
    if (kind === "down") return page.mouse.down({ button });
    if (kind === "up" || kind === "cancel") return page.mouse.up({ button });
    throw invalid("Use a pointer down, move, up, click, tap, or cancel event");
  }

  async call(params) {
    if (this.fallback) return this.fallbackCall(params);
    if (!this.browser?.isConnected()) throw new WorkerError("browser_closed", "The preview browser is closed. Start or retry the preview.");
    if (params.action === "origins") return this.state(this.selected, { origins: this.proxy.setOrigins(params.origins) });
    if (params.action === "resize" || params.action === "emulate") return this.state(undefined, await this.resize(params.device ?? params));
    if (params.action === "new_tab") {
      if (this.tabs.size >= MAX_TABS) throw invalid(`Close a tab before opening more than ${MAX_TABS}`);
      const page = await this.context.newPage();
      if (params.url) await this.navigate(page, params.url);
      return this.state();
    }
    if (params.action === "status" || params.action === "tabs") return this.state(params.tab);
    const tab = this.tab(params.tab);
    const { page } = tab;
    const selectedBefore = this.selected;
    let extra = {};
    switch (params.action) {
      case "select_tab": this.selected = tab.id; await page.bringToFront(); break;
      case "close_tab": await page.close(); return this.state();
      case "navigate": await this.navigate(page, params.url); break;
      case "back": await page.goBack({ waitUntil: "domcontentloaded" }); break;
      case "forward": await page.goForward({ waitUntil: "domcontentloaded" }); break;
      case "reload": await page.reload({ waitUntil: "domcontentloaded" }); break;
      case "snapshot": {
        const depth = integer(params.depth ?? 12, 1, 24, "Snapshot depth");
        const target = this.locator(tab, params, true) ?? page;
        const snapshot = (await target.ariaSnapshot({ mode: "ai", depth, boxes: params.boxes === true })).slice(0, MAX_TEXT);
        tab.refs = new Set([...snapshot.matchAll(/\[ref=([\w-]+)\]/g)].map(match => match[1]));
        extra = { snapshot };
        break;
      }
      case "dom": {
        const target = this.locator(tab, params, true) ?? page.locator("html");
        const max = integer(params.maxChars ?? MAX_TEXT, 1, MAX_TEXT, "DOM character limit");
        extra = await target.evaluate((element, limit) => ({
          html: element.outerHTML.slice(0, limit), text: element.textContent?.slice(0, limit) ?? "",
        }), max, { timeout: ACTION_TIMEOUT });
        break;
      }
      case "console":
      case "errors": {
        const since = Number.isInteger(params.since) ? params.since : 0;
        const selected = params.action === "console" ? event => event.kind === "console" : event => event.kind !== "console" || event.level === "error";
        const entries = this.events.filter(event => event.id > since && (!params.tab || event.tab === tab.id || !event.tab) && selected(event));
        extra = { entries, since: this.eventSerial };
        break;
      }
      case "screenshot": extra = await this.screenshot(tab, params); break;
      case "click":
      case "tap": {
        const target = this.locator(tab, params, true);
        if (target) await target[params.action]();
        else await this.pointer(tab, { ...params, kind: params.action });
        break;
      }
      case "type": {
        const value = boundedString(params.text, "text", MAX_TEXT);
        const target = this.locator(tab, params, true);
        if (target) await target.fill(value);
        else await page.keyboard.insertText(value);
        break;
      }
      case "insert_text": await page.keyboard.insertText(boundedString(params.text, "text", MAX_TEXT)); break;
      case "key": {
        const key = boundedString(params.key, "a key", 64);
        const target = this.locator(tab, params, true);
        if (target) await target.press(key);
        else await page.keyboard.press(key);
        break;
      }
      case "scroll": {
        const x = params.deltaX ?? 0;
        const y = params.deltaY ?? 0;
        if (!Number.isFinite(x) || !Number.isFinite(y) || Math.abs(x) > 20_000 || Math.abs(y) > 20_000) throw invalid("Scroll deltas must be within 20,000 pixels");
        if (params.x !== undefined || params.y !== undefined) {
          const point = this.coordinates(params);
          await page.mouse.move(point.x, point.y);
        }
        await page.mouse.wheel(x, y);
        break;
      }
      case "wait": {
        const timeout = integer(params.timeout ?? ACTION_TIMEOUT, 1, ACTION_TIMEOUT, "Wait timeout");
        if (params.url) {
          const url = boundedString(params.url, "a URL");
          await page.waitForURL(candidate => candidate.href === url, { timeout });
        } else if (params.text !== undefined) {
          await page.getByText(boundedString(params.text, "visible text", 1024)).first().waitFor({ timeout });
        } else {
          await this.locator(tab, params).waitFor({ timeout });
        }
        break;
      }
      case "pointer": await this.pointer(tab, params); break;
      default: throw invalid("Choose a supported preview action");
    }
    // An action or navigation may have opened a new tab or closed its origin tab.
    return this.state(this.selected === selectedBefore && this.tabs.has(tab.id) ? tab.id : this.selected, extra);
  }

  async frame(params) {
    if (this.fallback) throw new WorkerError("screenshot_only", "Live frames need an interactive Chromium browser");
    const tab = this.tab(params.tab);
    return this.state(tab.id, await this.screenshot(tab, {}, true));
  }

  async close() {
    this.proxy?.close();
    this.proxy = undefined;
    await this.browser?.close().catch(() => {});
    this.browser = undefined;
    this.context = undefined;
    this.fallback = "";
    this.tabs.clear();
    this.selected = "";
    return {};
  }
}

async function runProtocol() {
  const worker = new PreviewWorker();
  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
  const shutdown = async () => {
    const forcedExit = setTimeout(() => process.exit(0), 3000);
    await worker.close();
    clearTimeout(forcedExit);
    process.exit(0);
  };
  process.once("SIGTERM", shutdown);
  process.once("SIGINT", shutdown);
  try {
    for await (const line of lines) {
      let id = null;
      let reply;
      let method;
      let timedOut = false;
      let timer;
      try {
        if (line.length > MAX_LINE) throw invalid("Preview request exceeds its size limit");
        const request = JSON.parse(line);
        id = request?.id ?? null;
        method = request?.method;
        const params = request?.params ?? {};
        if (!Number.isSafeInteger(id) || !["probe", "open", "call", "frame", "close"].includes(method) || !params || typeof params !== "object" || Array.isArray(params)) {
          throw invalid("Expected a preview request with id, method, and params");
        }
        const limit = method === "open" ? 36_000 : 14_000;
        const deadline = new Promise((_, reject) => {
          timer = setTimeout(() => {
            timedOut = true;
            reject(new WorkerError("browser_timeout", "The preview worker stopped responding. Restart the preview."));
          }, limit);
        });
        const operation = method === "probe" ? probeNetwork(params) : worker[method](params);
        reply = { id, result: await Promise.race([operation, deadline]) };
      } catch (err) {
        reply = { id, error: errorReply(err) };
      } finally {
        clearTimeout(timer);
      }
      if (!process.stdout.write(`${JSON.stringify(reply)}\n`)) await once(process.stdout, "drain");
      if (timedOut) {
        await shutdown();
        break;
      }
      if (method === "close") break;
    }
  } finally {
    lines.close();
    await worker.close();
  }
}

async function install() {
  const cli = require.resolve("playwright-core/package.json").replace(/package\.json$/, "cli.js");
  const child = spawn(process.execPath, [cli, "install", "chromium", "--no-shell"], { stdio: "inherit" });
  const [code] = await once(child, "exit");
  process.exitCode = code ?? 1;
}

if (["--install", "install"].includes(process.argv[2])) await install();
else await runProtocol();
