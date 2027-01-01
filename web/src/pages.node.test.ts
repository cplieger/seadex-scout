import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import { PAGES } from "../pages.gen.js";
import { buildPath, defaultLibraryQuery, parseRoute, type Route } from "./route-path.js";

type PageName = keyof typeof PAGES;

interface CorpusEntry {
  readonly path: string;
  readonly name?: string;
  readonly params?: Readonly<Record<string, string>>;
  readonly redirect?: string;
  readonly serverOnly?: boolean;
}

// The server's own verdict on each sample path, rendered from webui.Pages.
const corpus = JSON.parse(
  readFileSync(new URL("../pages.corpus.gen.json", import.meta.url), "utf8"),
) as readonly CorpusEntry[];

const ROUTE_OF: Readonly<Record<PageName, Route["name"]>> = {
  overview: "overview",
  library: "library",
  entry: "entry",
  finding: "finding",
  activity: "activity",
  releases: "releases",
  settings: "settings",
  settingsPart: "settings",
  setup: "setup",
  setupStep: "setup",
  account: "account",
  signIn: "signIn",
};

const SAMPLES: { readonly [N in Route["name"]]: readonly Extract<Route, { name: N }>[] } = {
  overview: [{ name: "overview" }],
  library: [{ name: "library", query: defaultLibraryQuery() }],
  entry: [{ name: "entry", alId: 42, tab: "copies", arr: null }],
  finding: [{ name: "finding", finding: "0123456789ab" }],
  activity: [{ name: "activity" }],
  releases: [{ name: "releases" }],
  settings: [{ name: "settings", part: "connections" }],
  setup: [
    { name: "setup", step: null },
    { name: "setup", step: "account" },
  ],
  account: [{ name: "account" }],
  signIn: [{ name: "signIn", next: null }],
};

function isPage(name: string): name is PageName {
  return Object.hasOwn(PAGES, name);
}

// Reads the two wildcard forms webui.Pages uses; any other form fails the test rather than
// being matched by a guess.
function matches(pattern: string, pathname: string): boolean {
  const want = pattern.split("/");
  if (want.at(-1) === "{$}") {
    want[want.length - 1] = "";
  }
  const got = pathname.split("/");
  return (
    want.length === got.length &&
    want.every((seg, i) => {
      if (/^\{\w+\}$/u.test(seg)) {
        return got[i] !== "";
      }
      if (seg.includes("{")) {
        throw new Error(`page pattern ${pattern} has a wildcard form this test does not read`);
      }
      return seg === got[i];
    })
  );
}

function pageOf(route: Route): PageName[] {
  const { pathname } = new URL(buildPath(route), "https://seadex-scout.invalid");
  return (Object.keys(PAGES) as PageName[]).filter((p) => matches(PAGES[p], pathname));
}

const named = corpus.filter(
  (e): e is CorpusEntry & { name: string } => e.name !== undefined && e.serverOnly !== true,
);
const plain = named.flatMap((e) =>
  isPage(e.name) && Object.keys(e.params ?? {}).length === 0 ? [[e.path, e.name] as const] : [],
);
const samples = Object.values(SAMPLES).flat() as Route[];

describe("the page table and the client router", () => {
  it("names only pages of the generated table in the corpus", () => {
    expect(named.map((e) => e.name).filter((n) => !isPage(n))).toEqual([]);
  });

  // A wildcard page's corpus samples are webbundle's generic values, which a route's own
  // grammar (entry's AniList id) may refuse, so wildcard pages are read through SAMPLES.
  it.each(plain)("reads %s as the route of page %s", (path, name) => {
    expect(parseRoute(path).name).toBe(ROUTE_OF[name]);
  });

  it.each(samples.map((r) => [buildPath(r), r] as const))(
    "serves %s as a page of its own route",
    (path, route) => {
      const pages = pageOf(route);
      expect(pages, path).toHaveLength(1);
      expect(pages.map((p) => ROUTE_OF[p])).toEqual([route.name]);
      expect(parseRoute(path).name).toBe(route.name);
    },
  );

  it("reaches every page of the table from the corpus or a route sample", () => {
    const reached = new Set<string>([...plain.map(([, name]) => name), ...samples.flatMap(pageOf)]);
    expect(Object.keys(PAGES).filter((p) => !reached.has(p))).toEqual([]);
  });
});
