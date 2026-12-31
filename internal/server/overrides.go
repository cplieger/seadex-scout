package server

import (
	"context"
	"net/http"
	"reflect"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// OverrideWriter commits the override writes, each under the per-AniList-id
// lock set the entry re-check shares, and re-judges in the write's own
// transaction.
type OverrideWriter interface {
	// SaveOverride commits s, refused as overrides.Tables.Apply refuses it.
	SaveOverride(ctx context.Context, s *overrides.Save) (overrides.Saved, error)
	// RemoveOverride deletes aniListID's override in the state tag names,
	// refused as overrides.Tables.Remove refuses it.
	RemoveOverride(ctx context.Context, aniListID int, tag string) error
	// ImportOverrides commits im, refused as overrides.Tables.Import
	// refuses it.
	ImportOverrides(ctx context.Context, im *overrides.Import) (overrides.Imported, error)
}

// OverridePreviewer judges a draft override's entry, writing nothing.
type OverridePreviewer interface {
	PreviewOverride(ctx context.Context, draft *mapping.Record) (scout.Preview, error)
}

// overrideRoutes are the mapping override routes.
type overrideRoutes struct {
	rd *Reads
	w  OverrideWriter
	p  OverridePreviewer
}

func (or *overrideRoutes) list(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.Overrides, error) {
	out := wire.Overrides{Overrides: []wire.OverrideRow{}}
	err := or.rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		list, err := or.rd.Overrides.List(r)
		if err != nil {
			return err
		}
		for i := range list {
			out.Overrides = append(out.Overrides, wire.OverrideRow{
				ALID: wire.ALID(list[i].Record.AniListID), Override: projectOverride(&list[i]), Tag: list[i].Stamp.Tag,
			})
		}
		return nil
	})
	return out, err
}

// exportName is the export's attachment name, the file an import reads.
const exportName = "overrides.json"

func (or *overrideRoutes) export(w http.ResponseWriter, r *http.Request, _ httpwire.NoParts) error {
	var b []byte
	err := or.rd.Store.View(r.Context(), func(tx *store.ReadTx) error {
		var err error
		b, err = or.rd.Overrides.Export(tx)
		return err
	})
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Disposition", `attachment; filename="`+exportName+`"`)
	_, err = w.Write(b)
	return err
}

func (or *overrideRoutes) preview(ctx context.Context, c httpwire.Call[wire.EntryParams, none, wire.OverrideBody, none]) (wire.OverridePreview, error) {
	id := int(c.Params.ALID)
	draft, err := overrides.ParseDraft(c.Body.Record, id)
	if err != nil {
		return wire.OverridePreview{}, err
	}
	p, err := or.p.PreviewOverride(ctx, &draft)
	if err != nil {
		return wire.OverridePreview{}, err
	}
	out := wire.OverridePreview{Copies: []wire.CopyPreview{}, Unmapped: unmapped(draft)}
	if err := or.rd.Store.View(ctx, func(r *store.ReadTx) (err error) {
		out.Tag, err = or.rd.Overrides.Tag(r, id)
		return err
	}); err != nil {
		return wire.OverridePreview{}, err
	}
	for _, arr := range arrs {
		k := view.Key{Arr: string(arr), AniListID: id}
		before, after := judgementOf(p.Before, k), judgementOf(p.After, k)
		if !reflect.DeepEqual(before, after) {
			out.Copies = append(out.Copies, wire.CopyPreview{Arr: arr, Before: before, After: after})
		}
	}
	return out, nil
}

// unmapped are the entries of recs that lead to neither arr.
func unmapped(recs ...mapping.Record) (ids []wire.ALID) {
	for i := range recs {
		if !recs[i].HasRoute() {
			ids = append(ids, wire.ALID(recs[i].AniListID))
		}
	}
	return ids
}

// judgementOf is copy k of copies as a preview compares it, nil when
// copies holds none.
func judgementOf(copies map[view.Key]view.Copy, k view.Key) *wire.CopyJudgement {
	c, ok := copies[k]
	if !ok {
		return nil
	}
	j := &c.Judged
	return &wire.CopyJudgement{
		Shape: wire.CopyShape(c.Shape), HiddenReason: wire.HiddenReason(c.HiddenReason),
		Verdict: wire.Verdict(j.Verdict), Action: wire.Action(j.Action), PlaceCause: wire.PlaceCause(j.PlaceCause),
		MatchedBy: wire.MatchedBy(j.MatchedBy), Withheld: j.Withheld, Scope: projectScope(&j.Scope), Item: wire.SafeInt(c.Item),
	}
}

func (or *overrideRoutes) save(ctx context.Context, c httpwire.Call[wire.EntryParams, none, wire.OverrideBody, none]) (wire.OverrideSaved, error) {
	saved, err := or.w.SaveOverride(ctx, &overrides.Save{
		Now: or.rd.now(), Body: c.Body.Record, AniListID: int(c.Params.ALID),
		Against: store.Against{Tag: c.IfMatch, Attempt: httpwire.Attempt(ctx)},
	})
	if err != nil {
		return wire.OverrideSaved{}, err
	}
	out := wire.OverrideSaved{SavedAt: saved.SavedAt, Version: wire.FromStore[wire.RowVersion](saved.Version), Tag: saved.Tag, Unmapped: unmapped(saved.Record)}
	if rj := saved.Rejudged; rj != nil {
		out.Changed, out.Seq = new(wire.Count(rj.Changed)), new(wire.FromStore[wire.StoreSeq](rj.Seq))
	}
	return out, nil
}

func (or *overrideRoutes) remove(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (none, error) {
	return none{}, or.w.RemoveOverride(ctx, int(c.Params.ALID), c.IfMatch)
}

func (or *overrideRoutes) importFile(ctx context.Context, c httpwire.Call[none, none, wire.OverridesImport, none]) (wire.OverridesImported, error) {
	file, err := overrides.Parse(c.Body.Overrides)
	if err != nil {
		return wire.OverridesImported{}, err
	}
	im := &overrides.Import{Now: or.rd.now(), File: file, Replace: c.Body.Replace}
	var done overrides.Imported
	if c.Body.DryRun {
		err = or.rd.Store.View(ctx, func(r *store.ReadTx) (perr error) {
			done, perr = or.rd.Overrides.PlanImport(r, im)
			return perr
		})
	} else {
		done, err = or.w.ImportOverrides(ctx, im)
	}
	if err != nil {
		return wire.OverridesImported{}, err
	}
	return wire.OverridesImported{
		Unmapped: unmapped(file.Records...),
		Added:    wire.Count(done.Added), Updated: wire.Count(done.Changed), Unchanged: wire.Count(done.Unchanged), Removed: wire.Count(done.Removed),
		Changed: wire.Count(done.Rejudged.Changed), Seq: wire.FromStore[wire.StoreSeq](done.Rejudged.Seq),
	}, nil
}

// projectOverride is o on the wire.
func projectOverride(o *overrides.Override) wire.Override {
	return wire.Override{SavedAt: o.SavedAt, Version: wire.FromStore[wire.RowVersion](o.Version), Mapping: projectMapping(&o.Record)}
}
