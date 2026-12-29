package server

import (
	"context"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/alerting"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tracker"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func (rd *Reads) finding(ctx context.Context, c httpwire.Call[wire.FindingParams, none, none, none]) (wire.Finding, error) {
	var told alerting.Told
	var found bool
	var env wire.Envelope
	err := rd.read(ctx, &env, func(r *store.ReadTx) (err error) {
		told, found, err = rd.Alerts.Get(r, string(c.Params.Finding))
		return err
	})
	if err != nil {
		return wire.Finding{}, err
	}
	if !found {
		return wire.Finding{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "no alert told of this finding, or SeaDex dropped its release since"}
	}
	out := projectFinding(&told)
	out.Envelope = env
	return out, nil
}

func projectFinding(f *alerting.Told) wire.Finding {
	out := wire.Finding{
		Finding: wire.FindingID(f.ID), ALID: wire.ALID(f.AniListID), Arr: wire.Arr(f.Arr),
		AnnouncedAt: f.AnnouncedAt, ResolvedAt: timePtr(f.ResolvedAt),
		Title: text(f.Title), Season: wire.SafeInt(f.Season), Action: wire.Action(f.Action),
		RecommendedGroup: text(f.RecommendedGroup), HeldGroups: lines(f.HeldGroups), Tags: lines(f.Tags),
		SeaDexURL: link(f.SeadexURL), ArrURL: link(f.ArrURL), Links: []wire.FindingLink{},
	}
	if f.Class == alerting.Unverifiable {
		out.PlaceCause, out.OrderName = wire.PlaceCause(f.Cause), text(f.Order)
	}
	for _, l := range []wire.FindingLink{
		{Tracker: tracker.NameNyaa, URL: link(f.NyaaURL)},
		{Tracker: text(f.PublicTracker), URL: link(f.PublicURL)},
		{Tracker: text(f.ABTracker), URL: link(f.ABURL)},
	} {
		if l.URL != "" {
			out.Links = append(out.Links, l)
		}
	}
	return out
}
