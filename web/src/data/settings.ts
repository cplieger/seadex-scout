import { batch, signal, type ReadonlySignal } from "@cplieger/reactive/signal";

import { settingsGet } from "../api/client.gen.js";
import type { ChangeKind, Settings } from "../api/types.gen.js";
import { atOf, coalesced, latest, type At, type SyncedStore } from "./synced.js";

/** One settings part as `GET /api/v1/settings/{part}` answers it. */
export interface SettingsStore extends SyncedStore {
  readonly part: string;
  readonly value: ReadonlySignal<Settings | null>;
  readonly at: ReadonlySignal<At | null>;
  load(): ReturnType<typeof settingsGet>;
  refetch(): ReturnType<typeof settingsGet>;
}

/** A store of the settings part `part`, holding nothing until its first load. */
export function createSettingsStore(part: string): SettingsStore {
  const value = signal<Settings | null>(null);
  const at = signal<At | null>(null);
  const kinds: readonly ChangeKind[] = ["settings"];
  const load = latest(
    () => settingsGet({ part }),
    (r) => {
      if (r.ok) {
        batch(() => {
          value.value = r.data;
          at.value = atOf(r.data);
        });
      }
    },
  );
  return { part, value, at, kinds, load, refetch: coalesced(load) };
}
