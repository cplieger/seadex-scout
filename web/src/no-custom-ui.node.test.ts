import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { checkCSS, checkSeeds } from "@cplieger/ui/testing";
import { ESLint } from "eslint";
import { HtmlValidate, StaticConfigLoader } from "html-validate";
import tseslint from "typescript-eslint";
import { describe, expect, it } from "vitest";

const root = fileURLToPath(new URL(".", import.meta.url));

// Each source is linted as text at a module path through the real config, so the preset's files
// and ignores are the ones under test; the ui rules read no types.
function linter(keep: (ruleId: string) => boolean): ESLint {
  return new ESLint({
    cwd: root,
    overrideConfig: [{ files: ["**/*.ts"], ...tseslint.configs.disableTypeChecked }],
    ruleFilter: ({ ruleId }) => keep(ruleId),
  });
}

const ui = linter((id) => id.startsWith("@cplieger/ui/"));

async function uiRules(code: string, at = "screens/fixture.ts"): Promise<string[]> {
  const [result] = await ui.lintText(code, { filePath: join(root, at) });
  return (result?.messages ?? []).map((m) => m.ruleId ?? `fatal: ${m.message}`);
}

const head = `import * as dom from "@cplieger/reactive/dom";
import { el } from "@cplieger/reactive/dom";
declare const node: HTMLElement, bar: HTMLElement, step: HTMLElement, items: HTMLElement[];
declare const k: string, name: string, tone: string, attr: string, s: string, prop: string;
declare const className: string, style: string, v: string, i: number, x: unknown;
declare const on: boolean, a: boolean, b: boolean, props: Record<string, string>;
declare const VERDICT: Record<string, string>, defaults: object, options: object;
declare const anchor: HTMLAnchorElement, frame: HTMLIFrameElement;
declare const sheet: CSSStyleSheet, shadow: ShadowRoot;
export {};
`;

// The writes whose class, style or sheet the source spells; a write the source cannot spell is
// rendered and read by checkDOM in no-custom-ui.test.ts.
const refused: [code: string, rule: string][] = [
  ['el("div", { class: "sx-card" });', "known-class"],
  ['el("div", { CLASS: "sx-card" });', "known-class"],
  ['el("div", { "\\u0063lass": "sx-card" });', "known-class"],
  ['el("div", { class: on ? "cp-stack" : "sx-card" });', "known-class"],
  ['dom.el("div", { class: "sx-card" });', "known-class"],
  ['const make = el; make("div", { class: "sx-card" });', "known-class"],
  ['node.className = "cp-card-fancy";', "known-class"],
  ['node.className += " sx-card";', "known-class"],
  ['node["className"] = "sx-card";', "known-class"],
  ['node.classList.add("sx-card");', "known-class"],
  ['node.setAttribute("class", "sx-card");', "known-class"],
  ['node.setAttribute("CLASS", "sx-card");', "known-class"],
  ['el("p", { style: "color: red" });', "no-inline-style"],
  ['el("p", { STYLE: "color: red" });', "no-inline-style"],
  ['el("p", { "st\\u0079le": "color: red" });', "no-inline-style"],
  ['el("p", { style });', "no-inline-style"],
  ['dom.el("p", { style });', "no-inline-style"],
  ['const make = el; make("p", { style });', "no-inline-style"],
  ['node.style.color = "red";', "no-inline-style"],
  ['node.style.cssText = "color: red";', "no-inline-style"],
  ['node.style = "color: red";', "no-inline-style"],
  ['node.style["color"] = "red";', "no-inline-style"],
  ['node.st\\u0079le.color = "red";', "no-inline-style"],
  ['node.style.setProperty("gap", "1rem");', "no-inline-style"],
  ['bar.style.setProperty("--cp-progress-from", "red");', "no-inline-style"],
  ['bar.style.setProperty("--cp-progress", "40%");', "no-inline-style"],
  ['bar.style.setProperty(`--cp-progress`, "40%");', "no-inline-style"],
  ['node.style.setProperty(name, "1rem");', "no-inline-style"],
  ['bar.style["setProperty"]("--cp-progress", "40%");', "no-inline-style"],
  ['bar["style"].setProperty("--cp-progress", "40%");', "no-inline-style"],
  ['node["style"].color = "red";', "no-inline-style"],
  ['node["st\\u0079le"].color = "red";', "no-inline-style"],
  ['node[`style`] = "color: red";', "no-inline-style"],
  ['Object.assign(node.style, { color: "red" });', "no-inline-style"],
  ["Object.assign(node.style, x);", "no-inline-style"],
  ['Object.assign(node["style"], x);', "no-inline-style"],
  ['node.setAttribute("style", "color: red");', "no-inline-style"],
  ['node.setAttribute("STYLE", "color: red");', "no-inline-style"],
  ['node.setAttribute(`style`, "color: red");', "no-inline-style"],
  ['node["setAttribute"]("style", "color: red");', "no-inline-style"],
  ['node.setAttributeNS(null, "style", "color: red");', "no-inline-style"],
  ['document.createElement("style");', "no-own-sheet"],
  ['node.attributeStyleMap.set("color", "red");', "no-inline-style"],
  ["new CSSStyleSheet();", "no-own-sheet"],
  ['sheet.replaceSync("p { gap: 1rem }");', "no-own-sheet"],
  ['document.styleSheets[0]?.insertRule("p { gap: 1rem }");', "no-own-sheet"],
  ["document.adoptedStyleSheets = [sheet];", "no-own-sheet"],
  ["shadow.adoptedStyleSheets = [];", "no-own-sheet"],
  ["document.adoptedStyleSheets.push(sheet);", "no-own-sheet"],
];

