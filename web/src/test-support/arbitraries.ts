import fc from "fast-check";

import { ACTIONS, ARRS, VERDICTS } from "../labels.js";
import {
  ENTRY_TABS,
  NEED_GROUPS,
  SETTINGS_PARTS,
  SETUP_STEPS,
  SINCE_GROUPS,
  isSameOriginPath,
  SORT_COLUMNS,
  type LibraryQuery,
  type Route,
  type SeenFilter,
} from "../route-path.js";

const arbTri = fc.constantFrom<boolean | null>(null, true, false);

// Well-formed text only: a lone surrogate has no URL encoding.
const arbText = fc.string({ unit: "grapheme", maxLength: 12 });

const arbSeen: fc.Arbitrary<SeenFilter | null> = fc.oneof(
  fc.constant(null),
  fc.constantFrom<SeenFilter>("new", "changed"),
  fc.subarray([...SINCE_GROUPS], { minLength: 1 }),
);

const arbLibraryQuery: fc.Arbitrary<LibraryQuery> = fc.record({
  need: fc.subarray([...NEED_GROUPS]),
  alt: arbTri,
  seen: arbSeen,
  q: arbText,
  arr: fc.subarray([...ARRS]),
  verdict: fc.subarray([...VERDICTS]),
  action: fc.subarray([...ACTIONS]),
  monitored: arbTri,
  special: arbTri,
  ignored: fc.boolean(),
  dismissed: fc.boolean(),
  hidden: fc.boolean(),
  changes: fc.option(fc.integer({ min: 1, max: Number.MAX_SAFE_INTEGER }), { nil: null }),
  batch: fc.option(fc.string({ unit: "grapheme", minLength: 1, maxLength: 12 }), { nil: null }),
  sort: fc.option(fc.record({ column: fc.constantFrom(...SORT_COLUMNS), desc: fc.boolean() }), {
    nil: null,
  }),
  page: fc.integer({ min: 1, max: 10_000 }),
});

const arbNext = fc.option(arbText.map((s) => "/" + s).filter(isSameOriginPath), { nil: null });

/** Every canonical route: the values buildPath writes and parseRoute gives back. */
export const arbRoute: fc.Arbitrary<Route> = fc.oneof(
  fc.constant<Route>({ name: "overview" }),
  arbLibraryQuery.map<Route>((query) => ({ name: "library", query })),
  fc
    .record({
      alId: fc.integer({ min: 1, max: 2 ** 31 - 1 }),
      tab: fc.constantFrom(...ENTRY_TABS),
      arr: fc.option(fc.constantFrom(...ARRS), { nil: null }),
    })
    .map<Route>((r) => ({ name: "entry", ...r })),
  fc.stringMatching(/^[0-9a-f]{12}$/u).map<Route>((finding) => ({ name: "finding", finding })),
  fc.constant<Route>({ name: "activity" }),
  fc.constant<Route>({ name: "releases" }),
  fc.constantFrom(...SETTINGS_PARTS).map<Route>((part) => ({ name: "settings", part })),
  fc
    .option(fc.constantFrom(...SETUP_STEPS), { nil: null })
    .map<Route>((step) => ({ name: "setup", step })),
  fc.constant<Route>({ name: "account" }),
  arbNext.map<Route>((next) => ({ name: "signIn", next })),
);
