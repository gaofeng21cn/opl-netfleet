import { spawn } from "node:child_process";
import { createDevSeededApp, DEV_SEED_IDENTITY } from "./dev-seed.js";
import { createCloudServer, installGracefulShutdown } from "./server.js";
import { SqliteStore } from "./store.js";

async function runDev() {
  const apiHost = "127.0.0.1";
  const apiPort = Number(process.env.PORT ?? 8788);
  const env: NodeJS.ProcessEnv = {
    ...process.env,
    NODE_ENV: "development",
    OPL_NETFLEET_DEV_SEED: "1",
    OPL_NETFLEET_CLOUD_SECURE_COOKIE: "0",
  };
  process.env.OPL_NETFLEET_CLOUD_SECURE_COOKIE = "0";

  const store = new SqliteStore(
    env.OPL_NETFLEET_CLOUD_SQLITE_FILE ?? ":memory:",
  );
  const app = await createDevSeededApp(store, env, apiHost);
  const server = createCloudServer(app);
  installGracefulShutdown(server, app);

  await new Promise<void>((resolve) => {
    server.listen(apiPort, apiHost, () => resolve());
  });

  console.log(
    `[netfleet-dev] Seeded API listening on http://${apiHost}:${apiPort} (login: ${DEV_SEED_IDENTITY.email} / password: netfleet-dev, or bearer token: dev-seed-token)`,
  );

  if (env.OPL_NETFLEET_DEV_API_ONLY === "1") {
    return;
  }

  const vite = spawn("npx", ["vite", "--host", "127.0.0.1", "--port", "5173"], {
    stdio: "inherit",
    env,
  });

  vite.on("exit", (code) => {
    server.close();
    void app.close().finally(() => {
      process.exit(code ?? 0);
    });
  });
}

void runDev().catch((err) => {
  console.error("[netfleet-dev] Failed to start:", err);
  process.exit(1);
});
