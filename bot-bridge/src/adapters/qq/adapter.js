import { QQBot } from "@tencent-connect/qqbot-nodejs";

import {
  AccountUnavailableError,
  TimeoutError,
  sanitizeMessage,
} from "../../errors.js";
import { encodeQQTargetId, mapQQSendError, mapQQStartError } from "./errors.js";
import { ObservedTargets } from "../../observed-targets.js";
import { normalizeQQStatus } from "./status.js";

const GROUP_AND_C2C_INTENT = 1 << 25;
const DEFAULT_SEND_TIMEOUT_MS = 10_000;
const SEND_TIMEOUT_MARGIN_MS = 25;
const NOOP_LOGGER = Object.freeze({
  debug() {},
  info() {},
  warn() {},
  error() {},
});

function withTimeoutAndAbort(promise, { timeoutMs, signal }) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new TimeoutError("qq bot send timed out"));
      return;
    }
    let settled = false;
    const finish = (error, value) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      signal?.removeEventListener("abort", onAbort);
      if (error) reject(error);
      else resolve(value);
    };
    const onAbort = () => finish(new TimeoutError("qq bot send timed out"));
    const timer = setTimeout(
      () => finish(new TimeoutError("qq bot send timed out")),
      Math.max(0, timeoutMs),
    );
    signal?.addEventListener("abort", onAbort, { once: true });
    Promise.resolve(promise).then(
      (value) => finish(null, value),
      (error) => finish(error),
    );
  });
}

