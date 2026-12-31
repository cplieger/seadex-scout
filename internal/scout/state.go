package scout

import (
	"context"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// State is what one pass hands the next. The library items, the mapping
// cache and the memo are store rows (internal/inputs), and the streaks are
// health rows (internal/healthstate); every other field is held in memory
// for the process's life and starts empty after a restart.
type State struct {
	// StoredCatalogueAt is when StoredCatalogue was fetched.
	StoredCatalogueAt time.Time
	// CoveredAt is until when StoredCatalogue holds each change of SeaDex.
	CoveredAt time.Time
	// Arrs is each arr's walk facts as the health rows hold them; a full
	// check's walk replaces an arr's entry. Load fills it.
	Arrs map[string]healthstate.ArrFacts
	// Judgement is the view half of this save; nil writes no copy. Load
	// never fills it.
	Judgement *Judgement
	// Judge, when set, makes this save's judgement inside its publish, under
	// the policy the publish's transaction holds, read through r, for att,
	// the publish attempt: it sets att.Judgement, and att.Feed when the feed
	// pass must be built again. Load never fills it.
	Judge func(ctx context.Context, r *store.ReadTx, p *Policy, att *State) error
	// Mapped and Unmapped are, by arr, SeaDex's entries that the map leads there and those
	// it does not, which are looked for by their title.
	Mapped, Unmapped map[string]int
	// Titles is what this save changed of the stored libraries.
	Titles inputs.LibraryChange
	// Finish, when set, is the finish of Run, the request this pass runs,
	// which Save writes in the publish. Load never fills either.
	Finish *passes.Finish
	// Catalogue is the SeaDex fetch this pass stores; nil stores none. Load
	// never fills it.
	Catalogue *CatalogueFetch
	// Feed is the feed pass this save publishes; nil publishes none. Load
	// never fills it, and Save clears it once committed.
	Feed *indexer.Publication
	Memo match.Memo
	// Observed is what this pass observed of the components its publish
	// writes; Load never fills it, and Save clears it once committed.
	Observed Observed
	Run      passes.Request
	// SkippedArrs are the arrs whose stored library Save leaves as it is.
	SkippedArrs []string
	// Reread are the arr items an entry re-check read by id. Save sets
	// RereadCopies to the copies naming one, as its transaction holds them,
	// before Judge runs.
	Reread       []arrwalk.ItemRef
	RereadCopies []view.Key
	// Listed are the arrs whose whole list this pass read.
	Listed []string
	// Read are the arr items this pass read whole, from ReadFrom on.
	Read     []arrwalk.ItemRef
	ReadFrom time.Time
	// Gone are the items of Reread the arr answered not found for. After
	// the judgement's writes, Save deletes every copy still naming one,
	// with its dismissal; their library rows go with Library.
	Gone []arrwalk.ItemRef
	// StoredCatalogue is the catalogue as Load read it. Save never writes
	// it, StoredCatalogueAt or CoveredAt.
	StoredCatalogue []seadex.Entry
	Library         library.Snapshot
	Mapping         mapping.Cache
	// Policy is the judgement policy as Load read it, which the fetch half
	// matches and builds the feed under.
	Policy Policy
	// SeadexFailures counts consecutive cycles whose SeaDex fetch failed,
	// whichever pre-compare gate closed the cycle; Load reads it from SeaDex's
	// health row.
	SeadexFailures int
	// AniListDegraded counts consecutive completed cycles whose matching left
	// AniList lookups incomplete; Load reads it from AniList's health row.
	// Owner: recordAniListDegradation.
	AniListDegraded int
	// KeepInputs makes Save write none of the pass's inputs.
	KeepInputs bool
	// Overtaken is set by a Save that found a settings save committed since
	// Load read Policy: it wrote only Run's finish, skipped with
	// passes.ReasonSettingsChanged, and nothing the pass fetched or judged.
	Overtaken bool
}

// Observed is one pass's component facts, observed at At; a nil part writes
// nothing.
type Observed struct {
	At      time.Time
	SeaDex  *healthstate.SeaDexFacts
	AniList *healthstate.AniListFacts
	Mapping *healthstate.MappingFacts
	// Prowlarr is each Prowlarr scope's calls by scope: the publish writes
	// just the scopes its policy's switches turn on.
	Prowlarr map[string]indexer.ScopeFacts
	Arrs     []ArrObserved
}

// ArrObserved is one arr's walk as a full check observed it. Failure is set
// for a failed walk.
type ArrObserved struct {
	Failure *arrwalk.ArrFailure
	Arr     string
	Facts   healthstate.ArrFacts
}

// CatalogueFetch is one SeaDex fetch: a complete catalogue replaces the
// stored one, a change window adds its entries and deletes nothing.
type CatalogueFetch struct {
	FetchedAt time.Time
	Entries   []seadex.Entry
	Window    bool
	// Covers says of a window that with it the stored entries hold each change.
	Covers bool
}
