-- The app's tables. A column is what is searched, sorted or joined by; a body
-- is a JSON text that is always read and written whole. Times are
-- milliseconds in UTC, 0 for none.

-- meta is one row: the change sequence, and whether the newest restore was told.
create table meta (
  id integer primary key check (id = 1),
  seq integer not null default 0,
  overrides_version integer not null default 0,
  restore_told integer not null default 1
) strict;
insert into meta (id) values (1);

-- feed_keys: a key's hash opens the feed; a revoked key keeps its row.
create table feed_keys (
  id integer primary key autoincrement,
  name text not null,
  prefix text not null,
  suffix text not null,
  hash text not null unique check (hash <> ''),
  created_at integer not null,
  revoked_at integer not null default 0
) strict;

-- overrides: a person's correction of one AniList entry's mapping.
create table overrides (
  al_id integer primary key check (al_id > 0),
  record text not null,
  version integer not null,
  saved_at integer not null,
  tag text not null,
  from_tag text not null,
  attempt text not null
) strict;

-- overrides_gone: the tag of an entry whose correction was removed, so a
-- save made before it is not taken for one made after.
create table overrides_gone (
  al_id integer primary key check (al_id > 0),
  tag text not null
) strict;

-- gate_disables: a key an upstream refused, by its hash, so it is not sent again.
-- reason is callgate's DisableReason, and status the HTTP status that did it, 0 for none.
create table gate_disables (
  gate text not null,
  fingerprint text not null,
  reason integer not null check (reason in (1, 2)),
  status integer not null,
  at integer not null,
  primary key (gate, fingerprint)
) strict, without rowid;

-- dismissals hide a copy's finding while its release_key stays the same.
create table dismissals (
  arr text not null,
  al_id integer not null,
  release_key text not null,
  action text not null,
  held_groups text not null,
  at integer not null,
  primary key (arr, al_id)
) strict, without rowid;

-- seen is each account's mark, with the one it replaced for an undo.
create table seen (
  user_id text primary key,
  seq integer not null,
  at integer not null,
  prev_seq integer not null default 0,
  prev_at integer not null default 0
) strict, without rowid;

-- copies: each SeaDex entry in each app, with its state against SeaDex.
create table copies (
  al_id integer not null check (al_id > 0),
  arr text not null check (arr <> ''),
  item integer not null check (item >= 0),
  body text not null,
  primary key (al_id, arr)
) strict, without rowid;
create index copies_by_item on copies (arr, item) where item > 0;

-- copy_items: the feed items a copy's releases are, for the offering of each.
create table copy_items (
  item text not null,
  al_id integer not null,
  arr text not null,
  primary key (item, al_id, arr),
  foreign key (al_id, arr) references copies (al_id, arr) on delete cascade
) strict, without rowid;
create index copy_items_by_copy on copy_items (al_id, arr);

-- view_inputs is what the copies were last judged from, one row.
create table view_inputs (
  id integer primary key check (id = 1),
  body text not null
) strict;

-- settings: one row for each part of the settings a person has saved.
create table settings (
  part text primary key,
  version integer not null,
  saved_at integer not null,
  body text not null,
  tag text not null,
  from_tag text not null,
  attempt text not null
) strict, without rowid;

-- settings_secrets: a part's keys, sealed with the key file. A backup holds
-- none of them.
create table settings_secrets (
  part text not null,
  field text not null,
  sealed text,
  primary key (part, field)
) strict, without rowid;

-- catalogue: SeaDex's entries as the last checks fetched them.
create table catalogue (
  al_id integer primary key check (al_id > 0),
  body text not null
) strict;

-- catalogue_fetch is one row: when a fetch last changed the catalogue.
create table catalogue_fetch (
  id integer primary key check (id = 1),
  fetched_at integer not null default 0
) strict;
insert into catalogue_fetch (id) values (1);

-- libraries: each app whose library was read, with its tag labels.
create table libraries (
  arr text primary key check (arr <> ''),
  tags text not null default '[]'
) strict, without rowid;

-- library_items: each app's series or films as last read.
create table library_items (
  arr text not null check (arr <> ''),
  id integer not null check (id > 0),
  body text not null,
  primary key (arr, id)
) strict, without rowid;

-- library_reads: when the last whole read of each of them began. It moves with
-- every check, which the rows themselves mostly do not.
create table library_reads (
  arr text not null,
  id integer not null,
  read_at integer not null,
  primary key (arr, id),
  foreign key (arr, id) references library_items (arr, id) on delete cascade
) strict, without rowid;

