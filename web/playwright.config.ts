// The real seadex_scout_e2e binary in three engines. e2e/serve.ts bundles the client before it
// builds the binary, because the binary embeds the bundle.
import { defineConfig, devices } from "@playwright/test";

const port = process.env["SEADEX_SCOUT_E2E_PORT"] ?? "39118";
const origin = `https://127.0.0.1:${port}`;
// The binary's control routes (start a pass, advance its clock) listen apart from the UI port.
const controlPort = process.env["SEADEX_SCOUT_E2E_CONTROL_PORT"] ?? "39119";
// The feed's plain port, which no spec reads either.
const plainPort = process.env["SEADEX_SCOUT_E2E_PLAIN_PORT"] ?? "39120";
// /healthz and /metrics listen on a port of their own, which no spec reads.
const opsPort = process.env["SEADEX_SCOUT_E2E_OPS_PORT"] ?? "38119";

export default defineConfig({
  testDir: "e2e",
  forbidOnly: true,
  fullyParallel: false,
  // The specs share one daemon and its store.
  workers: 1,
  retries: 0,
  reporter: "list",
  outputDir: "test-results",
  use: { baseURL: origin, ignoreHTTPSErrors: true, trace: "retain-on-failure" },
  projects: [
    { name: "chromium", use: { ...devices["Desktop Chrome"], channel: "chromium" } },
    { name: "firefox", use: { ...devices["Desktop Firefox"] } },
    { name: "webkit", use: { ...devices["Desktop Safari"] } },
  ],
  webServer: {
    command: "node e2e/serve.ts",
    env: {
      LISTEN_ADDR: `127.0.0.1:${port}`,
      PLAIN_LISTEN_ADDR: `127.0.0.1:${plainPort}`,
      SEADEX_SCOUT_TEST_CONTROL_LISTEN: `127.0.0.1:${controlPort}`,
      OPS_LISTEN_ADDR: `127.0.0.1:${opsPort}`,
    },
    url: `${origin}/e2e/empty`,
    ignoreHTTPSErrors: true,
    reuseExistingServer: false,
    // A cold go build of the binary.
    timeout: 240_000,
    stdout: "pipe",
    stderr: "pipe",
    gracefulShutdown: { signal: "SIGTERM", timeout: 10_000 },
  },
});
