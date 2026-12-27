import { ActionError, defineAction } from "@cplieger/reactive/actions";
import { afterEach, describe, expect, it } from "vitest";

import { startActions } from "./actions-boot.js";
import { errorCodeLabel, failureLabel, MAY_HAVE_RUN } from "./labels.js";

function toasts(): HTMLElement[] {
  return [...document.querySelectorAll<HTMLElement>(".cp-toast")];
}

afterEach(() => {
  for (const n of document.querySelectorAll(".cp-toast-stack, .cp-toast-slot")) {
    n.remove();
  }
});

describe("startActions", () => {
  it("shows an action's success notice as a success toast", async () => {
    startActions();
    const save = defineAction({
      name: "fixture.save",
      run: () => Promise.resolve(1),
      success: "Saved",
    });
    await save.dispatch(undefined);
    const shown = toasts();
    expect(shown).toHaveLength(1);
    expect(shown[0]?.dataset["kind"]).toBe("success");
    expect(shown[0]?.textContent).toContain("Saved");
  });

  it("shows an action's error as an error toast with Retry when the error is retryable", async () => {
    startActions();
    let runs = 0;
    const fail = defineAction({
      name: "fixture.fail",
      run: () => {
        runs++;
        return Promise.reject(new ActionError("the arr refused it"));
      },
      retryable: () => true,
    });
    await fail.dispatch(undefined);
    const shown = toasts();
    expect(shown).toHaveLength(1);
    expect(shown[0]?.dataset["kind"]).toBe("danger");
    expect(shown[0]?.textContent).toContain("the arr refused it");
    const retry = [...(shown[0]?.querySelectorAll("button") ?? [])].find(
      (b) => b.textContent === "Retry",
    );
    expect(retry).toBeDefined();
    retry?.click();
    await expect.poll(() => runs).toBe(2);
  });

  async function refuse(error: ActionError): Promise<HTMLElement | undefined> {
    startActions();
    const fail = defineAction({
      name: "fixture.refused",
      run: () => Promise.reject(error),
    });
    await fail.dispatch(undefined);
    const shown = toasts();
    expect(shown).toHaveLength(1);
    expect(shown[0]?.dataset["kind"]).toBe("danger");
    return shown[0];
  }

  it("words a refusal whose code has a row from labels.ts, never the envelope's English", async () => {
    const english = "If-Match names version 3, the row is at version 4";
    const shown = await refuse(new ActionError(english, { status: 412, code: "stale_version" }));
    expect(shown?.textContent).toContain(errorCodeLabel("stale_version"));
    expect(shown?.textContent).not.toContain(english);
    expect(shown?.textContent).not.toContain(MAY_HAVE_RUN);
  });

  it("words reactive's own replay_window_ended from its row", async () => {
    const shown = await refuse(
      new ActionError("resend past the replay window", {
        code: "replay_window_ended",
        mayHaveRun: true,
        final: true,
      }),
    );
    expect(shown?.textContent).toContain(failureLabel("replay_window_ended"));
    expect(shown?.textContent).not.toContain("resend past the replay window");
  });

  it("adds the doubt line to a failure that may have run", async () => {
    const shown = await refuse(
      new ActionError("upstream timed out", {
        status: 500,
        code: "internal_error",
        mayHaveRun: true,
      }),
    );
    expect(shown?.textContent).toContain(errorCodeLabel("internal_error"));
    expect(shown?.textContent).toContain(MAY_HAVE_RUN);
  });

  it("shows the server's message for a code labels.ts has no row for", async () => {
    const shown = await refuse(
      new ActionError("Sonarr is mid-update", { status: 409, code: "zz_unlisted" }),
    );
    expect(shown?.textContent).toContain("Sonarr is mid-update");
  });

  it("shows a definition's own words as given", async () => {
    startActions();
    const fail = defineAction({
      name: "fixture.worded",
      run: () => Promise.reject(new ActionError("refused", { status: 412, code: "stale_version" })),
      error: "The filter was not saved",
    });
    await fail.dispatch(undefined);
    expect(toasts()[0]?.textContent).toContain("The filter was not saved");
    expect(toasts()[0]?.textContent).not.toContain(errorCodeLabel("stale_version"));
  });
});
