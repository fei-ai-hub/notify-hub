import { BridgeError, ErrorCodes, sanitizeMessage } from "./errors.js";

export const MAX_BODY_BYTES = 64 * 1024;

function sendJson(res, status, payload) {
  const body = JSON.stringify(payload);
  res.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "content-length": Buffer.byteLength(body),
    "cache-control": "no-store",
  });
  res.end(body);
}

function sendEmpty(res, status) {
  res.writeHead(status, { "cache-control": "no-store" });
  res.end();
}

function sendError(res, error, logger) {
  let status = 500;
  let code = "internal_error";
  let message = "internal error";
  if (error instanceof BridgeError) {
    status = error.status || 500;
    code = error.code;
    message = sanitizeMessage(error.message) || code;
  } else {
    logger?.error?.(`bot-bridge request failed with ${error?.name || "error"}`);
  }
  if (res.headersSent) {
    res.end();
    return;
  }
  sendJson(res, status, { error: { code, message } });
}

function readJsonBody(req, maxBytes) {
  return new Promise((resolve, reject) => {
    const contentLength = Number(req.headers["content-length"]);
    if (Number.isFinite(contentLength) && contentLength > maxBytes) {
      req.resume();
      reject(new BridgeError(ErrorCodes.InvalidRequest, "request body is too large", 413));
      return;
    }
    let total = 0;
    const chunks = [];
    let settled = false;
    const cleanup = () => {
      req.removeListener("data", onData);
      req.removeListener("end", onEnd);
      req.removeListener("error", onError);
    };
    const finish = (error, value) => {
      if (settled) return;
      settled = true;
      cleanup();
      if (error) reject(error);
      else resolve(value);
    };
    const onData = (chunk) => {
      total += chunk.length;
      if (total > maxBytes) {
        finish(new BridgeError(ErrorCodes.InvalidRequest, "request body is too large", 413));
        req.resume();
        return;
      }
      chunks.push(chunk);
    };
    const onEnd = () => {
      const raw = Buffer.concat(chunks).toString("utf8");
      if (raw.trim() === "") {
        finish(new BridgeError(ErrorCodes.InvalidRequest, "request body is required", 400));
        return;
      }
      try {
        finish(null, JSON.parse(raw));
      } catch {
        finish(new BridgeError(ErrorCodes.InvalidRequest, "invalid JSON body", 400));
      }
    };
    const onError = (error) => {
      finish(new BridgeError(ErrorCodes.InvalidRequest, error?.message || "failed to read request body", 400));
    };
    req.on("data", onData);
    req.on("end", onEnd);
    req.on("error", onError);
  });
}

function decodeSegment(segment) {
  try {
    return decodeURIComponent(segment);
  } catch {
    throw new BridgeError(ErrorCodes.InvalidRequest, "invalid URL encoding", 400);
  }
}

async function handleRequest(req, res, registry, bindings, logger, maxBytes) {
  const url = new URL(req.url || "/", "http://bot-bridge.internal");
  const pathname = url.pathname;

  if (pathname === "/healthz") {
    if (req.method !== "GET") {
      sendJson(res, 405, {
        error: { code: "method_not_allowed", message: "method not allowed" },
      });
      return;
    }
    sendJson(res, 200, { status: "ok" });
    return;
  }

  const segments = pathname.split("/").filter(Boolean);
  if (segments[0] === "internal" && segments[1] === "qqbot") {
    if (segments.length === 4 && segments[2] === "accounts") {
      const key = decodeSegment(segments[3]);
      if (req.method === "PUT") {
        const body = await readJsonBody(req, maxBytes);
        await registry.putAccount(key, body);
        sendEmpty(res, 204);
        return;
      }
      if (req.method === "DELETE") {
        await registry.deleteAccount(key);
        sendEmpty(res, 204);
        return;
      }
      sendJson(res, 405, {
        error: { code: "method_not_allowed", message: "method not allowed" },
      });
      return;
    }
    if (
      segments.length === 5 &&
      segments[2] === "accounts" &&
      (segments[4] === "status" || segments[4] === "observed-targets")
    ) {
      if (req.method !== "GET") {
        sendJson(res, 405, {
          error: { code: "method_not_allowed", message: "method not allowed" },
        });
        return;
      }
      const key = decodeSegment(segments[3]);
      if (segments[4] === "status") {
        sendJson(res, 200, registry.getStatus(key));
      } else {
        sendJson(res, 200, registry.getObservedTargets(key));
      }
      return;
    }
    if (segments.length === 3 && segments[2] === "send") {
      if (req.method !== "POST") {
        sendJson(res, 405, {
          error: { code: "method_not_allowed", message: "method not allowed" },
        });
        return;
      }
      const body = await readJsonBody(req, maxBytes);
      await registry.send(body);
      sendJson(res, 200, { status: "sent" });
      return;
    }
    if (segments[2] === "bind-sessions") {
      if (!bindings) {
        throw new BridgeError(ErrorCodes.BridgeBusy, "bind sessions are unavailable", 503);
      }
      if (segments.length === 3) {
        if (req.method !== "POST") {
          sendJson(res, 405, {
            error: { code: "method_not_allowed", message: "method not allowed" },
          });
          return;
        }
        const created = await bindings.create();
        sendJson(res, 201, created);
        return;
      }
      if (segments.length === 4) {
        const id = decodeSegment(segments[3]);
        if (req.method === "GET") {
          sendJson(res, 200, bindings.get(id));
          return;
        }
        if (req.method === "DELETE") {
          await bindings.delete(id);
          sendEmpty(res, 204);
          return;
        }
      }
      sendJson(res, 405, {
        error: { code: "method_not_allowed", message: "method not allowed" },
      });
      return;
    }
  }

  sendJson(res, 404, { error: { code: "not_found", message: "route not found" } });
}

export function createRequestHandler({
  registry,
  bindings = null,
  logger = { info() {}, warn() {}, error() {} },
  maxBodyBytes = MAX_BODY_BYTES,
} = {}) {
  if (!registry) throw new TypeError("registry is required");
  return (req, res) => {
    handleRequest(req, res, registry, bindings, logger, maxBodyBytes).catch((error) => {
      sendError(res, error, logger);
    });
  };
}
