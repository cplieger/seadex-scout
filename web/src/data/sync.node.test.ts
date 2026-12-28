import { describe, expect, it, vi } from "vitest";

import { ENDPOINTS } from "../api/client.gen.js";
import { golden, useFake } from "../test-support/fake.js";
import { createActivityStore } from "./activity.js";
import { createFeedStore } from "./feed.js";
import { createHealthStore } from "./health.js";
import { createLibraryStore } from "./library.js";
import { createSettingsStore } from "./settings.js";
import { planFrame, planReconnect } from "./sync.js";
import type { SyncedStore } from "./synced.js";

const server = useFake();

const EPOCH = "0123456789abcdeffedcba9876543210";
const OTHER_EPOCH = "fedcba98765432100123456789abcdef";

// Every golden answers at rev 4812.
function serveGoldens(): void {
  server().answer(ENDPOINTS["library.get"], golden(ENDPOINTS["library.get"], "library"));
  server().answer(
    ENDPOINTS["library.counts"],
    golden(ENDPOINTS["library.counts"], "library_counts"),
  );
  server().answer(ENDPOINTS["health.list"], golden(ENDPOINTS["health.list"], "health"));
  server().answer(ENDPOINTS["activity.list"], golden(ENDPOINTS["activity.list"], "activity"));
  server().answer(ENDPOINTS["feed.get"], golden(ENDPOINTS["feed.get"], "feed"));
  server().answer(
    ENDPOINTS["settings.get"],
    golden(ENDPOINTS["settings.get"], "settings_connections"),
  );
}

// How many requests each row received.
function requests(): Map<string, number> {
  const n = new Map<string, number>();
  for (const c of server().calls) {
    n.set(c.name, (n.get(c.name) ?? 0) + 1);
  }
  return n;
}

async function loaded(): Promise<{
  library: ReturnType<typeof createLibraryStore>;
  health: ReturnType<typeof createHealthStore>;
  activity: ReturnType<typeof createActivityStore>;
  feed: ReturnType<typeof createFeedStore>;
  settings: ReturnType<typeof createSettingsStore>;
}> {
  const stores = {
    library: createLibraryStore(),
    health: createHealthStore(),
    activity: createActivityStore(),
    feed: createFeedStore(),
    settings: createSettingsStore("connections"),
  };
  await Promise.all(Object.values(stores).map((s) => s.load()));
  return stores;
}

// Whether a request is a library.get page read, which these tests hold back; the counts pass.
function isPage(input: RequestInfo | URL, init?: RequestInit): boolean {
  return new URL(new Request(input, init).url).pathname === "/api/v1/library";
}

async function refetchAll(stores: readonly SyncedStore[]): Promise<void> {
  await Promise.all(stores.map((s) => s.refetch()));
}

describe("planFrame", () => {
  it("refetches a store listing copy once on a frame naming copy, with no catch-up call", async () => {
    serveGoldens();
    const { library, feed } = await loaded();
    const stores = planFrame({ store_epoch: EPOCH, rev: 4900, kinds: ["copy"] }, [library, feed]);
    expect(stores).toEqual([library]);
    await refetchAll(stores);
    expect(requests()).toEqual(
      new Map([
        ["library.get", 2],
        ["library.counts", 2],
        ["health.list", 1],
        ["activity.list", 1],
        ["feed.get", 1],
        ["settings.get", 1],
      ]),
    );
  });

  it("refetches no store listing copy on a frame naming feed", async () => {
    serveGoldens();
    const { library, feed } = await loaded();
    expect(planFrame({ store_epoch: EPOCH, rev: 4900, kinds: ["feed"] }, [library])).toEqual([]);
    expect(planFrame({ store_epoch: EPOCH, rev: 4900, kinds: ["feed"] }, [library, feed])).toEqual([
      feed,
    ]);
  });

  it("refetches nothing for a frame at or below the revision a store holds", async () => {
    serveGoldens();
    const { library } = await loaded();
    for (const rev of [4811, 4812]) {
      expect(planFrame({ store_epoch: EPOCH, rev, kinds: ["copy"] }, [library])).toEqual([]);
    }
  });

  it("leaves a store that has not loaded yet to its own load", () => {
    const library = createLibraryStore();
    expect(planFrame({ store_epoch: EPOCH, rev: 4900, kinds: ["copy"] }, [library])).toEqual([]);
  });

  it("refetches the stores a frame of another epoch names, whatever its revision", async () => {
    serveGoldens();
    const { library, health } = await loaded();
    expect(
      planFrame({ store_epoch: OTHER_EPOCH, rev: 1, kinds: ["copy"] }, [library, health]),
    ).toEqual([library]);
  });

  it("refetches the stores listing the kind of a frame with no revision", async () => {
    serveGoldens();
    const { library, health, activity, feed } = await loaded();
    const all = [library, health, activity, feed];
    expect(planFrame({ store_epoch: EPOCH, kinds: ["store_health"] }, all)).toEqual([health]);
    expect(planFrame({ store_epoch: EPOCH, kinds: ["run_progress"] }, all)).toEqual([health]);
    expect(planFrame({ store_epoch: EPOCH, kinds: ["gate_state"] }, all)).toEqual([health]);
    expect(planFrame({ store_epoch: EPOCH, kinds: ["grabs"] }, all)).toEqual([library, activity]);
  });
});

