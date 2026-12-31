package store

// noBackup are the tables a backup leaves out: the next full check fills
// them again from SeaDex, Sonarr, Radarr and the ID map, and a key an upstream
// refused before the backup may be good again.
var noBackup = []string{
	"catalogue", "catalogue_fetch", "libraries", "library_items", "library_reads", "library_summed", "map_entries", "map_anidb", "map_release", "anilist_memo", "health", "gate_disables",
}

// emptied gives the tables of one row that a backup leaves out their row.
const emptied = `insert into catalogue_fetch (id) values (1) on conflict do nothing;
insert into map_release (id) values (1) on conflict do nothing;`
