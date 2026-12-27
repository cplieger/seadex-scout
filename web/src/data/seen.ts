import type { ReadonlySignal } from "@cplieger/reactive/signal";

import type { At } from "./synced.js";

interface Held {
  readonly at: ReadonlySignal<At | null>;
}

/**
 * The tab's view cursor, which Mark all seen submits: the smaller `seq` of the Library's answer and
 * the Since box's activity answer, so nothing committed after the tab's data is marked seen. Null
 * until both are held. Every load and refetch takes its answer's `seq`.
 */
export function viewCursor(library: Held, since: Held): number | null {
  const a = library.at.value;
  const b = since.at.value;
  return a === null || b === null ? null : Math.min(a.seq, b.seq);
}
