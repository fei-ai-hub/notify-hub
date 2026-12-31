import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";

import { AccountRegistry } from "../src/accounts.js";
import { createRequestHandler } from "../src/app.js";
import { BindSessionManager } from "../src/bindings.js";
import { ErrorCodes, PlatformError } from "../src/errors.js";

function createFakeAdapterFactory() {
  const created = [];
  const factory = (credentials, options) => {
    const adapter = {
      credentials,
      options,
      started: false,
      stopped: false,
      state: "connected",
      last_error: "",
      async start() {
        this.started = true;
      },
      async waitReady() {},
      async send() {},
      getStatus() {
        return { state: this.state, last_error: this.last_error };
      },
      getObservedTargets() {
        return {
          groups: [{ id: "group-openid-1", last_seen_at: "2026-12-31T12:00:00.000Z" }],
          c2c: [],
        };
      },
      async stop() {
        this.stopped = true;
      },
    };
    created.push(adapter);
    return adapter;
  };
  return { factory, created };
}

async function startTestServer(options = {}) {
  const { factory, created } = createFakeAdapterFactory();
  const logger = options.logger ?? { warn() {}, error() {}, info() {} };
  const registry = new AccountRegistry({
    createAdapter: options.createAdapter ?? factory,
    maxConcurrentSendsPerAccount: 4,
    logger,
  });
  const startQrConnect = options.startQrConnect ?? ((callbacks) => {
    callbacks.onQrDisplayed?.("https://q.qq.com/connect?task=test");
    return () => {};
  });
  const bindings = options.bindings ?? new BindSessionManager({ startQrConnect, logger });
  const server = http.createServer(createRequestHandler({ registry, bindings, logger }));
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  return {
    baseURL: `http://127.0.0.1:${address.port}`,
    registry,
    bindings,
    created,
    close: async () => {
      await new Promise((resolve) => server.close(resolve));
      await Promise.all([registry.close(), bindings.close()]);
    },
  };
}

const account = {
  app_id: "1000000001",
  client_secret: "super-secret-client",
  sandbox: false,
};

const sendBody = {
  account_key: "acct-1:false",
  target_type: "group",
  target_id: "group-openid",
  text: "title\nbody-secret",
  timeout_seconds: 5,
};

