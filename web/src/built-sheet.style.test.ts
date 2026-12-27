import { checkCSS, type Finding } from "@cplieger/ui/testing";
import { describe, expect, inject, it } from "vitest";

function rules(css: string): CSSRule[] {
  const sheet = new CSSStyleSheet();
  sheet.replaceSync(css);
  return [...sheet.cssRules];
}

function shape(rule: CSSRule): string {
  return rule instanceof CSSStyleRule ? `style ${rule.selectorText}` : rule.constructor.name;
}

// The built sheet must start with the system stylesheet's rules, in order, or which rules are
// v3's is unknown; those are read as the source slice is.
function appFindings(system: string, built: string): readonly Finding[] {
  const own = rules(system);
  const all = rules(built);
  const head = all.slice(0, own.length).map(shape);
  if (own.length === 0 || head.join("\n") !== own.map(shape).join("\n")) {
    throw new Error("the built sheet does not start with the system stylesheet");
  }
  return checkCSS(
    all
      .slice(own.length)
      .map((rule) => rule.cssText)
      .join("\n"),
  );
}

describe("the built stylesheet", () => {
  const system = inject("systemSheet");

  it("holds only the seed block after the system stylesheet", () => {
    expect(appFindings(system, inject("builtSheet"))).toEqual([]);
  });

  it("refuses a class rule after the system stylesheet", () => {
    expect(appFindings(system, `${system}\n.sx-card { gap: 1rem; }\n`)).toEqual([
      expect.objectContaining({ rule: "css", where: ".sx-card" }),
    ]);
  });

  it("refuses a glyph rule", () => {
    const own = '[data-cp-icon="circle-x"] { --cp-icon-image: url("./circle-x-ABC123.svg"); }\n';
    expect(appFindings(system, `${system}\n${own}`)).toEqual([
      expect.objectContaining({ rule: "css", where: '[data-cp-icon="circle-x"]' }),
    ]);
  });

  it("passes a seed block", () => {
    expect(appFindings(system, `${system}\n:root { --cp-accent-h: 255; }\n`)).toEqual([]);
  });

  it("fails when the bundle does not start with the system stylesheet", () => {
    expect(() => appFindings(system, ".sx-card { gap: 1rem; }\n")).toThrow("does not start");
  });
});
