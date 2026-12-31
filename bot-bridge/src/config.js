const DEFAULT_PORT = 8080;
const DEFAULT_MAX_CONCURRENT = 4;
const DEFAULT_QQ_API_BASE_URL = "https://api.sgroup.qq.com";
const DEFAULT_QQ_TOKEN_BASE_URL = "https://bots.qq.com";

function parseIntEnv(env, name, fallback, min, max) {
  const raw = env[name];
  if (raw === undefined || String(raw).trim() === "") return fallback;
  const text = String(raw).trim();
  if (!/^\d+$/.test(text)) {
    throw new Error(`${name} must be an integer between ${min} and ${max}`);
  }
  const value = Number(text);
  if (!Number.isSafeInteger(value) || value < min || value > max) {
    throw new Error(`${name} must be between ${min} and ${max}`);
  }
  return value;
}

function parseBaseUrl(env, name, fallback) {
  const raw = env[name];
  const value = raw === undefined || String(raw).trim() === "" ? fallback : String(raw).trim();
  let parsed;
  try {
    parsed = new URL(value);
  } catch {
    throw new Error(`${name} must be a valid URL`);
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error(`${name} must use http or https`);
  }
  if (parsed.username || parsed.password) {
    throw new Error(`${name} must not contain userinfo`);
  }
  if (parsed.search || parsed.hash) {
    throw new Error(`${name} must not contain query or fragment`);
  }
  return parsed.toString().replace(/\/$/, "");
}

export function loadConfig(env = process.env) {
  return {
    port: parseIntEnv(env, "PORT", DEFAULT_PORT, 1, 65535),
    maxConcurrentSendsPerAccount: parseIntEnv(
      env,
      "BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT",
      DEFAULT_MAX_CONCURRENT,
      1,
      32,
    ),
    logLevel: String(env.LOG_LEVEL || "info").trim().toLowerCase() || "info",
    apiBaseUrl: parseBaseUrl(env, "BOT_BRIDGE_QQ_API_BASE_URL", DEFAULT_QQ_API_BASE_URL),
    tokenBaseUrl: parseBaseUrl(env, "BOT_BRIDGE_QQ_TOKEN_BASE_URL", DEFAULT_QQ_TOKEN_BASE_URL),
  };
}
