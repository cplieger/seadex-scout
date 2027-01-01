import { el } from "@cplieger/reactive/dom";
import { createIcons } from "@cplieger/ui/icons";
import { enhanceListDetail } from "@cplieger/ui/list-detail";
import { checkDOM, type Finding } from "@cplieger/ui/testing";
import { describe, expect, it } from "vitest";

import indexPage from "../index.html?raw";
import signInPage from "../sign-in.html?raw";

const iconsOption = { base: "/icons/" };
const icons = createIcons(iconsOption);

// Each render goes into a host no document holds, so the page check every browser test ends
// with never reads these refused fixtures.
function rendered(render: (host: HTMLElement) => void): readonly Finding[] {
  const host = document.createElement("div");
  render(host);
  return checkDOM(host, { icons: iconsOption });
}

function rules(findings: readonly Finding[]): string[] {
  return [...new Set(findings.map((f) => f.rule))].sort();
}

// Values a lint rule cannot read without running the code.
const off = (text: string): string => text;
const name = off("sx-card");
const red = off("color: red");

type Loose = Record<string, unknown>;
const loose = (target: object): Loose => target as Loose;

function child(host: HTMLElement): HTMLElement {
  const p = document.createElement("p");
  host.append(p);
  return p;
}

// The writes whose value no lint rule reads: each puts an off-system class or an inline style on
// the screen, which checkDOM refuses once it is rendered.
const classWrites: [form: string, write: (node: HTMLElement) => void][] = [
  [
    'el("div", { class: on ? "cp-stack" : tone })',
    (n) => {
      n.append(el("div", { class: name }));
    },
  ],
  [
    'el("div", { [k]: "x" })',
    (n) => {
      n.append(el("div", { [off("class")]: name }));
    },
  ],
  [
    'el("div", { ...props })',
    (n) => {
      n.append(el("div", { ...{ class: name } }));
    },
  ],
  [
    'el("div", { className })',
    (n) => {
      n.append(el("div", { className: name }));
    },
  ],
  [
    'el("div", { get class() { … } })',
    (n) => {
      n.append(
        el("div", {
          get class() {
            return name;
          },
        }),
      );
    },
  ],
  [
    'el("div", props, "x")',
    (n) => {
      n.append(el("div", { class: name }, "x"));
    },
  ],
  [
    'const p = { className: … }; el("div", p)',
    (n) => {
      const p = { className: name };
      n.append(el("div", p));
    },
  ],
  [
    'node.className ||= "…"',
    (n) => {
      n.className ||= name;
    },
  ],
  [
    "node.cl\\u0061ssName = …",
    (n) => {
      n.className = name;
    },
  ],
  [
    "node[`className`] = …",
    (n) => {
      n.className = name;
    },
  ],
  [
    "node.classList = …",
    (n) => {
      (n as unknown as { classList: string }).classList = name;
    },
  ],
  [
    "node.classList.add(name)",
    (n) => {
      n.classList.add(name);
    },
  ],
  ["node.classList.toggle(name, on)", (n) => n.classList.toggle(name, true)],
  [
    'node.classList.replace("cp-stack", name)',
    (n) => {
      n.classList.add("cp-stack");
      n.classList.replace("cp-stack", name);
    },
  ],
  [
    "node.classList.add(...items.map(String))",
    (n) => {
      n.classList.add(...[name].map(String));
    },
  ],
  [
    "node.classList.value = s",
    (n) => {
      n.classList.value = name;
    },
  ],
  [
    'node["classList"].add(…)',
    (n) => {
      n.classList.add(name);
    },
  ],
  [
    "node[`classList`].add(…)",
    (n) => {
      n.classList.add(name);
    },
  ],
  [
    'node.classList["add"](…)',
    (n) => {
      n.classList.add(name);
    },
  ],
  [
    "const l = node.classList; l.add(…)",
    (n) => {
      const l = n.classList;
      l.add(name);
    },
  ],
  [
    "list.add(…)",
    (n) => {
      const list: DOMTokenList = n.classList;
      list.add(name);
    },
  ],
  ['Reflect.set(list, "value", …)', (n) => void Reflect.set(n.classList, "value", name)],
  [
    "Object.assign(node.classList, { value })",
    (n) => void Object.assign(n.classList, { value: name }),
  ],
  [
    'node.setAttribute("class", tone)',
    (n) => {
      n.setAttribute("class", name);
    },
  ],
  [
    "node.setAttribute(attr, v)",
    (n) => {
      n.setAttribute(off("class"), name);
    },
  ],
  [
    'node["setAttribute"]("class", …)',
    (n) => {
      n.setAttribute("class", name);
    },
  ],
  [
    'node["setAttribute"](attr, …)',
    (n) => {
      n.setAttribute(off("class"), name);
    },
  ],
  [
    "Reflect.apply(Element.prototype.setAttribute, node, …)",
    (n) => {
      Element.prototype.setAttribute.apply(n, ["class", name]);
    },
  ],
  [
    'node.setAttributeNS(null, "class", …)',
    (n) => {
      n.setAttributeNS(null, "class", name);
    },
  ],
  [
    "node.setAttributeNS(null, attr, …)",
    (n) => {
      n.setAttributeNS(null, off("class"), name);
    },
  ],
  ['Reflect.set(node, "className", …)', (n) => void Reflect.set(n, "className", name)],
  ["Reflect.set(node, prop, x)", (n) => void Reflect.set(n, off("className"), name)],
  [
    "node[k] = …",
    (n) => {
      loose(n)[off("className")] = name;
    },
  ],
  [
    "node[k](…)",
    (n) => {
      (loose(n)[off("setAttribute")] as (this: Element, ...a: string[]) => void).call(
        n,
        "class",
        name,
      );
    },
  ],
  [
    "node[k].add(…)",
    (n) => {
      (loose(n)[off("classList")] as DOMTokenList).add(name);
    },
  ],
  [
    "node[k].value = …",
    (n) => {
      (loose(n)[off("classList")] as DOMTokenList).value = name;
    },
  ],
  [
    "const l = node[k]; l.add(…)",
    (n) => {
      const l = loose(n)[off("classList")] as DOMTokenList;
      l.add(name);
    },
  ],
  [
    'node[key] = "…" as never',
    (n) => {
      const key = off("className") as keyof HTMLElement;
      (n as unknown as Record<keyof HTMLElement, string>)[key] = name;
    },
  ],
  [
    "Object.assign(node[k], { value })",
    (n) => void Object.assign(loose(n)[off("classList")] as DOMTokenList, { value: name }),
  ],
  ["Object.assign(node, { className })", (n) => void Object.assign(n, { className: name })],
  [
    "Object.assign(node, { className, hidden })",
    (n) => void Object.assign(n, { className: name, hidden: false }),
  ],
  ["Object.assign(node, { ...props })", (n) => void Object.assign(n, { ...{ className: name } })],
  ["Object.assign(node, props)", (n) => void Object.assign(n, { className: name } as Loose)],
  [
    "const p = { className }; Object.assign(node, p)",
    (n) => {
      const p = { className: name };
      Object.assign(n, p);
    },
  ],
  [
    "const assign = Object.assign; assign(node, { className })",
    (n) => {
      const assign = Object.assign;
      assign(n, { className: name });
    },
  ],
  [
    'Object["assign"](node, JSON.parse(s))',
    (n) => void Object.assign(n, JSON.parse(`{"className":"${name}"}`) as Loose),
  ],
  [
    "Object.assign(...[node, { className }])",
    (n) => void Object.assign(...([n, { className: name }] as const)),
  ],
  [
    "Reflect.apply(Object.assign, Object, [node, { className }])",
    (n) => void Reflect.apply(Object.assign, Object, [n, { className: name }]),
  ],
  [
    "Reflect.apply(Object.assign, Object, args)",
    (n) => {
      const args: unknown[] = [n, { className: name }];
      Reflect.apply(Object.assign, Object, args);
    },
  ],
  [
    "Object.assign.call(Object, node, { className })",
    (n) => void Object.assign.call(Object, n, { className: name }),
  ],
  [
    "Object.assign.apply(Object, [node, { className }])",
    (n) => void Object.assign.apply(Object, [n, { className: name }]),
  ],
];

