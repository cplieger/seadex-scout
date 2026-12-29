import { createFakeServer } from "@cplieger/httpwire/testing";
import { afterEach, describe, expect, it, vi } from "vitest";

import told from "../../internal/wire/testdata/finding.json";
import { ENDPOINTS, ERROR_CODES, WIRE_VERSION } from "./api/client.gen.js";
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

describe("a finding's address", () => {
  const finding = "0123456789ab";
  const answer = ENDPOINTS["findings.get"].decode(told, 200);

  function serve() {
    const fake = createFakeServer({
      endpoints: ENDPOINTS,
      wireVersion: WIRE_VERSION,
      errorCodes: ERROR_CODES,
    });
    vi.stubGlobal("fetch", fake.fetch);
    return fake;
  }

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("opens the entry of the finding, on its arr", async () => {
    const spy = spyHistory();
    serve().answer(ENDPOINTS["findings.get"], answer);
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    bus.emit("nav:route", { route: { name: "finding", finding } });
    await vi.waitFor(() => {
      expect(seen).toHaveLength(2);
    });
    stop();

    expect(seen.at(-1)).toEqual({ name: "entry", alId: 21519, tab: "copies", arr: "radarr" });
    expect(spy.replaceState).toHaveBeenLastCalledWith(null, "", "/entry/21519#radarr");
  });

  it("opens the Overview for one no alert told of", async () => {
    const spy = spyHistory();
    serve().refuse(ENDPOINTS["findings.get"], "not_found");
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    bus.emit("nav:route", { route: { name: "finding", finding } });
    await vi.waitFor(() => {
      expect(seen).toHaveLength(2);
    });
    stop();

    expect(seen.at(-1)).toEqual({ name: "overview" });
    expect(spy.replaceState).toHaveBeenLastCalledWith(null, "", "/");
  });

  it("keeps the address while the finding could not be read, so a reload asks again", async () => {
    const spy = spyHistory();
    serve().refuse(ENDPOINTS["findings.get"], "store_unavailable");
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    spy.replaceState.mockClear();
    bus.emit("nav:route", { route: { name: "finding", finding } });
    await vi.waitFor(() => {
      expect(seen).toHaveLength(2);
    });
    stop();

    expect(seen.at(-1)).toEqual({ name: "overview" });
    expect(spy.replaceState).not.toHaveBeenCalled();
  });

  it("gives way to a route asked for while it is read", async () => {
    spyHistory();
    const fake = serve();
    fake.answer(ENDPOINTS["findings.get"], answer);
    const seen: Route[] = [];
    const stop = startRouter((r) => seen.push(r));
    bus.emit("nav:route", { route: { name: "finding", finding } });
    bus.emit("nav:route", { route: library });
    await vi.waitFor(() => {
      expect(fake.calls).toHaveLength(1);
    });
    await new Promise((done) => setTimeout(done, 0));
    stop();

    expect(seen).toEqual([{ name: "overview" }, library]);
  });
});
