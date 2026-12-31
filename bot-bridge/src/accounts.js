import {
  AccountUnavailableError,
  BridgeError,
  ErrorCodes,
  PlatformError,
  TimeoutError,
  sanitizeMessage,
} from "./errors.js";
import { normalizeQQStatus } from "./adapters/qq/status.js";

const ACCOUNT_KEY_PATTERN = /^[A-Za-z0-9_-]{1,128}:(true|false)$/;
const CONTROL_PATTERN = /[\p{Cc}]/u;
const DIGITS_PATTERN = /^\d{1,64}$/;
const ACCOUNT_FIELDS = new Set(["app_id", "client_secret", "sandbox"]);
const SEND_FIELDS = new Set(["account_key", "target_type", "target_id", "text", "timeout_seconds"]);
export const MAX_PENDING_SENDS_PER_ACCOUNT = 64;

function invalidRequest(message, status = 400) {
  return new BridgeError(ErrorCodes.InvalidRequest, message, status);
}

function isPlainObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function assertOnlyKeys(value, allowed, context) {
  for (const key of Object.keys(value)) {
    if (!allowed.has(key)) {
      throw invalidRequest(`${context} contains unknown field "${key}"`);
    }
  }
}

function codePointLength(value) {
  return Array.from(value).length;
}

function textSecrets(text) {
  const secrets = [text];
  for (const line of text.split(/\r?\n/)) {
    if (line.trim() !== "") secrets.push(line);
  }
  return secrets;
}

function parseAccountKey(key) {
  if (typeof key !== "string" || !ACCOUNT_KEY_PATTERN.test(key)) {
    throw invalidRequest("account key must be <account_id>:<true|false>");
  }
  return { key, sandbox: key.endsWith(":true") };
}

function validateAppID(raw) {
  if (typeof raw !== "string") {
    throw invalidRequest("app_id must be a string");
  }
  const value = raw.trim();
  if (!DIGITS_PATTERN.test(value)) {
    throw invalidRequest("app_id must be 1-64 digits");
  }
  return value;
}

function validateClientSecret(raw) {
  if (typeof raw !== "string") {
    throw invalidRequest("client_secret must be a string");
  }
  const value = raw.trim();
  if (value === "") {
    throw invalidRequest("client_secret is required");
  }
  if (codePointLength(value) > 256) {
    throw invalidRequest("client_secret must be at most 256 characters");
  }
  if (CONTROL_PATTERN.test(value)) {
    throw invalidRequest("client_secret must not contain control characters");
  }
  return value;
}

function validateTargetID(raw) {
  if (typeof raw !== "string") {
    throw invalidRequest("target_id must be a string");
  }
  const value = raw.trim();
  if (value === "") {
    throw invalidRequest("target_id is required");
  }
  if (codePointLength(value) > 256) {
    throw invalidRequest("target_id must be at most 256 characters");
  }
  if (CONTROL_PATTERN.test(value)) {
    throw invalidRequest("target_id must not contain control characters");
  }
  return value;
}

function validateSendPayload(body) {
  if (!isPlainObject(body)) {
    throw invalidRequest("request body must be a JSON object");
  }
  assertOnlyKeys(body, SEND_FIELDS, "send request");
  const { key: accountKey } = parseAccountKey(body.account_key);
  if (typeof body.target_type !== "string" || !["group", "c2c"].includes(body.target_type.trim())) {
    throw invalidRequest("target_type must be group or c2c");
  }
  const targetType = body.target_type.trim();
  const targetID = validateTargetID(body.target_id);
  if (typeof body.text !== "string" || body.text.trim() === "") {
    throw invalidRequest("text is required");
  }
  if (!Number.isInteger(body.timeout_seconds) || body.timeout_seconds < 1 || body.timeout_seconds > 120) {
    throw invalidRequest("timeout_seconds must be an integer between 1 and 120");
  }
  return {
    accountKey,
    targetType,
    targetID,
    text: body.text,
    timeoutSeconds: body.timeout_seconds,
  };
}

