import {
  batch,
  createStore,
  signal,
  type ReadonlySignal,
  type Store,
} from "@cplieger/reactive/signal";

import { statusGet } from "../api/client.gen.js";
import type { Component, CurrentCondition, Notice } from "../api/types.gen.js";
import { atOf, coalesced, latest, type At, type ReadStore } from "./synced.js";

/** The status store: what is wrong, one key per component id in the answer's order, and the notices. */
export interface StatusStore extends ReadStore {
  readonly conditions: ReadonlySignal<readonly CurrentCondition[]>;
  readonly components: Store<Record<string, Component | undefined>>;
  readonly ids: ReadonlySignal<readonly string[]>;
  readonly notices: ReadonlySignal<readonly Notice[]>;
  readonly at: ReadonlySignal<At | null>;
  load(): ReturnType<typeof statusGet>;
  refetch(): ReturnType<typeof statusGet>;
}

/** A status store holding nothing until its first load. */
export function createStatusStore(): StatusStore {
  const conditions = signal<readonly CurrentCondition[]>([]);
  const components = createStore<Record<string, Component | undefined>>();
  const ids = signal<readonly string[]>([]);
  const notices = signal<readonly Notice[]>([]);
  const at = signal<At | null>(null);

  const load = latest(statusGet, (r) => {
    if (!r.ok) {
      return;
    }
    const next = r.data.components.map((c) => c.id);
    batch(() => {
      for (const id of ids.value) {
        if (!next.includes(id)) {
          components.set(id, undefined);
        }
      }
      for (const c of r.data.components) {
        components.set(c.id, c);
      }
      ids.value = next;
      conditions.value = r.data.conditions;
      notices.value = r.data.notices;
      at.value = atOf(r.data);
    });
  });

  return { conditions, components, ids, notices, at, load, refetch: coalesced(load) };
}