export function createQQAdapter({
  appId,
  appSecret,
  sandbox = false,
  config = {},
} = {}) {
  if (typeof appId !== "string" || appId.trim() === "") {
    throw new TypeError("appId is required");
  }
  if (typeof appSecret !== "string" || appSecret.trim() === "") {
    throw new TypeError("appSecret is required");
  }
  const apiBaseUrl = config.apiBaseUrl || "https://api.sgroup.qq.com";
  const tokenBaseUrl = config.tokenBaseUrl || "https://bots.qq.com";

  let bot = null;
  let abortController = null;
  let startPromise = null;
  let state = "idle";
  let lastError = "";
  let observedTargets = null;
  const waiters = new Set();

  function notifyWaiters() {
    for (const check of Array.from(waiters)) check();
  }

  function setLastError(error, secrets = [appSecret]) {
    lastError = sanitizeMessage(error?.message || String(error || ""), secrets);
  }

  function setState(next, error = null, secrets = [appSecret]) {
    if (state === "stopped" && next !== "stopped") return;
    state = next;
    if (next === "connected") {
      lastError = "";
    } else if (error) {
      setLastError(error, secrets);
    }
    notifyWaiters();
  }

  function start() {
    if (startPromise) return startPromise;
    abortController = new AbortController();
    state = "connecting";
    lastError = "";
    observedTargets = new ObservedTargets();
    const currentBot = new QQBot({
      appId,
      appSecret,
      logger: NOOP_LOGGER,
      userAgent: "notify-hub-bot-bridge",
      baseUrl: apiBaseUrl,
      tokenBaseUrl,
      markdownSupport: false,
      transport: "websocket",
      intents: GROUP_AND_C2C_INTENT,
    });
    bot = currentBot;

    currentBot.on("ready", () => {
      if (bot !== currentBot || state === "stopped") return;
      setState("connected");
    });
    currentBot.on("resumed", () => {
      if (bot !== currentBot || state === "stopped") return;
      setState("connected");
    });
    currentBot.on("error", (error) => {
      if (bot !== currentBot || state === "stopped") return;
      setLastError(error, [appSecret]);
    });
    currentBot.on("disconnected", (event) => {
      if (bot !== currentBot || state === "stopped") return;
      const reason = new Error(
        event?.reason || `gateway disconnected (${event?.code ?? "unknown"})`,
      );
      if (event?.willReconnect) {
        setState("connecting", reason, [appSecret]);
      } else {
        setState("disconnected", reason, [appSecret]);
      }
    });
    currentBot.on("message", (_ctx, message) => {
      if (bot !== currentBot || state === "stopped") return;
      const target = message?.replyTarget;
      if (!target || typeof target.targetId !== "string") return;
      if (target.scope === "group") {
        observedTargets?.record("group", target.targetId);
      } else if (target.scope === "c2c") {
        observedTargets?.record("c2c", target.targetId);
      }
    });

    const runResult = currentBot.start(abortController.signal);
    startPromise = runResult.then(
      () => {
        if (state === "stopped" || bot !== currentBot) return;
        setState("disconnected", new Error("qq bot gateway stopped"));
      },
      (error) => {
        if (state === "stopped" || bot !== currentBot) return;
        const mapped = mapQQStartError(error, { secret: appSecret });
        setState("disconnected", mapped, [appSecret]);
        throw mapped;
      },
    );
    return startPromise;
  }

  function waitReady({ deadline, signal } = {}) {
    const timeoutMs = deadline ? Math.max(0, deadline - Date.now()) : 10_000;
    return new Promise((resolve, reject) => {
      let settled = false;
      let timer = null;
      let removeAbort = null;
      const finish = (error) => {
        if (settled) return;
        settled = true;
        if (timer) clearTimeout(timer);
        if (removeAbort) removeAbort();
        waiters.delete(check);
        if (error) reject(error);
        else resolve();
      };
      const check = () => {
        if (state === "connected") {
          finish();
          return;
        }
        if (state === "disconnected" || state === "stopped" || state === "idle") {
          finish(
            new AccountUnavailableError(lastError || "qq bot account is not connected"),
          );
        }
      };
      const onAbort = () => finish(new TimeoutError("qq bot connection timed out"));
      timer = setTimeout(
        () => finish(new TimeoutError("qq bot connection timed out")),
        timeoutMs,
      );
      if (signal) {
        if (signal.aborted) {
          onAbort();
          return;
        }
        signal.addEventListener("abort", onAbort, { once: true });
        removeAbort = () => signal.removeEventListener("abort", onAbort);
      }
      waiters.add(check);
      check();
    });
  }

  async function send({
    targetType,
    targetId,
    text,
    timeoutMs = DEFAULT_SEND_TIMEOUT_MS,
    deadline: deadlineInput,
    signal,
  } = {}) {
    if (!bot) {
      throw new AccountUnavailableError("qq bot is not started");
    }
    if (state !== "connected") {
      await waitReady({ deadline: Date.now() + timeoutMs, signal });
    }
    const currentBot = bot;
    if (!currentBot) {
      throw new AccountUnavailableError("qq bot is not started");
    }
    const deadline =
      typeof deadlineInput === "number" ? deadlineInput : Date.now() + timeoutMs;
    const budgetMs = () =>
      Math.max(1, Math.floor(deadline - Date.now()) - SEND_TIMEOUT_MARGIN_MS);
    if (deadline - Date.now() <= 0) {
      throw new TimeoutError("qq bot send timed out");
    }
    const scope = targetType === "group" ? "groups" : "users";
    const path = `/v2/${scope}/${encodeQQTargetId(targetId)}/messages`;

    let token;
    try {
      token = await withTimeoutAndAbort(currentBot.api.getToken(), {
        timeoutMs: budgetMs(),
        signal,
      });
    } catch (error) {
      if (error instanceof TimeoutError || error?.name === "AbortError") {
        throw new TimeoutError("qq bot send timed out");
      }
      throw mapQQSendError(error, { secret: appSecret, text, targetId });
    }
    if (deadline - Date.now() <= 0) {
      throw new TimeoutError("qq bot send timed out");
    }
    try {
      await currentBot.apiClient.request(
        token,
        "POST",
        path,
        { content: text, msg_type: 0 },
        { timeoutMs: budgetMs() },
      );
    } catch (error) {
      throw mapQQSendError(error, { secret: appSecret, text, targetId });
    }
  }

  function getStatus() {
    return normalizeQQStatus(
      { state: state === "idle" ? "connecting" : state, last_error: lastError },
      { secrets: [appSecret] },
    );
  }

  function getObservedTargets() {
    return observedTargets ? observedTargets.list() : { groups: [], c2c: [] };
  }

  async function stop() {
    const currentBot = bot;
    const currentStart = startPromise;
    const controller = abortController;
    state = "stopped";
    lastError = "";
    notifyWaiters();
    try {
      controller?.abort();
    } catch {
      // ignore
    }
    try {
      currentBot?.stop?.();
    } catch {
      // ignore
    }
    if (currentStart) {
      try {
        await currentStart;
      } catch {
        // startup failures are recorded in status; stop still completes
      }
    }
    if (bot === currentBot) bot = null;
    if (startPromise === currentStart) startPromise = null;
    if (abortController === controller) abortController = null;
    observedTargets?.close();
    observedTargets = null;
  }

  // `sandbox` is validated and carried by the account key at the registry
  // boundary; the current official SDK uses the same base URLs for both
  // environments unless config explicitly overrides them.
  void sandbox;

  return { start, waitReady, send, getStatus, getObservedTargets, stop };
}