function mapAdapterError(error, secrets, defaultCode = ErrorCodes.PlatformError) {
  if (error instanceof BridgeError) {
    return new BridgeError(
      error.code,
      sanitizeMessage(error.message, secrets) || "qq bot bridge error",
      error.status,
    );
  }
  if (error instanceof TimeoutError || error?.name === "TimeoutError" || error?.name === "AbortError") {
    return new BridgeError(
      ErrorCodes.BridgeTimeout,
      sanitizeMessage(error?.message || "qq bot send timed out", secrets) || "qq bot send timed out",
      504,
    );
  }
  if (error instanceof AccountUnavailableError || error?.kind === "account_unavailable") {
    return new BridgeError(
      ErrorCodes.AccountUnavailable,
      sanitizeMessage(error?.message || "qq bot account is unavailable", secrets) ||
        "qq bot account is unavailable",
      503,
    );
  }
  if (error instanceof PlatformError || error?.kind === "platform_error") {
    const platformCode = error?.code ? `(${String(error.code)}) ` : "";
    const message = sanitizeMessage(
      `${platformCode}${error?.message || "platform request failed"}`,
      secrets,
    );
    return new BridgeError(ErrorCodes.PlatformError, message || "platform request failed", 502);
  }
  const message = sanitizeMessage(error?.message || "platform request failed", secrets);
  if (defaultCode === ErrorCodes.AccountUnavailable) {
    return new BridgeError(ErrorCodes.AccountUnavailable, message || "qq bot account is unavailable", 503);
  }
  return new BridgeError(ErrorCodes.PlatformError, message || "platform request failed", 502);
}

function mapWaitReadyError(error, secrets) {
  if (error instanceof BridgeError) return mapAdapterError(error, secrets);
  if (error instanceof TimeoutError || error?.name === "TimeoutError" || error?.name === "AbortError") {
    return mapAdapterError(error, secrets);
  }
  if (error instanceof PlatformError || error?.kind === "platform_error") {
    return mapAdapterError(error, secrets);
  }
  if (error instanceof AccountUnavailableError || error?.kind === "account_unavailable") {
    return mapAdapterError(error, secrets);
  }
  return mapAdapterError(error, secrets, ErrorCodes.AccountUnavailable);
}

function raceWithTimeout(promise, timeoutMs, controller) {
  let timer;
  const source = Promise.resolve(promise);
  // Prevent an unhandled rejection if the timeout wins the race.
  source.catch(() => {});
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => {
      controller?.abort();
      reject(new TimeoutError("qq bot send timed out"));
    }, Math.max(0, timeoutMs));
  });
  return Promise.race([source, timeout]).finally(() => clearTimeout(timer));
}

class Semaphore {
  constructor(limit) {
    this.limit = limit;
    this.active = 0;
    this.waiters = [];
  }

  acquire(timeoutMs) {
    if (this.active < this.limit) {
      this.active += 1;
      return Promise.resolve(this.release.bind(this));
    }
    if (this.waiters.length >= MAX_PENDING_SENDS_PER_ACCOUNT) {
      return Promise.reject(
        new BridgeError(ErrorCodes.BridgeBusy, "too many pending sends for account", 503),
      );
    }
    return new Promise((resolve, reject) => {
      const waiter = { resolve, reject, timer: null };
      waiter.timer = setTimeout(() => {
        const index = this.waiters.indexOf(waiter);
        if (index >= 0) this.waiters.splice(index, 1);
        reject(new BridgeError(ErrorCodes.BridgeBusy, "too many concurrent sends for account", 503));
      }, Math.max(0, timeoutMs));
      this.waiters.push(waiter);
    });
  }

  release() {
    const next = this.waiters.shift();
    if (next) {
      clearTimeout(next.timer);
      next.resolve(this.release.bind(this));
      return;
    }
    this.active = Math.max(0, this.active - 1);
  }
}

