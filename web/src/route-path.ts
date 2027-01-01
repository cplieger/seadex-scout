import { ACTIONS, ARRS, VERDICTS } from "./labels.js";
import type { Action, Arr, LastChange, Verdict } from "./api/types.gen.js";

export const NEED_GROUPS = ["upgrade", "manual", "maybe", "withheld"] as const;
type NeedGroup = (typeof NEED_GROUPS)[number];

/** The Since box's copy groups, each a `last_change` value. */
export const SINCE_GROUPS = [
  "resolved",
  "verdict",
  "cleared",
  "added",
  "hidden",
  "kept",
] as const satisfies readonly LastChange[];
type SinceGroup = (typeof SINCE_GROUPS)[number];
export type SeenFilter = "new" | "changed" | SinceGroup[];

export const SORT_COLUMNS = [
  "title",
  "arr",
  "verdict",
  "action",
  "size",
  "change",
  "monitored",
  "special",
] as const;
type SortColumn = (typeof SORT_COLUMNS)[number];

export const ENTRY_TABS = ["copies", "seadex", "mapping", "indexer"] as const;
type EntryTab = (typeof ENTRY_TABS)[number];

export const SETTINGS_PARTS = [
  "general",
  "connections",
  "checks",
  "filters",
  "indexer",
  "overrides",
  "security",
  "data",
  "about",
] as const;
type SettingsPart = (typeof SETTINGS_PARTS)[number];

export const SETUP_STEPS = ["account", "connections", "checks", "indexer", "alerts"] as const;
type SetupStep = (typeof SETUP_STEPS)[number];

/** The Library's filters, sort and page; each field's default is the value `buildPath` omits. */
export interface LibraryQuery {
  need: NeedGroup[];
  /** Absent follows the owner's Display setting, so a bookmark never pins it. */
  alt: boolean | null;
  seen: SeenFilter | null;
  q: string;
  arr: Arr[];
  verdict: Verdict[];
  action: Action[];
  monitored: boolean | null;
  special: boolean | null;
  ignored: boolean;
  dismissed: boolean;
  hidden: boolean;
  changes: number | null;
  batch: string | null;
  sort: { column: SortColumn; desc: boolean } | null;
  page: number;
}

export type Route =
  | { name: "overview" }
  | { name: "library"; query: LibraryQuery }
  | { name: "entry"; alId: number; tab: EntryTab; arr: Arr | null }
  /** The address an alert links to; the router opens the finding's entry. */
  | { name: "finding"; finding: string }
  | { name: "activity" }
  | { name: "releases" }
  | { name: "settings"; part: SettingsPart }
  /** `null` opens the first unfinished step. */
  | { name: "setup"; step: SetupStep | null }
  /** `next` is a same-origin path or `null`. */
  | { name: "account" }
  | { name: "signIn"; next: string | null };

export function defaultLibraryQuery(): LibraryQuery {
  return {
    need: [],
    alt: null,
    seen: null,
    q: "",
    arr: [],
    verdict: [],
    action: [],
    monitored: null,
    special: null,
    ignored: false,
    dismissed: false,
    hidden: false,
    changes: null,
    batch: null,
    sort: null,
    page: 1,
  };
}

const OVERVIEW: Route = { name: "overview" };
// Any origin works: only a parse that lands on another origin ("//host", "/\host") is refused.
const BASE = "https://seadex-scout.invalid";
const MAX_AL_ID = 2 ** 31 - 1;

/** A path on this origin: one leading slash not followed by a second slash or a backslash, and no control character. */
export function isSameOriginPath(s: string): boolean {
  if (!s.startsWith("/") || s[1] === "/" || s[1] === "\\") {
    return false;
  }
  for (const c of s) {
    const code = c.charCodeAt(0);
    if (code < 0x20 || code === 0x7f) {
      return false;
    }
  }
  return true;
}

function pick<T extends string>(list: readonly T[], value: string | null | undefined): T | null {
  return list.find((v) => v === value) ?? null;
}

// In the list's own order, so every spelling of one set parses to the same array.
function pickAll<T extends string>(list: readonly T[], raw: string | null): T[] {
  if (raw === null) {
    return [];
  }
  const tokens = new Set(raw.split(","));
  return list.filter((v) => tokens.has(v));
}

function positiveInt(raw: string | null, max = Number.MAX_SAFE_INTEGER): number | null {
  if (raw === null || !/^[1-9][0-9]*$/u.test(raw)) {
    return null;
  }
  const n = Number(raw);
  return Number.isSafeInteger(n) && n <= max ? n : null;
}

const nonEmpty = (raw: string | null): string | null => (raw === "" ? null : raw);

function tri(raw: string | null): boolean | null {
  return raw === "1" ? true : raw === "0" ? false : null;
}