const styleWrites: [form: string, write: (node: HTMLElement) => void][] = [
  [
    'const p = { style: "…" }; el("p", p)',
    (n) => {
      const p = { style: red };
      n.append(el("p", p));
    },
  ],
  [
    "node[k].color = …",
    (n) => {
      (loose(n)[off("style")] as CSSStyleDeclaration).color = "red";
    },
  ],
  [
    'node[k].setProperty("letter-spacing", …)',
    (n) => {
      (loose(n)[off("style")] as CSSStyleDeclaration).setProperty("letter-spacing", "1px");
    },
  ],
  [
    "const s4 = node[k]; s4.color = …",
    (n) => {
      const s4 = loose(n)[off("style")] as CSSStyleDeclaration;
      s4.color = "red";
    },
  ],
  [
    'node["sty" + "le"].color = …',
    (n) => {
      (loose(n)["sty" + "le"] as CSSStyleDeclaration).color = "red";
    },
  ],
  [
    "st.color = …",
    (n) => {
      const st: CSSStyleDeclaration = n.style;
      st.color = "red";
    },
  ],
  [
    "Object.assign(st, { color })",
    (n) => {
      const st: CSSStyleDeclaration = n.style;
      Object.assign(st, { color: "red" });
    },
  ],
  ['Reflect.set(node.style, "color", …)', (n) => void Reflect.set(n.style, "color", "red")],
  [
    'Reflect.set(st, "color", …)',
    (n) => {
      const st: CSSStyleDeclaration = n.style;
      Reflect.set(st, "color", "red");
    },
  ],
  ["Object.assign(node, { style })", (n) => void Object.assign(n, { style: red })],
  ['Object.assign(node, { "style": … })', (n) => void Object.assign(n, { ["style"]: red })],
  [
    "const assign = Object.assign; assign(node, { style })",
    (n) => {
      const assign = Object.assign;
      assign(n, { style: red });
    },
  ],
  ['Object["assign"](node, { style: s })', (n) => void Object.assign(n, { style: red })],
  ['Reflect.set(node, "style", …)', (n) => void Reflect.set(n, "style", red)],
  [
    "Object.assign(...[st, { color }])",
    (n) => void Object.assign(...([n.style, { color: "red" }] as const)),
  ],
  [
    "Reflect.apply(Object.assign, Object, [st, { color }])",
    (n) => void Reflect.apply(Object.assign, Object, [n.style, { color: "red" }]),
  ],
  [
    "a custom property ui does not leave to an app",
    (n) => {
      n.style.setProperty("--cp-progress", "40%");
    },
  ],
];

