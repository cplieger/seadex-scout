// Package store is seadex-scout's one bolttable file: its namespaces and
// tables, the open and format policy, and the one write helper every write
// goes through.
package store

// NamespaceClass says whether the app may reset a namespace on a format change.
type NamespaceClass uint8

const (
	// Derived holds what upstreams or a re-judgement rebuild; Open resets it on a format change.
	Derived NamespaceClass = iota + 1
	// Durable holds what only the owner, or time, created; the app never resets it.
	Durable
)

// NamespaceSpec names one top-level bucket and its class.
type NamespaceSpec struct {
	Name  string
	Class NamespaceClass
}

// TableSpec is one table's place in the file: its namespace, its name, its
// prefix byte (unique across the schema) and whether its writes reach the
// change feed. A Silent table records no subject; every other table records
// each touched row as itself. A Dropped table is still declared, so its
// namespace's digest and its prefix stay as stored, but nothing reads or
// writes it.
type TableSpec struct {
	Name      string
	Namespace NamespaceSpec
	Prefix    byte
	Silent    bool
	Dropped   bool
}

// The namespaces of the file.
var (
	NSInputs    = NamespaceSpec{Name: "inputs", Class: Derived}
	NSView      = NamespaceSpec{Name: "view", Class: Derived}
	NSHealth    = NamespaceSpec{Name: "health", Class: Derived}
	NSRuns      = NamespaceSpec{Name: "runs", Class: Derived}
	NSFeed      = NamespaceSpec{Name: "feed", Class: Derived}
	NSArr       = NamespaceSpec{Name: "arr", Class: Derived}
	NSTelemetry = NamespaceSpec{Name: "telemetry", Class: Derived}
	NSLedger    = NamespaceSpec{Name: "ledger", Class: Durable}
	NSUser      = NamespaceSpec{Name: "user", Class: Durable}
	NSGrabs     = NamespaceSpec{Name: "grabs", Class: Durable}
	NSAccounts  = NamespaceSpec{Name: "accounts", Class: Durable}
	NSSecurity  = NamespaceSpec{Name: "security", Class: Durable}
	NSUpstream  = NamespaceSpec{Name: "upstream", Class: Durable}
	// NSAccountMethods holds access's per-user second-factor, recovery-code
	// and temporary-password records and the SSO mode, apart from NSAccounts:
	// a new table changes a durable namespace's stored digest, which an
	// existing file then refuses.
	NSAccountMethods = NamespaceSpec{Name: "account_methods", Class: Durable}
	NSMeta           = NamespaceSpec{Name: "meta", Class: Durable}
)

