import type { ClientResult } from "@cplieger/reactive/fetch";
import type { ReadonlySignal } from "@cplieger/reactive/signal";

/** Where a store's data was read: the change sequence's head. */
export interface At {
  readonly seq: number;
}

/** A data store over one read, which reads it again once a list it shows has moved. */
export interface ReadStore {
  /** Null until the first load succeeds. */
  readonly at: ReadonlySignal<At | null>;
  /** Reads the store's GET again; a failed load keeps what the store held. */
  load(): Promise<{ readonly ok: boolean }>;
  /**
   * Reads the store's GET again. Calls made while one is in flight share one more read, issued
   * once it settles, so a burst of them costs at most two reads.
   */
  refetch(): Promise<{ readonly ok: boolean }>;
}

/** The answer's position, with every other envelope field dropped. */
export function atOf(answer: At): At {
  return { seq: answer.seq };
}

/**
 * Whether `answer` refused the page cursor it was asked with. A cursor stops opening when the server
 * restarts and after 24 hours, and the list is then read again from its first page.
 */
export function cursorRefused<T, E extends string>(answer: ClientResult<T, E>): boolean {
  return !answer.ok && answer.failure === "http" && answer.code === "cursor_invalid";
}

/**
 * Runs `load` so that only the newest call's answer is applied: an older answer that arrives late is
 * dropped, because the newer one was read later.
 */
export function latest<A extends unknown[], R>(
  load: (...args: A) => Promise<R>,
  apply: (answer: R) => void,
): (...args: A) => Promise<R> {
  let issued = 0;
  return async (...args) => {
    const mine = ++issued;
    const answer = await load(...args);
    if (mine === issued) {
      apply(answer);
    }
    return answer;
  };
}

/**
 * Wraps `read` as a store's `refetch`: a call while a read is in flight waits for it and then shares
 * one more read with every other such call, because what called for it may be a
 * change that read did not see.
 */
export function coalesced<R>(read: () => Promise<R>): () => Promise<R> {
  let running: Promise<R> | null = null;
  let queued: Promise<R> | null = null;
  function start(): Promise<R> {
    const p = read().finally(() => {
      if (running === p) {
        running = null;
      }
    });
    running = p;
    return p;
  }
  return () => {
    if (running === null) {
      return start();
    }
    queued ??= running
      .then(
        () => undefined,
        () => undefined,
      )
      .then(() => {
        queued = null;
        return start();
      });
    return queued;
  };
}
