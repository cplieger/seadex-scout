package inputs

import (
	"database/sql"
	"encoding/json"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

var mapTopics = []string{store.TopicEntry}

// MappingCache reads the stored animap cache. Its FetchedAt is zero: the
// check time is not stored here.
func (*Tables) MappingCache(r *store.ReadTx) (mapping.Cache, error) {
	c, _, err := store.One(r, func(scan store.Scan) (c mapping.Cache, err error) {
		err = scan(&c.Tag, &c.Build, &c.RefusedTag, &c.RefusedReason, store.JSON(&c.RefusedBy))
		return c, err
	}, "select tag, build, refused_tag, refused_reason, refused_by from map_release")
	if err != nil {
		return c, err
	}
	err = store.Each(r, func(scan store.Scan) error {
		var id int
		var record, facts sql.NullString
		if serr := scan(&id, &record, &facts); serr != nil {
			return serr
		}
		if record.Valid {
			var rec mapping.Record
			if jerr := json.Unmarshal([]byte(record.String), &rec); jerr != nil {
				return jerr
			}
			c.Records = append(c.Records, rec)
		}
		if !facts.Valid {
			return nil
		}
		c.AniListMappings, err = addFacts(c.AniListMappings, id, facts.String)
		return err
	}, "select al_id, record, facts from map_entries order by al_id")
	if err != nil {
		return c, err
	}
	err = store.Each(r, func(scan store.Scan) error {
		var id int
		var facts string
		if serr := scan(&id, &facts); serr != nil {
			return serr
		}
		c.Mappings, err = addFacts(c.Mappings, id, facts)
		return err
	}, "select anidb_id, facts from map_anidb")
	return c, err
}

func addFacts(to map[int]mapping.Mapping, id int, text string) (map[int]mapping.Mapping, error) {
	var m mapping.Mapping
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return to, err
	}
	if to == nil {
		to = map[int]mapping.Mapping{}
	}
	to[id] = m
	return to, nil
}

// MappingRecord reads aniListID's stored animap record; found is false when
// animap holds none for it.
func (*Tables) MappingRecord(r *store.ReadTx, aniListID int) (rec mapping.Record, found bool, err error) {
	return store.One(r, store.Body[mapping.Record], "select record from map_entries where al_id = ? and record is not null", aniListID)
}

// MappingFacts is what the stored animap map says about rec's episodes, as
// mapping.Index.MappingFor joins them with no override applied.
func (*Tables) MappingFacts(r *store.ReadTx, rec *mapping.Record) (mapping.Mapping, error) {
	src := mapping.Source{Records: []mapping.Record{*rec}}
	m, found, err := store.One(r, store.Body[mapping.Mapping], "select facts from map_anidb where anidb_id = ?", rec.AniDBID)
	if err != nil {
		return mapping.Mapping{}, err
	}
	if found {
		src.Mappings = map[int]mapping.Mapping{rec.AniDBID: m}
	}
	m, found, err = store.One(r, store.Body[mapping.Mapping], "select facts from map_entries where al_id = ? and facts is not null", rec.AniListID)
	if err != nil {
		return mapping.Mapping{}, err
	}
	if found {
		src.AniListMappings = map[int]mapping.Mapping{rec.AniListID: m}
	}
	m, _ = mapping.NewIndex(src).MappingFor(rec)
	return m, nil
}

// MappingTag is the animap release the stored map came from, "" before the
// first one is stored.
func (*Tables) MappingTag(r *store.ReadTx) (string, error) {
	return store.Value[string](r, "select tag from map_release")
}

// ReplaceMappingCache stores c: records and facts it no longer holds are
// deleted. A release's content never changes under its tag, so one the same
// build has stored is not written again. Of several records for one AniList id, the
// last is the one kept, as the loader's index keeps it.
func (t *Tables) ReplaceMappingCache(tx *store.Tx, c *mapping.Cache) error {
	same, err := store.Value[bool](tx.Read(), "select tag <> '' and tag = ? and build = ? from map_release", c.Tag, c.Build)
	if err != nil {
		return err
	}
	if !same {
		if rerr := replaceMap(tx, c); rerr != nil {
			return rerr
		}
	}
	_, err = tx.ExecFor([]string{store.TopicUpstream}, `update map_release set tag = ?1, build = ?2, refused_tag = ?3, refused_reason = ?4, refused_by = ?5
		where (tag, build, refused_tag, refused_reason, refused_by) <> (?1, ?2, ?3, ?4, ?5)`,
		c.Tag, c.Build, c.RefusedTag, c.RefusedReason, store.JSON(c.RefusedBy))
	return err
}

// replaceMap makes the stored entries c's.
func replaceMap(tx *store.Tx, c *mapping.Cache) error {
	type entry struct{ record, facts any }
	entries := map[int]entry{}
	for i := range c.Records {
		entries[c.Records[i].AniListID] = entry{record: store.JSON(&c.Records[i])}
	}
	for id := range c.AniListMappings {
		e := entries[id]
		e.facts = store.JSON(c.AniListMappings[id])
		entries[id] = e
	}
	ids := make([]int, 0, len(entries))
	for id, e := range entries {
		ids = append(ids, id)
		if _, err := tx.ExecFor(mapTopics, `insert into map_entries (al_id, record, facts) values (?, ?, ?)
			on conflict (al_id) do update set record = excluded.record, facts = excluded.facts
			where record is not excluded.record or facts is not excluded.facts`, id, e.record, e.facts); err != nil {
			return err
		}
	}
	if _, err := deleteAbsent(tx, mapTopics, "delete from map_entries where al_id not in (select value from json_each(?))", ids); err != nil {
		return err
	}
	ids = make([]int, 0, len(c.Mappings))
	for id := range c.Mappings {
		ids = append(ids, id)
		if _, err := tx.ExecFor(mapTopics, `insert into map_anidb (anidb_id, facts) values (?, ?)
			on conflict (anidb_id) do update set facts = excluded.facts where facts <> excluded.facts`,
			id, store.JSON(c.Mappings[id])); err != nil {
			return err
		}
	}
	_, err := deleteAbsent(tx, mapTopics, "delete from map_anidb where anidb_id not in (select value from json_each(?))", ids)
	return err
}
