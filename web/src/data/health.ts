import {
  batch,
  createStore,
  signal,
  type ReadonlySignal,
  type Store,
} from "@cplieger/reactive/signal";

import { healthList } from "../api/client.gen.js";
import type { ChangeKind, Component, Notice } from "../api/types.gen.js";
import { atOf, coalesced, latest, type At, type SyncedStore } from "./synced.js";

/** The status store: one key per component id, in the answer's order, and the notices. */
export interface HealthStore extends SyncedStore {
  readonly components: Store<Record<string, Component | undefined>>;
  readonly ids: ReadonlySignal<readonly string[]>;
  readonly notices: ReadonlySignal<readonly Notice[]>;
  readonly at: ReadonlySignal<At | null>;
  load(): ReturnType<typeof healthList>;
  refetch(): ReturnType<typeof healthList>;
}

const kinds: readonly ChangeKind[] = [
  "health",
  "problems",
  "store_health",
  "run_progress",
  "gate_state",
];

/** A status store holding nothing until its first load. */
export function createHealthStore(): HealthStore {
  const components = createStore<Record<string, Component | undefined>>();
  const ids = signal<readonly string[]>([]);
  const notices = signal<readonly Notice[]>([]);
  const at = signal<At | null>(null);

  const load = latest(healthList, (r) => {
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
      notices.value = r.data.notices;
      at.value = atOf(r.data);
    });
  });

  return { components, ids, notices, at, kinds, load, refetch: coalesced(load) };
}
