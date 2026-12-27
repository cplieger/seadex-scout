import { describe, expect, it } from "vitest";

import { ENDPOINTS } from "../api/client.gen.js";
import { golden, olderActivity, queriesOf, refuseCursors, useFake } from "../test-support/fake.js";
import { createActivityStore } from "./activity.js";
import { createFeedStore, createReleasesStore } from "./feed.js";
import { createHealthStore } from "./health.js";
import { createLibraryStore } from "./library.js";
import { createSettingsStore } from "./settings.js";
import { planFrame } from "./sync.js";

const server = useFake();

const at = { store_epoch: "0123456789abcdeffedcba9876543210", rev: 4812, seq: 90311 };

function serveLibrary(): void {
  server().answer(ENDPOINTS["library.get"], golden(ENDPOINTS["library.get"], "library"));
  server().answer(
    ENDPOINTS["library.counts"],
    golden(ENDPOINTS["library.counts"], "library_counts"),
  );
}

describe("each store loads its endpoint's wire golden", () => {
  it("library: one page of copies keyed by the copy id, its place in the match and the counts", async () => {
    serveLibrary();
    const s = createLibraryStore();
    expect(s.at.value).toBeNull();
    expect((await s.load()).ok).toBe(true);
    expect(s.copies.ids.value).toEqual(["154587:sonarr", "2:radarr"]);
    expect(s.copies.get("154587:sonarr")?.grab?.id).toBe(7);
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
    expect(s.rows.items().map((r) => r.seq)).toEqual([90300, 90200, 90100]);
    expect(s.next.value).toBe("c2VhbGVkLW5leHQ");
    expect(s.totals.value?.copies_removed).toBe(2);
    server().answer(ENDPOINTS["activity.list"], olderActivity(1000));
    expect((await s.older())?.ok).toBe(true);
    expect(queriesOf(server(), "activity.list")).toEqual(["", "?cursor=c2VhbGVkLW5leHQ"]);
    expect(s.rows.items().map((r) => r.seq)).toEqual([90300, 90200, 90100, 89300, 89200, 89100]);
    expect(s.next.value).toBeUndefined();
    expect(await s.older()).toBeNull();
    expect(s.at.value).toEqual(at);
  });

  it("activity: rows of one commit share a seq and are each held", async () => {
    const page = golden(ENDPOINTS["activity.list"], "activity");
    page.items = page.items.map((r) => ({ ...r, seq: 90300 }));
    server().answer(ENDPOINTS["activity.list"], page);
    const s = createActivityStore();
    await s.load();
    expect(s.rows.items().map((r) => r.kind)).toEqual(["grab", "problem", "pass"]);
  });

  it("activity: a first read's row and its top record's own grab row are each held", async () => {
    const page = golden(ENDPOINTS["activity.list"], "activity");
    const grab = page.items.find((r) => r.kind === "grab");
    if (grab?.grab === undefined) {
      throw new Error("the activity golden holds no grab row");
    }
    const backfill = {
      at: "2026-11-01T12:00:00Z",
      oldest: "2026-08-06T09:00:00Z",
      arr: "sonarr" as const,
      top_id: grab.grab.id,
      count: 214,
    };
    page.items = [grab, { kind: "grab_backfill", seq: grab.seq - 1, backfill }];
    server().answer(ENDPOINTS["activity.list"], page);
    const s = createActivityStore();
    expect((await s.load()).ok).toBe(true);
    expect(s.rows.items().map((r) => r.kind)).toEqual(["grab", "grab_backfill"]);
  });

  it("activity: a refetch upserts the newest page by row key and leaves an older page as it was", async () => {
    const first = golden(ENDPOINTS["activity.list"], "activity");
    const [grab, problem, run] = first.items;
    if (grab?.grab === undefined || problem === undefined || run?.run === undefined) {
      throw new Error("the activity golden holds no grab, problem and pass rows");
    }
    server().answer(ENDPOINTS["activity.list"], first);
    const s = createActivityStore();
    await s.load();
    server().answer(ENDPOINTS["activity.list"], olderActivity(1000));
    await s.older();
    expect(planFrame({ store_epoch: at.store_epoch, rev: 4900, kinds: ["runs"] }, [s])).toEqual([
      s,
    ]);
    server().answer(ENDPOINTS["activity.list"], {
      ...first,
      rev: 4900,
      seq: 90500,
      items: [
        { ...run, seq: 90400, run: { ...run.run, id: 89 } },
        { ...grab, seq: 90350, grab: { ...grab.grab, seq: 90350 } },
        problem,
      ],
      next_cursor: "c2VhbGVkLW5leHQy",
    });
    expect((await s.refetch()).ok).toBe(true);
    expect(queriesOf(server(), "activity.list")).toEqual(["", "?cursor=c2VhbGVkLW5leHQ", ""]);
    expect(s.rows.items().map((r) => `${String(r.seq)} ${r.kind}`)).toEqual([
      "90400 pass",
      "90350 grab",
      "90200 problem",
      "90100 pass",
      "89300 grab",
      "89200 problem",
      "89100 pass",
    ]);
    expect(s.next.value).toBeUndefined();
    expect(s.at.value).toEqual({ ...at, rev: 4900, seq: 90500 });
  });

  it("activity: an older page whose cursor no longer opens reads the newest page again", async () => {
    server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
    const s = createActivityStore();
    await s.load();
    const head = { ...olderActivity(0), next_cursor: "c2VhbGVkLWhlYWQ" };
    refuseCursors(server(), ENDPOINTS["activity.list"], head);
    expect((await s.older())?.ok).toBe(true);
    expect(queriesOf(server(), "activity.list")).toEqual(["", "?cursor=c2VhbGVkLW5leHQ", ""]);
    expect(s.rows.items().map((r) => r.seq)).toEqual([90300, 90200, 90100]);
    expect(s.next.value).toBe("c2VhbGVkLWhlYWQ");
  });

  it("activity: a refetch from a restarted server replaces the older pages and their cursor", async () => {
    server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
    const s = createActivityStore();
    await s.load();
    server().answer(ENDPOINTS["activity.list"], {
      ...olderActivity(1000),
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
    expect(s.rows.items().map((r) => r.seq)).toEqual([90300, 90200, 90100]);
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
