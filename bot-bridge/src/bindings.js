import { randomBytes } from "node:crypto";

import { startQrConnect as defaultStartQrConnect } from "@tencent-connect/qqbot-connector";

import { BridgeError, ErrorCodes, sanitizeMessage } from "./errors.js";

const DEFAULT_TTL_MS = 5 * 60 * 1000;
const DEFAULT_MAX_SESSIONS = 64;
const APP_ID_PATTERN = /^\d{1,64}$/;

function bindExpiredError(message = "qq bot bind session expired", status = 404) {
  return new BridgeError(ErrorCodes.BindSessionExpired, message, status);
}

function sanitizeFailure(error) {
  const message = sanitizeMessage(error?.message || String(error || ""), []);
  return message || "qq bot QR binding failed";
}

function stopConnector(session) {
  if (!session || session.connectorStopped) return;
  session.connectorStopped = true;
  try {
    session.stop?.();
  } catch {
    // Cleanup must not fail the request path.
  }
  try {
    session.abortController?.abort();
  } catch {
    // Cleanup must not fail the request path.
  }
}

function scrub(session) {
  if (!session) return;
  session.clientSecret = "";
  session.qrURL = "";
}

export class BindSessionManager {
  constructor({
    startQrConnect = defaultStartQrConnect,
    logger = { warn() {}, error() {}, info() {} },
    ttlMs = DEFAULT_TTL_MS,
    maxSessions = DEFAULT_MAX_SESSIONS,
    now = Date.now,
  } = {}) {
    if (typeof startQrConnect !== "function") {
      throw new TypeError("startQrConnect must be a function");
    }
    if (!Number.isFinite(ttlMs) || ttlMs <= 0) {
      throw new Error("ttlMs must be positive");
    }
    if (!Number.isInteger(maxSessions) || maxSessions < 1) {
      throw new Error("maxSessions must be a positive integer");
    }
    this.startQrConnect = startQrConnect;
    this.logger = logger;
    this.ttlMs = ttlMs;
    this.maxSessions = maxSessions;
    this.now = now;
    this.sessions = new Map();
    this.sweepTimer = setInterval(
      () => this.sweep(),
      Math.max(10, Math.min(30_000, Math.floor(ttlMs / 2))),
    );
    this.sweepTimer.unref?.();
  }

  warn(message, error) {
    try {
      const detail = sanitizeMessage(error?.message || String(error || ""), []);
      this.logger?.warn?.(`${message}${detail ? `: ${detail}` : ""}`);
    } catch {
      // Logging must never affect binding flows.
    }
  }

  sweep() {
    const current = this.now();
    for (const session of Array.from(this.sessions.values())) {
      if (current >= session.expiresAt) {
        this.sessions.delete(session.id);
        stopConnector(session);
        scrub(session);
      }
    }
  }

  async create() {
    this.sweep();
    if (this.sessions.size >= this.maxSessions) {
      throw new BridgeError(ErrorCodes.BridgeBusy, "too many active bind sessions", 503);
    }
    const current = this.now();
    const session = {
      id: randomBytes(24).toString("base64url"),
      status: "pending",
      qrURL: "",
      createdAt: current,
      expiresAt: current + this.ttlMs,
      appID: "",
      clientSecret: "",
      error: "",
      stop: null,
      abortController: new AbortController(),
      connectorStopped: false,
    };
    this.sessions.set(session.id, session);

    let qrDisplayed = false;
    let resolveReady;
    let rejectReady;
    const ready = new Promise((resolve, reject) => {
      resolveReady = resolve;
      rejectReady = reject;
    });
    // Prevent unhandled rejection when failure happens after the QR was shown.
    ready.catch(() => {});

    const fail = (error) => {
      if (session.status !== "pending") return;
      session.status = "failed";
      session.error = sanitizeFailure(error);
      stopConnector(session);
      if (!qrDisplayed) {
        rejectReady(new BridgeError(ErrorCodes.PlatformError, session.error, 502));
      }
      this.warn("qq bot QR binding failed", error);
    };

    const callbacks = {
      onQrDisplayed: (url) => {
        if (session.status !== "pending") return;
        if (typeof url !== "string" || url.trim() === "") {
          fail(new Error("connector returned an empty QR URL"));
          return;
        }
        session.qrURL = url.trim();
        if (!qrDisplayed) {
          qrDisplayed = true;
          resolveReady();
        }
      },
      onSuccess: (credentials) => {
        if (session.status !== "pending") return;
        const first = Array.isArray(credentials) ? credentials[0] : credentials;
        const appID = typeof first?.appId === "string" ? first.appId.trim() : "";
        const secret = typeof first?.appSecret === "string" ? first.appSecret.trim() : "";
        if (!APP_ID_PATTERN.test(appID) || secret === "") {
          fail(new Error("connector returned invalid binding credentials"));
          return;
        }
        session.status = "succeeded";
        session.appID = appID;
        session.clientSecret = secret;
        stopConnector(session);
        if (!qrDisplayed) {
          rejectReady(
            new BridgeError(ErrorCodes.PlatformError, "QR code was not displayed before binding", 502),
          );
        }
      },
      onFailure: (error) => {
        fail(error);
      },
      onQrExpired: () => {
        // The connector refreshes automatically; a subsequent onQrDisplayed
        // updates the pending QR URL.
      },
    };

    try {
      const stop = this.startQrConnect(callbacks, {
        displayQrCodeToConsole: false,
        signal: session.abortController.signal,
      });
      session.stop = typeof stop === "function" ? stop : null;
    } catch (error) {
      this.sessions.delete(session.id);
      session.status = "failed";
      this.warn("qq bot QR connector start failed", error);
      throw new BridgeError(ErrorCodes.PlatformError, sanitizeFailure(error), 502);
    }
    if (session.status !== "pending") stopConnector(session);

    try {
      await ready;
    } catch (error) {
      this.sessions.delete(session.id);
      stopConnector(session);
      scrub(session);
      throw error;
    }
    if (session.status === "failed") {
      this.sessions.delete(session.id);
      stopConnector(session);
      const error = new BridgeError(ErrorCodes.PlatformError, session.error, 502);
      scrub(session);
      throw error;
    }
    return {
      id: session.id,
      qr_url: session.qrURL,
      expires_at: new Date(session.expiresAt).toISOString(),
    };
  }

  get(id) {
    const session = this.sessions.get(id);
    if (!session) throw bindExpiredError();
    if (this.now() >= session.expiresAt) {
      this.sessions.delete(id);
      stopConnector(session);
      scrub(session);
      throw bindExpiredError("qq bot bind session expired", 410);
    }
    this.sweep();
    if (session.status === "pending") {
      return {
        status: "pending",
        qr_url: session.qrURL,
        expires_at: new Date(session.expiresAt).toISOString(),
      };
    }
    if (session.status === "failed") {
      return { status: "failed", error: session.error || "qq bot QR binding failed" };
    }
    const response = {
      status: "succeeded",
      app_id: session.appID,
      client_secret: session.clientSecret,
    };
    this.sessions.delete(id);
    stopConnector(session);
    scrub(session);
    return response;
  }

  async delete(id) {
    const session = this.sessions.get(id);
    if (!session) return;
    this.sessions.delete(id);
    stopConnector(session);
    scrub(session);
  }

  async close() {
    clearInterval(this.sweepTimer);
    for (const session of this.sessions.values()) {
      stopConnector(session);
      scrub(session);
    }
    this.sessions.clear();
  }
}
