import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { NavCommand } from "./bus.js";
import { defaultLibraryQuery, type Route } from "./route-path.js";
import { createFilterHistory, FILTER_TYPING_DELAY_MS } from "./url-filters.js";

const withText = (q: string): Route => ({
  name: "library",
  query: { ...defaultLibraryQuery(), q },
});

describe("createFilterHistory", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("waits 250 ms", () => {
    expect(FILTER_TYPING_DELAY_MS).toBe(250);
  });

  it("pushes one entry for a discrete change at once", () => {
    const sent: NavCommand[] = [];
    const history = createFilterHistory({ navigate: (c) => sent.push(c) });
    history.change(withText(""));

    expect(sent).toEqual([{ route: withText(""), replace: false }]);
  });

  it("replaces the entry once, 250 ms after the last keystroke", () => {
    const sent: NavCommand[] = [];
    const history = createFilterHistory({ navigate: (c) => sent.push(c) });
    history.type(withText("f"));
    vi.advanceTimersByTime(200);
    history.type(withText("fr"));
    vi.advanceTimersByTime(249);
    expect(sent).toEqual([]);
    vi.advanceTimersByTime(1);

    expect(sent).toEqual([{ route: withText("fr"), replace: true }]);
  });

  it("drops pending typing when a discrete change follows", () => {
    const sent: NavCommand[] = [];
    const history = createFilterHistory({ navigate: (c) => sent.push(c) });
    history.type(withText("fr"));
    history.change(withText("fr"));
    vi.advanceTimersByTime(FILTER_TYPING_DELAY_MS * 2);

    expect(sent).toEqual([{ route: withText("fr"), replace: false }]);
  });

  it("sends nothing after dispose", () => {
    const sent: NavCommand[] = [];
    const history = createFilterHistory({ navigate: (c) => sent.push(c) });
    history.type(withText("fr"));
    history.dispose();
    vi.advanceTimersByTime(FILTER_TYPING_DELAY_MS * 2);
    history.change(withText(""));

    expect(sent).toEqual([]);
  });
});
