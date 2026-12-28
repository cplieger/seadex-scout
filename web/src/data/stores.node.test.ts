import { describe, expect, it } from "vitest";

import { ENDPOINTS } from "../api/client.gen.js";
import type { ChangeKind } from "../api/types.gen.js";
import { golden, olderActivity, queriesOf, refuseCursors, useFake } from "../test-support/fake.js";
import { type ActivityStore, createActivityStore } from "./activity.js";
import { createFeedStore, createReleasesStore } from "./feed.js";
import { createHealthStore } from "./health.js";
import { createLibraryStore } from "./library.js";
import { createSettingsStore } from "./settings.js";
import { planFrame } from "./sync.js";
import type { SyncedStore } from "./synced.js";

const server = useFake();

const at = { store_epoch: "0123456789abcdeffedcba9876543210", rev: 4812, seq: 90311 };

function serveLibrary(): void {
  server().answer(ENDPOINTS["library.get"], golden(ENDPOINTS["library.get"], "library"));
  server().answer(
    ENDPOINTS["library.counts"],
    golden(ENDPOINTS["library.counts"], "library_counts"),
  );
}

const newest = ["sonarr-7", "radarr-9", "run 88", "attempt-5"];
const dayBefore = ["sonarr-70", "radarr-90", "run 87", "attempt-50"];

function idsOf(s: ActivityStore): string[] {
  return s.rows.items().map((r) => r.grab?.id ?? `run ${String(r.run?.id)}`);
}

