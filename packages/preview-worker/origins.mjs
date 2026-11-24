import http from "node:http";
import net from "node:net";
import dns from "node:dns";

const CONNECTION_LIMIT = 64;
const CONNECT_TIMEOUT = 8_000;
const REQUEST_TIMEOUT = 30_000;

export function webOrigin(value) {
  const url = new URL(value);
  if (url.username || url.password) throw new Error("Preview URLs cannot contain credentials");
  if (url.protocol === "ws:") url.protocol = "http:";
  if (url.protocol === "wss:") url.protocol = "https:";
  if (url.protocol !== "http:" && url.protocol !== "https:") throw new Error("Use an HTTP or HTTPS URL");
  if (url.hostname.endsWith(".")) url.hostname = url.hostname.slice(0, -1);
  return url.origin;
}

function headersForProxy(req, target) {
  const headers = { ...req.headers, host: target.host };
  for (const name of (String(headers.connection ?? "")).split(",")) delete headers[name.trim().toLowerCase()];
  delete headers.connection;
  delete headers["proxy-connection"];
  delete headers["proxy-authorization"];
  return headers;
}

function isPublicAddress(address) {
  if (net.isIPv4(address)) {
    const [first, second] = address.split(".").map(Number);
    return !([0, 10, 127].includes(first) || first >= 224 ||
      (first === 100 && second >= 64 && second <= 127) ||
      (first === 169 && second === 254) || (first === 172 && second >= 16 && second <= 31) ||
      (first === 192 && [0, 168].includes(second)) || (first === 198 && [18, 19].includes(second)));
  }
  // Only IPv6 global unicast addresses. This excludes loopback, IPv4-mapped,
  // link-local, unique-local and multicast ranges.
  return net.isIPv6(address) && /^[23][\da-f]{3}:/i.test(address);
}

export function lookupPreviewHost(host, options, callback) {
  host = host.toLowerCase().replace(/\.$/, "");
  const local = host === "localhost" || host.endsWith(".localhost");
  const family = Number(options.family) || 0;
  const reply = addresses => {
    const destinations = family ? addresses.filter(address => address.family === family) : addresses;
    if (destinations.length === 0) {
      callback(Object.assign(new Error("Approve an explicit IP address for a private development host"), { code: "ERR_PREVIEW_DESTINATION" }));
    } else if (options.all) {
      callback(null, destinations);
    } else {
      callback(null, destinations[0].address, destinations[0].family);
    }
  };
  if (local) return reply([{ address: "127.0.0.1", family: 4 }, { address: "::1", family: 6 }]);
  dns.lookup(host, { ...options, all: true }, (error, addresses) => {
    if (error) callback(error);
    else reply(addresses.filter(address => isPublicAddress(address.address)));
  });
}

// Chromium sends even loopback requests through this proxy. Context routing adds
// scheme-level checks and diagnostics, while the proxy checks redirect connections
// and closes in-flight connections if an origin is revoked.
export class OriginProxy {
  #allowed = new Set();
  #denied;
  #ports;
  #active = new Map();
  #sockets = new Set();
  #server;