// The tables of the file. Each slice defines its own through Define.
var (
	Catalogue     = TableSpec{Namespace: NSInputs, Name: "catalogue", Prefix: 0x01}
	CatalogueMeta = TableSpec{Namespace: NSInputs, Name: "catalogue_meta", Prefix: 0x02}
	Library       = TableSpec{Namespace: NSInputs, Name: "library", Prefix: 0x03}
	LibraryMeta   = TableSpec{Namespace: NSInputs, Name: "library_meta", Prefix: 0x04}
	Mapping       = TableSpec{Namespace: NSInputs, Name: "mapping", Prefix: 0x05}
	MappingMeta   = TableSpec{Namespace: NSInputs, Name: "mapping_meta", Prefix: 0x06}
	AniListMemo   = TableSpec{Namespace: NSInputs, Name: "anilist_memo", Prefix: 0x07, Silent: true}
	SeadexTags    = TableSpec{Namespace: NSInputs, Name: "seadex_tags", Prefix: 0x09}

	Copies   = TableSpec{Namespace: NSView, Name: "copies", Prefix: 0x10}
	ViewMeta = TableSpec{Namespace: NSView, Name: "view_meta", Prefix: 0x11}

	Conditions   = TableSpec{Namespace: NSHealth, Name: "conditions", Prefix: 0x18}
	Observations = TableSpec{Namespace: NSHealth, Name: "observations", Prefix: 0x19, Silent: true}
	Problems     = TableSpec{Namespace: NSHealth, Name: "problems", Prefix: 0x1A}

	Runs       = TableSpec{Namespace: NSRuns, Name: "runs", Prefix: 0x20}
	RunsLatest = TableSpec{Namespace: NSRuns, Name: "runs_latest", Prefix: 0x21}

	FeedItems       = TableSpec{Namespace: NSFeed, Name: "items", Prefix: 0x28}
	FeedOwners      = TableSpec{Namespace: NSFeed, Name: "owners", Prefix: 0x29}
	FeedTitles      = TableSpec{Namespace: NSFeed, Name: "titles", Prefix: 0x2A}
	FeedHarvest     = TableSpec{Namespace: NSFeed, Name: "harvest", Prefix: 0x2B, Silent: true}
	FeedGenerations = TableSpec{Namespace: NSFeed, Name: "generations", Prefix: 0x2C}
	FeedOffers      = TableSpec{Namespace: NSFeed, Name: "offers", Prefix: 0x2D}

	GrabBatches  = TableSpec{Namespace: NSArr, Name: "grab_batches", Prefix: 0x32}
	ArrWatch     = TableSpec{Namespace: NSArr, Name: "watch", Prefix: 0x33, Silent: true}
	GrabProgress = TableSpec{Namespace: NSArr, Name: "grab_progress", Prefix: 0x34}
	GrabOpen     = TableSpec{Namespace: NSArr, Name: "grab_open", Prefix: 0x35, Silent: true}

	Requests    = TableSpec{Namespace: NSTelemetry, Name: "requests", Prefix: 0x38, Silent: true}
	CallBuckets = TableSpec{Namespace: NSTelemetry, Name: "call_buckets", Prefix: 0x39}

	LedgerFeed   = TableSpec{Namespace: NSLedger, Name: "feed", Prefix: 0x40}
	LedgerAlerts = TableSpec{Namespace: NSLedger, Name: "alerts", Prefix: 0x41}

	Settings   = TableSpec{Namespace: NSUser, Name: "settings", Prefix: 0x48}
	Overrides  = TableSpec{Namespace: NSUser, Name: "overrides", Prefix: 0x49}
	Dismissals = TableSpec{Namespace: NSUser, Name: "dismissals", Prefix: 0x4A}
	Seen       = TableSpec{Namespace: NSUser, Name: "seen", Prefix: 0x4B}
	FeedKeys   = TableSpec{Namespace: NSUser, Name: "feed_keys", Prefix: 0x4C}

	UpstreamDisables = TableSpec{Namespace: NSUpstream, Name: "disables", Prefix: 0x52, Silent: true}

	GrabsLog     = TableSpec{Namespace: NSGrabs, Name: "log", Prefix: 0x58}
	GrabsCursors = TableSpec{Namespace: NSGrabs, Name: "cursors", Prefix: 0x59, Silent: true}

	AccountUsers           = TableSpec{Namespace: NSAccounts, Name: "users", Prefix: 0x60, Silent: true}
	AccountSessions        = TableSpec{Namespace: NSAccounts, Name: "sessions", Prefix: 0x61, Silent: true}
	AccountPasskeys        = TableSpec{Namespace: NSAccounts, Name: "passkeys", Prefix: 0x62, Silent: true}
	AccountKeys            = TableSpec{Namespace: NSAccounts, Name: "keys", Prefix: 0x63, Silent: true}
	AccountKeyAttributions = TableSpec{Namespace: NSAccounts, Name: "key_attributions", Prefix: 0x64, Silent: true}
	AccountTokens          = TableSpec{Namespace: NSAccounts, Name: "tokens", Prefix: 0x65, Silent: true}
	AccountAuthFailures    = TableSpec{Namespace: NSAccounts, Name: "auth_failures", Prefix: 0x66, Silent: true}
	AccountSecrets         = TableSpec{Namespace: NSAccounts, Name: "secrets", Prefix: 0x67, Silent: true}

	AccountTOTP          = TableSpec{Namespace: NSAccountMethods, Name: "totp", Prefix: 0x6C, Silent: true}
	AccountRecoveryCodes = TableSpec{Namespace: NSAccountMethods, Name: "recovery_codes", Prefix: 0x6D, Silent: true}
	AccountTempPasswords = TableSpec{Namespace: NSAccountMethods, Name: "temporary_passwords", Prefix: 0x6E, Silent: true}
	AccountSSOMode       = TableSpec{Namespace: NSAccountMethods, Name: "sso_mode", Prefix: 0x6F, Silent: true}

	SecurityLog        = TableSpec{Namespace: NSSecurity, Name: "log", Prefix: 0x68}
	SecurityLogClasses = TableSpec{Namespace: NSSecurity, Name: "log_classes", Prefix: 0x69}

	MetaStore = TableSpec{Namespace: NSMeta, Name: "store", Prefix: 0x70}
	MetaProbe = TableSpec{Namespace: NSMeta, Name: "probe", Prefix: 0x71, Silent: true, Dropped: true}
	MetaSeq   = TableSpec{Namespace: NSMeta, Name: "seq", Prefix: 0x72, Silent: true}
)

// Tables lists every table of the file.
func Tables() []TableSpec {
	return []TableSpec{
		Catalogue, CatalogueMeta, Library, LibraryMeta, Mapping, MappingMeta, AniListMemo, SeadexTags,
		Copies, ViewMeta,
		Conditions, Observations, Problems,
		Runs, RunsLatest,
		FeedItems, FeedOwners, FeedTitles, FeedHarvest, FeedGenerations, FeedOffers,
		GrabBatches, ArrWatch, GrabProgress, GrabOpen,
		Requests, CallBuckets,
		LedgerFeed, LedgerAlerts,
		Settings, Overrides, Dismissals, Seen, FeedKeys,
		UpstreamDisables,
		GrabsLog, GrabsCursors,
		AccountUsers, AccountSessions, AccountPasskeys, AccountKeys, AccountKeyAttributions,
		AccountTokens, AccountAuthFailures, AccountSecrets,
		AccountTOTP, AccountRecoveryCodes, AccountTempPasswords, AccountSSOMode,
		SecurityLog, SecurityLogClasses,
		MetaStore, MetaProbe, MetaSeq,
	}
}

// Retired names and prefixes are never reused: a file may still hold them.
// Open resets a stored namespace on retiredNamespaces like a derived one.
var (
	retiredNamespaces = []string{"journal"}
	retiredPrefixes   = []byte{0x08, 0x30, 0x31, 0x50, 0x51}
)
