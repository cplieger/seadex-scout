package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpwire"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var (
	storeComponent  = healthstate.ComponentID(healthstate.KindStore, "")
	accessComponent = healthstate.ComponentID(healthstate.KindAccess, "")
)

// Status answers GET /api/status: what is wrong, every stored component, every component
// nothing stored that its gate's state judges, the store's component, the notices and the
// executor's work.
func (rd *Reads) Status(ctx context.Context, _ httpwire.Call[none, none, none, none]) (status.Status, error) {
	out := status.Status{Components: []wire.Component{}, Notices: []wire.Notice{}, Work: rd.work(), TimeZone: zoneName(rd.Zone)}
	g := rd.gateReads(ctx)
	in := status.Inputs{Store: rd.Store.Conditions(ctx), Access: rd.access(ctx), KeysOff: g.KeysOff()}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) (err error) {
		in.Components, err = rd.Health.Conditions(r, rd.now())
		if err == nil {
			err = rd.components(r, in.Components, g, &out)
		}
		if err != nil {
			return err
		}
		out.Components = append(out.Components, storeComponentOf(in.Store), accessComponentOf(in.Access))
		rd.storeNotices(&out)
		if rd.NextFull == nil {
			return nil
		}
		next, err := rd.NextFull(r)
		if next.At.After(rd.now()) {
			out.Work.NextFullCheck = &next.At
		}
		return err
	})
	if err == nil {
		out.Conditions = httpwire.ConditionsOf[status.ConditionCode](ctx, status.Conditions(&in, rd.now()))
		return out, nil
	}
	// A store that cannot be read says so. The rest is not told, since nobody can judge it.
	stored := rd.Store.Conditions(ctx)
	if len(stored) == 0 || ctx.Err() != nil {
		return out, err
	}
	return troubled(ctx, rd.Build, stored, rd.access(ctx)), nil
}

// Wrong is everything that is wrong now, as GET /api/status lists it, and the codes that nobody
// can judge while the store cannot be read.
func (rd *Reads) Wrong(ctx context.Context) (all []health.Condition, unknown []string) {
	in := status.Inputs{Store: rd.Store.Conditions(ctx), Access: rd.access(ctx), KeysOff: rd.gateReads(ctx).KeysOff()}
	err := rd.Store.View(ctx, func(r *store.ReadTx) (err error) {
		in.Components, err = rd.Health.Conditions(r, rd.now())
		return err
	})
	if err != nil {
		unknown = status.OfComponents().Names()
	}
	return status.Conditions(&in, rd.now()), unknown
}

// troubled is GET /api/status's answer while the store cannot be read: what is wrong with it,
// and with how people reach the app.
func troubled(ctx context.Context, version string, stored, access []health.Condition) status.Status {
	return status.Status{
		Conditions: httpwire.ConditionsOf[status.ConditionCode](ctx, status.Conditions(&status.Inputs{Store: stored, Access: access}, time.Time{})),
		Envelope:   wire.NewEnvelope(0, version), Notices: []wire.Notice{}, Work: wire.Work{Queued: []wire.QueuedPass{}},
		Components: []wire.Component{storeComponentOf(stored), accessComponentOf(access)},
	}
}

// zoneName is the name of the time zone that the settings have, "" for a clock without one.
func zoneName(zone func() *time.Location) string {
	if zone == nil {
		return ""
	}
	return settingsapi.ZoneName(cmp.Or(zone(), time.Local))
}

// statusCodes answers GET /api/status/codes/all.
func statusCodes(context.Context, httpwire.Call[none, none, none, none]) (health.Codes, error) {
	return status.Codes(), nil
}

// heldStatus are the two calls in the hold state.
type heldStatus struct{ cfg *Config }

func (h heldStatus) status(ctx context.Context, _ httpwire.Call[none, none, none, none]) (status.Status, error) {
	stored, access := h.cfg.Held(ctx)
	return troubled(ctx, h.cfg.Version, stored, access), nil
}

func (h heldStatus) component(ctx context.Context, c httpwire.Call[wire.ComponentParams, none, none, none]) (wire.ComponentDetail, error) {
	stored, access := h.cfg.Held(ctx)
	out := wire.ComponentDetail{Envelope: wire.NewEnvelope(0, h.cfg.Version)}
	switch string(c.Params.Component) {
	case storeComponent:
		out.Component, out.Store = storeComponentOf(stored), &wire.StoreDetail{Conditions: stored}
	case accessComponent:
		out.Component, out.Access = accessComponentOf(access), &wire.AccessDetail{Conditions: append([]health.Condition{}, access...)}
	default:
		return out, holdRefusal(h.cfg.Hold, h.cfg.HoldWhy)
	}
	return out, nil
}

