// The shared ruleset is ./eslint.config.base.mjs, synced from cplieger/ci;
// this file adds seadex-scout's deltas.
import ui from "@cplieger/ui/eslint";
import tseslint from "typescript-eslint";

import baseConfig from "./eslint.config.base.mjs";

// No markup from strings: build nodes with el().
const htmlSinks = ["innerHTML", "outerHTML"].map((name) => ({
  selector: `AssignmentExpression > MemberExpression.left[property.name='${name}']`,
  message: `${name} is banned: build nodes with el() from @cplieger/reactive/dom.`,
}));

const restricted = [
  ...htmlSinks,
  ...["insertAdjacentHTML", "setHTMLUnsafe", "parseHTMLUnsafe"].map((name) => ({
    selector: `CallExpression[callee.property.name='${name}']`,
    message: `${name} is banned: build nodes with el() from @cplieger/reactive/dom.`,
  })),
];

const viteGlob = {
  selector: "CallExpression[callee.object.type='MetaProperty'][callee.property.name='glob']",
  message:
    "import.meta.glob is banned: esbuild, which webbundle builds with, does not implement it.",
};

// The UI reaches the server only through the generated client in src/api/, so every call is
// checked against the OpenAPI contract. esquery regexes cannot hold a "/", hence \x2F.
const viaWire = "reach the API through the generated client in src/api/.";
const globalReceiver = "[callee.object.name=/^(globalThis|window|self)$/]";
const apiOnlyThroughWire = [
  {
    selector: `CallExpression[callee.name='fetch'], CallExpression[callee.property.name='fetch']${globalReceiver}`,
    message: `fetch is banned outside src/api/: ${viaWire}`,
  },
  {
    selector: `NewExpression[callee.name='EventSource'], NewExpression[callee.property.name='EventSource']${globalReceiver}`,
    message: `EventSource is banned outside src/api/: ${viaWire}`,
  },
  {
    selector:
      "Literal[value=/^\\x2Fapi\\x2F/], TemplateLiteral[quasis.0.value.raw=/^\\x2Fapi\\x2F/]",
    message: `A /api/ path is banned outside src/api/: ${viaWire}`,
  },
];

// Each type-checked rule as the base sets it for v3's modules; the base turns them off for tests.
const forModules = baseConfig.filter((c) => !c.files?.includes("**/*.test.ts"));
const typeCheckedRules = Object.fromEntries(
  Object.keys(tseslint.configs.disableTypeChecked.rules).map((rule) => [
    rule,
    forModules.findLast((c) => c.rules?.[rule] !== undefined)?.rules[rule] ?? "off",
  ]),
);

export default [
  ...baseConfig,
  { ignores: [".vitest/**", "reports/**", ".stryker-tmp/**", "test-results/**"] },
  {
    rules: {
      "no-restricted-syntax": ["error", ...restricted, ...apiOnlyThroughWire, viteGlob],
    },
  },
  // The design-language rules read the modules a page runs: tests and test support render
  // refused fixtures, and src/api/ is generated.
  {
    ...ui.configs.recommended,
    files: ["**/*.ts"],
    ignores: [
      "src/api/**",
      "**/*.test.ts",
      "src/test-support/**",
      "e2e/**",
      "src/fc-strict-setup.ts",
      "*.config.ts",
    ],
  },
  // ESLint replaces a rule's options per matching object, so this one restates `restricted`.
  // A test's fake server answers its own /api/ paths.
  {
    files: ["src/api/**", "**/*.test.ts", "src/test-support/**"],
    rules: { "no-restricted-syntax": ["error", ...restricted] },
  },
  // The base lints tests without type information; they get the type-checked rules v3's modules
  // get, so a member read on an any is refused there too.
  {
    files: ["**/*.test.ts", "src/test-support/*.ts", "src/fc-strict-setup.ts"],
    languageOptions: {
      parserOptions: {
        projectService: false,
        project: "./tsconfig.test.json",
        tsconfigRootDir: import.meta.dirname,
      },
    },
    rules: typeCheckedRules,
  },
];
