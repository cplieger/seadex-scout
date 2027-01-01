package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/cplieger/go/core/keylock"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Deps is what the bound handlers read.
type Deps struct {
	// Metrics answers the ops listener's /metrics; nil answers 404.
	Metrics http.Handler
	// RecordHTTP is called once per access-logged request outside the
	// Torznab tree; nil records nothing.
	RecordHTTP func(httpserver.RequestMetric)
	// Reads is the read endpoints' sources; nil only where no read is
	// admitted.
	Reads *Reads
	// Passes is the executor the pass routes call; nil only where no pass
	// route is admitted.
	Passes Passes
	// Verifier runs the entry open check, whose route queues on Passes; nil
	// only where that route is not admitted.
	Verifier EntryVerifier
	// Connections runs the arrs' connection tests; nil only where that
	// route is not admitted.
	Connections ConnectionTester
	// EntryLocks is the one per-AniList-id lock set, which the entry
	// re-check shares with the override save.
	EntryLocks *keylock.Set[int]
	// Dismissals writes the dismissals and the seen mark; nil only where no
	// dismissal or last-seen route is admitted.
	Dismissals *triage.Commands
	// Ignores writes the ignore list; nil only where no ignore route is
	// admitted.
	Ignores Ignores
	// Overrides commits the override writes; nil only where no override
	// write is admitted.
	Overrides OverrideWriter
	// Previewer judges a draft override; nil only where the preview is not
	// admitted.
	Previewer OverridePreviewer
	// Settings is what the settings' calls bring about.
	Settings SettingsBehind
	// FeedKeys commits the feed key writes; nil only where no feed key
	// route is admitted.
	FeedKeys FeedKeyWriter
	// Health is the ops listener's /healthz checks; none answers healthy.
	Health []health.Check
}

// SettingsBehind is what the settings' calls bring about beside the sections.
type SettingsBehind interface {
	// SettingsSaved saves in tx what follows from a save of section, whose fields
	// changed are new.
	SettingsSaved(ctx context.Context, tx *sqlitestore.Tx, section string, changed []string, f *settings.Follows) error
	// SettingsLosses counts the finished checks that go once each stays for kept.
	SettingsLosses(ctx context.Context, q sqlitestore.Queryer, kept time.Duration) (settingsapi.Loss, error)
	// TakeOver puts in force what is stored.
	TakeOver(ctx context.Context) error
}

// bindings is every product row's handler.
func bindings(d *Deps, b *binder, log *slog.Logger) []httpwire.Binding {
	rd := d.Reads
	if rd == nil {
		rd = &Reads{}
	}
	pr := &passRoutes{ex: d.Passes, entries: d.EntryLocks, rd: rd}
	tr := &triageRoutes{cmd: d.Dismissals, ignores: d.Ignores}
	fr := &feedKeyRoutes{rd: rd, keys: d.FeedKeys}
	vr := &verifyRoute{rd: rd, check: d.Verifier, pr: pr}
	cr := newConnectionRoutes(rd, d.Connections, log)
	or := &overrideRoutes{rd: rd, w: d.Overrides, p: d.Previewer}
	return []httpwire.Binding{
		bindJSON(b, "bootstrap.get", rd.bootstrap),
		bindJSON(b, "library.list", rd.libraryGet),
		bindJSON(b, "library.counts", rd.libraryCounts),
		bindRaw(b, "library.export", rd.libraryExport),
		bindJSON(b, "entries.get", rd.entry),
		bindJSON(b, "entries.grabs", rd.entryGrabs),
		bindJSON(b, "findings.get", rd.finding),
		bindJSON(b, "feed.get", rd.feed),
		bindJSON(b, "releases.list", rd.releases),
		bindJSON(b, "activity.list", rd.activity),
		bindHeld(b, "status.get", rd.Status, b.held.status),
		bindHeld(b, "status.component.get", rd.componentDetail, b.held.component),
		bindHeld(b, "status.codes.all", statusCodes, statusCodes),
		bindJSON(b, "tags.all", rd.tags),
		bindJSON(b, "arr_tags.all", rd.arrTags),
		bindJSON(b, "feed_keys.all", rd.feedKeys),
		bindJSON(b, "feed_keys.create", fr.create),
		bindJSON(b, "feed_keys.rename", fr.rename),
		bindJSON(b, "feed_keys.delete", fr.revoke),
		bindJSON(b, "passes.start", pr.start),
		bindJSON(b, "passes.cancel", pr.cancel),
		bindJSON(b, "entries.recheck", pr.recheck),
		bindJSON(b, "entries.verify", vr.verify),
		bindJSON(b, "copies.dismiss", tr.set),
		bindJSON(b, "copies.restore", tr.clear),
		bindJSON(b, "copies.dismiss_many", tr.bulkSet),
		bindJSON(b, "copies.restore_many", tr.bulkClear),
		bindJSON(b, "entries.ignore", tr.ignore),
		bindJSON(b, "entries.unignore", tr.unignore),
		bindJSON(b, "last_seen.mark", tr.markSeen),
		bindJSON(b, "last_seen.undo", tr.undoSeen),
		bindJSON(b, "settings.sonarr.test", cr.testArr(wire.ArrSonarr, func(s *settings.Sections) *libsettings.Section[settings.ArrConnection] { return s.Sonarr })),
		bindJSON(b, "settings.radarr.test", cr.testArr(wire.ArrRadarr, func(s *settings.Sections) *libsettings.Section[settings.ArrConnection] { return s.Radarr })),
		bindJSON(b, "settings.indexer.test", cr.testIndexer),
		bindJSON(b, "overrides.all", or.list),
		bindRaw(b, "overrides.export", or.export),
		bindJSON(b, "overrides.preview", or.preview),
		bindJSON(b, "overrides.save", or.save),
		bindJSON(b, "overrides.delete", or.remove),
		bindJSON(b, "overrides.import", or.importFile),
		bindJSON(b, "store.verify", (&verifyStore{rd: rd}).run),
	}
}