describe("each store loads its endpoint's wire golden", () => {
  it("library: one page of copies keyed by the copy id, its place in the match and the counts", async () => {
    serveLibrary();
    const s = createLibraryStore();
    expect(s.at.value).toBeNull();
    expect((await s.load()).ok).toBe(true);
    expect(s.copies.ids.value).toEqual(["154587:sonarr", "2:radarr"]);
    expect(s.copies.get("154587:sonarr")?.grab?.id).toBe("sonarr-7");
    expect(s.copies.get("154587:sonarr")?.dismissal).toBeDefined();
    expect(s.copies.get("2:radarr")?.dismissal).toBeUndefined();
    expect(s.page.value).toEqual({ offset: 50, total: 120, next: "c2", prev: "c0" });
    expect(s.counts.value).toEqual(golden(ENDPOINTS["library.counts"], "library_counts"));
    expect(s.at.value).toEqual(at);
  });

  it("library: the query goes to both reads, the sort and the page size to the page only", async () => {
    serveLibrary();
    const s = createLibraryStore({
      need: ["upgrade", "manual"],
      q: "frieren",
      sort: "-size",
      limit: 20,
    });
    await s.load();
    const [page] = queriesOf(server(), "library.get").map((q) => new URLSearchParams(q));
    const [counts] = queriesOf(server(), "library.counts").map((q) => new URLSearchParams(q));
    expect(page?.getAll("need")).toEqual(["upgrade", "manual"]);
    expect(page?.get("q")).toBe("frieren");
    expect(page?.get("sort")).toBe("-size");
    expect(page?.get("limit")).toBe("20");
    expect(counts?.getAll("need")).toEqual(["upgrade", "manual"]);
    expect(counts?.get("q")).toBe("frieren");
    expect(counts?.has("sort")).toBe(false);
    expect(counts?.has("limit")).toBe(false);
  });

  it("library: next and previous read the pages either side by the answered cursors", async () => {
    serveLibrary();
    const s = createLibraryStore();
    await s.load();
    expect((await s.next())?.ok).toBe(true);
    expect((await s.previous())?.ok).toBe(true);
    expect(queriesOf(server(), "library.get")).toEqual(["", "?cursor=c2", "?cursor=c0"]);
    expect(queriesOf(server(), "library.counts")).toEqual([""]);

    const {
      next_cursor: _next,
      prev_cursor: _prev,
      ...only
    } = golden(ENDPOINTS["library.get"], "library");
    server().answer(ENDPOINTS["library.get"], { ...only, offset: 0, total: 2 });
    await s.load();
    expect(s.page.value).toEqual({ offset: 0, total: 2, next: undefined, prev: undefined });
    expect(s.next()).toBeNull();
    expect(s.previous()).toBeNull();
  });

  it("library: a refetch reads the held page again, and the first page once its cursor is refused", async () => {
    serveLibrary();
    const s = createLibraryStore();
    await s.load();
    await s.next();
    await s.refetch();
    expect(queriesOf(server(), "library.get")).toEqual(["", "?cursor=c2", "?cursor=c2"]);
    expect(queriesOf(server(), "library.counts")).toEqual(["", ""]);

    const head = { ...golden(ENDPOINTS["library.get"], "library"), offset: 0, rev: 4900 };
    refuseCursors(server(), ENDPOINTS["library.get"], head);
    expect((await s.refetch()).ok).toBe(true);
    expect(queriesOf(server(), "library.get").slice(3)).toEqual(["?cursor=c2", ""]);
    expect(s.page.value?.offset).toBe(0);
    await s.refetch();
    expect(queriesOf(server(), "library.get").slice(5)).toEqual([""]);
  });

  it("health: one store key per component id, and the notices", async () => {
    server().answer(ENDPOINTS["health.list"], golden(ENDPOINTS["health.list"], "health"));
    const s = createHealthStore();
    expect((await s.load()).ok).toBe(true);
    expect(s.ids.value).toEqual(["arr:sonarr", "indexer", "anilist", "seadex", "store"]);
    expect(s.components.get("store")?.state).toBe("failing");
    expect(s.components.get("anilist")?.gate).toEqual({
      code: "slowed",
      health: "degraded",
      pool: { limit: 90, remaining: 0, reported: true, reset: "2026-11-09T14:30:00Z" },
      until: "2026-11-09T14:30:00Z",
    });
    expect(s.notices.value.map((n) => n.kind)).toEqual(["store_restored"]);
    expect(s.at.value).toEqual(at);
  });

  it("activity: the first page, then older pages by the answered cursor", async () => {
    server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
    const s = createActivityStore();
    expect((await s.load()).ok).toBe(true);
    expect(idsOf(s)).toEqual(newest);
    expect(s.next.value).toBe("c2VhbGVkLW5leHQ");
    expect(s.totals.value?.copies_removed).toBe(2);
    server().answer(ENDPOINTS["activity.list"], olderActivity());
    expect((await s.older())?.ok).toBe(true);
    expect(queriesOf(server(), "activity.list")).toEqual(["", "?cursor=c2VhbGVkLW5leHQ"]);
    expect(idsOf(s)).toEqual([...newest, ...dayBefore]);
    expect(s.next.value).toBeUndefined();
    expect(await s.older()).toBeNull();
    expect(s.at.value).toEqual(at);
  });

  it("activity: a refetch puts the newest page first and leaves an older page as it was", async () => {
    const first = golden(ENDPOINTS["activity.list"], "activity");
    const [grab, failed, run] = first.items;
    if (grab?.grab === undefined || failed === undefined || run?.run === undefined) {
      throw new Error("the activity golden holds no two grabs and a pass");
    }
    server().answer(ENDPOINTS["activity.list"], first);
    const s = createActivityStore();
    await s.load();
    server().answer(ENDPOINTS["activity.list"], olderActivity());
    await s.older();
    expect(planFrame({ store_epoch: at.store_epoch, rev: 4900, kinds: ["runs"] }, [s])).toEqual([
      s,
    ]);
    server().answer(ENDPOINTS["activity.list"], {
      ...first,
      rev: 4900,
      seq: 90500,
      items: [
        { ...run, run: { ...run.run, id: 89, finished: "2026-11-09T15:00:00Z" } },
        { ...grab, grab: { ...grab.grab, at: "2026-11-09T14:45:00Z" } },
        failed,
      ],
      next_cursor: "c2VhbGVkLW5leHQy",
    });
    expect((await s.refetch()).ok).toBe(true);
    expect(queriesOf(server(), "activity.list")).toEqual(["", "?cursor=c2VhbGVkLW5leHQ", ""]);
    expect(idsOf(s)).toEqual(["run 89", ...newest, ...dayBefore]);
    expect(s.next.value).toBeUndefined();
    expect(s.at.value).toEqual({ ...at, rev: 4900, seq: 90500 });
  });

  it("activity: a refetch drops an attempt whose grab the arr now shows", async () => {
    const page = golden(ENDPOINTS["activity.list"], "activity");
    const attempt = page.items.pop();
    if (attempt?.grab?.id !== "attempt-5") {
      throw new Error("the activity golden ends with no attempt");
    }
    const sent = { ...attempt, grab: { ...attempt.grab, at: "2026-11-09T15:00:00Z" } };
    const shown = {
      ...attempt,
      grab: { ...attempt.grab, id: "sonarr-11", at: "2026-11-09T15:00:05Z" },
    };
    server().answer(ENDPOINTS["activity.list"], { ...page, items: [sent, ...page.items] });
    const s = createActivityStore();
    await s.load();
    server().answer(ENDPOINTS["activity.list"], olderActivity());
    await s.older();
    const after = { ...page, items: [shown, ...page.items] };
    server().answer(ENDPOINTS["activity.list"], after);
    await s.refetch();
    const now = ["sonarr-11", ...newest.slice(0, -1)];
    expect(idsOf(s)).toEqual([...now, ...dayBefore]);

    delete after.next_cursor;
    server().answer(ENDPOINTS["activity.list"], after);
    await s.refetch();
    expect(idsOf(s)).toEqual(now);
  });

  it("activity: an older page whose cursor no longer opens reads the newest page again", async () => {
    server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
    const s = createActivityStore();
    await s.load();
    const head = {
      ...golden(ENDPOINTS["activity.list"], "activity"),
      next_cursor: "c2VhbGVkLWhlYWQ",
    };
    refuseCursors(server(), ENDPOINTS["activity.list"], head);
    expect((await s.older())?.ok).toBe(true);
    expect(queriesOf(server(), "activity.list")).toEqual(["", "?cursor=c2VhbGVkLW5leHQ", ""]);
    expect(idsOf(s)).toEqual(newest);
    expect(s.next.value).toBe("c2VhbGVkLWhlYWQ");
  });

  it("activity: a refetch from a restarted server replaces the older pages and their cursor", async () => {
    server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
    const s = createActivityStore();
    await s.load();
    server().answer(ENDPOINTS["activity.list"], {
      ...olderActivity(),
      next_cursor: "c2VhbGVkLW5leHQ",
    });
    await s.older();
    const restarted = { ...at, store_epoch: "fedcba98765432100123456789abcdef" };
    server().answer(ENDPOINTS["activity.list"], {
      ...golden(ENDPOINTS["activity.list"], "activity"),
      ...restarted,
      next_cursor: "c2VhbGVkLWhlYWQ",
    });
    expect((await s.refetch()).ok).toBe(true);
    expect(idsOf(s)).toEqual(newest);
    expect(s.next.value).toBe("c2VhbGVkLWhlYWQ");
    expect(s.at.value).toEqual(restarted);
  });

  it("activity: the query it was made with rides every page", async () => {
    server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
    await createActivityStore({ since: "mark" }).load();
    expect(queriesOf(server(), "activity.list")).toEqual(["?since=mark"]);
  });

  it("feed: the snapshot", async () => {
    server().answer(ENDPOINTS["feed.get"], golden(ENDPOINTS["feed.get"], "feed"));
    const s = createFeedStore();
    expect((await s.load()).ok).toBe(true);
    expect(s.feed.value?.generation).toBe(golden(ENDPOINTS["feed.get"], "feed").generation);
    expect(s.at.value).toEqual(at);
  });

  it("releases: one page with its cursors and counts", async () => {
    server().answer(ENDPOINTS["releases.list"], golden(ENDPOINTS["releases.list"], "releases"));
    const s = createReleasesStore();
    expect((await s.load({ tracker: "nyaa" })).ok).toBe(true);
    expect(queriesOf(server(), "releases.list")).toEqual(["?tracker=nyaa"]);
    expect(s.items.ids.value).toEqual(["nyaa:1902345", "ab:88231"]);
    expect(s.page.value).toEqual({
      next_cursor: "c2VhbGVkLW5leHQ",
      prev_cursor: "c2VhbGVkLXByZXY",
      total: 186,
      offset: 50,
    });
    expect(s.at.value).toEqual(at);
  });

  it("releases: a status filter is sent as one status= per status", async () => {
    server().answer(ENDPOINTS["releases.list"], golden(ENDPOINTS["releases.list"], "releases"));
    const s = createReleasesStore();
    await s.load({ status: ["not_grabbed", "unknown"] });
    expect(queriesOf(server(), "releases.list")).toEqual(["?status=not_grabbed&status=unknown"]);
  });

  it("releases: a refetch whose cursor no longer opens reads the first page", async () => {
    const releases = golden(ENDPOINTS["releases.list"], "releases");
    server().answer(ENDPOINTS["releases.list"], releases);
    const s = createReleasesStore();
    await s.load({ tracker: "nyaa", cursor: "c2VhbGVkLW5leHQ" });
    const head = { ...releases, next_cursor: "c2VhbGVkLWhlYWQ", offset: 0 };
    delete head.prev_cursor;
    refuseCursors(server(), ENDPOINTS["releases.list"], head);
    expect((await s.refetch()).ok).toBe(true);
    expect(queriesOf(server(), "releases.list")).toEqual([
      "?tracker=nyaa&cursor=c2VhbGVkLW5leHQ",
      "?tracker=nyaa&cursor=c2VhbGVkLW5leHQ",
      "?tracker=nyaa",
    ]);
    expect(s.page.value).toEqual({ next_cursor: "c2VhbGVkLWhlYWQ", total: 186, offset: 0 });
    expect((await s.refetch()).ok).toBe(true);
    expect(queriesOf(server(), "releases.list").at(-1)).toBe("?tracker=nyaa");
  });

  it("settings: one part by name", async () => {
    server().answer(
      ENDPOINTS["settings.get"],
      golden(ENDPOINTS["settings.get"], "settings_connections"),
    );
    const s = createSettingsStore("connections");
    expect((await s.load()).ok).toBe(true);
    expect(server().calls.map((c) => new URL(c.url).pathname)).toEqual([
      "/api/v1/settings/connections",
    ]);
    expect(s.value.value?.version).toBe(2);
    expect(s.value.value?.tag).toBe("9f86d081884c7d65.2");
    expect(s.at.value).toEqual(at);
  });

  it("library and releases: a change of anything their reads show makes them refetch", async () => {
    serveLibrary();
    server().answer(ENDPOINTS["releases.list"], golden(ENDPOINTS["releases.list"], "releases"));
    const library = createLibraryStore();
    const releases = createReleasesStore();
    await Promise.all([library.load(), releases.load()]);
    const told = (kind: ChangeKind): SyncedStore[] =>
      planFrame({ store_epoch: at.store_epoch, rev: at.rev + 1, kinds: [kind] }, [
        library,
        releases,
      ]);
    // The Library resolves the ignored entries, the default filter and the owner's mark.
    for (const kind of ["entry", "dismissal", "settings", "last_seen"] as const) {
      expect(told(kind)).toEqual([library]);
    }
    // A release's lines name the copies it is for.
    for (const kind of ["copy", "grabs"] as const) {
      expect(told(kind)).toEqual([library, releases]);
    }
    expect(told("feed")).toEqual([releases]);
  });

  it("a failed load answers the error and keeps what the store held", async () => {
    serveLibrary();
    const s = createLibraryStore();
    await s.load();
    server().refuse(ENDPOINTS["library.get"], "store_corrupt");
    server().refuse(ENDPOINTS["library.counts"], "store_corrupt");
    const r = await s.load();
    expect(r.ok).toBe(false);
    expect(r.page.ok || r.page.failure !== "http" ? null : r.page.code).toBe("store_corrupt");
    expect(r.counts.ok || r.counts.failure !== "http" ? null : r.counts.code).toBe("store_corrupt");
    expect(s.copies.size).toBe(2);
    expect(s.page.value?.total).toBe(120);
    expect(s.counts.value?.matched).toBe(41);
    expect(s.at.value).toEqual(at);
  });
});
