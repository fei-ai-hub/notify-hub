import http from "node:http";

import { WebSocketServer } from "ws";

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    req.on("error", reject);
  });
}

function sendJson(res, status, payload) {
  const body = JSON.stringify(payload);
  res.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "content-length": Buffer.byteLength(body),
  });
  res.end(body);
}

export async function startMockQQPlatform() {
  const state = {
    tokenRequests: [],
    gatewayRequests: [],
    identifyPayloads: [],
    sendRequests: [],
    abortedRequests: 0,
    wsConnections: 0,
    openSockets: new Set(),
    hitPaths: [],
  };

  const mock = {
    state,
    suppressReady: false,
    rejectIdentifyCode: 0,
    tokenFailure: null,
    gatewayFailure: null,
    sendHandler: null,
    wsUrl: "",
    apiBaseUrl: "",
    tokenBaseUrl: "",
  };

  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url || "/", "http://mock-qq");
    state.hitPaths.push(`${req.method} ${url.pathname}`);
    try {
      if (req.method === "POST" && url.pathname === "/app/getAppAccessToken") {
        const raw = await readBody(req);
        const body = raw ? JSON.parse(raw) : {};
        state.tokenRequests.push({
          body,
          authorization: req.headers.authorization || "",
        });
        if (mock.tokenFailure) {
          sendJson(res, mock.tokenFailure.status, mock.tokenFailure.body);
          return;
        }
        sendJson(res, 200, {
          access_token: "mock-access-token",
          expires_in: 7200,
        });
        return;
      }

      if (req.method === "GET" && url.pathname === "/gateway") {
        state.gatewayRequests.push({ authorization: req.headers.authorization || "" });
        if (mock.gatewayFailure) {
          sendJson(res, mock.gatewayFailure.status, mock.gatewayFailure.body);
          return;
        }
        sendJson(res, 200, { url: mock.wsUrl });
        return;
      }

      const messageMatch = url.pathname.match(/^\/v2\/(groups|users)\/([^/]+)\/messages$/);
      if (req.method === "POST" && messageMatch) {
        const raw = await readBody(req);
        let body = {};
        try {
          body = raw ? JSON.parse(raw) : {};
        } catch {
          body = { raw };
        }
        const record = {
          kind: messageMatch[1],
          targetId: decodeURIComponent(messageMatch[2]),
          path: url.pathname,
          headers: {
            authorization: req.headers.authorization || "",
            "content-type": req.headers["content-type"] || "",
          },
          body,
        };
        state.sendRequests.push(record);
        res.on("close", () => {
          if (!res.writableEnded) state.abortedRequests += 1;
        });
        if (mock.sendHandler) {
          await mock.sendHandler(req, res, record);
          return;
        }
        sendJson(res, 200, { id: "mock-message-id", timestamp: "2026-12-31T00:00:00+08:00" });
        return;
      }

      sendJson(res, 404, { code: 404, message: "not found" });
    } catch (error) {
      if (!res.headersSent) {
        sendJson(res, 500, { message: error?.message || "mock error" });
      }
    }
  });

  let eventSequence = 1;
  mock.sendEvent = (type, data) => {
    eventSequence += 1;
    const packet = JSON.stringify({ op: 0, s: eventSequence, t: type, d: data });
    for (const ws of state.openSockets) {
      if (ws.readyState === 1) ws.send(packet);
    }
  };

  const wss = new WebSocketServer({ noServer: true });
  server.on("upgrade", (request, socket, head) => {
    const url = new URL(request.url || "/", "http://mock-qq");
    if (url.pathname !== "/websocket") {
      socket.destroy();
      return;
    }
    wss.handleUpgrade(request, socket, head, (ws) => {
      wss.emit("connection", ws, request);
    });
  });

  wss.on("connection", (ws) => {
    state.wsConnections += 1;
    state.openSockets.add(ws);
    ws.on("close", () => state.openSockets.delete(ws));
    ws.on("error", () => state.openSockets.delete(ws));
    ws.send(JSON.stringify({ op: 10, d: { heartbeat_interval: 45000 } }));
    ws.on("message", (raw) => {
      let packet;
      try {
        packet = JSON.parse(String(raw));
      } catch {
        return;
      }
      if (packet.op === 1) {
        ws.send(JSON.stringify({ op: 11 }));
        return;
      }
      if (packet.op === 2) {
        state.identifyPayloads.push(packet.d);
        if (mock.rejectIdentifyCode) {
          ws.close(mock.rejectIdentifyCode, "rejected");
          return;
        }
        if (mock.suppressReady) return;
        ws.send(
          JSON.stringify({
            op: 0,
            s: 1,
            t: "READY",
            d: {
              session_id: "mock-session",
              user: { id: "mock-bot", username: "mock-bot", bot: true },
              shard: [0, 1],
            },
          }),
        );
        return;
      }
      if (packet.op === 6) {
        ws.send(JSON.stringify({ op: 0, s: 2, t: "RESUMED", d: {} }));
      }
    });
  });

  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  mock.apiBaseUrl = `http://127.0.0.1:${address.port}`;
  mock.tokenBaseUrl = mock.apiBaseUrl;
  mock.wsUrl = `ws://127.0.0.1:${address.port}/websocket`;

  mock.closeConnections = (code = 1000, reason = "mock close") => {
    for (const ws of state.openSockets) {
      try {
        ws.close(code, reason);
      } catch {
        // ignore
      }
    }
  };

  mock.close = async () => {
    for (const ws of state.openSockets) {
      try {
        ws.terminate();
      } catch {
        // ignore
      }
    }
    await new Promise((resolve) => wss.close(() => resolve()));
    const closed = new Promise((resolve) => server.close(() => resolve()));
    server.closeAllConnections?.();
    await closed;
  };

  return mock;
}
