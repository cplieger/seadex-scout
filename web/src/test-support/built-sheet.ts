// The browser-style project's globalSetup: bundles the client with webbundle, as the image and
// e2e/serve.ts do, and hands the built stylesheet and the system stylesheet it starts with to
// the tests, which cannot read files. The system stylesheet comes from webbundle's cmd/style,
// which builds one file exactly as a style entry is built, so the two compare rule for rule.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import type { TestProject } from "vitest/node";

declare module "vitest" {
  export interface ProvidedContext {
    builtSheet: string;
    systemSheet: string;
  }
}

const repo = fileURLToPath(new URL("../../../", import.meta.url));
const src = join(repo, "web");
const distDir = join(repo, "internal/webui/dist");

interface BundleEntry {
  name: string;
  kind: string;
  path: string;
}

export default function setup(project: TestProject): void {
  execFileSync("go", ["generate", "./internal/webui/..."], { cwd: repo, stdio: "inherit" });
  const bundle = JSON.parse(readFileSync(join(distDir, "bundle.json"), "utf8")) as {
    entries?: BundleEntry[];
  };
  const style = bundle.entries?.find((e) => e.name === "app" && e.kind === "style")?.path;
  if (style === undefined) {
    throw new Error("bundle.json names no app style entry");
  }
  project.provide("builtSheet", readFileSync(join(distDir, style), "utf8"));
  project.provide(
    "systemSheet",
    execFileSync(
      "go",
      [
        "run",
        "github.com/cplieger/go/webbundle/cmd/style",
        "-src",
        src,
        "node_modules/@cplieger/ui/css/system.css",
      ],
      { cwd: repo, encoding: "utf8" },
    ),
  );
}
