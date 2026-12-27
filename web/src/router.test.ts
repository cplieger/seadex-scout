import { describe, expect, it, vi } from "vitest";

import { bus } from "./bus.js";
import { buildPath, defaultLibraryQuery, type Route } from "./route-path.js";
import { startRouter } from "./router.js";

// Spies keep the runner's own iframe URL where it is; `restoreMocks` puts them back.
function spyHistory() {
  return {
    pushState: vi.spyOn(History.prototype, "pushState").mockImplementation(() => undefined),
    replaceState: vi.spyOn(History.prototype, "replaceState").mockImplementation(() => undefined),
  };
}

const library: Route = { name: "library", query: { ...defaultLibraryQuery(), need: ["upgrade"] } };

describe("startRouter", () => {
  it("replaces a non-canonical location before the first render", () => {
    const spy = spyHistory();
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    stop();

    // The runner's own path is owned by no screen, so it settles on the Overview.
    expect(spy.replaceState).toHaveBeenCalledWith(null, "", "/");
    expect(spy.pushState).not.toHaveBeenCalled();
    expect(seen).toEqual([{ name: "overview" }]);
  });

  it("pushes a navigation command and renders its route", () => {
    const spy = spyHistory();
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    bus.emit("nav:route", { route: library });
    stop();

    expect(spy.pushState).toHaveBeenCalledWith(null, "", buildPath(library));
    expect(seen.at(-1)).toEqual(library);
  });

  it("replaces the entry for a command that asks to", () => {
    const spy = spyHistory();
    const stop = startRouter(() => undefined);
    spy.replaceState.mockClear();
    bus.emit("nav:route", { route: library, replace: true });
    stop();

    expect(spy.replaceState).toHaveBeenCalledWith(null, "", buildPath(library));
    expect(spy.pushState).not.toHaveBeenCalled();
  });

  it("renders the location again on popstate", () => {
    spyHistory();
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    window.dispatchEvent(new PopStateEvent("popstate"));
    stop();

    expect(seen).toHaveLength(2);
  });

  it("writes nothing and renders nothing after it stops", () => {
    const spy = spyHistory();
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    stop();
    spy.pushState.mockClear();
    bus.emit("nav:route", { route: library });
    window.dispatchEvent(new PopStateEvent("popstate"));

    expect(spy.pushState).not.toHaveBeenCalled();
    expect(seen).toHaveLength(1);
  });
});
