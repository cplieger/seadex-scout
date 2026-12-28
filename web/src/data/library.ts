import {
  batch,
  createCollection,
  signal,
  type Collection,
  type ReadonlySignal,
} from "@cplieger/reactive/signal";

import { libraryCounts, libraryGet, type LibraryGetArgs } from "../api/client.gen.js";
import type { ChangeKind, Library, LibraryCopy, LibraryCounts } from "../api/types.gen.js";
import { atOf, coalesced, cursorRefused, type At, type SyncedStore } from "./synced.js";

/** The Library query a store is made with; the page cursor is the store's own. */
export type LibraryQuery = Omit<LibraryGetArgs, "cursor">;

type PageRead = Awaited<ReturnType<typeof libraryGet>>;
type CountsRead = Awaited<ReturnType<typeof libraryCounts>>;

/** A read of the page and the counts; ok only when both answered. */
interface LibraryRead {
  readonly ok: boolean;
  readonly page: PageRead;
  readonly counts: CountsRead;
}

/** Where the held page sits in the match, and the cursors of the pages either side. */
interface LibraryPage {
  readonly offset: number;
  readonly total: number;
  readonly next: string | undefined;
  readonly prev: string | undefined;
}

/** One `library.get` page of the Library query and its `library.counts` answer. */
export interface LibraryStore extends SyncedStore {
  /** The page's copies in the server's order, keyed by the copy id, each with its dismissal. */
  readonly copies: Collection<LibraryCopy>;
  readonly page: ReadonlySignal<LibraryPage | null>;
  readonly counts: ReadonlySignal<LibraryCounts | null>;
  readonly at: ReadonlySignal<At | null>;
  /** Reads the first page and the counts. */
  load(): Promise<LibraryRead>;
  /**
   * Reads the held page again at its cursor, and the counts. A cursor the server refuses reads the
   * first page.
   */
  refetch(): Promise<LibraryRead>;
  /** Reads the page after the held one; null on the last page. */
  next(): Promise<PageRead> | null;
  /** Reads the page before the held one; null on the first page. */
  previous(): Promise<PageRead> | null;
}

// Settings holds the ignored entries and the default filter, and `last_seen` the owner's mark.
const kinds: readonly ChangeKind[] = [
  "copy",
  "entry",
  "dismissal",
  "grabs",
  "last_seen",
  "settings",
];

function pageOf(p: Library): LibraryPage {
  return { offset: p.offset, total: p.total, next: p.next_cursor, prev: p.prev_cursor };
}

/** A Library store over `query`, holding nothing until its first load. */
export function createLibraryStore(query: LibraryQuery = {}): LibraryStore {
  const copies = createCollection<LibraryCopy>((c) => c.id);
  const page = signal<LibraryPage | null>(null);
  const counts = signal<LibraryCounts | null>(null);
  const at = signal<At | null>(null);

  // The cursor the held page was read at; undefined for the first page.
  let held: string | undefined;
  // Each read applies only if no later read of its kind was issued.
  let pages = 0;
  let countReads = 0;

  async function readPage(cursor: string | undefined): Promise<PageRead> {
    const mine = ++pages;
    const r = await libraryGet(cursor === undefined ? query : { ...query, cursor });
    if (mine !== pages) {
      return r;
    }
    if (cursor !== undefined && cursorRefused(r)) {
      return readPage(undefined);
    }
    if (r.ok) {
      batch(() => {
        held = cursor;
        copies.setAll(r.data.items);
        page.value = pageOf(r.data);
        at.value = atOf(r.data);
      });
    }
    return r;
  }

  async function readCounts(): Promise<CountsRead> {
    const mine = ++countReads;
    // The counts row sends only its own parameters, so sort and limit stay off it.
    const r = await libraryCounts(query);
    if (r.ok && mine === countReads) {
      counts.value = r.data;
    }
    return r;
  }

  async function read(cursor: string | undefined): Promise<LibraryRead> {
    const [p, c] = await Promise.all([readPage(cursor), readCounts()]);
    return { ok: p.ok && c.ok, page: p, counts: c };
  }

  function turn(cursor: string | undefined): Promise<PageRead> | null {
    return cursor === undefined ? null : readPage(cursor);
  }

  return {
    copies,
    page,
    counts,
    at,
    kinds,
    load: () => read(undefined),
    refetch: coalesced(() => read(held)),
    next: () => turn(page.value?.next),
    previous: () => turn(page.value?.prev),
  };
}
