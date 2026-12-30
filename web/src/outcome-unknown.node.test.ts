import { describe, expect, it } from "vitest";

import { copiesDismiss, ENDPOINTS } from "./api/client.gen.js";
import { useFake } from "./test-support/fake.js";

const server = useFake();

describe("an outcome_unknown answer", () => {
  it("reads as an http failure with no detail", async () => {
    server().refuse(ENDPOINTS["copies.dismiss"], "outcome_unknown");
    const r = await copiesDismiss({
      arr: "sonarr",
      al_id: 1,
      body: { release_key: "0123456789abcdef0123456789abcdef" },
    });
    expect(r.ok ? undefined : r.failure).toBe("http");
  });
});