// StatusShown is what GET /api/status shows but for the executor's work, and how
// many feed requests were refused: text to compare with that of another moment.
func (rd *Reads) StatusShown(ctx context.Context) (string, error) {
	s, err := rd.Status(ctx, httpwire.Call[none, none, none, none]{})
	if err != nil {
		return "", err
	}
	s.Envelope, s.Work = wire.Envelope{}, wire.Work{}
	n, at := rd.Requests.Refused()
	b, err := json.Marshal(s)
	return fmt.Sprint(n, at, string(b)), err
}

// components adds every stored component, then every component g judges
// that nothing stored and its gate holds in a known state.
func (rd *Reads) components(r *store.ReadTx, conds []healthstate.Condition, g *healthstate.GateReads, out *status.Status) error {
	stored := make(map[string]bool, len(conds))
	for i := range conds {
		c, err := rd.component(&conds[i], g)
		if err != nil {
			return err
		}
		stored[c.ID] = true
		out.Components = append(out.Components, c)
	}
	for _, id := range g.Judged() {
		if stored[id] {
			continue
		}
		c, held, err := rd.unobserved(r, id, g)
		if err != nil {
			return err
		}
		if held && c.State != wire.HealthUnknown {
			out.Components = append(out.Components, c)
		}
	}
	return nil
}

func (rd *Reads) work() wire.Work {
	out := wire.Work{Queued: []wire.QueuedPass{}}
	if rd.Work == nil {
		return out
	}
	w := rd.Work()
	out.Running = runningPass(w.Running)
	for _, q := range w.Queued {
		out.Queued = append(out.Queued, wire.QueuedPass{Kind: passKinds[q.Kind], ID: wire.FromStore[wire.PassID](q.ID)})
	}
	return out
}

func runningPass(r *passes.Running) *wire.RunningPass {
	if r == nil {
		return nil
	}
	return &wire.RunningPass{
		Started: r.Started, Kind: passKinds[r.Kind], Phase: wire.PassPhase(r.Phase), ID: wire.FromStore[wire.PassID](r.ID),
		Step: wire.Count(r.Step.N), Steps: wire.Count(r.Step.Of),
	}
}

// storeNotices adds the newest restore's notice while it is inside
// store.NoticeKept.
func (rd *Reads) storeNotices(out *status.Status) {
	cutoff := rd.now().Add(-store.NoticeKept)
	restore := rd.Store.Restored()
	if !restore.At.After(cutoff) {
		return
	}
	out.Notices = append(out.Notices, wire.Notice{Kind: wire.NoticeStoreRestored, At: timePtr(restore.At), BackupAt: timePtr(restore.BackupAt), FeedKeysOff: restore.FeedKeysOff})
}

// gateReads is the gates' states now, nil with no gates.
func (rd *Reads) gateReads(ctx context.Context) *healthstate.GateReads {
	if rd.Gates == nil {
		return nil
	}
	return rd.Gates(ctx)
}

// component is c judged by and carrying its gate's state in g. A verdict its gate gave has no stored
// since.
func (rd *Reads) component(c *healthstate.Condition, g *healthstate.GateReads) (wire.Component, error) {
	kind, _, err := healthstate.ParseComponentID(c.ID)
	if err != nil {
		return wire.Component{}, err
	}
	since, v := timePtr(c.Since), g.Judge(c.ID, c.Verdict)
	if v != c.Verdict {
		since = nil
	}
	return wire.Component{
		Since: since, ID: c.ID, Kind: wire.ComponentKind(kind), Arr: wire.Arr(c.Arr),
		State: wire.HealthState(v.State), Reason: v.Reason, Condition: string(v.Condition),
		Failure: failurePtr(rd.redactor(), &c.Failure), Call: callPtr(c.Call), Gate: gateState(kind, c.ID, g),
	}, nil
}

// callPtr is f as an answer carries it, nil for none.
func callPtr(f callfail.Failure) *wire.CallFailure {
	if f.Sentence == "" {
		return nil
	}
	return &wire.CallFailure{Cause: wire.CallCause(f.Cause), Sentence: f.Sentence}
}

