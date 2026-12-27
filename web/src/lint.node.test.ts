import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { ESLint } from "eslint";
import tseslint from "typescript-eslint";
import { describe, expect, it } from "vitest";

const root = fileURLToPath(new URL(".", import.meta.url));

// The fixtures are linted as text at a virtual path, so they need no tsconfig: type-aware
// parsing is switched off, and only the rule under test reports.
function linter(rule: string): ESLint {
  return new ESLint({
    cwd: root,
    overrideConfig: [{ files: ["**/*.ts"], ...tseslint.configs.disableTypeChecked }],
    ruleFilter: ({ ruleId }) => ruleId === rule,
  });
}

const eslint = linter("no-restricted-syntax");

async function refusals(fixture: string, at: string): Promise<string[]> {
  const code = readFileSync(join(root, "test/fixtures/lint", fixture), "utf8");
  const [result] = await eslint.lintText(code, { filePath: join(root, at) });
  return (result?.messages ?? []).map((m) => m.message);
}

// Each refusal is named by a word its message must hold, in source order.
const cases: [fixture: string, refused: string[]][] = [
  ["fetch-call.ts", ["fetch", "/api/"]],
  ["global-fetch.ts", ["fetch"]],
  ["event-source.ts", ["EventSource"]],
  ["api-literal.ts", ["/api/"]],
  ["api-template.ts", ["/api/"]],
];

describe("the API-only-through-wire rule", () => {
  for (const [fixture, refused] of cases) {
    it(`refuses ${fixture} outside src/api/`, async () => {
      const messages = await refusals(fixture, "screens/library.ts");
      expect(messages).toHaveLength(refused.length);
      refused.forEach((word, i) => {
        expect(messages[i]).toContain(word);
      });
    });

    it(`accepts ${fixture} inside src/api/`, async () => {
      expect(await refusals(fixture, "api/client.ts")).toEqual([]);
    });
  }

  it("accepts a path that does not start with /api/", async () => {
    expect(await refusals("not-api.ts", "screens/library.ts")).toEqual([]);
  });

  it("accepts a test file's fake API path", async () => {
    expect(await refusals("fetch-call.ts", "screens/library.test.ts")).toEqual([]);
  });

  it("refuses markup parsed from a string by setHTMLUnsafe or parseHTMLUnsafe", async () => {
    const [result] = await eslint.lintText(
      'declare const node: Element;\nnode.setHTMLUnsafe("<b>x</b>");\nDocument.parseHTMLUnsafe("<b>x</b>");\nexport {};\n',
      { filePath: join(root, "screens/library.ts") },
    );
    expect(result?.messages.map((m) => m.message)).toEqual([
      expect.stringContaining("setHTMLUnsafe is banned"),
      expect.stringContaining("parseHTMLUnsafe is banned"),
    ]);
  });

  it("keeps the package's other restrictions inside src/api/", async () => {
    const [result] = await eslint.lintText('document.body.innerHTML = "<b>x</b>";\n', {
      filePath: join(root, "api/client.ts"),
    });
    expect(result?.messages.map((m) => m.message)).toEqual([expect.stringContaining("innerHTML")]);
  });
});

describe("stylesheet imports", () => {
  const lint = async (code: string, at: string): Promise<string[]> => {
    const eslint = new ESLint({
      cwd: root,
      overrideConfig: [{ files: ["**/*.ts"], ...tseslint.configs.disableTypeChecked }],
      ruleFilter: ({ ruleId }) =>
        ruleId === "@cplieger/ui/no-own-sheet" || ruleId === "no-restricted-syntax",
    });
    const [result] = await eslint.lintText(code, { filePath: join(root, at) });
    return (result?.messages ?? []).map((m) => m.ruleId ?? `fatal: ${m.message}`);
  };

  it.each([
    'import "./css/01-app.css";\n',
    'import sheet from "./x.css?inline";\nexport { sheet };\n',
    'await import("./x.css");\nexport {};\n',
    "await import(`./x.css`);\nexport {};\n",
    'import "./x.pcss";\n',
    "await import(`./x.scss?inline`);\nexport {};\n",
    "await import(`./themes/${name}.css`);\nexport {};\n",
  ])("refuses %s in a module of v3's", async (code) => {
    expect(await lint(code, "screens/library.ts")).toEqual(["@cplieger/ui/no-own-sheet"]);
  });

  it.each([
    'import.meta.glob("./themes/*.css", { eager: true });\nexport {};\n',
    'import.meta.glob(["./a.scss"]);\nexport {};\n',
    "import.meta.glob(`./themes/*.css`);\nexport {};\n",
    'import.meta.glob("./data/*.json");\nexport {};\n',
  ])("refuses %s in a module of v3's, naming esbuild", async (code) => {
    const [result] = await eslint.lintText(code, { filePath: join(root, "screens/library.ts") });
    expect(result?.messages.map((m) => m.message)).toEqual([expect.stringContaining("esbuild")]);
  });

  it("passes a test's import.meta.glob of JSON goldens", async () => {
    expect(
      await lint(
        'const goldens = import.meta.glob("../../../internal/wire/testdata/*.json", { eager: true });\nexport { goldens };\n',
        "screens/library.test.ts",
      ),
    ).toEqual([]);
  });

  it.each(["@cplieger/ui/theme", "@cplieger/reactive/signal", "./css-names.js"])(
    "passes a module import of %s",
    async (specifier) => {
      expect(
        await lint(`import { x } from "${specifier}";\nexport { x };\n`, "screens/library.ts"),
      ).toEqual([]);
    },
  );
});
