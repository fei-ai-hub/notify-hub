import assert from "node:assert/strict";
import test from "node:test";

import { createQQAdapter } from "../src/adapters/qq/adapter.js";
import { mapQQSendError } from "../src/adapters/qq/errors.js";
import { AccountRegistry } from "../src/accounts.js";
import { startMockQQPlatform } from "./helpers/mock-qq-platform.js";

const APP_ID = "1000000001";
const APP_SECRET = "super-secret-client";

async function waitFor(predicate, timeoutMs = 2000, message = "condition") {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  throw new Error(`timed out waiting for ${message}`);
}

function createAdapter(mock, overrides = {}) {
  return createQQAdapter({
    appId: APP_ID,
    appSecret: APP_SECRET,
    sandbox: false,
    config: {
      apiBaseUrl: mock.apiBaseUrl,
      tokenBaseUrl: mock.tokenBaseUrl,
    },
    ...overrides,
  });
}

test("QQ adapter connects, reports connected and sends proactive group/c2c text", async () => {
  const mock = await startMockQQPlatform();
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    await adapter.waitReady({ deadline: Date.now() + 3000 });
    assert.equal(adapter.getStatus().state, "connected");

    await adapter.send({
      targetType: "group",
      targetId: "group-openid",
      text: "deploy\nversion 1",
      timeoutMs: 2000,
    });
    await adapter.send({
      targetType: "c2c",
      targetId: "user-openid",
      text: "hello user",
      timeoutMs: 2000,
    });

    assert.equal(mock.state.tokenRequests.length, 1);
    assert.equal(mock.state.tokenRequests[0].body.appId, APP_ID);
    assert.equal(mock.state.tokenRequests[0].body.clientSecret, APP_SECRET);
    assert.equal(mock.state.gatewayRequests.length, 1);
    assert.equal(mock.state.gatewayRequests[0].authorization, "QQBot mock-access-token");
    assert.equal(mock.state.identifyPayloads.length, 1);
    assert.equal(mock.state.identifyPayloads[0].token, "QQBot mock-access-token");
    assert.equal(mock.state.identifyPayloads[0].intents, 1 << 25);

    assert.equal(mock.state.sendRequests.length, 2);
    const [groupReq, c2cReq] = mock.state.sendRequests;
    assert.equal(groupReq.kind, "groups");
    assert.equal(groupReq.targetId, "group-openid");
    assert.deepEqual(groupReq.body, { content: "deploy\nversion 1", msg_type: 0 });
    assert.equal(c2cReq.kind, "users");
    assert.equal(c2cReq.targetId, "user-openid");
    assert.deepEqual(c2cReq.body, { content: "hello user", msg_type: 0 });
    assert.equal(groupReq.headers.authorization, "QQBot mock-access-token");
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter waitReady times out when gateway never becomes ready", async () => {
  const mock = await startMockQQPlatform();
  mock.suppressReady = true;
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    const startedAt = Date.now();
    await assert.rejects(
      () => adapter.waitReady({ deadline: Date.now() + 100 }),
      (err) => err?.name === "TimeoutError" || err?.kind === "timeout",
    );
    assert.ok(Date.now() - startedAt >= 80);
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter maps platform errors and redacts secret, token, text and target", async () => {
  const mock = await startMockQQPlatform();
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    await adapter.waitReady({ deadline: Date.now() + 3000 });
    mock.sendHandler = async (_req, res) => {
      const body = JSON.stringify({
        code: 22009,
        message:
          "rejected text line-secret super-secret-client access_token=mock-access-token target-openid",
      });
      res.writeHead(400, { "content-type": "application/json" });
      res.end(body);
    };
    await assert.rejects(
      () =>
        adapter.send({
          targetType: "c2c",
          targetId: "target-openid",
          text: "title\nline-secret",
          timeoutMs: 2000,
        }),
      (err) => {
        assert.equal(err?.kind, "platform_error");
        assert.equal(String(err?.code), "22009");
        assert.ok(Buffer.byteLength(err.message, "utf8") <= 512);
        for (const leaked of [
          "line-secret",
          APP_SECRET,
          "mock-access-token",
          "target-openid",
        ]) {
          assert.ok(!err.message.includes(leaked), `leaked ${leaked}: ${err.message}`);
        }
        return true;
      },
    );
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter maps slow sends to timeout and actually aborts the SDK request", async () => {
  const mock = await startMockQQPlatform();
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    await adapter.waitReady({ deadline: Date.now() + 3000 });
    mock.sendHandler = async (_req, res) => {
      await new Promise((resolve) => setTimeout(resolve, 300));
      if (res.destroyed) return;
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ id: "late" }));
    };
    const startedAt = Date.now();
    await assert.rejects(
      () =>
        adapter.send({
          targetType: "c2c",
          targetId: "user-openid",
          text: "slow body",
          timeoutMs: 80,
        }),
      (err) => err?.name === "TimeoutError" || err?.kind === "timeout",
    );
    assert.ok(Date.now() - startedAt < 250);
    await waitFor(() => mock.state.abortedRequests >= 1, 500, "SDK request abort");
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter encodes target id path segments and prevents path injection", async () => {
  const mock = await startMockQQPlatform();
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    await adapter.waitReady({ deadline: Date.now() + 3000 });
    const malicious = "group/../?x#y%";
    await adapter.send({
      targetType: "group",
      targetId: malicious,
      text: "safe body",
      timeoutMs: 2000,
    });
    assert.equal(mock.state.sendRequests.length, 1);
    const record = mock.state.sendRequests[0];
    assert.equal(record.kind, "groups");
    assert.equal(record.targetId, malicious);
    assert.ok(record.path.includes("%2F"), `slash not encoded: ${record.path}`);
    assert.ok(record.path.includes("%2E%2E"), `dot segment not encoded: ${record.path}`);
    assert.ok(record.path.includes("%3F"), `query not encoded: ${record.path}`);
    assert.ok(record.path.includes("%23"), `fragment fragment not encoded: ${record.path}`);
    assert.ok(!record.path.includes("?x"), `query leaked into path: ${record.path}`);
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter maps SDK HTTP client timeout ApiErrors to timeout errors", () => {
  const error = mapQQSendError(
    {
      name: "ApiError",
      httpStatus: 0,
      message: "Request timeout [/v2/groups/gid/messages]: exceeded 35000ms",
    },
    { secret: APP_SECRET, text: "body", targetId: "gid" },
  );
  assert.equal(error.name, "TimeoutError");
  assert.equal(error.kind, "timeout");
});