// gateState is id's gate's state in g, nil for a component no gate serves,
// with the pool AniList's calls report on the anilist component.
func gateState(kind healthstate.Kind, id string, g *healthstate.GateReads) *wire.GateState {
	if g == nil {
		return nil
	}
	s, ok := g.Gates[id]
	if !ok {
		return nil
	}
	out := &wire.GateState{Until: timePtr(s.Until), Health: wire.GateHealth(s.Health), Code: wire.GateCode(s.Code), Disable: disables[s.Disable], Status: wire.SafeInt(s.Status)}
	if kind == healthstate.KindAniList {
		out.Pool = &wire.GatePool{}
		if i := slices.IndexFunc(s.Pools, func(p callgate.PoolState) bool { return p.Reported }); i >= 0 {
			p := &s.Pools[i]
			out.Pool = &wire.GatePool{Reset: timePtr(p.Reset), Remaining: wire.Count(p.Remaining), Limit: wire.Count(p.Limit), Reported: true}
		}
	}
	return out
}

// storeComponentOf is the store's component by what is wrong with it, which no row says: a
// store that cannot save cannot save that.
func storeComponentOf(wrong []health.Condition) wire.Component {
	v := healthstate.Worst(wrong)
	return wire.Component{
		ID: storeComponent, Kind: wire.ComponentStore, State: wire.HealthState(v.State), Reason: v.Reason,
	}
}

// access is what is wrong with how people reach the app.
func (rd *Reads) access(ctx context.Context) []health.Condition {
	if rd.Access == nil {
		return nil
	}
	return rd.Access(ctx)
}

func accessComponentOf(wrong []health.Condition) wire.Component {
	v := healthstate.Worst(wrong)
	return wire.Component{ID: accessComponent, Kind: wire.ComponentAccess, State: wire.HealthState(v.State), Reason: v.Reason}
}

func (rd *Reads) componentDetail(ctx context.Context, c httpwire.Call[wire.ComponentParams, none, none, none]) (wire.ComponentDetail, error) {
	id := string(c.Params.Component)
	var out wire.ComponentDetail
	if id == storeComponent {
		wrong := rd.Store.Conditions(ctx)
		out.Component, out.Store = storeComponentOf(wrong), &wire.StoreDetail{Conditions: append([]health.Condition{}, wrong...)}
		return out, rd.read(ctx, &out.Envelope, func(*store.ReadTx) error { return nil })
	}
	held := true
	g := rd.gateReads(ctx)
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		c, ok, err := rd.detailComponent(r, id, g)
		held = ok
		if err != nil || !ok {
			return err
		}
		out.Component = c
		return rd.componentFacts(r, g, &out)
	})
	if err == nil && !held {
		return wire.ComponentDetail{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "the configuration holds no such health component"}
	}
	return out, err
}

// detailComponent is id's component: a stored
// condition's, or an unobserved one's, each with its gate's state in g. A
// stored condition is held whether or not the configuration still names id;
// held is false only when nothing is stored and unobserved declines id.
func (rd *Reads) detailComponent(r *store.ReadTx, id string, g *healthstate.GateReads) (c wire.Component, held bool, err error) {
	if id == accessComponent {
		ctx, _ := r.SQL()
		return accessComponentOf(rd.access(ctx)), true, nil
	}
	cond, found, err := rd.Health.Condition(r, id, rd.now())
	switch {
	case err != nil:
		return wire.Component{}, false, err
	case found:
		c, err = rd.component(&cond, g)
		return c, true, err
	default:
		return rd.unobserved(r, id, g)
	}
}

// unobserved is id's component, Unknown unless its gate's state in g judges
// it, when the current configuration holds it: a fixed component, an enabled
// arr's walk and watch, a tracker with a Prowlarr Torznab URL, or the
// indexer listener while one is set. held is false for any other id.
func (rd *Reads) unobserved(r *store.ReadTx, id string, g *healthstate.GateReads) (c wire.Component, held bool, err error) {
	kind, key, err := healthstate.ParseComponentID(id)
	if err != nil {
		return wire.Component{}, false, nil
	}
	v := g.Judge(id, healthstate.Verdict{State: healthstate.Unknown})
	c = wire.Component{ID: id, Kind: wire.ComponentKind(kind), State: wire.HealthState(v.State), Reason: v.Reason, Gate: gateState(kind, id, g)}
	switch kind {
	case healthstate.KindArr, healthstate.KindArrWatch:
		conn, err := rd.Settings.Connections(r.SQL())
		c.Arr = wire.Arr(key)
		return c, err == nil && conn.Enabled(key), err
	case healthstate.KindProwlarr:
		ix, err := rd.Settings.IndexerInUse(r.SQL())
		return c, err == nil && slices.Contains(ix.Value.Trackers(), key), err
	case healthstate.KindIndexer:
		ix, err := rd.Settings.IndexerInUse(r.SQL())
		return c, err == nil && ix.Value.Configured(), err
	default:
		return c, true, nil
	}
}

