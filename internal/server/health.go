package server

import (
	"context"
	"maps"
	"slices"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var (
	storeComponent       = healthstate.ComponentID(healthstate.KindStore, "")
	credentialsComponent = healthstate.ComponentID(healthstate.KindCredentials, "")
)

// HealthList answers GET /api/v1/health: every stored component with its open
// episode, every component nothing stored that its gate's state judges, the
// store's component, the notices and the executor's work.
func (rd *Reads) HealthList(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.Health, error) {
	out := wire.Health{Components: []wire.Component{}, Notices: []wire.Notice{}, Work: rd.work()}
	g := rd.gateReads(ctx)
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		if err := rd.components(r, g, &out); err != nil {
			return err
		}
		out.Components = append(out.Components, rd.storeComponent())
		return rd.storeNotices(r, &out)
	})
	return out, err
}

// components adds every stored component, then every component g judges
// that nothing stored and its gate holds in a known state.
func (rd *Reads) components(r *store.ReadTx, g *healthstate.GateReads, out *wire.Health) error {
	conds, err := rd.Health.Conditions(r)
	if err != nil {
		return err
	}
	stored := make(map[string]bool, len(conds))
	for i := range conds {
		c, err := rd.component(r, &conds[i], g)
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

// hostsRefused is the allowed host entries start ignored, by position from
// 1; none without a host check.
func (rd *Reads) hostsRefused() []int {
	if rd.Hosts == nil {
		return nil
	}
	return rd.Hosts.Refused()
}

// judge is id's verdict v with its gate's state in g and, on Credentials,
// the allowed host entries start ignored.
func (rd *Reads) judge(id string, v healthstate.Verdict, g *healthstate.GateReads) healthstate.Verdict {
	v = g.Judge(id, v)
	if id == credentialsComponent {
		v = healthstate.HostSettingRefused(v, len(rd.hostsRefused()))
	}
	return v
}

// storeNotices adds the newest restore's notice while it is inside
// store.NoticeKept.
func (rd *Reads) storeNotices(r *store.ReadTx, out *wire.Health) error {
	cutoff := rd.now().Add(-store.NoticeKept)
	restore, found, err := rd.Store.LastRestore(r)
	if err != nil || !found || !restore.At.After(cutoff) {
		return err
	}
	n := wire.Notice{Kind: wire.NoticeStoreRestored, At: timePtr(restore.At), BackupAt: timePtr(restore.BackupAt)}
	for _, k := range restore.Keys {
		n.Keys = append(n.Keys, wire.RestoredKey{CreatedAt: k.CreatedAt, Kind: k.Kind, Name: text(k.Name)})
	}
	out.Notices = append(out.Notices, n)
	return nil
}

// gateReads is the gates' states now, nil with no gates.
func (rd *Reads) gateReads(ctx context.Context) *healthstate.GateReads {
	if rd.Gates == nil {
		return nil
	}
	return rd.Gates(ctx)
}

// component is c with its open problem episode, read in r, judged by and
// carrying its gate's state in g. A verdict its gate gave has no stored
// since.
func (rd *Reads) component(r *store.ReadTx, c *healthstate.Condition, g *healthstate.GateReads) (wire.Component, error) {
	kind, _, err := healthstate.ParseComponentID(c.ID)
	if err != nil {
		return wire.Component{}, err
	}
	since, v := timePtr(c.Since), rd.judge(c.ID, c.Verdict, g)
	if v != c.Verdict {
		since = nil
	}
	out := wire.Component{
		Since: since, ID: c.ID, Kind: wire.ComponentKind(kind), Arr: wire.Arr(c.Arr),
		State: wire.HealthState(v.State), Reason: v.Reason, Condition: string(v.Condition),
		Failure: failurePtr(rd.redactor(), &c.Failure), Gate: gateState(kind, c.ID, g),
	}
	e, found, err := rd.Health.OpenEpisode(r, c.ID)
	if found {
		ep := projectEpisode(rd.redactor(), &e)
		out.Episode = &ep
	}
	return out, err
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
	out := &wire.GateState{Until: timePtr(s.Until), Health: wire.GateHealth(s.Health), Code: wire.GateCode(s.Code)}
	if kind == healthstate.KindAniList {
		out.Pool = &wire.GatePool{}
		if i := slices.IndexFunc(s.Pools, func(p callgate.PoolState) bool { return p.Reported }); i >= 0 {
			p := &s.Pools[i]
			out.Pool = &wire.GatePool{Reset: timePtr(p.Reset), Remaining: wire.Count(p.Remaining), Limit: wire.Count(p.Limit), Reported: true}
		}
	}
	return out
}

// storeComponent is the store's component from its in-memory facts: a store
// that cannot commit cannot record its own state.
func (rd *Reads) storeComponent() wire.Component {
	f := healthstate.StoreFactsOf(rd.Store)
	v := healthstate.Store(f)
	return wire.Component{
		ID: storeComponent, Kind: wire.ComponentStore, State: wire.HealthState(v.State), Reason: v.Reason,
		Corrupt: slices.Clone(f.Corrupt),
	}
}

func (rd *Reads) healthDetail(ctx context.Context, c httpwire.Call[wire.ComponentParams, none, none, none]) (wire.HealthDetail, error) {
	id := string(c.Params.Component)
	out := wire.HealthDetail{Episodes: []wire.ProblemEpisode{}}
	held := true
	g := rd.gateReads(ctx)
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		c, ok, err := rd.detailComponent(r, id, g)
		held = ok
		if err != nil || !ok {
			return err
		}
		out.Component = c
		return rd.detailFacts(r, id, g, &out)
	})
	if err == nil && !held {
		return wire.HealthDetail{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "the configuration holds no such health component"}
	}
	return out, err
}