test("QQ adapter records sanitized disconnected status on startup failure", async () => {
  const mock = await startMockQQPlatform();
  mock.tokenFailure = {
    status: 500,
    body: {
      message: `invalid credentials ${APP_SECRET} access_token=leak-token`,
    },
  };
  const adapter = createAdapter(mock);
  try {
    let startError;
    try {
      await adapter.start();
    } catch (error) {
      startError = error;
    }
    assert.ok(startError, "start() should reject on token failure");
    assert.ok(!String(startError.message).includes(APP_SECRET));
    await waitFor(() => adapter.getStatus().state === "disconnected", 1000, "disconnected status");
    const status = adapter.getStatus();
    assert.equal(status.state, "disconnected");
    assert.ok(status.last_error);
    assert.ok(!status.last_error.includes(APP_SECRET));
    assert.ok(!status.last_error.includes("leak-token"));
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter reports disconnected with sanitized error when gateway closes fatally", async () => {
  const mock = await startMockQQPlatform();
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    await adapter.waitReady({ deadline: Date.now() + 3000 });
    mock.closeConnections(4914, `offline ${APP_SECRET}`);
    await waitFor(() => adapter.getStatus().state === "disconnected", 1500, "fatal close");
    const status = adapter.getStatus();
    assert.equal(status.state, "disconnected");
    if (status.last_error) {
      assert.ok(!status.last_error.includes(APP_SECRET));
    }
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter captures recent group and c2c targets without treating member_openid as c2c", async () => {
  const mock = await startMockQQPlatform();
  const adapter = createAdapter(mock);
  try {
    const startPromise = adapter.start();
    startPromise.catch(() => {});
    await adapter.waitReady({ deadline: Date.now() + 3000 });
    assert.deepEqual(adapter.getObservedTargets(), { groups: [], c2c: [] });

    mock.sendEvent("GROUP_AT_MESSAGE_CREATE", {
      id: "group-message-1",
      content: "message-body-secret",
      timestamp: "2026-12-31T12:00:00+08:00",
      author: { member_openid: "member-openid-1" },
      group_openid: "group-openid-1",
      message_type: 0,
    });
    mock.sendEvent("C2C_MESSAGE_CREATE", {
      id: "c2c-message-1",
      content: "c2c-body-secret",
      timestamp: "2026-12-31T12:00:01+08:00",
      author: { user_openid: "user-openid-1" },
      message_type: 0,
    });
    await waitFor(
      () => adapter.getObservedTargets().groups.length === 1 &&
        adapter.getObservedTargets().c2c.length === 1,
      2000,
      "observed targets captured",
    );
    const targets = adapter.getObservedTargets();
    assert.equal(targets.groups[0].id, "group-openid-1");
    assert.equal(targets.c2c[0].id, "user-openid-1");
    assert.equal(JSON.stringify(targets).includes("member-openid-1"), false);
    assert.equal(JSON.stringify(targets).includes("message-body-secret"), false);
    assert.equal(JSON.stringify(targets).includes("c2c-body-secret"), false);
    assert.ok(!Number.isNaN(Date.parse(targets.groups[0].last_seen_at)));
  } finally {
    await adapter.stop();
    await mock.close();
  }
});

test("QQ adapter works through AccountRegistry and stop closes its websocket", async () => {
  const mock = await startMockQQPlatform();
  const registry = new AccountRegistry({
    createAdapter: (credentials, { sandbox, config }) =>
      createQQAdapter({
        appId: credentials.appId,
        appSecret: credentials.clientSecret,
        sandbox,
        config,
      }),
    adapterConfig: {
      apiBaseUrl: mock.apiBaseUrl,
      tokenBaseUrl: mock.tokenBaseUrl,
    },
  });
  try {
    await registry.putAccount("acct-1:false", {
      app_id: APP_ID,
      client_secret: APP_SECRET,
      sandbox: false,
    });
    await waitFor(() => registry.getStatus("acct-1:false").state === "connected", 3000, "connected");
    await registry.send({
      account_key: "acct-1:false",
      target_type: "group",
      target_id: "group-openid",
      text: "title\nbody",
      timeout_seconds: 2,
    });
    assert.equal(mock.state.sendRequests.length, 1);
    await registry.deleteAccount("acct-1:false");
    await waitFor(() => mock.state.openSockets.size === 0, 1500, "websocket close");
    assert.throws(() => registry.getStatus("missing:false"), /account is not loaded/);
  } finally {
    await registry.close();
    await mock.close();
  }
});
