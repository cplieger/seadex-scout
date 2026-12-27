import {
  batch,
  createCollection,
  signal,
  type Collection,
  type ReadonlySignal,
} from "@cplieger/reactive/signal";

import { activityList, type ActivityListArgs } from "../api/client.gen.js";
import type { Activity, ActivityRow, ActivityTotals, ChangeKind } from "../api/types.gen.js";
import { atOf, coalesced, cursorRefused, type At, type SyncedStore } from "./synced.js";

/** The activity query a store is made with; the page cursor is the store's own. */
export type ActivityQuery = Omit<ActivityListArgs, "cursor">;

/** The activity log, newest first, paged backwards by `seq`. */
export interface ActivityStore extends SyncedStore {
  readonly rows: Collection<ActivityRow>;
  /** The cursor of the next older page, undefined once the oldest page is held. */
  readonly next: ReadonlySignal<string | undefined>;
  readonly totals: ReadonlySignal<ActivityTotals | undefined>;
  readonly at: ReadonlySignal<At | null>;
  /** Fetches the newest page again, dropping every older page held. */
  load(): ReturnType<typeof activityList>;
  /**
   * Fetches the newest page and upserts its rows by row key ahead of the rows held, keeping the held
   * older pages and their cursor as they were: a row that moved between the two can show twice
   * until the next load. An answer from a restarted server (another store epoch) replaces them as
   * load does, because their cursor no longer opens.
   */
  refetch(): ReturnType<typeof activityList>;
  /**
   * Appends the next older page; null when there is none to ask for. A cursor the server refuses
   * reloads the newest page.
   */
  older(): ReturnType<typeof activityList> | null;
}

const kinds: readonly ChangeKind[] = ["runs", "problems", "grabs", "last_seen"];

const sources: Record<ActivityRow["kind"], string> = {
  pass: "run",
  problem: "problem",
  grab: "grab",
  grab_backfill: "grab",
};

// A first read's row stands in the place of its top record id.
function recordId(r: ActivityRow): number {
  return r.run?.id ?? r.problem?.id ?? r.grab?.id ?? r.backfill?.top_id ?? 0;
}

// A grab's seq moves with its state, so a row is keyed by its record, never by its seq. A first
// read's row is one per arr, and its top record can later be a grab row of its own.
function rowKey(r: ActivityRow): string {
  if (r.kind === "grab_backfill") {
    return `grab_backfill.${r.backfill?.arr ?? ""}`;
  }
  return `${sources[r.kind]}.${String(recordId(r))}`;
}

/** An activity store over `query`, holding nothing until its first load. */
export function createActivityStore(query: ActivityQuery = {}): ActivityStore {
  const rows = createCollection<ActivityRow>(rowKey);
  const next = signal<string | undefined>(undefined);
  const totals = signal<ActivityTotals | undefined>(undefined);
  const at = signal<At | null>(null);

  // An older page that lands after a reload belongs to the list the reload replaced.
  let generation = 0;
  // load and refetch both read the newest page: only the last one issued is applied.
  let issued = 0;

  function replace(page: Activity): void {
    batch(() => {
      rows.setAll(page.items);
      next.value = page.next_cursor;
      totals.value = page.totals;
      at.value = atOf(page);
    });
  }

  async function load(): ReturnType<typeof activityList> {
    const mine = ++issued;
    generation++;
    const r = await activityList(query);
    if (r.ok && mine === issued) {
      replace(r.data);
    }
    return r;
  }

  async function readNewest(): ReturnType<typeof activityList> {
    const mine = ++issued;
    const r = await activityList(query);
    if (!r.ok || mine !== issued || at.value === null) {
      return r;
    }
    if (r.data.store_epoch !== at.value.store_epoch) {
      generation++;
      replace(r.data);
      return r;
    }
    const page = r.data.items;
    const fresh = new Set(page.map(rowKey));
    batch(() => {
      rows.setAll([...page, ...rows.items().filter((h) => !fresh.has(rowKey(h)))]);
      totals.value = r.data.totals;
      at.value = atOf(r.data);
    });
    return r;
  }

  function older(): ReturnType<typeof activityList> | null {
    const cursor = next.value;
    if (cursor === undefined) {
      return null;
    }
    const mine = generation;
    return activityList({ ...query, cursor }).then((r) => {
      if (mine !== generation || next.value !== cursor) {
        return r;
      }
      if (cursorRefused(r)) {
        return load();
      }
      if (r.ok) {
        batch(() => {
          for (const row of r.data.items) {
            rows.upsert(row);
          }
          next.value = r.data.next_cursor;
        });
      }
      return r;
    });
  }

  return { rows, next, totals, at, kinds, load, refetch: coalesced(readNewest), older };
}