describe("refetch", () => {
  it("coalesces the frames that arrive during a refetch into one more", async () => {
    server().answer(ENDPOINTS["library.get"], golden(ENDPOINTS["library.get"], "library"));
    server().answer(
      ENDPOINTS["library.counts"],
      golden(ENDPOINTS["library.counts"], "library_counts"),
    );
    const fake = server().fetch;
    let gets = 0;
    let release = (): void => undefined;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    let arrived = (): void => undefined;
    const inFlight = new Promise<void>((resolve) => {
      arrived = resolve;
    });
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      if (!isPage(input, init)) {
        return fake(input, init);
      }
      gets++;
      if (gets === 2) {
        arrived();
        await held;
      }
      return fake(input, init);
    });
    const library = createLibraryStore();
    await library.load();
    const first = library.refetch();
    await inFlight;
    const during = [library.refetch(), library.refetch(), library.refetch()];
    release();
    await Promise.all([first, ...during]);
    expect(gets).toBe(3);
  });

  it("drops a slower answer that lands after a newer one", async () => {
    const library0 = golden(ENDPOINTS["library.get"], "library");
    server().answer(ENDPOINTS["library.get"], { ...library0, rev: 4901 });
    server().answer(
      ENDPOINTS["library.counts"],
      golden(ENDPOINTS["library.counts"], "library_counts"),
    );
    const fake = server().fetch;
    let gets = 0;
    let firstServed = (): void => undefined;
    const served = new Promise<void>((resolve) => {
      firstServed = resolve;
    });
    // The first request's answer is read before the newer one is registered, then held back.
    vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
      if (!isPage(input, init)) {
        return fake(input, init);
      }
      gets++;
      if (gets === 1) {
        const slow = await fake(input, init);
        server().answer(ENDPOINTS["library.get"], { ...library0, rev: 4902 });
        firstServed();
        await new Promise((resolve) => setTimeout(resolve, 50));
        return slow;
      }
      await served;
      return fake(input, init);
    });
    const library = createLibraryStore();
    const slow = library.load();
    const fast = library.load();
    await Promise.all([slow, fast]);
    expect(library.at.value?.rev).toBe(4902);
  });
});

describe("planReconnect", () => {
  it("refetches a view whose held kind's floor is above its position, and only that view", async () => {
    serveGoldens();
    const { settings, feed } = await loaded();
    expect(
      planReconnect({ store_epoch: EPOCH, floors: { feed: 4900, settings: 4812 } }, [
        settings,
        feed,
      ]),
    ).toEqual([feed]);
  });

  it("refetches nothing when every held kind's floor is at or below the views' positions", async () => {
    serveGoldens();
    const { settings, feed } = await loaded();
    expect(
      planReconnect({ store_epoch: EPOCH, floors: { feed: 4812, settings: 4000 } }, [
        settings,
        feed,
      ]),
    ).toEqual([]);
  });

  it("refetches every loaded view under another epoch, and every view following an in-memory kind", async () => {
    serveGoldens();
    const { library, health, feed } = await loaded();
    const unloaded = createLibraryStore();
    expect(
      planReconnect({ store_epoch: OTHER_EPOCH, floors: {} }, [library, feed, unloaded]),
    ).toEqual([library, feed]);
    expect(planReconnect({ store_epoch: EPOCH, floors: {} }, [library, health, feed])).toEqual([
      library,
      health,
    ]);
  });
});