const passed: string[] = [
  'el("div", { class: "cp-stack" });',
  'el("div", { className: "cp-stack cp-cluster" });',
  'el("div", { "\\u0063lass": "cp-stack" });',
  'el("div", { class: on ? "cp-stack" : "cp-cluster" });',
  'el("div", { class: a ? "cp-stack" : b ? "cp-cluster" : "cp" });',
  'el("div", { class: on ? "cp-stack" : undefined });',
  'const c = "cp-stack"; el("div", { class: c });',
  'const p = { className: "cp-stack" } as const; el("div", p);',
  'el("p", null, name);',
  'el("p", undefined, name);',
  'el("p", { "data-state": s, "aria-label": name, onclick: () => undefined });',
  'node.classList.add("cp-stack", "cp-cluster");',
  'node.classList.remove("cp-stack");',
  'node.classList.toggle("cp-stack", on);',
  'node.classList.replace("cp-stack", "cp-cluster");',
  'document.documentElement.classList.add("cp");',
  'node.setAttribute("class", "cp-stack");',
  'node.setAttribute("aria-busy", "true");',
  'node.setAttribute(`aria-busy`, "true");',
  'step.style.setProperty("--cp-track-at", "60%");',
  "const merged = Object.assign({}, defaults, options);",
  'Object.assign(node.dataset, { state: "open" });',
  "const first = items[i];",
  "const label = VERDICT[v];",
  'const percent = new Intl.NumberFormat("en", { style: "percent" });',
  'node.hidden = true; node.dataset["state"] = "open";',
  'anchor.relList.add("noopener");',
  'frame.sandbox.add("allow-scripts");',
  "const rel = anchor.relList.contains(s);",
];

describe("the ui preset over v3's modules", () => {
  it.each(refused)("refuses %s", async (code, rule) => {
    expect(await uiRules(head + code)).toEqual([`@cplieger/ui/${rule}`]);
  });

  it.each(passed)("passes %s", async (code) => {
    expect(await uiRules(head + code)).toEqual([]);
  });

  it.each(["main.ts", "data/fixture.ts", "screens/library/fixture.ts"])(
    "reads a module at %s",
    async (at) => {
      expect(await uiRules(`${head}el("div", { class: "sx-card" });`, at)).toEqual([
        "@cplieger/ui/known-class",
      ]);
    },
  );
});

