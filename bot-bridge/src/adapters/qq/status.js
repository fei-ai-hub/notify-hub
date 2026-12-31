import { sanitizeMessage } from "../../errors.js";

export function normalizeQQStatus(rawStatus, { startError = null, secrets = [] } = {}) {
  const state =
    typeof rawStatus?.state === "string"
      ? rawStatus.state
      : startError
        ? "disconnected"
        : "connecting";
  const response = { state };
  const rawError = rawStatus?.last_error ?? startError?.message;
  if (rawError) {
    const message = sanitizeMessage(String(rawError), secrets);
    if (message) response.last_error = message;
  }
  return response;
}
