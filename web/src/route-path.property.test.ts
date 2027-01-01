import { describe, expect, it } from "vitest";
import fc from "fast-check";

import { buildPath, defaultLibraryQuery, NEED_GROUPS, parseRoute } from "./route-path.js";
import { arbRoute } from "./test-support/arbitraries.js";

const LIBRARY_KEYS = [
  "need",
  "alt",
  "seen",
  "q",
  "arr",
  "verdict",
  "action",
  "monitored",
  "special",
  "ignored",
  "dismissed",
  "hidden",
  "changes",
  "batch",
  "sort",
  "page",
] as const;

const arbValue = fc.oneof(
  fc.constantFrom(
    "any",
    "1",
    "0",
    "new",
    "changed",
    "upgrade,manual",
    "maybe,upgrade,upgrade",
    "withheld,any",
    "resolved,kept,resolved",
    "radarr,sonarr",
    "have_best,nope",
    "better_release",
    "-title",
    "since",
    "2",
    "-1",
    "01",
    "9007199254740993",
    "",
  ),
  fc.string({ maxLength: 8 }),
);

const arbSearch = fc
  .array(
    fc.tuple(
      fc.oneof(fc.constantFrom(...LIBRARY_KEYS, "tab", "next"), fc.string({ maxLength: 5 })),
      arbValue,
    ),
    { maxLength: 8 },
  )
  .map((pairs) => new URLSearchParams(pairs).toString());

const arbPathname = fc.oneof(
  fc.constantFrom(
    "/",
    "/library",
    "/library/",
    "/entry/1",
    "/entry/0",
    "/entry/abc",
    "/entry/99999999999",
    "/findings/0123456789ab",
    "/findings/0123456789AB",
    "/activity",
    "/releases",
    "/settings",
    "/settings/security",
    "/settings/nope",
    "/setup",
    "/setup/alerts",
    "/setup/nope",
    "/sign-in",
    "/nowhere",
  ),
  fc.string({ maxLength: 10 }).map((s) => "/" + s),
);

const arbUrl = fc
  .tuple(arbPathname, arbSearch, fc.constantFrom("", "#sonarr", "#radarr", "#x"))
  .map(([path, search, hash]) => path + (search === "" ? "" : "?" + search) + hash);

describe("parseRoute and buildPath", () => {
  it("round-trip every canonical route", () => {
    fc.assert(
      fc.property(arbRoute, (route) => {
        expect(parseRoute(buildPath(route))).toEqual(route);
      }),
    );
  });

  it("settle any URL on one canonical form", () => {
    fc.assert(
      fc.property(arbUrl, (url) => {
        const once = buildPath(parseRoute(url));
        expect(buildPath(parseRoute(once))).toBe(once);
      }),
    );
  });

  it("write parameters in table order, lists in enum order, defaults omitted", () => {
    expect(
      buildPath(parseRoute("/library?page=2&need=maybe,upgrade,upgrade&alt=1&q=frieren%202")),
    ).toBe("/library?need=upgrade,maybe&alt=1&q=frieren%202&page=2");
    expect(buildPath(parseRoute("/library?page=1&ignored=0&q="))).toBe("/library");
    expect(buildPath(parseRoute("/library?monitored=1&seen=new&need=any"))).toBe(
      "/library?need=any&seen=new&monitored=1",
    );
  });

  it("write a need list of all four groups as any, and read any as all four", () => {
    const all = buildPath(parseRoute("/library?need=withheld,maybe,manual,upgrade"));
    expect(all).toBe("/library?need=any");
    expect(buildPath(parseRoute("/library?need=any"))).toBe(all);
    expect(parseRoute("/library?need=any")).toEqual({
      name: "library",
      query: { ...defaultLibraryQuery(), need: [...NEED_GROUPS] },
    });
  });

  it("drop an unknown parameter or value", () => {
    expect(buildPath(parseRoute("/library?need=bogus&zz=1&verdict=have_best,nope&sort=nope"))).toBe(
      "/library?verdict=have_best",
    );
    expect(buildPath(parseRoute("/library?seen=resolved,found"))).toBe("/library?seen=resolved");
  });

  it("leave alt absent rather than taking the setting's value", () => {
    const route = parseRoute("/library?need=upgrade");
    expect(route.name === "library" && route.query.alt).toBeNull();
  });

  it("fall back to the Copies tab for an unknown tab id", () => {
    expect(parseRoute("/entry/21?tab=bogus#sonarr")).toEqual({
      name: "entry",
      alId: 21,
      tab: "copies",
      arr: "sonarr",
    });
    expect(buildPath(parseRoute("/entry/21?tab=bogus#sonarr"))).toBe("/entry/21#sonarr");
    expect(buildPath(parseRoute("/entry/21?tab=mapping"))).toBe("/entry/21?tab=mapping");
  });

  it("keep only a same-origin path as the sign-in return", () => {
    expect(parseRoute("/sign-in?next=%2F%2Fevil.example")).toEqual({ name: "signIn", next: null });
    expect(parseRoute("/sign-in?next=%2F%5Cevil.example")).toEqual({ name: "signIn", next: null });
    expect(parseRoute("/sign-in?next=https%3A%2F%2Fevil.example")).toEqual({
      name: "signIn",
      next: null,
    });
    expect(parseRoute("/sign-in?next=%2Flibrary%3Fneed%3Dany")).toEqual({
      name: "signIn",
      next: "/library?need=any",
    });
  });

  it("open the first unfinished step for /setup and the first part for /settings", () => {
    expect(parseRoute("/setup")).toEqual({ name: "setup", step: null });
    expect(parseRoute("/settings")).toEqual({ name: "settings", part: "connections" });
    expect(buildPath(parseRoute("/settings"))).toBe("/settings/connections");
  });

  it("open the Overview for a path no screen owns", () => {
    expect(parseRoute("/nowhere?need=any")).toEqual({ name: "overview" });
    expect(parseRoute("/entry/0")).toEqual({ name: "overview" });
  });
});