export class AccountRegistry {
  constructor({
    createAdapter,
    maxConcurrentSendsPerAccount = 4,
    logger = { warn() {}, error() {}, info() {} },
    adapterConfig = {},
  }) {
    if (typeof createAdapter !== "function") {
      throw new TypeError("createAdapter must be a function");
    }
    if (
      !Number.isInteger(maxConcurrentSendsPerAccount) ||
      maxConcurrentSendsPerAccount < 1 ||
      maxConcurrentSendsPerAccount > 32
    ) {
      throw new Error("maxConcurrentSendsPerAccount must be between 1 and 32");
    }
    this.createAdapter = createAdapter;
    this.maxConcurrentSendsPerAccount = maxConcurrentSendsPerAccount;
    this.logger = logger;
    this.adapterConfig = adapterConfig;
    this.accounts = new Map();
  }

  warn(message, error, secrets = []) {
    try {
      const detail = sanitizeMessage(error?.message || String(error || ""), secrets);
      this.logger?.warn?.(`${message}${detail ? `: ${detail}` : ""}`);
    } catch {
      // Logging must never affect account operations.
    }
  }

  async stopRuntime(runtime) {
    try {
      await runtime.adapter?.stop?.();
    } catch (error) {
      this.warn("qq bot adapter stop failed", error, [runtime.credentials.clientSecret]);
    }
  }

  async putAccount(key, body) {
    const { key: normalizedKey, sandbox } = parseAccountKey(key);
    if (!isPlainObject(body)) {
      throw invalidRequest("request body must be a JSON object");
    }
    assertOnlyKeys(body, ACCOUNT_FIELDS, "account request");
    const appID = validateAppID(body.app_id);
    const clientSecret = validateClientSecret(body.client_secret);
    if (typeof body.sandbox !== "boolean") {
      throw invalidRequest("sandbox must be an explicit boolean");
    }
    if (body.sandbox !== sandbox) {
      throw invalidRequest("sandbox does not match the account key");
    }

    const existing = this.accounts.get(normalizedKey);
    if (
      existing &&
      existing.credentials.appId === appID &&
      existing.credentials.clientSecret === clientSecret &&
      existing.sandbox === sandbox &&
      !existing.startError
    ) {
      return;
    }

    let adapter;
    try {
      adapter = this.createAdapter(
        { appId: appID, clientSecret },
        { sandbox, config: this.adapterConfig },
      );
    } catch (error) {
      throw mapAdapterError(error, [clientSecret], ErrorCodes.AccountUnavailable);
    }
    const runtime = {
      key: normalizedKey,
      credentials: { appId: appID, clientSecret },
      sandbox,
      adapter,
      semaphore: new Semaphore(this.maxConcurrentSendsPerAccount),
      startError: null,
    };

    try {
      const startResult = adapter.start?.();
      if (startResult && typeof startResult.then === "function") {
        startResult.catch((error) => {
          if (runtime.startError) return;
          runtime.startError = mapAdapterError(error, [clientSecret], ErrorCodes.AccountUnavailable);
          this.warn("qq bot adapter start failed", error, [clientSecret]);
        });
      }
    } catch (error) {
      runtime.startError = mapAdapterError(error, [clientSecret], ErrorCodes.AccountUnavailable);
      this.warn("qq bot adapter start failed", error, [clientSecret]);
    }

    this.accounts.set(normalizedKey, runtime);
    if (existing) {
      await this.stopRuntime(existing);
    }
  }

  async deleteAccount(key) {
    const { key: normalizedKey } = parseAccountKey(key);
    const runtime = this.accounts.get(normalizedKey);
    if (!runtime) return;
    this.accounts.delete(normalizedKey);
    await this.stopRuntime(runtime);
  }

