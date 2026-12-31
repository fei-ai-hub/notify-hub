import assert from "node:assert/strict";
import test from "node:test";

import {
  AccountRegistry,
  MAX_PENDING_SENDS_PER_ACCOUNT,
} from "../src/accounts.js";
import {
  AccountUnavailableError,
  BridgeError,
  ErrorCodes,
  PlatformError,
  TimeoutError,
} from "../src/errors.js";

function createFakeAdapterFactory() {
  const created = [];
  const stopped = [];
  const factory = (credentials, options) => {
    const adapter = {
      credentials,
      options,
      started: false,
      stopped: false,
      state: "connected",
      lastError: "",
      waitReadyImpl: async () => {},
      sendImpl: async () => {},
      status: "connected",
      sent: [],
      async start() {
        this.started = true;
      },
      async waitReady() {
        return this.waitReadyImpl();
      },
      async send(payload) {
        this.sent.push(payload);
        return this.sendImpl(payload);
      },
      getStatus() {
        return { state: this.status, last_error: this.lastError };
      },
      async stop() {
        this.stopped = true;
        stopped.push(this);
      },
    };
    created.push(adapter);
    return adapter;
  };
  return { factory, created, stopped };
}

const validAccount = (overrides = {}) => ({
  app_id: "1000000001",
  client_secret: "super-secret-client",
  sandbox: false,
  ...overrides,
});

const validSend = (overrides = {}) => ({
  account_key: "acct-1:false",
  target_type: "group",
  target_id: "group-openid",
  text: "title\nbody",
  timeout_seconds: 5,
  ...overrides,
});

test("putAccount validates account key and body", async () => {
  const { factory } = createFakeAdapterFactory();
  const registry = new AccountRegistry({ createAdapter: factory });
  const invalidCases = [
    ["bad-key", validAccount()],
    ["acct-1:maybe", validAccount({ sandbox: true })],
    ["acct-1:false", validAccount({ sandbox: true })],
    ["acct-1:false", { ...validAccount(), sandbox: undefined }],
    ["acct-1:false", validAccount({ app_id: "not-digits" })],
    ["acct-1:false", validAccount({ app_id: "1".repeat(65) })],
    ["acct-1:false", validAccount({ client_secret: " " })],
    ["acct-1:false", validAccount({ client_secret: "bad\u0000secret" })],
    ["acct-1:false", validAccount({ extra: true })],
  ];
  for (const [key, body] of invalidCases) {
    await assert.rejects(() => registry.putAccount(key, body), (err) => {
      assert.ok(err instanceof BridgeError);
      assert.equal(err.code, ErrorCodes.InvalidRequest);
      assert.equal(err.status, 400);
      return true;
    });
  }
  await registry.close();
});

test("putAccount starts, reuses, rebuilds and deletes adapters", async () => {
  const { factory, created, stopped } = createFakeAdapterFactory();
  const registry = new AccountRegistry({ createAdapter: factory });
  await registry.putAccount("acct-1:false", validAccount());
  assert.equal(created.length, 1);
  assert.equal(created[0].started, true);
  assert.deepEqual(created[0].credentials, { appId: "1000000001", clientSecret: "super-secret-client" });
  assert.equal(created[0].options.sandbox, false);

  await registry.putAccount("acct-1:false", validAccount());
  assert.equal(created.length, 1, "same credentials must not rebuild adapter");

  await registry.putAccount("acct-1:false", validAccount({ client_secret: "rotated-secret" }));
  assert.equal(created.length, 2);
  assert.equal(created[0].stopped, true);
  assert.equal(stopped.length, 1);
  assert.equal(created[1].credentials.clientSecret, "rotated-secret");

  const status = registry.getStatus("acct-1:false");
  assert.equal(status.state, "connected");
  await registry.deleteAccount("acct-1:false");
  assert.equal(created[1].stopped, true);
  await registry.deleteAccount("acct-1:false");
  await assert.rejects(
    async () => registry.send(validSend()),
    (err) => err.code === ErrorCodes.AccountUnavailable && err.status === 503,
  );
  await registry.close();
});

test("getStatus returns sanitized adapter state", async () => {
  const { factory, created } = createFakeAdapterFactory();
  const registry = new AccountRegistry({
    createAdapter: factory,
    logger: { warn() {}, error() {}, info() {} },
  });
  await registry.putAccount("acct-1:false", validAccount());
  created[0].lastError = "token=abc123 secret super-secret-client";
  const status = registry.getStatus("acct-1:false");
  assert.equal(status.state, "connected");
  assert.ok(!status.last_error.includes("abc123"));
  assert.ok(!status.last_error.includes("super-secret-client"));
  assert.throws(
    () => registry.getStatus("missing:false"),
    (err) => err instanceof BridgeError && err.code === ErrorCodes.AccountUnavailable,
  );
  await registry.close();
});

