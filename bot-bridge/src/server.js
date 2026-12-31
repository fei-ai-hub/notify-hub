import http from "node:http";
import { pathToFileURL } from "node:url";

import { AccountRegistry } from "./accounts.js";
import { createRequestHandler } from "./app.js";
import { BindSessionManager } from "./bindings.js";
import { loadConfig } from "./config.js";

export async function startServer({
  env = process.env,
  createAdapter,
  startQrConnect,
  logger = console,
} = {}) {
  const config = loadConfig(env);
  let adapterFactory = createAdapter;
  if (!adapterFactory) {
    const { createQQAdapter } = await import("./adapters/qq/adapter.js");
    adapterFactory = (credentials, { sandbox, config: adapterConfig }) =>
      createQQAdapter({
        appId: credentials.appId,
        appSecret: credentials.clientSecret,
        sandbox,
        config: adapterConfig,
      });
  }
  const registry = new AccountRegistry({
    createAdapter: adapterFactory,
    maxConcurrentSendsPerAccount: config.maxConcurrentSendsPerAccount,
    logger,
    adapterConfig: {
      apiBaseUrl: config.apiBaseUrl,
      tokenBaseUrl: config.tokenBaseUrl,
    },
  });
  const bindings = new BindSessionManager({ startQrConnect, logger });
  const server = http.createServer(createRequestHandler({ registry, bindings, logger }));
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(config.port, "0.0.0.0", resolve);
  });

  let closing = false;
  async function shutdown() {
    if (closing) return;
    closing = true;
    await new Promise((resolve) => server.close(resolve));
    await Promise.all([registry.close(), bindings.close()]);
  }
  return { server, registry, bindings, config, shutdown };
}

async function main() {
  let running;
  try {
    running = await startServer();
  } catch (error) {
    console.error("bot-bridge failed to start:", error?.message || error);
    process.exit(1);
  }
  console.log(`bot-bridge listening on 0.0.0.0:${running.config.port}`);
  let stopping = false;
  const stop = async () => {
    if (stopping) return;
    stopping = true;
    try {
      await running.shutdown();
      process.exit(0);
    } catch {
      process.exit(1);
    }
  };
  process.on("SIGTERM", stop);
  process.on("SIGINT", stop);
}

const entry = process.argv[1] ? pathToFileURL(process.argv[1]).href : "";
if (entry && import.meta.url === entry) {
  main();
}
