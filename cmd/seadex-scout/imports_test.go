package main

import (
	"testing"

	"github.com/cplieger/go/apptest/importrules"
)

// The package groups the rules below keep apart.
var (
	pureCore = []string{
		"./internal/align", "./internal/match", "./internal/compare", "./internal/audit", "./internal/release",
		"./internal/classify", "./internal/payload", "./internal/filter", "./internal/tagfilter",
		"./internal/degradation", "./internal/finding", "./internal/arrtext", "./internal/copyquery",
	}
	fetchers  = []string{"./internal/seadexapi", "./internal/anilist", "./internal/arrwalk", "./internal/mapping", "./internal/library"}
	slicePkgs = []string{
		"./internal/inputs", "./internal/view", "./internal/healthstate", "./internal/passes", "./internal/indexer",
		"./internal/grablog", "./internal/arrwatch", "./internal/arrcmd", "./internal/settings",
		"./internal/overrides", "./internal/triage", "./internal/feedkeys", "./internal/signin", "./internal/alerting",
	}
	// ioLibraries are the packages that do I/O, which the pure core never
	// imports itself.
	ioLibraries = []string{
		"net", "net/http", "os/exec", "github.com/cplieger/go/sqlitestore/...", "modernc.org/sqlite/...",
		"github.com/cplieger/arrapi/...", "github.com/cplieger/go/httpclient/...",
		"github.com/cplieger/go/core/filesafe/...", "github.com/cplieger/animap/mapread/...",
	}
	// retiredModules are the pre-reorg library paths; two paths of one
	// library in a graph are two packages whose types never meet.
	retiredModules = []string{
		"github.com/cplieger/httpx/...", "github.com/cplieger/runesafe/...", "github.com/cplieger/jsoncap/...",
		"github.com/cplieger/webhttp/...", "github.com/cplieger/metrics/...", "github.com/cplieger/atomicfile/...",
	}
	// ownerPkgs own error code sets, which wirespec lifts into httpwire Owners
	// (owners.go); none imports wire or wirespec.
	ownerPkgs = []string{
		"./internal/arrcmd", "./internal/grablog", "./internal/triage", "./internal/settings", "./internal/overrides",
		"./internal/passes", "./internal/feedkeys", "./internal/store",
	}
)

func importRules() []importrules.Rule {
	rules := []importrules.Rule{
		importrules.NeverReach("./internal/store/storetest", "./...").Production(),
		importrules.NeverReach("./internal/store", fetchers...).Production(),
		importrules.NeverReach("github.com/cplieger/go/sqlitestore/...", fetchers...).Production(),
		importrules.NeverReach("./internal/triage", "./internal/alerting", "./internal/signin").Production().
			Because("a dismissal never silences an alert"),
		importrules.NeverReach("./internal/healthstate", "./internal/alerting").Production(),
		importrules.NeverReach("./internal/scout", "./internal/arrwatch", "./internal/arrcmd").Production(),
		importrules.NeverReach("./internal/arrcmd", "./internal/arrwatch").Production(),
		// Gate and MarkGone reach their callers only as function values.
		importrules.NeverReach("./internal/alerting",
			"./internal/scout", "./internal/triage", "./internal/settings", "./internal/overrides", "./internal/view").Production(),
		importrules.NeverReach("./internal/server", "./internal/scout").Production(),
		importrules.NeverReach("./internal/live", "./internal/scout").Production(),
		importrules.NeverReach("./internal/obs", "./internal/scout").Production(),

		importrules.OnlyFrom("./internal/gates", "./cmd/seadex-scout").Production().
			Because("the composition root hands each client its gate and each reader a gate's State"),
		importrules.OnlyFrom("./internal/healthmark", "./cmd/seadex-scout").Production().
			Because("only the composition root builds, runs and drains the health owner"),
		importrules.OnlyFrom("./internal/arrtext", "./internal/server", "./cmd/seadex-scout").Production().
			Because("the root builds the one Redactor and hands its Text to the tables as an arrwalk.Redact; the server applies Text on the way out"),
		importrules.OnlyFrom("./internal/webui", "./cmd/seadex-scout", "./internal/webui/bundle").Production().
			Because("the API packages know nothing of the UI"),
		importrules.NotFrom("github.com/cplieger/go/sqlitestore/backup", "./internal/server").Production(),

		importrules.OnlyImports("./internal/store", "./internal/settings", "./internal/signin", "github.com/cplieger/access/accessdb", "github.com/cplieger/go/sqlitestore", "github.com/cplieger/go/sqlitestore/backup",
			"github.com/cplieger/go/core/slogx").Production(),
		importrules.OnlyImports("./internal/healthmark", "github.com/cplieger/go/health/v2").Production(),
		importrules.OnlyImports("./internal/arrtext", "github.com/cplieger/go/core/textsafe").Production(),
		// A List row's query embeds httpwire.Page and its answer httpwire.List;
		// jsonx holds the safe-integer ceiling of every 64-bit Range.
		// The access component answers health's own conditions.
		// The settings are answered as they are stored, by the library's own calls.
		importrules.OnlyImports("./internal/wire", "./internal/settings", "github.com/cplieger/go/storewire/settingsapi", "github.com/cplieger/go/core/errcode", "github.com/cplieger/go/httpwire", "github.com/cplieger/go/health/v2",
			"github.com/cplieger/go/core/jsonx").Production(),
		importrules.OnlyImports("./internal/webui", "github.com/cplieger/go/httpserver/v3").Production(),
		importrules.OnlyImports("./internal/webui/bundle", "github.com/cplieger/go/webbundle", "./internal/webui").Production(),
	}
	for _, lib := range ioLibraries {
		rules = append(rules, importrules.NotFrom(lib, pureCore...).Production())
	}
	for _, pkg := range append([]string{"./internal/store"}, slicePkgs...) {
		rules = append(rules, importrules.NeverReach(pkg, pureCore...).Production())
	}
	for _, wirePkg := range []string{"./internal/wire", "./internal/wirespec"} {
		rules = append(rules, importrules.NotFrom(wirePkg, ownerPkgs...).Production())
	}
	for _, m := range retiredModules {
		rules = append(rules, importrules.NeverReach(m, "./...").Because("retired for its github.com/cplieger/go home"))
	}
	return rules
}

func TestImportRules(t *testing.T) {
	t.Parallel()
	importrules.Check(t, importRules(),
		importrules.WithTags("noui"), importrules.WithTags("functional"), importrules.WithTags("seadex_scout_e2e"))
}