function parseLibrary(p: URLSearchParams): LibraryQuery {
  const need = p.get("need");
  const seen = p.get("seen");
  const since = pickAll(SINCE_GROUPS, seen);
  const sort = p.get("sort") ?? "";
  const desc = sort.startsWith("-");
  const column = pick(SORT_COLUMNS, desc ? sort.slice(1) : sort);
  return {
    need: need?.split(",").includes("any") === true ? [...NEED_GROUPS] : pickAll(NEED_GROUPS, need),
    alt: tri(p.get("alt")),
    seen: seen === "new" || seen === "changed" ? seen : since.length > 0 ? since : null,
    q: p.get("q") ?? "",
    arr: pickAll(ARRS, p.get("arr")),
    verdict: pickAll(VERDICTS, p.get("verdict")),
    action: pickAll(ACTIONS, p.get("action")),
    monitored: tri(p.get("monitored")),
    special: tri(p.get("special")),
    ignored: p.get("ignored") === "1",
    dismissed: p.get("dismissed") === "1",
    hidden: p.get("hidden") === "1",
    changes: positiveInt(p.get("changes")),
    batch: nonEmpty(p.get("batch")),
    sort: column === null ? null : { column, desc },
    page: positiveInt(p.get("page")) ?? 1,
  };
}

/** Reads any location string; an unknown parameter or value is dropped and a path no screen owns opens the Overview. */
export function parseRoute(location: string): Route {
  let url: URL;
  try {
    url = new URL(location, BASE);
  } catch {
    return OVERVIEW;
  }
  if (url.origin !== BASE) {
    return OVERVIEW;
  }
  const [head, sub, ...rest] = url.pathname.split("/").filter((s) => s !== "");
  if (rest.length > 0) {
    return OVERVIEW;
  }
  const p = url.searchParams;
  switch (head) {
    case "library":
      return sub === undefined ? { name: "library", query: parseLibrary(p) } : OVERVIEW;
    case "entry": {
      const alId = positiveInt(sub ?? null, MAX_AL_ID);
      if (alId === null) {
        return OVERVIEW;
      }
      return {
        name: "entry",
        alId,
        tab: pick(ENTRY_TABS, p.get("tab")) ?? "copies",
        arr: pick(ARRS, url.hash.slice(1)),
      };
    }
    case "findings":
      return sub !== undefined && /^[0-9a-f]{12}$/u.test(sub)
        ? { name: "finding", finding: sub }
        : OVERVIEW;
    case "activity":
    case "releases":
    case "account":
      return sub === undefined ? { name: head } : OVERVIEW;
    case "settings":
      return { name: "settings", part: pick(SETTINGS_PARTS, sub) ?? "connections" };
    case "setup":
      return { name: "setup", step: pick(SETUP_STEPS, sub) };
    case "sign-in": {
      if (sub !== undefined) {
        return OVERVIEW;
      }
      const next = p.get("next");
      return { name: "signIn", next: next !== null && isSameOriginPath(next) ? next : null };
    }
    default:
      return OVERVIEW;
  }
}

function libraryQuery(q: LibraryQuery): string {
  const out: string[] = [];
  const add = (key: string, value: string): void => {
    out.push(`${key}=${value}`);
  };
  const list = <T extends string>(key: string, all: readonly T[], values: readonly T[]): void => {
    const kept = all.filter((v) => values.includes(v));
    if (kept.length > 0) {
      add(key, kept.join(","));
    }
  };
  const flag = (key: string, value: boolean | null): void => {
    if (value !== null) {
      add(key, value ? "1" : "0");
    }
  };

  const need = NEED_GROUPS.filter((g) => q.need.includes(g));
  if (need.length === NEED_GROUPS.length) {
    add("need", "any");
  } else {
    list("need", NEED_GROUPS, need);
  }
  flag("alt", q.alt);
  if (typeof q.seen === "string") {
    add("seen", q.seen);
  } else if (q.seen !== null) {
    list("seen", SINCE_GROUPS, q.seen);
  }
  if (q.q !== "") {
    add("q", encodeURIComponent(q.q));
  }
  list("arr", ARRS, q.arr);
  list("verdict", VERDICTS, q.verdict);
  list("action", ACTIONS, q.action);
  flag("monitored", q.monitored);
  flag("special", q.special);
  if (q.ignored) {
    add("ignored", "1");
  }
  if (q.dismissed) {
    add("dismissed", "1");
  }
  if (q.hidden) {
    add("hidden", "1");
  }
  if (q.changes !== null) {
    add("changes", String(q.changes));
  }
  if (q.batch !== null && q.batch !== "") {
    add("batch", encodeURIComponent(q.batch));
  }
  if (q.sort !== null) {
    add("sort", (q.sort.desc ? "-" : "") + q.sort.column);
  }
  if (q.page > 1) {
    add("page", String(q.page));
  }
  return out.length === 0 ? "" : "?" + out.join("&");
}

/** Writes the one canonical form: parameters in S4's table order, lists in enum order, defaults omitted. */
export function buildPath(route: Route): string {
  switch (route.name) {
    case "overview":
      return "/";
    case "library":
      return "/library" + libraryQuery(route.query);
    case "entry":
      return (
        `/entry/${String(route.alId)}` +
        (route.tab === "copies" ? "" : `?tab=${route.tab}`) +
        (route.arr === null ? "" : `#${route.arr}`)
      );
    case "finding":
      return `/findings/${route.finding}`;
    case "activity":
    case "releases":
    case "account":
      return `/${route.name}`;
    case "settings":
      return `/settings/${route.part}`;
    case "setup":
      return route.step === null ? "/setup" : `/setup/${route.step}`;
    case "signIn":
      return route.next === null ? "/sign-in" : `/sign-in?next=${encodeURIComponent(route.next)}`;
  }
}
