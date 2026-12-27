import type { ChangeKind, Changed } from "../api/types.gen.js";
import type { SyncedStore } from "./synced.js";

/** What a reconnect learns of the feed: its epoch and, per kind, the revision of its last change. */
interface Listening {
  readonly store_epoch: string;
  readonly floors: Partial<Record<ChangeKind, number>>;
}

// The in-memory kinds have no revision, so a store following one refetches on every frame naming it
// and on every reconnect.
const LIVE: ReadonlySet<ChangeKind> = new Set<ChangeKind>([
  "store_health",
  "run_progress",
  "gate_state",
]);

function followsLive(store: SyncedStore, kinds: readonly ChangeKind[]): boolean {
  return store.kinds.some((k) => LIVE.has(k) && kinds.includes(k));
}

/**
 * The stores one `changed` frame makes refetch: each loaded store listing a kind the frame names,
 * when the frame is of another epoch, past the store's revision, or of an in-memory kind. A store
 * that has not loaded is left to its own load.
 */
export function planFrame(frame: Changed, stores: readonly SyncedStore[]): SyncedStore[] {
  return stores.filter((s) => {
    const at = s.at.value;
    if (at === null || !s.kinds.some((k) => frame.kinds.includes(k))) {
      return false;
    }
    if (followsLive(s, frame.kinds)) {
      return true;
    }
    return frame.rev !== undefined && (frame.store_epoch !== at.store_epoch || frame.rev > at.rev);
  });
}

/**
 * The stores to refetch after the stream could have missed frames: each loaded store under another
 * epoch, following an in-memory kind, or listing a kind whose floor is past the store's revision.
 */
export function planReconnect(listening: Listening, stores: readonly SyncedStore[]): SyncedStore[] {
  return stores.filter((s) => {
    const at = s.at.value;
    if (at === null) {
      return false;
    }
    if (listening.store_epoch !== at.store_epoch || followsLive(s, [...LIVE])) {
      return true;
    }
    return s.kinds.some((k) => (listening.floors[k] ?? -Infinity) > at.rev);
  });
}