describe("checkDOM over the writes no lint rule reads", () => {
  it.each(classWrites)("refuses the class %s writes", (_form, write) => {
    expect(
      rules(
        rendered((h) => {
          write(child(h));
        }),
      ),
    ).toEqual(["class"]);
  });

  it.each(styleWrites)("refuses the style %s writes", (_form, write) => {
    expect(
      rules(
        rendered((h) => {
          write(child(h));
        }),
      ),
    ).toEqual(["style"]);
  });

  it.each([
    [
      "Object.assign onto a shadow root",
      (root: ShadowRoot, sheet: CSSStyleSheet) =>
        void Object.assign(root, { adoptedStyleSheets: [sheet] }),
    ],
    [
      "Reflect.set onto a shadow root",
      (root: ShadowRoot, sheet: CSSStyleSheet) =>
        void Reflect.set(root, "adoptedStyleSheets", [sheet]),
    ],
  ])("refuses a sheet adopted through %s", (_form, adopt) => {
    const found = rendered((h) => {
      adopt(h.attachShadow({ mode: "open" }), new CSSStyleSheet());
    });
    expect(rules(found)).toEqual(["css"]);
  });
});

type Render = (host: HTMLElement, mode?: ShadowRootMode) => void;

async function fixture(file: string): Promise<Render> {
  const { render } = (await import(`./test/fixtures/dom/${file}.ts`)) as { render: Render };
  return render;
}

