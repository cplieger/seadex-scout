package scout

import (
	"log/slog"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Policy is what a judgement reads of the settings: the filters and the
// override records, with the tag and the version they were stored at,
// and the tag of the connections the same read saw; a pass's
// State holds the one its arr walk was built from instead (Scout.load).
// Switches are the stored indexer section's: they decide only the feed, which a
// publish builds again under the ones it holds, so they overtake no pass.
type Policy struct {
	Overrides        []mapping.Record
	Filters          settings.Filters
	FiltersTag       string
	OverridesVersion uint64
	ConnectionsTag   string
	Switches         indexer.Switches
}

// sameVersions reports whether p and q were read from the same saves: each
// save that commits between the two reads gives one of them another tag.
func (p *Policy) sameVersions(q *Policy) bool {
	return p.FiltersTag == q.FiltersTag && p.OverridesVersion == q.OverridesVersion &&
		p.ConnectionsTag == q.ConnectionsTag
}

// policy reads the policy r holds.
func (s *StoreState) policy(r *store.ReadTx) (p Policy, err error) {
	filters, err := s.t.Settings.Filters.Get(r.SQL())
	if p.Filters, err = settings.Valid(filters, err); err != nil {
		return p, err
	}
	connections, err := s.t.Settings.Connections(r.SQL())
	if err != nil {
		return p, err
	}
	p.FiltersTag, p.ConnectionsTag = filters.Tag, connections.Tag()
	if p.Switches, err = s.switches(r); err != nil {
		return p, err
	}
	if p.Overrides, err = s.t.Overrides.Records(r); err != nil {
		return p, err
	}
	p.OverridesVersion, err = s.t.Overrides.SetVersion(r)
	return p, err
}

// switches are the indexer section's and its passkey's r holds.
func (s *StoreState) switches(r *store.ReadTx) (indexer.Switches, error) {
	ix, err := settings.Valid(s.t.Settings.Indexer.Get(r.SQL()))
	if err != nil {
		return indexer.Switches{}, err
	}
	secrets, err := s.t.Settings.Secrets(r.SQL())
	if err != nil {
		return indexer.Switches{}, err
	}
	cfg := indexer.UpstreamConfig{
		NyaaTorznabURL: string(ix.NyaaTorznabURL), ABTorznabURL: string(ix.ABTorznabURL),
		ABPasskey: secrets[settings.SecretABPasskey].Value.Reveal(),
	}
	return cfg.Switches(), nil
}

// IgnoreSet is the ignore set of the filters tx holds. A write that
// judges no copy (a dismissal) hands it to the alert ledger, so the ledger's
// firing set never meets an ignore list the passes do not.
func (s *StoreState) IgnoreSet(tx *store.Tx) (map[int]struct{}, error) {
	f, err := settings.Valid(s.t.Settings.Filters.Get(tx.Read().SQL()))
	return f.IgnoreSet(), err
}

// comparer is the compare policy p sets.
func (p *Policy) comparer(log *slog.Logger) *compare.Comparer {
	return compare.New(compare.Config{
		Logger:    log,
		TagFilter: p.Filters.TagFilter(),
		Filter: filter.Options{
			ExcludeRemux:     p.Filters.ExcludeRemux,
			RequireDualAudio: p.Filters.RequireDualAudio,
		},
		AnimeBytes: p.Filters.AnimeBytes,
	})
}

// auditor is the verdict policy p sets.
func (p *Policy) auditor() *audit.Auditor {
	return audit.New(audit.Config{
		TagFilter:       p.Filters.TagFilter(),
		ExcludeSpecials: p.Filters.ExcludeSpecials,
		AnimeBytes:      p.Filters.AnimeBytes,
	})
}

// matcher is m under p's specials policy.
func (p *Policy) matcher(m *match.Matcher) *match.Matcher {
	return m.WithExcludeSpecials(p.Filters.ExcludeSpecials)
}

// feedInfo is the feed's per-pass input under p: idx's per-show metadata
// over lib and memo, p's exclude tags and its switches.
func (p *Policy) feedInfo(idx *mapping.Index, lib *library.Snapshot, memo match.Memo) indexer.FeedInfo {
	info := feedInfo(idx, lib, memo)
	info.Tags, info.Switches = p.Filters.TagFilter(), p.Switches
	return info
}

// judged is one judgement made inside a publish, with what it was made from.
type judged struct {
	j        *Judgement
	feed     *indexer.Publication
	result   *match.Result
	idx      *mapping.Index
	findings []compare.Finding
	policy   Policy
}