test("send validates payload and missing account", async () => {
  const { factory } = createFakeAdapterFactory();
  const registry = new AccountRegistry({ createAdapter: factory });
  await registry.putAccount("acct-1:false", validAccount());
  for (const body of [
    validSend({ account_key: "bad" }),
    validSend({ target_type: "guild" }),
    validSend({ target_id: " " }),
    validSend({ target_id: "bad\u0000id" }),
    validSend({ target_id: "x".repeat(257) }),
    validSend({ text: "" }),
    validSend({ text: "x".repeat(1) + "" , timeout_seconds: 0 }),
    validSend({ timeout_seconds: 121 }),
    validSend({ extra: true }),
  ]) {
    await assert.rejects(() => registry.send(body), (err) => {
      assert.ok(err instanceof BridgeError);
      assert.equal(err.code, ErrorCodes.InvalidRequest);
      assert.equal(err.status, 400);
      return true;
    });
  }
  await assert.rejects(
    () => registry.send(validSend({ account_key: "missing:false" })),
    (err) => err.code === ErrorCodes.AccountUnavailable && err.status === 503,
  );
  await registry.close();
});

test("send enforces per-account concurrency with bridge_busy on exhausted budget", async () => {
  const { factory, created } = createFakeAdapterFactory();
  const registry = new AccountRegistry({ createAdapter: factory, maxConcurrentSendsPerAccount: 1 });
  await registry.putAccount("acct-1:false", validAccount());
  let releaseFirst;
  const firstStarted = new Promise((resolve) => {
    created[0].sendImpl = () => {
      resolve();
      return new Promise((done) => {
        releaseFirst = done;
      });
    };
  });
  const first = registry.send(validSend({ timeout_seconds: 5 }));
  await firstStarted;
  const startedAt = Date.now();
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => err instanceof BridgeError && err.code === ErrorCodes.BridgeBusy && err.status === 503,
  );
  assert.ok(Date.now() - startedAt >= 800, "busy waited for the timeout budget");
  releaseFirst();
  await first;
  await registry.close();
});

test("send rejects immediately when the per-account waiter queue is full", async () => {
  const { factory, created } = createFakeAdapterFactory();
  const registry = new AccountRegistry({ createAdapter: factory, maxConcurrentSendsPerAccount: 1 });
  await registry.putAccount("acct-1:false", validAccount());
  let releaseFirst;
  let blockFirst = true;
  const firstStarted = new Promise((resolve) => {
    created[0].sendImpl = () => {
      if (!blockFirst) return Promise.resolve();
      blockFirst = false;
      resolve();
      return new Promise((done) => {
        releaseFirst = done;
      });
    };
  });
  const first = registry.send(validSend({ timeout_seconds: 5 }));
  await firstStarted;
  const queued = [];
  for (let i = 0; i < MAX_PENDING_SENDS_PER_ACCOUNT; i += 1) {
    queued.push(registry.send(validSend({ timeout_seconds: 5 })));
  }
  const startedAt = Date.now();
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 5 })),
    (err) => err instanceof BridgeError && err.code === ErrorCodes.BridgeBusy && err.status === 503,
  );
  assert.ok(Date.now() - startedAt < 500, "queue overflow rejected without waiting for timeout");
  releaseFirst();
  await first;
  const results = await Promise.allSettled(queued);
  for (const result of results) {
    assert.equal(result.status, "fulfilled");
  }
  await registry.close();
});

test("send maps adapter errors to bridge errors and redacts messages", async () => {
  const { factory, created } = createFakeAdapterFactory();
  const logs = [];
  const registry = new AccountRegistry({
    createAdapter: factory,
    logger: { warn: (...args) => logs.push(args), error: (...args) => logs.push(args), info() {} },
  });
  await registry.putAccount("acct-1:false", validAccount());
  const adapter = created[0];
  adapter.sendImpl = async () => {
    throw new PlatformError("rejected body text super-secret-client access_token=abc123", "22009");
  };
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => {
      assert.ok(err instanceof BridgeError);
      assert.equal(err.code, ErrorCodes.PlatformError);
      assert.equal(err.status, 502);
      assert.ok(Buffer.byteLength(err.message) <= 512);
      for (const leaked of ["body", "super-secret-client", "abc123"]) {
        assert.ok(!err.message.includes(leaked));
      }
      return true;
    },
  );
  adapter.sendImpl = async () => {
    throw new TimeoutError("timed out");
  };
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => err.code === ErrorCodes.BridgeTimeout && err.status === 504,
  );
  adapter.waitReadyImpl = async () => {
    throw new AccountUnavailableError("not connected");
  };
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => err.code === ErrorCodes.AccountUnavailable && err.status === 503,
  );
  adapter.waitReadyImpl = async () => {};
  adapter.sendImpl = async () => {
    throw new Error("raw platform failure");
  };
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => err.code === ErrorCodes.PlatformError && err.status === 502,
  );
  assert.ok(!JSON.stringify(logs).includes("super-secret-client"));
  assert.ok(!JSON.stringify(logs).includes("body"));
  await registry.close();
});

test("send times out waiting for readiness or a hung adapter", async () => {
  const { factory, created } = createFakeAdapterFactory();
  const registry = new AccountRegistry({ createAdapter: factory });
  await registry.putAccount("acct-1:false", validAccount());
  created[0].waitReadyImpl = () => new Promise(() => {});
  const readyStart = Date.now();
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => err.code === ErrorCodes.BridgeTimeout && err.status === 504,
  );
  assert.ok(Date.now() - readyStart >= 800);
  created[0].waitReadyImpl = async () => {};
  created[0].sendImpl = () => new Promise(() => {});
  await assert.rejects(
    () => registry.send(validSend({ timeout_seconds: 1 })),
    (err) => err.code === ErrorCodes.BridgeTimeout && err.status === 504,
  );
  await registry.close();
});
