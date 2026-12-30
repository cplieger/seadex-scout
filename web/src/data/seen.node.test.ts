import { describe, expect, it } from "vitest";

import { ENDPOINTS } from "../api/client.gen.js";
import type { Activity, Library } from "../api/types.gen.js";
import { golden, useFake } from "../test-support/fake.js";
import { createActivityStore } from "./activity.js";
import { createLibraryStore } from "./library.js";
import { viewCursor } from "./seen.js";

const server = useFake();

function answers(library: Partial<Library>, activity: Partial<Activity>): void {
  server().answer(ENDPOINTS["library.list"], {
    ...golden(ENDPOINTS["library.list"], "library"),
    ...library,
  });
  server().answer(
    ENDPOINTS["library.counts"],
    golden(ENDPOINTS["library.counts"], "library_counts"),
  );
  server().answer(ENDPOINTS["activity.list"], {
    ...golden(ENDPOINTS["activity.list"], "activity"),
    ...activity,
  });
}

describe("the view cursor", () => {
  it("is unknown until both answers are held", async () => {
    answers({ seq: 40 }, { seq: 38 });
    const library = createLibraryStore();
    const since = createActivityStore({ since: "mark" });
    expect(viewCursor(library, since)).toBeNull();
    await library.load();
    expect(viewCursor(library, since)).toBeNull();
    await since.load();
    expect(viewCursor(library, since)).not.toBeNull();
  });

  it("is the smaller seq of the library answer and the Since box's activity answer", async () => {
    answers({ seq: 40 }, { seq: 38 });
    const library = createLibraryStore();
    const since = createActivityStore({ since: "mark" });
    await Promise.all([library.load(), since.load()]);
    expect(viewCursor(library, since)).toBe(38);

    answers({ seq: 37 }, { seq: 41 });
    await Promise.all([library.load(), since.load()]);
    expect(viewCursor(library, since)).toBe(37);
  });

  it("follows the answers a refetch reads", async () => {
    answers({ seq: 40 }, { seq: 38 });
    const library = createLibraryStore();
    const since = createActivityStore({ since: "mark" });
    await Promise.all([library.load(), since.load()]);
    expect(viewCursor(library, since)).toBe(38);

    answers({ seq: 44 }, { seq: 45 });
    await Promise.all([library.refetch(), since.refetch()]);
    expect(viewCursor(library, since)).toBe(44);
  });
});
