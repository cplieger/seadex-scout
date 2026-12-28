import {
  batch,
  createCollection,
  signal,
  type Collection,
  type ReadonlySignal,
} from "@cplieger/reactive/signal";

import { feedGet, releasesList, type ReleasesListArgs } from "../api/client.gen.js";
import type { ChangeKind, Feed, ReleaseItem } from "../api/types.gen.js";
import { atOf, coalesced, cursorRefused, latest, type At, type SyncedStore } from "./synced.js";

/** The indexer feed's snapshot: its scopes and generation. */
export interface FeedStore extends SyncedStore {
  readonly feed: ReadonlySignal<Feed | null>;
  readonly at: ReadonlySignal<At | null>;
  load(): ReturnType<typeof feedGet>;
  refetch(): ReturnType<typeof feedGet>;
}

/** A feed store holding nothing until its first load. */
export function createFeedStore(): FeedStore {
  const feed = signal<Feed | null>(null);
  const at = signal<At | null>(null);
  const kinds: readonly ChangeKind[] = ["feed", "settings"];
  const load = latest(feedGet, (r) => {
    if (r.ok) {
      batch(() => {
        feed.value = r.data;
        at.value = atOf(r.data);
      });
    }
  });
  return { feed, at, kinds, load, refetch: coalesced(load) };
}

/** Where a releases page sits in the whole list. */
interface ReleasesPage {
  readonly next_cursor?: string;
  readonly prev_cursor?: string;
  readonly total: number;
  readonly offset: number;
}

/** One page of the feed's releases, keyed by the release key. */
export interface ReleasesStore extends SyncedStore {
  readonly items: Collection<ReleaseItem>;
  readonly page: ReadonlySignal<ReleasesPage | null>;
  readonly at: ReadonlySignal<At | null>;
  /**
   * Fetches the page `query` names, or the last page asked for when omitted. A cursor the server
   * refuses is dropped, and the first page of the same query is read in its place.
   */
  load(query?: ReleasesListArgs): ReturnType<typeof releasesList>;
  /** Fetches the last page asked for again. */
  refetch(): ReturnType<typeof releasesList>;
}

/** A releases store holding nothing until its first load. */
export function createReleasesStore(): ReleasesStore {
  const items = createCollection<ReleaseItem>((i) => i.key);
  const page = signal<ReleasesPage | null>(null);
  const at = signal<At | null>(null);
  const kinds: readonly ChangeKind[] = ["feed", "copy", "grabs"];
  let asked: ReleasesListArgs = {};
  const fetchPage = latest(releasesList, (r) => {
    if (r.ok) {
      const { next_cursor, prev_cursor, total, offset } = r.data;
      batch(() => {
        items.setAll(r.data.items);
        page.value = {
          ...(next_cursor === undefined ? {} : { next_cursor }),
          ...(prev_cursor === undefined ? {} : { prev_cursor }),
          total,
          offset,
        };
        at.value = atOf(r.data);
      });
    }
  });
  async function load(query?: ReleasesListArgs): ReturnType<typeof releasesList> {
    if (query !== undefined) {
      asked = query;
    }
    const sent = asked;
    const r = await fetchPage(sent);
    if (sent.cursor === undefined || asked !== sent || !cursorRefused(r)) {
      return r;
    }
    const { cursor: _refused, ...first } = sent;
    asked = first;
    return fetchPage(first);
  }
  return { items, page, at, kinds, load, refetch: coalesced(() => load()) };
}
