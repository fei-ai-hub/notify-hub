import assert from "node:assert/strict";
import test from "node:test";

import { BindSessionManager } from "../src/bindings.js";
import { ErrorCodes } from "../src/errors.js";

function createFakeConnector({ autoDisplay = true, qrPrefix = "https://q.qq.com/connect?task=" } = {}) {
  const calls = [];
  let sequence = 0;
  const startQrConnect = (callbacks, options) => {
    sequence += 1;
    const call = {
      callbacks,
      options,
      stopped: false,
      stopCalls: 0,
      qrURL: `${qrPrefix}${sequence}`,
    };
    calls.push(call);
    if (autoDisplay) {
      callbacks.onQrDisplayed?.(call.qrURL);
    }
    return () => {
      call.stopped = true;
      call.stopCalls += 1;
    };
  };
  return { startQrConnect, calls };
}

test("BindSessionManager creates pending sessions, announces QR URLs and refreshes them", async () => {
  let now = 1_700_000_000_000;
  const connector = createFakeConnector();
  const manager = new BindSessionManager({
    startQrConnect: connector.startQrConnect,
    now: () => now,
    ttlMs: 300_000,
  });
  try {
    const created = await manager.create();
    assert.ok(created.id.length >= 32, "session id must contain at least 128 random bits");
    assert.equal(created.qr_url, "https://q.qq.com/connect?task=1");
    assert.equal(created.expires_at, new Date(now + 300_000).toISOString());
    assert.equal(connector.calls.length, 1);
    assert.equal(connector.calls[0].options.displayQrCodeToConsole, false);
    assert.equal(connector.calls[0].options.signal instanceof AbortSignal, true);

    let pending = manager.get(created.id);
    assert.deepEqual(pending, {
      status: "pending",
      qr_url: "https://q.qq.com/connect?task=1",
      expires_at: new Date(now + 300_000).toISOString(),
    });

    // Expired QR refresh updates the URL exposed by pending polls.
    connector.calls[0].callbacks.onQrDisplayed("https://q.qq.com/connect?task=refresh");
    pending = manager.get(created.id);
    assert.equal(pending.status, "pending");
    assert.equal(pending.qr_url, "https://q.qq.com/connect?task=refresh");
  } finally {
    await manager.close();
  }
});

test("BindSessionManager returns scanned credentials once and deletes the bridge session", async () => {
  const connector = createFakeConnector();
  const logs = [];
  const manager = new BindSessionManager({
    startQrConnect: connector.startQrConnect,
    logger: {
      warn: (...args) => logs.push(args),
      info: (...args) => logs.push(args),
      error: (...args) => logs.push(args),
    },
  });
  try {
    const created = await manager.create();
    connector.calls[0].callbacks.onSuccess([
      { appId: "1000000001", appSecret: "scanned-client-secret", userOpenid: "user" },
    ]);
    const result = manager.get(created.id);
    assert.deepEqual(result, {
      status: "succeeded",
      app_id: "1000000001",
      client_secret: "scanned-client-secret",
    });
    assert.equal(connector.calls[0].stopCalls, 1);
    assert.equal(JSON.stringify(logs).includes("scanned-client-secret"), false);
    assert.throws(
      () => manager.get(created.id),
      (err) => err.code === ErrorCodes.BindSessionExpired && err.status >= 400,
    );
    await manager.delete(created.id);
    assert.equal(connector.calls[0].stopCalls, 1);
  } finally {
    await manager.close();
  }
});

test("BindSessionManager sanitizes connector failures and never logs credentials or tokens", async () => {
  const connector = createFakeConnector();
  const logs = [];
  const manager = new BindSessionManager({
    startQrConnect: connector.startQrConnect,
    logger: {
      warn: (...args) => logs.push(args),
      info: (...args) => logs.push(args),
      error: (...args) => logs.push(args),
    },
  });
  try {
    const created = await manager.create();
    connector.calls[0].callbacks.onFailure(
      new Error("bind failed token=leak-token client_secret=leak-secret"),
    );
    const failed = manager.get(created.id);
    assert.equal(failed.status, "failed");
    assert.ok(failed.error);
    assert.equal(failed.error.includes("leak-token"), false);
    assert.equal(failed.error.includes("leak-secret"), false);
    assert.equal(JSON.stringify(logs).includes("leak-token"), false);
    assert.equal(JSON.stringify(logs).includes("leak-secret"), false);
    assert.equal(connector.calls[0].stopCalls, 1);
  } finally {
    await manager.close();
  }
});

test("BindSessionManager cancels sessions idempotently and stops the connector", async () => {
  const connector = createFakeConnector();
  const manager = new BindSessionManager({ startQrConnect: connector.startQrConnect });
  try {
    const created = await manager.create();
    await manager.delete(created.id);
    assert.equal(connector.calls[0].stopCalls, 1);
    await manager.delete(created.id);
    assert.equal(connector.calls[0].stopCalls, 1);
    assert.throws(
      () => manager.get(created.id),
      (err) => err.code === ErrorCodes.BindSessionExpired,
    );
  } finally {
    await manager.close();
  }
});

test("BindSessionManager expires sessions, stops connectors and rejects create failures", async () => {
  let now = 1_700_000_000_000;
  const connector = createFakeConnector();
  const manager = new BindSessionManager({
    startQrConnect: connector.startQrConnect,
    now: () => now,
    ttlMs: 50,
  });
  try {
    const created = await manager.create();
    now += 51;
    assert.throws(
      () => manager.get(created.id),
      (err) => err.code === ErrorCodes.BindSessionExpired && err.status === 410,
    );
    assert.equal(connector.calls[0].stopCalls, 1);

    const failingConnector = createFakeConnector({ autoDisplay: false });
    const failing = new BindSessionManager({ startQrConnect: failingConnector.startQrConnect });
    const createPromise = failing.create();
    // Wait for the connector to be registered before failing it.
    await new Promise((resolve) => setImmediate(resolve));
    failingConnector.calls[0].callbacks.onFailure(new Error("connector unavailable"));
    await assert.rejects(
      () => createPromise,
      (err) => err.code === ErrorCodes.PlatformError && err.message.includes("connector unavailable"),
    );
    assert.equal(failingConnector.calls[0].stopCalls, 1);
    await failing.close();
  } finally {
    await manager.close();
  }
});

test("BindSessionManager caps active sessions at 64 with bridge_busy", async () => {
  const connector = createFakeConnector();
  const manager = new BindSessionManager({ startQrConnect: connector.startQrConnect });
  try {
    for (let i = 0; i < 64; i += 1) {
      await manager.create();
    }
    await assert.rejects(
      () => manager.create(),
      (err) => err.code === ErrorCodes.BridgeBusy && err.status === 503,
    );
    assert.equal(connector.calls.length, 64);
  } finally {
    await manager.close();
  }
});