describe("checkDOM over the forms the type checker cannot follow", () => {
  it.each([
    ["class-by-attribute-node", ["class"]],
    ["class-by-cast", ["class"]],
    ["class-by-upcast", ["class"]],
    ["markup", ["class", "css", "style"]],
    ["shadow-markup", ["class", "css", "style"]],
    ["forged-vite-style", ["css"]],
  ])("refuses %s", async (file, want) => {
    const render = await fixture(file);
    expect(
      rules(
        rendered((h) => {
          render(h);
        }),
      ),
    ).toEqual(want);
  });

  it("refuses a class an attribute node writes inside an open shadow root", async () => {
    const render = await fixture("shadow-attribute-node");
    expect(
      rules(
        rendered((h) => {
          render(h, "open");
        }),
      ),
    ).toEqual(["class"]);
  });

  it("refuses a class added once the element is rendered", () => {
    const host = document.createElement("div");
    const p = child(host);
    expect(checkDOM(host)).toEqual([]);
    p.classList.add(name);
    expect(rules(checkDOM(host))).toEqual(["class"]);
  });

  it("refuses a stylesheet link", () => {
    const found = rendered((h) => {
      h.append(el("link", { rel: "StyleSheet", href: "data:text/css," }));
    });
    expect(rules(found)).toEqual(["css"]);
  });

  it("refuses a frame, without walking into it", () => {
    const found = rendered((h) => {
      h.append(el("iframe", { srcdoc: '<p class="sx-card">x</p>' }));
    });
    expect(found).toEqual([expect.objectContaining({ rule: "element" })]);
  });

  it("refuses a declaration v3 adds beside ui's own", () => {
    const found = rendered((h) => {
      const span = icons.icon("circle-x");
      span.style.color = "red";
      h.append(span);
    });
    expect(found).toEqual([expect.objectContaining({ rule: "style" })]);
  });

  it("refuses a glyph image v3 sets with no glyph", () => {
    const found = rendered((h) => {
      const span = el("span");
      span.style.setProperty("--cp-icon-image", 'url("/icons/x.svg")');
      h.append(span);
    });
    expect(rules(found)).toEqual(["icon"]);
  });

  it("refuses a glyph image v3 rewrites past ui's", () => {
    const found = rendered((h) => {
      const span = icons.icon("circle-x");
      span.style.setProperty("--cp-icon-image", 'url("/icons/other.svg")');
      h.append(span);
    });
    expect(rules(found)).toEqual(["icon"]);
  });

  it("passes the glyph ui draws", () => {
    expect(
      rendered((h) => {
        h.append(icons.icon("circle-x"));
      }),
    ).toEqual([]);
  });

  it("passes the property v3 sets on a step track's current step", () => {
    const found = rendered((h) => {
      const step = el("li", { "data-state": "current" });
      step.style.setProperty("--cp-track-at", "60%");
      h.append(el("ol", { class: "cp-steps" }, step));
    });
    expect(found).toEqual([]);
  });

  it("passes the classes ui's list and detail writes", () => {
    const done = new AbortController();
    const host = document.createElement("div");
    const root = el("div", { class: "cp-list-detail" }, el("section", { class: "cp-detail" }));
    host.append(root);
    enhanceListDetail(root, { signal: done.signal });
    try {
      expect(root.nextElementSibling?.className).toBe("cp-dialog cp-detail-dialog");
      expect(checkDOM(host)).toEqual([]);
    } finally {
      done.abort();
    }
  });
});

describe("the pages v3 serves", () => {
  it.each([
    ["index.html", indexPage],
    ["sign-in.html", signInPage],
  ])("draw %s with the design language only, before any script runs", (_file, html) => {
    const page = new DOMParser().parseFromString(html, "text/html");
    expect(checkDOM(page, { authored: true, styles: ["/app.css"] })).toEqual([]);
  });

  it("refuses a class of v3's in a page", () => {
    const page = new DOMParser().parseFromString(
      indexPage.replace("<main>", '<main class="app-shell">'),
      "text/html",
    );
    expect(rules(checkDOM(page, { authored: true, styles: ["/app.css"] }))).toEqual(["class"]);
  });
});
