import { afterEach, describe, expect, it, vi } from "vitest";

const KEY = "cp-theme";

interface Stage {
  mediaListeners: () => number;
  storageListeners: () => number;
}

// localStorage and matchMedia are stubbed whole; the attribute lands on the real <html>.
function stage(stored: string | null, osDark: boolean): Stage {
  let media = 0;
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => (k === KEY ? stored : null),
    setItem: () => undefined,
  });
  vi.stubGlobal("matchMedia", (query: string) => ({
    media: query,
    matches: osDark,
    addEventListener: () => {
      media++;
    },
    removeEventListener: () => {
      media--;
    },
  }));
  const add = vi.spyOn(window, "addEventListener");
  return {
    mediaListeners: () => media,
    storageListeners: () => add.mock.calls.filter(([type]) => type === "storage").length,
  };
}

let run = 0;
// A fresh specifier per case, because the browser runner never re-evaluates a cached module.
async function runPrepaint(): Promise<void> {
  run++;
  await import(/* @vite-ignore */ `./prepaint.ts?case=${String(run)}`);
}

const cases: [stored: string | null, osDark: boolean, want: "light" | "dark"][] = [
  [null, false, "light"],
  [null, true, "dark"],
  ["blue", true, "dark"],
  ["light", true, "light"],
  ["dark", false, "dark"],
  ["system", true, "dark"],
  ["system", false, "light"],
];

describe("prepaint", () => {
  afterEach(() => {
    document.documentElement.removeAttribute("data-theme");
  });

  for (const [stored, osDark, want] of cases) {
    it(`sets data-theme to ${want} for ${String(stored)} with the OS ${osDark ? "dark" : "light"}`, async () => {
      const s = stage(stored, osDark);

      await runPrepaint();

      expect(document.documentElement.getAttribute("data-theme")).toBe(want);
      expect(s.mediaListeners()).toBe(0);
      expect(s.storageListeners()).toBe(0);
    });
  }

  it("paints the OS theme when storage refuses the read", async () => {
    stage(null, true);
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new DOMException("denied", "SecurityError");
      },
      setItem: () => undefined,
    });
    await runPrepaint();

    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
  });
});