  getStatus(key) {
    const { key: normalizedKey } = parseAccountKey(key);
    const runtime = this.accounts.get(normalizedKey);
    if (!runtime) {
      throw new BridgeError(ErrorCodes.AccountUnavailable, "account is not loaded", 503);
    }
    let rawStatus = {};
    try {
      rawStatus = runtime.adapter?.getStatus?.() || {};
    } catch (error) {
      this.warn("qq bot adapter status failed", error, [runtime.credentials.clientSecret]);
      rawStatus = { state: "disconnected", last_error: error?.message };
    }
    return {
      account_key: normalizedKey,
      ...normalizeQQStatus(rawStatus, {
        startError: runtime.startError,
        secrets: [runtime.credentials.clientSecret],
      }),
    };
  }

  getObservedTargets(key) {
    const { key: normalizedKey } = parseAccountKey(key);
    const runtime = this.accounts.get(normalizedKey);
    if (!runtime) {
      throw new BridgeError(ErrorCodes.AccountUnavailable, "account is not loaded", 503);
    }
    let raw = { groups: [], c2c: [] };
    try {
      raw = runtime.adapter?.getObservedTargets?.() || raw;
    } catch (error) {
      this.warn("qq bot adapter observed targets failed", error, [runtime.credentials.clientSecret]);
      raw = { groups: [], c2c: [] };
    }
    const normalizeList = (items) => {
      if (!Array.isArray(items)) return [];
      return items
        .filter((item) => item && typeof item.id === "string" && typeof item.last_seen_at === "string")
        .map((item) => ({ id: item.id, last_seen_at: item.last_seen_at }))
        .slice(0, 10);
    };
    return {
      groups: normalizeList(raw?.groups),
      c2c: normalizeList(raw?.c2c),
    };
  }

  async send(body) {
    const request = validateSendPayload(body);
    const runtime = this.accounts.get(request.accountKey);
    if (!runtime) {
      throw new BridgeError(ErrorCodes.AccountUnavailable, "account is not loaded", 503);
    }
    const secret = runtime.credentials.clientSecret;
    const secrets = [secret, ...textSecrets(request.text)];
    const deadline = Date.now() + request.timeoutSeconds * 1000;

    const release = await runtime.semaphore
      .acquire(deadline - Date.now())
      .catch((error) => {
        if (error instanceof BridgeError) throw error;
        throw new BridgeError(ErrorCodes.BridgeBusy, "too many concurrent sends for account", 503);
      });

    try {
      if (runtime.startError) {
        throw runtime.startError;
      }
      const controller = new AbortController();
      if (typeof runtime.adapter?.waitReady === "function") {
        const remaining = deadline - Date.now();
        if (remaining <= 0) throw new TimeoutError("qq bot send timed out");
        try {
          await raceWithTimeout(
            runtime.adapter.waitReady({ deadline, signal: controller.signal }),
            remaining,
            controller,
          );
        } catch (error) {
          if (error instanceof TimeoutError || error?.name === "AbortError") {
            throw mapAdapterError(new TimeoutError("qq bot send timed out"), secrets);
          }
          throw mapWaitReadyError(error, secrets);
        }
      }

      const remaining = deadline - Date.now();
      if (remaining <= 0) throw new TimeoutError("qq bot send timed out");
      try {
        await raceWithTimeout(
          runtime.adapter.send({
            targetType: request.targetType,
            targetId: request.targetID,
            text: request.text,
            timeoutMs: remaining,
            deadline,
            signal: controller.signal,
          }),
          remaining,
          controller,
        );
      } catch (error) {
        if (error instanceof TimeoutError || error?.name === "AbortError") {
          throw mapAdapterError(new TimeoutError("qq bot send timed out"), secrets);
        }
        throw mapAdapterError(error, secrets, ErrorCodes.PlatformError);
      }
    } finally {
      release();
    }
  }

  async close() {
    const runtimes = Array.from(this.accounts.values());
    this.accounts.clear();
    await Promise.all(runtimes.map((runtime) => this.stopRuntime(runtime)));
  }
}