describe("the markup sinks", () => {
  const sinks = linter((id) => id === "no-restricted-syntax");

  // A closed shadow root is out of checkDOM's reach, so these renders are refused at their sink.
  it.each([
    "declarative-element",
    "declarative-parse",
    "declarative-shadow",
    "shadow-attribute-node",
  ])("refuses the closed-root fixture %s", async (name) => {
    const code = readFileSync(join(root, `test/fixtures/dom/${name}.ts`), "utf8");
    const [result] = await sinks.lintText(code, { filePath: join(root, "screens/fixture.ts") });
    expect(result?.messages.map((m) => m.message)).toEqual([
      expect.stringMatching(/^(setHTMLUnsafe|parseHTMLUnsafe) is banned/),
    ]);
  });
});

// The stylesheet as webbundle reads it: app.css with its relative import replaced by the slice.
function builtSource(): string {
  return readFileSync(join(root, "app.css"), "utf8").replace(
    '@import "./css/01-app.css";',
    readFileSync(join(root, "css/01-app.css"), "utf8"),
  );
}

describe("v3's stylesheet", () => {
  it("bundles the system stylesheet, then css/01-app.css alone", () => {
    const imports = [
      ...readFileSync(join(root, "app.css"), "utf8").matchAll(/@import\s+"([^"]+)"/g),
    ].map((m) => m[1]);
    expect(imports).toEqual(["@cplieger/ui/css/system", "./css/01-app.css"]);
    expect(readdirSync(join(root, "css")).filter((n) => n.endsWith(".css"))).toEqual([
      "01-app.css",
    ]);
  });

  it("holds the seed block alone", () => {
    expect(checkCSS(builtSource())).toEqual([]);
    expect(checkCSS(readFileSync(join(root, "css/01-app.css"), "utf8"))).toEqual([]);
  });

  it("draws every colour of its seeds inside sRGB and over the contrast floor", () => {
    expect(checkSeeds(builtSource())).toEqual([]);
  });

  it.each([
    [".sx-card {\n  gap: 1rem;\n}\n", ".sx-card"],
    [":root {\n  --sx-gap: 1rem;\n}\n", ":root"],
    [":root {\n  color: #3372bf;\n}\n", ":root"],
    ['[data-series="3"] {\n  --cp-accent-h: 30;\n}\n', '[data-series="3"]'],
    ["@media (width >= 40rem) {\n  :root {\n    --cp-accent-h: 30;\n  }\n}\n", "@media"],
    [":root {\n  --cp-radius-control: 0;\n}\n", ":root"],
    [":root {\n  --cp-accent-h: 255 !important;\n}\n", ":root"],
    ['[data-cp-icon="circle-x"] {\n  mask: none;\n}\n', '[data-cp-icon="circle-x"]'],
    [
      '[data-cp-icon="circle-x"] {\n  --cp-icon-image: url("@cplieger/ui/icons/svg/circle-x.svg");\n}\n',
      '[data-cp-icon="circle-x"]',
    ],
    [
      '[data-cp-icon="triangle-alert"] {\n  --cp-icon-image: url("../node_modules/@cplieger/ui/icons/svg/triangle-alert.svg");\n}\n',
      '[data-cp-icon="triangle-alert"]',
    ],
  ])("refuses the slice %s", (css, where) => {
    expect(checkCSS(css)).toEqual([expect.objectContaining({ rule: "css", where })]);
  });

  it.each([":root {\n  --cp-accent-c: 0.137;\n}\n", ":root {\n  --cp-accent-c: .137;\n}\n"])(
    "passes the seed %s",
    (css) => {
      expect(checkCSS(css)).toEqual([]);
    },
  );
});

describe("html-validate", () => {
  it("refuses a style attribute", async () => {
    const config = JSON.parse(readFileSync(join(root, "../.htmlvalidate.json"), "utf8")) as Record<
      string,
      unknown
    >;
    delete config["$schema"];
    const validator = new HtmlValidate(new StaticConfigLoader(config));
    const page =
      '<!doctype html>\n<html lang="en">\n<head>\n<title>x</title>\n</head>\n<body>\n<main>\n<p style="color: red">x</p>\n</main>\n</body>\n</html>\n';
    const report = await validator.validateString(page, "fixture.html");
    expect(report.results.flatMap((r) => r.messages.map((m) => m.ruleId))).toEqual([
      "no-inline-style",
    ]);
  });
});