// detailComponent is id's component: the store's from memory, a stored
// condition's, or an unobserved one's, each with its gate's state in g. A
// stored condition is held whether or not the configuration still names id;
// held is false only when nothing is stored and unobserved declines id.
func (rd *Reads) detailComponent(r *store.ReadTx, id string, g *healthstate.GateReads) (c wire.Component, held bool, err error) {
	if id == storeComponent {
		return rd.storeComponent(), true, nil
	}
	cond, found, err := rd.Health.Condition(r, id)
	switch {
	case err != nil:
		return wire.Component{}, false, err
	case found:
		c, err = rd.component(r, &cond, g)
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
	v := rd.judge(id, healthstate.Verdict{State: healthstate.Unknown}, g)
	c = wire.Component{ID: id, Kind: wire.ComponentKind(kind), State: wire.HealthState(v.State), Reason: v.Reason, Gate: gateState(kind, id, g)}
	switch kind {
	case healthstate.KindArr, healthstate.KindArrWatch:
		conn, err := rd.Settings.Connections(r)
		c.Arr = wire.Arr(key)
		return c, err == nil && conn.Enabled(key), err
	case healthstate.KindProwlarr:
		ix, err := rd.Settings.Indexer(r)
		return c, err == nil && slices.Contains(ix.Trackers(), key), err
	case healthstate.KindIndexer:
		ix, err := rd.Settings.Indexer(r)
		return c, err == nil && ix.Configured(), err
	default:
		return c, true, nil
	}
}

// detailFacts adds id's episodes and its kind's facts,
// the credentials' with their keys' verdicts in g, to out.
func (rd *Reads) detailFacts(r *store.ReadTx, id string, g *healthstate.GateReads, out *wire.HealthDetail) error {
	if err := rd.episodes(r, id, out); err != nil {
		return err
	}
	return rd.componentFacts(r, g, out)
}

// episodes adds id's problem episodes of the kept window to out, newest
// first: an ended one the retention has not pruned yet is left out.
func (rd *Reads) episodes(r *store.ReadTx, id string, out *wire.HealthDetail) error {
	eps, err := rd.Health.Episodes(r, id)
	if err != nil {
		return err
	}
	cutoff := rd.now().Add(-healthstate.ProblemsKept)
	for i := range eps {
		if e := &eps[i]; e.Ended.IsZero() || !e.Ended.Before(cutoff) {
			out.Episodes = append(out.Episodes, projectEpisode(rd.redactor(), e))
		}
	}
	return nil
}

// componentFacts adds the facts a component's own kind keeps: an arr's
// unread series, SeaDex's census
// tags left out, a Prowlarr scope's calls, the credentials' secrets with
// their verdicts in g and inbound signals.
func (rd *Reads) componentFacts(r *store.ReadTx, g *healthstate.GateReads, out *wire.HealthDetail) error {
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
		outside, err := rd.Health.OutsideSignIn(r)
		out.Credentials = rd.projectCredentials(outside, g)
		return err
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
	case wire.ComponentSeaDex:
		meta, _, err := rd.Inputs.CatalogueMetaOf(r)
		if err != nil {
			return err
		}
		out.SeaDex = &wire.SeaDexDetail{TagsDropped: wire.Count(meta.TagsDropped)}
	case wire.ComponentScout, wire.ComponentIndexer, wire.ComponentArrWatch, wire.ComponentAniList, wire.ComponentMapping, wire.ComponentStore:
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
// verdict g gives the key its gates send now, which differs from the saved
// one only until an Indexer secret applies at the next start; the refused
// feed requests; the outside sign-in; and the allowed host entries start
// ignored.
func (rd *Reads) projectCredentials(outside string, g *healthstate.GateReads) *wire.CredentialsDetail {
	refused, at := rd.Requests.Refused()
	out := &wire.CredentialsDetail{
		Secrets: []wire.CredentialSecret{}, FeedRefused: wire.Count(refused), FeedRefusedAt: timePtr(at), OutsideSignIn: outside,
	}
	for _, p := range rd.hostsRefused() {
		out.AllowedHostsRefused = append(out.AllowedHostsRefused, wire.Count(p))
	}
	held := rd.held().Secrets
	for _, name := range settings.OutboundSecrets() {
		part, path, _ := settings.SecretField(name)
		s := wire.CredentialSecret{Part: string(part), Path: path, State: secretState(held[name].State)}
		if k, ok := keyRead(g, name); ok {
			s.Upstream, s.Verdict = k.Upstream, keyVerdicts[k.Code]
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

// keyVerdicts is each key verdict code's wire value.
var keyVerdicts = map[callgate.StateCode]wire.KeyVerdict{
	"": wire.KeyAccepted, callgate.StateCredentialWait: wire.KeyCredentialWait, callgate.StateCredentialDisabled: wire.KeyCredentialDisabled,
}
