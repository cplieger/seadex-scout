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
		"./internal/grablog", "./internal/arrwatch", "./internal/arrcmd", "./internal/telemetry", "./internal/settings",
		"./internal/overrides", "./internal/triage", "./internal/feedkeys", "./internal/accounts", "./internal/alerting",
	}
	// ioLibraries are the packages that do I/O, which the pure core never
	// imports itself.
	ioLibraries = []string{
		"net", "net/http", "os/exec", "github.com/cplieger/bolttable/...", "go.etcd.io/bbolt/...",
		"github.com/cplieger/arrapi/...", "github.com/cplieger/go/httpclient/...",
		"github.com/cplieger/go/filesafe/...", "github.com/cplieger/animap/mapread/...",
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
		importrules.NeverReach("github.com/cplieger/bolttable/...", fetchers...).Production(),
		importrules.NeverReach("./internal/triage", "./internal/alerting", "./internal/accounts").Production().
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

		importrules.OnlyFrom("./internal/seedv2", ".").Because("the seed's removal touches the composition root only"),
		importrules.OnlyFrom("./internal/gates", ".").Production().
			Because("the composition root hands each client its gate and each reader a gate's State"),
		importrules.OnlyFrom("./internal/healthmark", ".").Production().
			Because("only the composition root builds, runs and drains the health owner"),
		importrules.OnlyFrom("./internal/arrtext", "./internal/server", ".").Production().
			Because("the root builds the one Redactor and hands its Text to the tables as an arrwalk.Redact; the server applies Text on the way out"),
		importrules.OnlyFrom("./internal/webui", ".", "./internal/webui/bundle").Production().
			Because("the API packages know nothing of the UI"),
		importrules.NotFrom("github.com/cplieger/bolttable/...", "./internal/server", "./internal/admin").Production(),

		importrules.OnlyImports("./internal/store", "github.com/cplieger/bolttable", "github.com/cplieger/go/slogx").Production(),
		// Beside the write paths, the seed's private v2 decoders need jsonx,
		// and it judges overrides and tags by the editor's and the save's rules.
		// It reads the v2 files through filesafe's bounded in-root read.
		importrules.OnlyImports("./internal/seedv2", "./internal/store", "./internal/settings", "./internal/overrides",
			"./internal/feedkeys", "github.com/cplieger/go/yamlenv", "github.com/cplieger/go/jsonx",
			"github.com/cplieger/go/filesafe",
			"./internal/mapping", "./internal/tagfilter").Production(),
		importrules.OnlyImports("./internal/healthmark", "github.com/cplieger/go/health/v2").Production(),
		importrules.OnlyImports("./internal/arrtext", "github.com/cplieger/go/textsafe").Production(),
		// A List row's query embeds httpwire.Page and its answer httpwire.List;
		// jsonx holds the safe-integer ceiling of every 64-bit Range.
		importrules.OnlyImports("./internal/wire", "github.com/cplieger/go/errcode", "github.com/cplieger/go/httpwire",
			"github.com/cplieger/go/jsonx").Production(),
		importrules.OnlyImports("./internal/accounts/authmount").Production(),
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
	importrules.Check(t, importRules(),
		importrules.WithTags("noui"), importrules.WithTags("functional"), importrules.WithTags("seadex_scout_e2e"))
}
