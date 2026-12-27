// A file runs in headless Chromium unless named `.node.test.ts` (Node), `.touch.test.ts` (a page
// that is a touch device from creation), `.pointer.test.ts` (a page of its own for the real
// mouse) or `.style.test.ts` (given the stylesheet webbundle builds), the marotte project split.
// `channel: "chromium"` is the full browser, not headless-shell:
// `npx playwright install --with-deps chromium`.
import { configDefaults, defineConfig, type TestProjectInlineConfiguration } from "vitest/config";
import { playwright } from "@vitest/browser-playwright";

// A project's `exclude` replaces the root one, so every project carries the whole list.
const sharedExclude = [...configDefaults.exclude, "**/.stryker-tmp/**"];

// Touch emulation switched on inside a page leaves headless Chromium reporting no pointer at all,
// so a coarse-pointer test needs a context created with `hasTouch`.
function browserProject(
  name: string,
  include: string[],
  exclude: string[],
  hasTouch = false,
  globalSetup: string[] = [],
): TestProjectInlineConfiguration {
  return {
    extends: true,
    test: {
      name,
      include,
      exclude,
      globalSetup,
      setupFiles: ["./src/test-support/check-dom-setup.ts"],
      isolate: true,
      browser: {
        enabled: true,
        headless: true,
        provider: playwright({
          ...(hasTouch ? { contextOptions: { hasTouch } } : {}),
          launchOptions: {
            channel: "chromium",
            // Past about 49 test files in one session Chromium drops animation frames to ~1 Hz.
            args: ["--disable-frame-rate-limit"],
          },
        }),
        instances: [{ browser: "chromium" }],
        viewport: { width: 1280, height: 720 },
        screenshotFailures: false,
      },
    },
  };
}

export default defineConfig({
  server: {
    // The Go wire goldens the tests decode and the OpenAPI document the label tests read.
    fs: { allow: [".", "../internal/wire/testdata", "../internal/wirespec/openapi.gen.json"] },
  },
  test: {
    projects: [
      {
        extends: true,
        test: {
          name: "node",
          environment: "node",
          pool: "threads",
          isolate: true,
          include: ["**/*.node.test.ts"],
          exclude: sharedExclude,
        },
      },
      browserProject(
        "browser",
        ["**/*.test.ts"],
        [
          ...sharedExclude,
          "**/*.node.test.ts",
          "**/*.touch.test.ts",
          "**/*.pointer.test.ts",
          "**/*.style.test.ts",
        ],
      ),
      browserProject("browser-style", ["**/*.style.test.ts"], sharedExclude, false, [
        "./src/test-support/built-sheet.ts",
      ]),
      browserProject("browser-pointer", ["**/*.pointer.test.ts"], sharedExclude),
      browserProject("browser-touch", ["**/*.touch.test.ts"], sharedExclude, true),
    ],
    maxWorkers: 2,
    passWithNoTests: false,
    allowOnly: false,
    globals: false,
    expect: { requireAssertions: true },
    clearMocks: true,
    mockReset: true,
    restoreMocks: true,
    unstubEnvs: true,
    unstubGlobals: true,
    retry: process.env["CI"] ? 1 : 0,
    testTimeout: 20000,
    sequence: { shuffle: { files: false, tests: false }, concurrent: false, hooks: "stack" },
    setupFiles: ["./src/fc-strict-setup.ts"],
    chaiConfig: { truncateThreshold: 0, showDiff: true, includeStack: true },
  },
});
