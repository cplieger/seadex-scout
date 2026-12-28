import type { ChangeKind, Changed } from "../api/types.gen.js";
import type { SyncedStore } from "./synced.js";

/** What a reconnect learns of the feed: its epoch and, per kind, the revision of its last change. */
interface Listening {
  readonly store_epoch: string;
  readonly floors: Partial<Record<ChangeKind, number>>;
}

// The kinds a frame can name with no revision, since their facts, or for grabs what the arrs last
// said, live in memory: no floor tells of a change a view missed.
const LIVE: ReadonlySet<ChangeKind> = new Set<ChangeKind>([
  "store_health",
  "run_progress",
  "gate_state",
  "grabs",
]);

/**
 * The stores one `changed` frame makes refetch: each loaded store listing a kind the frame names,
 * when the frame has no revision, is of another epoch or is past the store's revision. A store that
 * has not loaded is left to its own load.
 */
export function planFrame(frame: Changed, stores: readonly SyncedStore[]): SyncedStore[] {
  return stores.filter((s) => {
    const at = s.at.value;
    return (
      at !== null &&
      s.kinds.some((k) => frame.kinds.includes(k)) &&
      (frame.rev === undefined || frame.store_epoch !== at.store_epoch || frame.rev > at.rev)
    );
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
    if (listening.store_epoch !== at.store_epoch || s.kinds.some((k) => LIVE.has(k))) {
      return true;
    }
    return s.kinds.some((k) => (listening.floors[k] ?? -Infinity) > at.rev);
  });
}
