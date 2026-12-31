import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";

import { AccountRegistry } from "../src/accounts.js";
import { createRequestHandler } from "../src/app.js";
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
  const registry = new AccountRegistry({
    createAdapter: options.createAdapter ?? factory,
    maxConcurrentSendsPerAccount: 4,
    logger: options.logger ?? { warn() {}, error() {}, info() {} },
  });
  const server = http.createServer(createRequestHandler({ registry, logger: options.logger }));
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  return {
    baseURL: `http://127.0.0.1:${address.port}`,
    registry,
    created,
    close: async () => {
      await new Promise((resolve) => server.close(resolve));
      await registry.close();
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