// componentFacts adds the facts a component's own kind keeps: an arr's
// unread series, a Prowlarr scope's calls, the credentials' secrets with
// their verdicts in g and inbound signals.
func (rd *Reads) componentFacts(r *store.ReadTx, g *healthstate.GateReads, out *wire.ComponentDetail) error {
	switch out.Component.Kind {
	case wire.ComponentProwlarr:
		_, scope, err := healthstate.ParseComponentID(out.Component.ID)
		if err != nil {
			return err
		}
		f, err := rd.Health.ProwlarrFacts(r, scope)
		out.Prowlarr = projectProwlarr(&f)
		return err
	case wire.ComponentCredentials:
		out.Credentials = rd.projectCredentials(g)
	case wire.ComponentAccess:
		ctx, _ := r.SQL()
		out.Access = &wire.AccessDetail{Conditions: append([]health.Condition{}, rd.access(ctx)...)}
	case wire.ComponentArr:
		f, err := rd.Health.ArrFacts(r, string(out.Component.Arr))
		if err != nil {
			return err
		}
		w := wire.ArrWalkDetail{Unread: []wire.UnreadSeries{}, UnreadMore: wire.Count(f.UnreadMore)}
		for i := range f.Unread {
			u := &f.Unread[i]
			w.Unread = append(w.Unread, wire.UnreadSeries{ArrID: wire.SafeInt(u.ArrID), Failure: failurePtr(rd.redactor(), &u.Failure)})
		}
		out.Walk = &w
	case wire.ComponentSeaDex, wire.ComponentScout, wire.ComponentIndexer, wire.ComponentArrWatch, wire.ComponentAniList, wire.ComponentMapping, wire.ComponentStore:
	}
	return nil
}

// projectProwlarr is f with its failures by class, in class order.
func projectProwlarr(f *healthstate.ProwlarrFacts) *wire.ProwlarrDetail {
	out := &wire.ProwlarrDetail{
		LastAt: timePtr(f.LastAt), LastClass: wire.ProwlarrClass(f.LastClass), LastError: f.LastError,
		HarvestLatch: wire.HarvestLatch(f.HarvestLatch), Failures: []wire.ProwlarrFailures{},
		LatencyMS: wire.Millis(f.Latency.Milliseconds()), Successes: wire.Count(f.Successes),
	}
	for _, class := range slices.Sorted(maps.Keys(f.Failures)) {
		out.Failures = append(out.Failures, wire.ProwlarrFailures{Class: wire.ProwlarrClass(class), Count: wire.Count(f.Failures[class])})
	}
	return out
}

// projectCredentials is every outbound secret's saved state with the
// verdict g gives the key its gates send now, and the refused feed requests.
func (rd *Reads) projectCredentials(g *healthstate.GateReads) *wire.CredentialsDetail {
	refused, at := rd.Requests.Refused()
	out := &wire.CredentialsDetail{Secrets: []wire.CredentialSecret{}, FeedRefused: wire.Count(refused), FeedRefusedAt: timePtr(at)}
	held := rd.held().Secrets
	for _, name := range settings.SecretNames() {
		section, secret := name.Place()
		s := wire.CredentialSecret{Section: section, Secret: secret, State: settingsapi.SecretState(cmp.Or(held[name].State, libsettings.NotSet))}
		if k, ok := keyRead(g, name); ok {
			s.Upstream, s.Verdict, s.NotInUse = k.Upstream, keyVerdicts[k.Code], k.Idle
			s.Disable, s.Status = disables[k.Disable], wire.SafeInt(k.Status)
			switch k.Code {
			case callgate.StateCredentialWait:
				s.Until = timePtr(k.Until)
			case callgate.StateCredentialDisabled:
				s.DisabledAt = timePtr(k.At)
			default:
			}
		}
		out.Secrets = append(out.Secrets, s)
	}
	return out
}

// keyRead is name's verdict at its gate in g, false for a key no gate binds.
func keyRead(g *healthstate.GateReads, name settings.SecretName) (healthstate.KeyRead, bool) {
	if g == nil {
		return healthstate.KeyRead{}, false
	}
	k, ok := g.Keys[string(name)]
	return k, ok
}

// disables is why a gate turned a key off, in the wire's words.
var disables = map[callgate.DisableReason]wire.GateDisable{callgate.DisableRepeated: wire.DisableRepeated}

// keyVerdicts is each key verdict code's wire value.
var keyVerdicts = map[callgate.StateCode]wire.KeyVerdict{
	"": wire.KeyAccepted, callgate.StateCredentialWait: wire.KeyCredentialWait, callgate.StateCredentialDisabled: wire.KeyCredentialDisabled,
}
