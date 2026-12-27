import { readFileSync } from "node:fs";

import {
  createFakeServer,
  type FakeServer,
  type GeneratedEndpoint,
} from "@cplieger/httpwire/testing";
import { afterEach, beforeEach, vi } from "vitest";

import { ENDPOINTS, ERROR_CODES, WIRE_VERSION } from "../api/client.gen.js";
import type { Activity } from "../api/types.gen.js";

const testdata = new URL("../../../internal/wire/testdata/", import.meta.url);

/** The Go wire golden `internal/wire/testdata/<name>.json`, decoded as `ep`'s primary answer. */
export function golden<T>(ep: GeneratedEndpoint<T>, name: string): T {
  const raw: unknown = JSON.parse(readFileSync(new URL(`${name}.json`, testdata), "utf8"));
  return ep.decode(raw, ep.statuses[0] ?? 200);
}

/**
 * A fake of the API for each test of a `.node.test.ts` file, installed as the global `fetch`. It
 * answers only what the generated rows can answer, and rejects a request no answer was registered
 * for. The client sends relative paths, which it resolves only against a `location`.
 */
export function useFake(): () => FakeServer {
  let fake: FakeServer | undefined;
  beforeEach(() => {
    const f = createFakeServer({
      endpoints: ENDPOINTS,
      wireVersion: WIRE_VERSION,
      errorCodes: ERROR_CODES,
    });
    fake = f;
    vi.stubGlobal("location", new URL("http://localhost/"));
    vi.stubGlobal("fetch", f.fetch);
  });
  afterEach(() => {
    fake = undefined;
  });
  return () => {
    if (fake === undefined) {
      throw new Error("useFake: the fake exists only inside a test");
    }
    return fake;
  };
}

/** The query of each request `fake` routed to the row `name`, in order. */
export function queriesOf(fake: FakeServer, name: string): string[] {
  return fake.calls.filter((c) => c.name === name).map((c) => new URL(c.url).search);
}

/**
 * Makes `fake` refuse each request to `ep` that carries a cursor with `cursor_invalid`, as the server
 * does after a restart, and answer `head` to each one without. Requests to other rows pass through.
 */
export function refuseCursors<T>(fake: FakeServer, ep: GeneratedEndpoint<T>, head: T): void {
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(new Request(input, init).url);
    if (url.pathname === ep.path) {
      if (url.searchParams.has("cursor")) {
        fake.refuse(ep, "cursor_invalid");
      } else {
        fake.answer(ep, head);
      }
    }
    return fake.fetch(input, init);
  });
}

/** The activity golden's page moved `by` down the log: older seqs, and other records' ids. */
export function olderActivity(by: number): Activity {
  const page = golden(ENDPOINTS["activity.list"], "activity");
  const items = page.items.map((r) => {
    const out = { ...r, seq: r.seq - by };
    if (out.run !== undefined) {
      out.run = { ...out.run, id: out.run.id + by };
    }
    if (out.problem !== undefined) {
      out.problem = { ...out.problem, id: out.problem.id + by };
    }
    if (out.grab !== undefined) {
      out.grab = { ...out.grab, id: out.grab.id + by, seq: r.seq - by };
    }
    return out;
  });
  const older: Activity = { ...page, items };
  delete older.next_cursor;
  return older;
}
