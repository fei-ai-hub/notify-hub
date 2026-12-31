import {
  AccountUnavailableError,
  PlatformError,
  TimeoutError,
  sanitizeMessage,
} from "../../errors.js";

function isTimeoutLike(error) {
  return (
    error instanceof TimeoutError ||
    error?.name === "TimeoutError" ||
    error?.name === "AbortError"
  );
}

export function encodeQQTargetId(targetId) {
  return encodeURIComponent(String(targetId)).replace(/\./g, "%2E");
}

function messageSecrets(secret, text = "", targetId = "") {
  const secrets = [];
  if (secret) secrets.push(secret);
  if (targetId) {
    secrets.push(targetId);
    secrets.push(encodeQQTargetId(targetId));
  }
  if (text) {
    secrets.push(text);
    for (const line of String(text).split(/\r?\n/)) {
      if (line.trim() !== "") secrets.push(line);
    }
  }
  return secrets;
}

export function mapQQStartError(error, { secret } = {}) {
  const message =
    sanitizeMessage(error?.message || String(error || ""), [secret]) ||
    "QQ bot startup failed";
  if (isTimeoutLike(error)) {
    return new TimeoutError(message);
  }
  return new AccountUnavailableError(message);
}

export function mapQQSendError(error, { secret, text, targetId } = {}) {
  const secrets = messageSecrets(secret, text, targetId);
  const isApiTimeout =
    error?.name === "ApiError" &&
    error?.httpStatus === 0 &&
    /timeout/i.test(String(error?.message || ""));
  if (isTimeoutLike(error) || isApiTimeout) {
    return new TimeoutError("qq bot send timed out");
  }
  if (error instanceof PlatformError) {
    return new PlatformError(
      sanitizeMessage(error.message, secrets) || "QQ platform request failed",
      error.code || "",
    );
  }
  const isPlatformError =
    error?.name === "ApiError" ||
    error?.bizCode !== undefined ||
    error?.httpStatus !== undefined;
  const message =
    sanitizeMessage(error?.message || String(error || ""), secrets) ||
    "QQ platform request failed";
  if (isPlatformError) {
    const code = error?.bizCode ?? error?.httpStatus ?? "";
    return new PlatformError(message, code === "" ? "" : String(code));
  }
  return new PlatformError(message);
}
