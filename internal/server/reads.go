package server

import (
	"context"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/animapreport"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Store is what the server asks of the store: its reads, its state and a
// copy of it. It has no write, which only the owner packages make.
type Store interface {
	View(ctx context.Context, fn func(*store.ReadTx) error) error
	Epoch() string
	Damaged() bool
	BackupHealth() store.BackupHealth
	Check(ctx context.Context) (faults []string, err error)
	Snapshot(ctx context.Context) (path string, remove func(), err error)
}

// Reads is what the read endpoints answer from. Every field but Feed,
// Held, Hosts, Deadline and Now must be set before a read is served.
type Reads struct {
	Store     Store
	Inputs    *inputs.Tables
	View      *view.Tables
	Triage    *triage.Tables
	Grabs     *grablog.Log
	Runs      *passes.Tables
	Settings  *settings.Tables
	Overrides *overrides.Tables
	Health    *healthstate.Tables
	FeedKeys  *feedkeys.Tables
	// Requests are what the Torznab feed's requests told since the start.
	Requests FeedRequests
	// Feed is the served Torznab snapshot; nil while the indexer is not set
	// up.
	Feed *indexer.Feed
	// Activity is the activity log over the runs and the grabs.
	Activity *activity.Log
	// Held reads the secrets the app holds now; nil holds none.
	Held func() Held
	// Hosts is the UI host check, whose ignored allowed entries turn
	// Credentials Degraded host_setting_refused; nil ignores none.
	Hosts *Hosts
	// Work reads the executor's in-memory queue and running pass; nil
	// answers no work.
	Work func() passes.Work
	// Gates reads the upstream gates' states, which live in memory only,
	// outside any read transaction; nil answers no gate.
	Gates func(context.Context) *healthstate.GateReads
	// Deadline is when a missing pass turns the scan stalled, given the
	// newest stored runs; nil or a zero answer leaves deadline_at out.
	Deadline func(*passes.Latest) time.Time
	// OIDCError is the OIDC provider's refusal of the published Security
	// configuration, "" while none; nil answers "".
	OIDCError func() string
	// Now is the reads' clock; nil is time.Now.
	Now func() time.Time
	// Build names this build in every answer's envelope.
	Build string
}

// FeedRequests are what the Torznab feed's requests told since the process
// started: when each key was last presented, by its id, and how many
// requests presented no known key, the last at last.
type FeedRequests interface {
	LastUses() map[uint64]time.Time
	Refused() (n int, last time.Time)
}

// Held is the secrets the app holds at one moment: each stored secret, and
// the Redactor over every held value, which transforms every arr-written
// text the wire carries (TestSecretsNeverLeave holds that no held secret
// leaves in an answer).
type Held struct {
	Secrets  map[settings.SecretName]settings.Secret
	Redactor *arrtext.Redactor
}

// held is rd's Held now, a Redactor holding no secret when rd holds none.
func (rd *Reads) held() Held {
	if rd.Held == nil {
		return Held{Redactor: arrtext.New()}
	}
	return rd.Held()
}

// redactor is the Redactor over the secrets held now.
func (rd *Reads) redactor() *arrtext.Redactor { return rd.held().Redactor }

func (rd *Reads) now() time.Time {
	if rd.Now != nil {
		return rd.Now()
	}
	return time.Now()
}

// read runs fn in one read transaction and fills env from it, so an
// answer's data and its position are one committed state.
func (rd *Reads) read(ctx context.Context, env *wire.Envelope, fn func(r *store.ReadTx) error) error {
	return rd.Store.View(ctx, func(r *store.ReadTx) error {
		rev, err := r.Rev()
		if err != nil {
			return err
		}
		seq, err := r.SeqHead()
		if err != nil {
			return err
		}
		*env = wire.NewEnvelope(wire.Position{Epoch: rd.Store.Epoch(), Rev: rev, Seq: seq}, rd.Build)
		return fn(r)
	})
}

// mark is user's stored mark; before one is stored it is the sequence
// head, so nothing reads as new.
func (rd *Reads) mark(r *store.ReadTx, user string) (triage.Mark, error) {
	m, found, err := rd.Triage.Seen(r, user)
	if err != nil || found {
		return m, err
	}
	m.Seq, err = r.SeqHead()
	return m, err
}

func (rd *Reads) bootstrap(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.Bootstrap, error) {
	var out wire.Bootstrap
	user := userIDOf(ctx)
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		mark, err := rd.mark(r, user)
		if err != nil {
			return err
		}
		out.LastSeen = projectMark(&mark)
		d, err := rd.Settings.Display(r)
		if err != nil {
			return err
		}
		out.Display = wire.DisplaySettings{
			Columns:            append([]string{}, d.Columns...),
			IncludeAltUpgrades: d.IncludeAltUpgrades, ShortcutsOff: d.ShortcutsOff,
		}
		sec, err := rd.Settings.Security(r)
		if err != nil {
			return err
		}
		out.PublicOrigin = sec.PublicURL
		if rd.Deadline != nil {
			l, err := rd.Runs.Latest(r)
			if err != nil {
				return err
			}
			out.DeadlineAt = timePtr(rd.Deadline(&l))
		}
		return nil
	})
	return out, err
}

