import assert from "node:assert/strict";
import test from "node:test";

import { BridgeError, ErrorCodes, sanitizeMessage } from "../src/errors.js";

test("sanitizeMessage removes exact secrets and credential-looking values", () => {
  const message = sanitizeMessage(
    "failed with super-secret-value access_token=abc123 Authorization: Bearer xyz",
    ["super-secret-value"],
  );
  assert.ok(!message.includes("super-secret-value"));
  assert.ok(!message.includes("abc123"));
  assert.ok(!message.includes("Bearer xyz"));
  assert.ok(message.length > 0);
});

test("sanitizeMessage truncates to at most 512 UTF-8 bytes", () => {
  const message = sanitizeMessage("错误".repeat(500));
  assert.ok(Buffer.byteLength(message, "utf8") <= 512);
  assert.equal(Buffer.from(message, "utf8").toString("utf8"), message);
});

test("BridgeError exposes a code, status and message", () => {
  const err = new BridgeError(ErrorCodes.BridgeBusy, "busy", 503);
  assert.equal(err.name, "BridgeError");
  assert.equal(err.code, "bridge_busy");
  assert.equal(err.status, 503);
});
