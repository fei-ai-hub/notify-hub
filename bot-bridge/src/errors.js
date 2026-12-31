export const ErrorCodes = Object.freeze({
  InvalidRequest: "invalid_request",
  AccountUnavailable: "account_unavailable",
  BridgeBusy: "bridge_busy",
  BridgeTimeout: "bridge_timeout",
  PlatformError: "platform_error",
  BindSessionExpired: "bind_session_expired",
});

export class BridgeError extends Error {
  constructor(code, message, status = 500) {
    super(message);
    this.name = "BridgeError";
    this.code = code;
    this.status = status;
  }
}

export class PlatformError extends Error {
  constructor(message, platformCode = "") {
    super(message);
    this.name = "PlatformError";
    this.kind = "platform_error";
    this.code = platformCode;
  }
}

export class TimeoutError extends Error {
  constructor(message = "qq bot send timed out") {
    super(message);
    this.name = "TimeoutError";
    this.kind = "timeout";
  }
}

export class AccountUnavailableError extends Error {
  constructor(message = "qq bot account is unavailable") {
    super(message);
    this.name = "AccountUnavailableError";
    this.kind = "account_unavailable";
  }
}

const CREDENTIAL_PATTERNS = [
  [
    /(access[_-]?token|refresh[_-]?token|token|client[_-]?secret|app[_-]?secret)(\s+is\s+|["'\s:=]+)[^\s",}]+/gi,
    "$1$2***",
  ],
  [/(authorization["'\s:=]+)(?:[a-z]+\s+)?[^\s",}]+/gi, "$1***"],
];

function truncateUtf8(value, maxBytes) {
  if (Buffer.byteLength(value, "utf8") <= maxBytes) return value;
  let output = "";
  for (const char of value) {
    if (Buffer.byteLength(output + char, "utf8") > maxBytes) break;
    output += char;
  }
  return output;
}

export function sanitizeMessage(value, secrets = []) {
  let message = String(value ?? "").trim();
  for (const secret of secrets) {
    if (typeof secret !== "string" || secret.length === 0) continue;
    message = message.split(secret).join("***");
  }
  for (const [pattern, replacement] of CREDENTIAL_PATTERNS) {
    message = message.replace(pattern, replacement);
  }
  message = message.replace(/\s+/g, " ");
  return truncateUtf8(message, 512).trim();
}
