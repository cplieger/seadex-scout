CREATE TABLE alerts (
  finding text not null primary key,
  al_id integer not null check (al_id > 0),
  arr text not null,
  facts text not null default '{}',
  releases text not null default '[]',
  announced_at integer not null default 0,
  resolved_at integer not null default 0,
  gone_at integer not null default 0,
  forfeited integer not null default 0,
  again integer not null default 0
) strict, without rowid;
CREATE TABLE anilist_memo (
  al_id integer primary key check (al_id > 0),
  body text not null
) strict;
CREATE TABLE catalogue (
  al_id integer primary key check (al_id > 0),
  body text not null
) strict;
CREATE TABLE catalogue_fetch (
  id integer primary key check (id = 1),
  fetched_at integer not null default 0
) strict;
CREATE TABLE copies (
  al_id integer not null check (al_id > 0),
  arr text not null check (arr <> ''),
  item integer not null check (item >= 0),
  body text not null,
  primary key (al_id, arr)
) strict, without rowid;
CREATE TABLE copy_items (
  item text not null,
  al_id integer not null,
  arr text not null,
  primary key (item, al_id, arr),
  foreign key (al_id, arr) references copies (al_id, arr) on delete cascade
) strict, without rowid;
CREATE TABLE dismissals (
  arr text not null,
  al_id integer not null,
  release_key text not null,
  action text not null,
  held_groups text not null,
  at integer not null,
  primary key (arr, al_id)
) strict, without rowid;
CREATE TABLE feed_items (
  item text primary key,
  first_seen_at integer not null,
  place integer not null,
  body text not null
) strict;
CREATE TABLE feed_keys (
  id integer primary key autoincrement,
  name text not null,
  prefix text not null,
  suffix text not null,
  hash text not null unique check (hash <> ''),
  created_at integer not null,
  revoked_at integer not null default 0
) strict;
CREATE TABLE feed_ledger (
  identity text primary key,
  published_at integer not null,
  forfeited integer not null
) strict, without rowid;
CREATE TABLE feed_offers (
  item text not null,
  arr text not null,
  title text not null default '',
  withheld text not null default '',
  category integer not null default 0,
  primary key (item, arr)
) strict, without rowid;
CREATE TABLE feed_owners (
  al_id integer primary key check (al_id > 0),
  body text not null
) strict;
CREATE TABLE feed_state (
  id integer primary key check (id = 1),
  generation integer not null default 0,
  harvest_cursor text not null default ''
) strict;
CREATE TABLE feed_titles (
  item text primary key,
  title text not null
) strict, without rowid;
CREATE TABLE gate_disables (
  gate text not null,
  fingerprint text not null,
  reason integer not null check (reason in (1, 2)),
  status integer not null,
  at integer not null,
  primary key (gate, fingerprint)
) strict, without rowid;
CREATE TABLE health (
  component text primary key,
  facts text not null,
  since_at integer not null,
  told_at integer not null default 0
) strict, without rowid;
CREATE TABLE libraries (
  arr text primary key check (arr <> ''),
  tags text not null default '[]'
) strict, without rowid;
CREATE TABLE library_items (
  arr text not null check (arr <> ''),
  id integer not null check (id > 0),
  body text not null,
  primary key (arr, id)
) strict, without rowid;
CREATE TABLE library_reads (
  arr text not null,
  id integer not null,
  read_at integer not null,
  primary key (arr, id),
  foreign key (arr, id) references library_items (arr, id) on delete cascade
) strict, without rowid;
CREATE TABLE library_summed (
  arr text not null,
  id integer not null,
  digest text not null,
  primary key (arr, id)
) strict, without rowid;
CREATE TABLE map_anidb (
  anidb_id integer primary key check (anidb_id > 0),
  facts text not null
) strict;
CREATE TABLE map_entries (
  al_id integer primary key check (al_id > 0),
  record text,
  facts text
) strict;
CREATE TABLE map_release (
  id integer primary key check (id = 1),
  tag text not null default '',
  build text not null default '',
  refused_tag text not null default '',
  refused_reason text not null default '',
  refused_by text not null default '{}'
) strict;
CREATE TABLE meta (
  id integer primary key check (id = 1),
  seq integer not null default 0,
  overrides_version integer not null default 0,
  restore_told integer not null default 1,
  cadence_at integer not null default 0,
  arr_tags_at integer not null default 0,
  covered_at integer not null default 0,
  feed_keys_off_at integer not null default 0,
  serving integer not null default 0,
  unclean_ends integer not null default 0,
  shut_out integer not null default 0,
  let_in_at integer not null default 0
) strict;
CREATE TABLE overrides (
  al_id integer primary key check (al_id > 0),
  record text not null,
  version integer not null,
  saved_at integer not null,
  tag text not null,
  from_tag text not null,
  attempt text not null
) strict;
CREATE TABLE overrides_gone (
  al_id integer primary key check (al_id > 0),
  tag text not null
) strict;
CREATE TABLE runs (
  id integer primary key check (id > 0),
  kind text not null,
  result text not null default '',
  started_at integer not null default 0,
  finished_at integer not null default 0,
  body text not null
) strict;
CREATE TABLE seen (
  user_id text primary key,
  seq integer not null,
  at integer not null,
  prev_seq integer not null default 0,
  prev_at integer not null default 0
) strict, without rowid;
CREATE TABLE settings_changes(id integer primary key autoincrement, at int not null, who text not null, section text not null, fields text not null) strict;
CREATE TABLE settings_secrets(section text not null, name text not null, binding int not null, text text, at int not null, primary key(section, name)) strict, without rowid;
CREATE TABLE settings_sections(name text primary key, body text not null, tag text not null, was text not null, mark text not null, who text not null, at int not null, offered text) strict, without rowid;
CREATE TABLE settings_unsaved(one int not null primary key check(one = 1), tag text not null) strict;
CREATE TABLE settingsapi_confirmed(
  effect text not null primary key,
  confirmed_at integer not null,
  confirmed_by text not null,
  seen_at integer not null,
  basis text not null
) strict, without rowid;
CREATE TABLE settingsapi_shorter(
  section text not null primary key,
  saved_at integer not null
, again_at integer not null default 0) strict, without rowid;
CREATE TABLE settingsapi_waits(
  effect text not null primary key,
  since integer not null
) strict, without rowid;
CREATE TABLE view_inputs (
  id integer primary key check (id = 1),
  body text not null
) strict;
CREATE INDEX alerts_copy on alerts (al_id, arr);
CREATE INDEX copies_by_item on copies (arr, item) where item > 0;
CREATE INDEX copy_items_by_copy on copy_items (al_id, arr);
CREATE INDEX feed_items_by_time on feed_items (first_seen_at, item);
CREATE INDEX runs_by_finish on runs (finished_at);
CREATE INDEX runs_by_kind on runs (kind, finished_at);
