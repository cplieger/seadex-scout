package store

// noBackup are the tables a backup leaves out: the next full check fills
// them again from SeaDex, Sonarr, Radarr and the ID map.
var noBackup = []string{
	"catalogue", "catalogue_fetch", "libraries", "library_items", "library_reads", "map_entries", "map_anidb", "map_release", "anilist_memo", "health",
}

// emptied gives the tables of one row that a backup leaves out their row.
const emptied = `insert into catalogue_fetch (id) values (1) on conflict do nothing;
insert into map_release (id) values (1) on conflict do nothing;`
