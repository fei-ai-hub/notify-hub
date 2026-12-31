import assert from "node:assert/strict";
import test from "node:test";

import { loadConfig } from "../src/config.js";

test("loadConfig applies defaults", () => {
  const config = loadConfig({});
  assert.equal(config.port, 8080);
  assert.equal(config.maxConcurrentSendsPerAccount, 4);
  assert.equal(config.logLevel, "info");
  assert.equal(config.apiBaseUrl, "https://api.sgroup.qq.com");
  assert.equal(config.tokenBaseUrl, "https://bots.qq.com");
});

test("loadConfig reads valid overrides", () => {
  const config = loadConfig({
    PORT: "18080",
    BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT: "32",
    LOG_LEVEL: "debug",
    BOT_BRIDGE_QQ_API_BASE_URL: "http://mock-qq:9000/",
    BOT_BRIDGE_QQ_TOKEN_BASE_URL: "https://token.mock/",
  });
  assert.equal(config.port, 18080);
  assert.equal(config.maxConcurrentSendsPerAccount, 32);
  assert.equal(config.logLevel, "debug");
  assert.equal(config.apiBaseUrl, "http://mock-qq:9000");
  assert.equal(config.tokenBaseUrl, "https://token.mock");
});

test("loadConfig rejects invalid concurrency and port values", () => {
  for (const value of ["0", "1.5", "33", "abc", "-1"]) {
    assert.throws(
      () => loadConfig({ BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT: value }),
      /BOT_BRIDGE_MAX_CONCURRENT_SENDS_PER_ACCOUNT/,
    );
  }
  for (const value of ["0", "65536", "abc", "-1"]) {
    assert.throws(() => loadConfig({ PORT: value }), /PORT/);
  }
});

test("loadConfig rejects invalid bridge base URLs", () => {
  for (const value of ["ftp://example.com", "not-a-url", "http://user:pass@example.com"]) {
    assert.throws(
      () => loadConfig({ BOT_BRIDGE_QQ_API_BASE_URL: value }),
      /BOT_BRIDGE_QQ_API_BASE_URL/,
    );
  }
});
