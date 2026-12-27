import { describe, expect, it } from "vitest";

import { dismissalsSet, ENDPOINTS } from "./api/client.gen.js";
import { useFake } from "./test-support/fake.js";

const server = useFake();

describe("an outcome_unknown answer", () => {
  it("decodes as failure decode when it carries a detail, since the code declares none", async () => {
    server().refuse(ENDPOINTS["dismissals.set"], "outcome_unknown", {
      detail: { code: "arr_status", status: 502, transient: true },
    });
    const r = await dismissalsSet({
      arr: "sonarr",
      al_id: 1,
      body: { release_key: "0123456789abcdef0123456789abcdef" },
    });
    expect(r.ok).toBe(false);
    expect(r.ok ? undefined : r.failure).toBe("decode");
  });

  it("reads as an http failure with no detail", async () => {
    server().refuse(ENDPOINTS["dismissals.set"], "outcome_unknown");
    const r = await dismissalsSet({
      arr: "sonarr",
      al_id: 1,
      body: { release_key: "0123456789abcdef0123456789abcdef" },
    });
    expect(r.ok ? undefined : r.failure).toBe("http");
  });
});