// copy is c with its arr item's alternative titles and its current grab in
// grabs, read in r.
func (rd *Reads) copy(r *store.ReadTx, grabs *grablog.Grabs, k view.Key, c *view.Copy) (wire.Copy, error) {
	it, _, err := rd.Inputs.LibraryItem(r, k.Arr, c.Item)
	if err != nil {
		return wire.Copy{}, err
	}
	cur, found := grabs.Current(k)
	if !found {
		return projectCopy(k, c, it.AltTitles, nil), nil
	}
	return projectCopy(k, c, it.AltTitles, new(projectGrab(rd.redactor(), &cur))), nil
}

var arrs = []wire.Arr{wire.ArrSonarr, wire.ArrRadarr}

func (rd *Reads) entry(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (wire.Entry, error) {
	id := int(c.Params.ALID)
	out := wire.Entry{
		ALID: wire.ALID(id), Copies: []wire.Copy{}, Dismissals: []wire.Dismissal{}, Items: []wire.ArrItem{},
		Grabs: []wire.CopyGrabs{}, Reports: []wire.CopyReport{},
	}
	held := false
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		copies, err := rd.View.Entry(r, id)
		if err != nil {
			return err
		}
		dismissed, err := rd.entryArrs(r, id, copies, &out)
		if err != nil {
			return err
		}
		found, err := rd.entryRecords(r, id, &out)
		held = len(copies) > 0 || dismissed || found
		if err != nil {
			return err
		}
		return rd.entryReports(r, id, &out)
	})
	if err == nil && !held {
		return wire.Entry{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "the store holds nothing for this AniList id"}
	}
	return out, err
}

// entryArrs adds id's dismissals and copies to out, arr by arr, and reports
// whether it found a dismissal.
func (rd *Reads) entryArrs(r *store.ReadTx, id int, copies map[view.Key]view.Copy, out *wire.Entry) (bool, error) {
	grabs, err := rd.Grabs.Read(r)
	if err != nil {
		return false, err
	}
	dismissed := false
	for _, arr := range arrs {
		k := view.Key{Arr: string(arr), AniListID: id}
		found, err := rd.entryDismissal(r, k, out)
		if err != nil {
			return false, err
		}
		dismissed = dismissed || found
		if cp, ok := copies[k]; ok {
			if err := rd.entryCopy(r, grabs, k, &cp, out); err != nil {
				return false, err
			}
		}
	}
	return dismissed, nil
}

// entryDismissal adds k's dismissal to out and reports whether it has one.
func (rd *Reads) entryDismissal(r *store.ReadTx, k view.Key, out *wire.Entry) (bool, error) {
	d, found, err := rd.Triage.Dismissal(r, k)
	if err != nil || !found {
		return false, err
	}
	out.Dismissals = append(out.Dismissals, projectDismissal(k, &d))
	return true, nil
}

