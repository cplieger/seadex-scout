package inputs

import (
	"fmt"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

// MappingCache reads the stored animap cache. Its FetchedAt is zero: the
// check time is not stored here.
func (t *Tables) MappingCache(r *bolttable.ReadTx) (mapping.Cache, error) {
	var c mapping.Cache
	meta, _, err := t.mappingMeta.Get(r, metaKey)
	if err != nil {
		return c, err
	}
	c.Tag, c.RefusedTag, c.RefusedReason, c.RefusedBy = meta.Tag, meta.RefusedTag, meta.RefusedReason, meta.RefusedBy.reader()
	err = t.mapping.Scan(r, bolttable.Range{}, func(k mappingKey, row *mappingRow) (bool, error) {
		addMappingRow(&c, k, row)
		return true, nil
	})
	return c, err
}

// MappingRecord reads aniListID's stored animap record; found is false when
// animap holds none for it.
func (t *Tables) MappingRecord(r *bolttable.ReadTx, aniListID int) (rec mapping.Record, found bool, err error) {
	if aniListID < 1 {
		return mapping.Record{}, false, nil
	}
	row, found, err := t.mapping.Get(r, mappingKey{Space: spaceRecord, ID: keyOf(aniListID)})
	if err != nil || !found || !row.HasRecord {
		return mapping.Record{}, false, err
	}
	return row.Record.record(aniListID), true, nil
}

// MappingFacts is what the stored animap map says about rec's episodes, as
// mapping.Index.MappingFor joins them with no override applied.
func (t *Tables) MappingFacts(r *bolttable.ReadTx, rec *mapping.Record) (mapping.Mapping, error) {
	src := mapping.Source{Records: []mapping.Record{*rec}}
	if rec.AniDBID > 0 {
		row, found, err := t.mapping.Get(r, mappingKey{Space: spaceFacts, ID: keyOf(rec.AniDBID)})
		if err != nil {
			return mapping.Mapping{}, err
		}
		if found && row.HasFacts {
			src.Mappings = map[int]mapping.Mapping{rec.AniDBID: row.Facts.mapping()}
		}
	}
	if rec.AniListID > 0 {
		row, found, err := t.mapping.Get(r, mappingKey{Space: spaceRecord, ID: keyOf(rec.AniListID)})
		if err != nil {
			return mapping.Mapping{}, err
		}
		if found && row.HasFacts {
			src.AniListMappings = map[int]mapping.Mapping{rec.AniListID: row.Facts.mapping()}
		}
	}
	m, _ := mapping.NewIndex(src).MappingFor(rec)
	return m, nil
}

// MappingTag is the animap release the stored map came from, "" before the
// first one is stored.
func (t *Tables) MappingTag(r *bolttable.ReadTx) (string, error) {
	meta, _, err := t.mappingMeta.Get(r, metaKey)
	return meta.Tag, err
}

func addMappingRow(c *mapping.Cache, k mappingKey, row *mappingRow) {
	id := idOf(k.ID)
	switch k.Space {
	case spaceFacts:
		if c.Mappings == nil {
			c.Mappings = map[int]mapping.Mapping{}
		}
		c.Mappings[id] = row.Facts.mapping()
	case spaceRecord:
		if row.HasRecord {
			c.Records = append(c.Records, row.Record.record(id))
		}
		if row.HasFacts {
			if c.AniListMappings == nil {
				c.AniListMappings = map[int]mapping.Mapping{}
			}
			c.AniListMappings[id] = row.Facts.mapping()
		}
	}
}

// ReplaceMappingCache stores c: records and facts it no longer holds are
// deleted. Of several records for one AniList id, the last is the one kept,
// as the loader's index keeps it.
func (t *Tables) ReplaceMappingCache(tx *store.Tx, c *mapping.Cache) error {
	rows := map[mappingKey]*mappingRow{}
	at := func(k mappingKey) *mappingRow {
		if rows[k] == nil {
			rows[k] = &mappingRow{}
		}
		return rows[k]
	}
	for i := range c.Records {
		rec := &c.Records[i]
		if rec.AniListID <= 0 {
			return fmt.Errorf("inputs: mapping record with AniList id %d", rec.AniListID)
		}
		row := at(mappingKey{Space: spaceRecord, ID: keyOf(rec.AniListID)})
		row.Record, row.HasRecord = recordRowOf(rec), true
	}
	for id := range c.AniListMappings {
		if id <= 0 {
			return fmt.Errorf("inputs: mapping facts with AniList id %d", id)
		}
		m := c.AniListMappings[id]
		row := at(mappingKey{Space: spaceRecord, ID: keyOf(id)})
		row.Facts, row.HasFacts = factsRowOf(&m), true
	}
	for id := range c.Mappings {
		if id <= 0 {
			return fmt.Errorf("inputs: mapping facts with AniDB id %d", id)
		}
		m := c.Mappings[id]
		row := at(mappingKey{Space: spaceFacts, ID: keyOf(id)})
		row.Facts, row.HasFacts = factsRowOf(&m), true
	}
	for k, row := range rows {
		if err := t.mapping.Put(tx.Tx, k, row); err != nil {
			return err
		}
	}
	if _, err := deleteAbsent(tx, t.mapping, &bolttable.Range{}, func(k mappingKey) bool { return rows[k] != nil }); err != nil {
		return err
	}
	return t.mappingMeta.Put(tx.Tx, metaKey, &mappingMetaRow{
		Tag: c.Tag, RefusedTag: c.RefusedTag, RefusedReason: c.RefusedReason, RefusedBy: readerRowOf(c.RefusedBy),
	})
}

func readerRowOf(r mapping.Reader) readerRow {
	return readerRow{
		Build: r.Build, Version: r.Version, MaxDocumentBytes: r.Limits.MaxDocumentBytes,
		MaxRows: r.Limits.MaxRows, MaxRowBytes: r.Limits.MaxRowBytes, MaxEpisodes: r.Limits.MaxEpisodes,
	}
}

func (row *readerRow) reader() mapping.Reader {
	return mapping.Reader{Build: row.Build, Version: row.Version, Limits: mapread.Limits{
		MaxDocumentBytes: row.MaxDocumentBytes, MaxRows: row.MaxRows, MaxRowBytes: row.MaxRowBytes, MaxEpisodes: row.MaxEpisodes,
	}}
}

func recordRowOf(rec *mapping.Record) recordRow {
	row := recordRow{SeasonKind: string(rec.SeasonKind), TvdbID: rec.TvdbID, AniDBID: rec.AniDBID, SeasonTvdb: rec.SeasonTvdb}
	for i, id := range rec.TmdbMovies {
		row.TmdbMovies = append(row.TmdbMovies, idAt{ID: id, Pos: i})
	}
	return row
}

func (row *recordRow) record(id int) mapping.Record {
	rec := mapping.Record{
		AniListID: id, SeasonKind: mapping.SeasonKind(row.SeasonKind),
		TvdbID: row.TvdbID, AniDBID: row.AniDBID, SeasonTvdb: row.SeasonTvdb,
	}
	for _, m := range row.TmdbMovies {
		rec.TmdbMovies = append(rec.TmdbMovies, m.ID)
	}
	return rec
}

func factsRowOf(m *mapping.Mapping) factsRow {
	row := factsRow{
		Specials: m.Specials, Episodes: m.Episodes,
		SeasonsTvdb: m.SeasonsTvdb, SpecialsTvdb: m.SpecialsTvdb, SpecialsEpisodes: m.SpecialsEpisodes,
		EpisodesTvdb: m.EpisodesTvdb, EpisodesSeason: m.EpisodesSeason, SpecialEpisode: m.SpecialEpisode,
		PlacementsTvdb: m.PlacementsTvdb,
	}
	for _, s := range m.Seasons {
		row.Seasons = append(row.Seasons, seasonRangeRow(s))
	}
	for _, p := range m.Placements {
		row.Placements = append(row.Placements, placementRow(p))
	}
	return row
}

func (row *factsRow) mapping() mapping.Mapping {
	m := mapping.Mapping{
		Specials: row.Specials, Episodes: row.Episodes,
		SeasonsTvdb: row.SeasonsTvdb, SpecialsTvdb: row.SpecialsTvdb, SpecialsEpisodes: row.SpecialsEpisodes,
		EpisodesTvdb: row.EpisodesTvdb, EpisodesSeason: row.EpisodesSeason, SpecialEpisode: row.SpecialEpisode,
		PlacementsTvdb: row.PlacementsTvdb,
	}
	for _, s := range row.Seasons {
		m.Seasons = append(m.Seasons, mapping.SeasonRange(s))
	}
	for _, p := range row.Placements {
		m.Placements = append(m.Placements, mapping.Placement(p))
	}
	return m
}
