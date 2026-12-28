// playwright.config.ts's web server: bundles the client, builds the seadex_scout_e2e binary,
// which embeds that bundle, and runs it with its state in a fresh directory that a SIGTERM or
// the binary's own exit removes.
import { execFileSync, spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const repo = fileURLToPath(new URL("../../", import.meta.url));
const work = mkdtempSync(join(tmpdir(), "seadex-scout-e2e-"));
const binary = join(work, "seadex-scout");
const config = join(work, "config");
mkdirSync(config);

function cleanup(): void {
  rmSync(work, { recursive: true, force: true });
}

try {
  execFileSync("go", ["generate", "./internal/webui/..."], { cwd: repo, stdio: "inherit" });
  execFileSync("go", ["build", "-tags", "seadex_scout_e2e", "-o", binary, "./cmd/seadex-scout"], {
    cwd: repo,
    stdio: "inherit",
  });
} catch (e: unknown) {
  cleanup();
  throw e;
}

const child = spawn(binary, [], {
  env: { ...process.env, SEADEX_SCOUT_TEST_CONFIG_DIR: config },
  stdio: ["ignore", "inherit", "inherit"],
});
for (const signal of ["SIGTERM", "SIGINT"] as const) {
  process.on(signal, () => {
    child.kill("SIGTERM");
  });
}
child.on("exit", (code, signal) => {
  cleanup();
  process.exit(code ?? (signal === "SIGTERM" ? 0 : 1));
});