// entryCopy adds copy k to out with its arr item and its grabs, newest
// first.
func (rd *Reads) entryCopy(r *store.ReadTx, grabs *grablog.Grabs, k view.Key, c *view.Copy, out *wire.Entry) error {
	wc, err := rd.copy(r, grabs, k, c)
	if err != nil {
		return err
	}
	out.Copies = append(out.Copies, wc)
	it, found, err := rd.Inputs.LibraryItem(r, k.Arr, c.Item)
	if err != nil {
		return err
	}
	if found {
		out.Items = append(out.Items, projectItem(&it))
	}
	g := wire.CopyGrabs{Arr: wire.Arr(k.Arr), Records: []wire.GrabRecord{}}
	of := grabs.OfCopy(k)
	for i := range of {
		g.Records = append(g.Records, projectGrab(rd.redactor(), &of[i]))
	}
	if len(g.Records) > 0 {
		out.Grabs = append(out.Grabs, g)
	}
	return nil
}

// entryRecords adds id's SeaDex, mapping and override records to out, and
// reports whether it found any.
func (rd *Reads) entryRecords(r *store.ReadTx, id int, out *wire.Entry) (bool, error) {
	e, seen, err := rd.Inputs.CatalogueEntry(r, id)
	if err != nil {
		return false, err
	}
	if seen {
		out.SeaDex = projectSeaDex(&e)
	}
	m, found, err := rd.Inputs.MappingRecord(r, id)
	if err != nil {
		return false, err
	}
	if found {
		w := projectMapping(&m)
		out.Mapping = &w
	}
	seen = seen || found
	o, found, err := rd.Overrides.Get(r, id)
	if err != nil {
		return false, err
	}
	out.OverrideTag = rowTag(rd.Store.Epoch(), o.Version)
	if found {
		w := projectOverride(&o)
		out.Override = &w
	}
	return seen || found, nil
}

// entryReports adds each of out's copies' links to animap's report form.
// They describe animap's own stored record, never an override of it,
// because the report asks animap to correct its mapping.
func (rd *Reads) entryReports(r *store.ReadTx, id int, out *wire.Entry) error {
	in := animapreport.Copy{AniListID: id}
	rec, found, err := rd.Inputs.MappingRecord(r, id)
	if err != nil {
		return err
	}
	if found {
		in.Record = &rec
		if in.Facts, err = rd.Inputs.MappingFacts(r, &rec); err != nil {
			return err
		}
	}
	if in.Release, err = rd.Inputs.MappingTag(r); err != nil {
		return err
	}
	b := animapreport.New(rd.Build)
	for i := range out.Copies {
		c := &out.Copies[i]
		in.Arr, in.Verdict, in.PlaceCause, in.MatchedBy = c.Arr, c.Verdict, c.PlaceCause, c.MatchedBy
		in.Withheld = animapreport.FeedWithheld(c.Releases)
		rep := b.For(&in)
		w := wire.CopyReport{Arr: c.Arr, Suggested: rep.Suggested, Links: make([]wire.ReportLink, len(rep.Links))}
		for j, l := range rep.Links {
			w.Links[j] = wire.ReportLink{Kind: l.Kind, URL: l.URL}
		}
		out.Reports = append(out.Reports, w)
	}
	return nil
}

var feedScopes = []string{feedscope.Nyaa, feedscope.AB}

func (rd *Reads) feed(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.Feed, error) {
	out := wire.Feed{Scopes: []wire.FeedScope{}}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		ix, err := rd.Settings.Indexer(r)
		if err != nil {
			return err
		}
		configured := map[string]bool{feedscope.Nyaa: ix.NyaaTorznabURL != "", feedscope.AB: ix.ABTorznabURL != ""}
		var snap *indexer.Snapshot
		if rd.Feed != nil {
			snap = rd.Feed.Current()
		}
		for _, scope := range feedScopes {
			s := wire.FeedScope{Scope: scope, Configured: configured[scope]}
			if snap != nil {
				s.Served = wire.Count(snap.Served(scope, rd.now()))
			}
			out.Scopes = append(out.Scopes, s)
		}
		if snap != nil {
			out.Generation = wire.FromStore[wire.StoreSeq](snap.Generation())
		}
		return nil
	})
	return out, err
}