-- map_entries: what the ID map says of each AniList entry, its record and its
-- own episode facts, either of which may be missing.
create table map_entries (
  al_id integer primary key check (al_id > 0),
  record text,
  facts text
) strict;

-- map_anidb: the ID map's episode facts that are kept by AniDB id.
create table map_anidb (
  anidb_id integer primary key check (anidb_id > 0),
  facts text not null
) strict;

-- map_release is one row: the map's release with the build that read it, and the
-- newest one refused.
create table map_release (
  id integer primary key check (id = 1),
  tag text not null default '',
  build text not null default '',
  refused_tag text not null default '',
  refused_reason text not null default '',
  refused_by text not null default '{}'
) strict;
insert into map_release (id) values (1);

-- anilist_memo: the titles AniList answered for entries the map lacks.
create table anilist_memo (
  al_id integer primary key check (al_id > 0),
  body text not null
) strict;

-- health: the facts last seen of each part the app depends on. Its state is
-- worked out from them when somebody reads it. told is the worst state a log
-- line has told of the trouble that still lasts, '' for none.
create table health (
  component text primary key,
  facts text not null,
  since_at integer not null,
  told text not null default '',
  told_at integer not null default 0
) strict, without rowid;

-- grab_attempts: the grabs the app itself sent, for a week. What became of
-- them is read from Sonarr and Radarr. answer is null while none came.
create table grab_attempts (
  id integer primary key autoincrement,
  arr text not null,
  al_id integer not null,
  requested_at integer not null,
  answered_at integer not null default 0,
  body text not null,
  answer text
) strict;
create index grab_attempts_by_time on grab_attempts (requested_at);

-- grab_batches: each Grab selected run, for a week.
create table grab_batches (
  id integer primary key autoincrement,
  state text not null,
  started_at integer not null,
  ended_at integer not null default 0,
  body text not null
) strict;
create index grab_batches_by_end on grab_batches (ended_at);

-- runs: the checks, each from its start. finished_at is 0 while one runs.
create table runs (
  id integer primary key check (id > 0),
  kind text not null,
  result text not null default '',
  started_at integer not null default 0,
  finished_at integer not null default 0,
  body text not null
) strict;
create index runs_by_finish on runs (finished_at);
create index runs_by_kind on runs (kind, finished_at);

-- alerts: each finding once told as a metric, by the id its finding label
-- carries, a hash of its class, copy and identity; facts is it as first told.
-- resolved_at is 0 while it is open. A forfeited one was there at the first
-- check and is never told. gone_at is when SeaDex stopped listing it.
create table alerts (
  finding text not null primary key,
  al_id integer not null check (al_id > 0),
  arr text not null,
  facts text not null default '{}',
  releases text not null default '[]',
  announced_at integer not null default 0,
  resolved_at integer not null default 0,
  gone_at integer not null default 0,
  forfeited integer not null default 0
) strict, without rowid;
create index alerts_copy on alerts (al_id, arr);

-- feed_state is one row: the number of the served feed, which grows with each
-- change of it, and where the title search goes on.
create table feed_state (
  id integer primary key check (id = 1),
  generation integer not null default 0,
  harvest_cursor text not null default ''
) strict;
insert into feed_state (id) values (1);

-- feed_items: the releases the RSS feed serves, for two weeks from
-- first_seen_at, in the order of place within one tracker.
create table feed_items (
  item text primary key,
  first_seen_at integer not null,
  place integer not null,
  body text not null
) strict;
create index feed_items_by_time on feed_items (first_seen_at, item);

-- feed_owners: what each SeaDex entry gives the search, by its AniList id.
create table feed_owners (
  al_id integer primary key check (al_id > 0),
  body text not null
) strict;

-- feed_titles: the titles found on the trackers for served releases.
create table feed_titles (
  item text primary key,
  title text not null
) strict, without rowid;

-- feed_offers: what the feed offers each app for a release, or why not.
create table feed_offers (
  item text not null,
  arr text not null,
  title text not null default '',
  withheld text not null default '',
  category integer not null default 0,
  primary key (item, arr)
) strict, without rowid;

-- feed_ledger: every release the feed ever took note of, so it is new once.
create table feed_ledger (
  identity text primary key,
  published_at integer not null,
  forfeited integer not null
) strict, without rowid;