test("internal HTTP routes support account sync, status and send", async () => {
  const testServer = await startTestServer();
  try {
    let resp = await fetch(`${testServer.baseURL}/healthz`);
    assert.equal(resp.status, 200);
    assert.deepEqual(await resp.json(), { status: "ok" });

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/accounts/acct-1:false`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(account),
    });
    assert.equal(resp.status, 204);
    assert.equal(testServer.created.length, 1);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/accounts/acct-1:false/status`);
    assert.equal(resp.status, 200);
    assert.equal((await resp.json()).state, "connected");

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/accounts/acct-1:false/observed-targets`);
    assert.equal(resp.status, 200);
    assert.deepEqual(await resp.json(), {
      groups: [{ id: "group-openid-1", last_seen_at: "2026-12-31T12:00:00.000Z" }],
      c2c: [],
    });
    resp = await fetch(`${testServer.baseURL}/internal/qqbot/accounts/missing:false/observed-targets`);
    assert.equal(resp.status, 503);
    assert.equal((await resp.json()).error.code, ErrorCodes.AccountUnavailable);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/send`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(sendBody),
    });
    assert.equal(resp.status, 200);
    assert.deepEqual(await resp.json(), { status: "sent" });

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/accounts/acct-1:false`, { method: "DELETE" });
    assert.equal(resp.status, 204);

    resp = await fetch(`${testServer.baseURL}/does-not-exist`);
    assert.equal(resp.status, 404);
    assert.equal((await resp.json()).error.code, "not_found");

    resp = await fetch(`${testServer.baseURL}/healthz`, { method: "POST" });
    assert.equal(resp.status, 405);
    assert.equal((await resp.json()).error.code, "method_not_allowed");
  } finally {
    await testServer.close();
  }
});

test("internal HTTP supports bind session creation, polling, one-time credentials and cancellation", async () => {
  const connectors = [];
  const startQrConnect = (callbacks, options) => {
    const call = { callbacks, options, stopped: false };
    connectors.push(call);
    callbacks.onQrDisplayed?.("https://q.qq.com/connect?task=bridge-test");
    return () => {
      call.stopped = true;
    };
  };
  const testServer = await startTestServer({ startQrConnect });
  try {
    let resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions`, {
      method: "POST",
    });
    assert.equal(resp.status, 201);
    const created = await resp.json();
    assert.ok(created.id);
    assert.equal(created.qr_url, "https://q.qq.com/connect?task=bridge-test");
    assert.ok(Date.parse(created.expires_at) > Date.now());
    assert.equal(connectors[0].options.displayQrCodeToConsole, false);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions/${created.id}`);
    assert.equal(resp.status, 200);
    const pending = await resp.json();
    assert.equal(pending.status, "pending");
    assert.equal(pending.qr_url, created.qr_url);

    connectors[0].callbacks.onSuccess([
      { appId: "1000000001", appSecret: "scanned-secret-value" },
    ]);
    resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions/${created.id}`);
    assert.equal(resp.status, 200);
    const succeeded = await resp.json();
    assert.deepEqual(succeeded, {
      status: "succeeded",
      app_id: "1000000001",
      client_secret: "scanned-secret-value",
    });
    assert.equal(connectors[0].stopped, true);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions/${created.id}`);
    assert.equal(resp.status, 404);
    const expired = await resp.json();
    assert.equal(expired.error.code, ErrorCodes.BindSessionExpired);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions`, {
      method: "POST",
    });
    const second = await resp.json();
    resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions/${second.id}`, {
      method: "DELETE",
    });
    assert.equal(resp.status, 204);
    resp = await fetch(`${testServer.baseURL}/internal/qqbot/bind-sessions/${second.id}`);
    assert.equal(resp.status, 404);
    assert.equal((await resp.json()).error.code, ErrorCodes.BindSessionExpired);
  } finally {
    await testServer.close();
  }
});

test("internal HTTP rejects malformed, oversized and invalid requests", async () => {
  const testServer = await startTestServer();
  try {
    let resp = await fetch(`${testServer.baseURL}/internal/qqbot/send`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: "{bad-json",
    });
    assert.equal(resp.status, 400);
    assert.equal((await resp.json()).error.code, ErrorCodes.InvalidRequest);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/send`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: "x".repeat(64 * 1024 + 1),
    });
    assert.equal(resp.status, 413);
    assert.equal((await resp.json()).error.code, ErrorCodes.InvalidRequest);

    resp = await fetch(`${testServer.baseURL}/internal/qqbot/accounts/bad-key`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(account),
    });
    assert.equal(resp.status, 400);
    assert.equal((await resp.json()).error.code, ErrorCodes.InvalidRequest);
  } finally {
    await testServer.close();
  }
});

test("internal HTTP errors are sanitized and contain no secret or text", async () => {
  const { factory, created } = createFakeAdapterFactory();
  const logs = [];
  const logger = {
    info: (...args) => logs.push(args),
    warn: (...args) => logs.push(args),
    error: (...args) => logs.push(args),
  };
  const testServer = await startTestServer({ createAdapter: factory, logger });
  try {
    await fetch(`${testServer.baseURL}/internal/qqbot/accounts/acct-1:false`, {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(account),
    });
    created[0].send = async () => {
      throw new PlatformError(
        `platform rejected body-secret super-secret-client access_token=abc123`,
        "22009",
      );
    };
    const resp = await fetch(`${testServer.baseURL}/internal/qqbot/send`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(sendBody),
    });
    assert.equal(resp.status, 502);
    const body = await resp.text();
    assert.equal(JSON.parse(body).error.code, ErrorCodes.PlatformError);
    for (const leaked of ["body-secret", "super-secret-client", "abc123"]) {
      assert.ok(!body.includes(leaked), `response leaked ${leaked}: ${body}`);
    }
    assert.ok(Buffer.byteLength(body, "utf8") < 1024);
    assert.ok(!JSON.stringify(logs).includes("super-secret-client"));
    assert.ok(!JSON.stringify(logs).includes("body-secret"));
  } finally {
    await testServer.close();
  }
});