  constructor({ blockedOrigins = [], blockedPorts = [], onDenied = () => {} } = {}) {
    this.#denied = new Set((blockedOrigins ?? []).map(webOrigin));
    this.#ports = new Set((blockedPorts ?? []).map(Number));
    this.onDenied = onDenied;
    this.#server = http.createServer({ requestTimeout: REQUEST_TIMEOUT, headersTimeout: CONNECT_TIMEOUT }, (req, res) => this.#request(req, res));
    this.#server.on("connect", (req, socket, head) => this.#connect(req, socket, head));
    // Chromium uses CONNECT for WebSocket tunnels. Reject direct HTTP Upgrade at
    // the proxy so it cannot bypass the same authority check.
    this.#server.on("upgrade", (_req, socket) => socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n"));
    this.#server.on("connection", socket => {
      this.#sockets.add(socket);
      socket.once("close", () => this.#sockets.delete(socket));
    });
    this.#server.maxConnections = CONNECTION_LIMIT;
  }

  permits(value) {
    try {
      const origin = webOrigin(value);
      const url = new URL(origin);
      const port = Number(url.port || (url.protocol === "https:" ? 443 : 80));
      return this.#allowed.has(origin) && !this.#denied.has(origin) && !this.#ports.has(port);
    } catch {
      return false;
    }
  }

  setOrigins(origins) {
    if (!Array.isArray(origins) || origins.length > 32) throw new Error("Choose up to 32 preview origins");
    this.#allowed = new Set(origins.map(webOrigin));
    for (const [connection, origins] of this.#active) {
      if (origins.some(origin => !this.permits(origin))) connection.destroy();
    }
    return [...this.#allowed].filter(origin => this.permits(origin));
  }

  async listen() {
    await new Promise((resolve, reject) => {
      this.#server.once("error", reject);
      this.#server.listen(0, "127.0.0.1", () => {
        this.#server.off("error", reject);
        resolve();
      });
    });
    const { port } = this.#server.address();
    this.#ports.add(port);
    return `http://127.0.0.1:${port}`;
  }

  close() {
    for (const socket of this.#sockets) socket.destroy();
    for (const connection of this.#active.keys()) connection.destroy();
    this.#server.close();
  }

  #request(req, res) {
    if (!this.permits(req.url)) {
      this.onDenied(req.url);
      res.writeHead(403, { "Content-Type": "text/plain" }).end("This origin is outside the preview grant");
      return;
    }
    const target = new URL(req.url);
    if (target.protocol !== "http:") {
      res.writeHead(400).end("HTTPS requires a tunnel");
      return;
    }
    const upstream = http.request(target, { method: req.method, headers: headersForProxy(req, target), agent: false, timeout: REQUEST_TIMEOUT, lookup: lookupPreviewHost }, response => {
      res.writeHead(response.statusCode, response.headers);
      response.pipe(res);
    });
    this.#active.set(upstream, [target.origin]);
    upstream.on("timeout", () => upstream.destroy(new Error("Preview request timed out")));
    upstream.on("error", error => {
      if (error.code === "ERR_PREVIEW_DESTINATION") this.onDenied(req.url);
      if (!res.headersSent) res.writeHead(502);
      res.end();
    });
    upstream.on("close", () => this.#active.delete(upstream));
    res.on("close", () => upstream.destroy());
    req.pipe(upstream);
  }

  #connect(req, socket, head) {
    socket.on("error", () => {});
    const candidates = [`https://${req.url}`, `http://${req.url}`].filter(value => this.permits(value));
    // A CONNECT target is an authority, with no paths or credentials.
    if (!/^(?:\[[\da-f:.]+\]|[\w.-]+):\d{1,5}$/i.test(req.url) || candidates.length === 0) {
      this.onDenied(`https://${req.url}`);
      socket.end("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n");
      return;
    }
    const target = new URL(`http://${req.url}`);
    const upstream = net.connect({ host: target.hostname.replace(/^\[|\]$/g, ""), port: Number(target.port || 80), lookup: lookupPreviewHost });
    this.#active.set(upstream, candidates.map(webOrigin));
    let connected = false;
    upstream.setTimeout(CONNECT_TIMEOUT, () => upstream.destroy(new Error("Preview connection timed out")));
    upstream.once("connect", () => {
      connected = true;
      upstream.setTimeout(0);
      socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
      if (head.length) upstream.write(head);
      socket.pipe(upstream).pipe(socket);
    });
    upstream.on("error", error => {
      if (error.code === "ERR_PREVIEW_DESTINATION") this.onDenied(`https://${req.url}`);
      if (connected) socket.destroy();
      else socket.end("HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n");
    });
    upstream.once("close", () => {
      this.#active.delete(upstream);
      if (connected) socket.destroy();
    });
    socket.once("close", () => upstream.destroy());
  }
}
