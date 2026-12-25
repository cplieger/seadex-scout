package app

import (
	"context"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api/serve"
	"github.com/cplieger/go/process/problem"
)

// The problems of a library server are named by why it was not read.
const troubleLibrary = "library_"

// What else can be wrong.
const (
	troubleSeaDex = "seadex_away"
	troubleIDMap  = "id_map_away"
	troubleNames  = "names_missing"
)

const (
	sectionConnections = "connections"
	theProblems        = "open" // the one record of openProblems
)

// troubles are all kinds of problems the app can have.
func troubles() []problem.ProblemKind {
	return []problem.ProblemKind{
		{Code: serve.CallersUnseen, About: serve.CallersUnseenAbout},
		{Code: troubleSeaDex, About: "SeaDex did not answer at the last check. The list and the feed stay as they were; the next check tries again."},
		{Code: troubleIDMap, About: "The ID map could not be loaded from GitHub at the last check. The last one is used; the next check tries again."},
		{Code: troubleNames, About: "AniList did not give all the names the ID map lacks. Those entries are missing in the library list; the next full check asks again."},
		serverTrouble(missedAway, false, "This library server did not answer at the last check. Its last list stays. Is it running, and is its address in the settings right?"),
		serverTrouble(missedKey, true, "This library server refuses its API key. Enter the one under Settings, General there."),
		serverTrouble(missedOld, true, "This version of the library server is too old to be read. Update it."),
		serverTrouble(missedOther, true, "Something answers at this address, but it is not this library server. Correct the address in the settings."),
		serverTrouble(missedShrunk, false, "This library server lists far fewer titles than before. Its last list stays; when it goes on like this, the short one counts."),
		serverTrouble(missedPart, false, "Some series of this library server could not be read. They count with what is known; the next check tries again."),
		serverTrouble(missedTags, true, "The tags in the settings leave no title of this library server. Is one of them mistyped?"),
	}
}

// serverTrouble is a problem with a library server, grave when only a person
// can end it.
func serverTrouble(why string, grave bool, about string) problem.ProblemKind {
	return problem.ProblemKind{Code: troubleLibrary + why, About: about, Grave: grave, Where: sectionConnections}
}

// tellTroubles brings the open problems in line with what the last checks
// noted about each source.
func (a *App) tellTroubles(known map[string]Reading, servers []LibraryServer) {
	open := map[string]map[string]map[string]string{} // by code and id, what there is to say
	add := func(code, id string, values map[string]string) {
		if open[code] == nil {
			open[code] = map[string]map[string]string{}
		}
		open[code][id] = values
	}
	for i := range servers {
		if s := &servers[i]; known[s.ID].Missed != "" {
			add(troubleLibrary+known[s.ID].Missed, s.ID, map[string]string{"server": string(s.Kind)})
		}
	}
	for source, code := range map[string]string{sourceSeaDex: troubleSeaDex, sourceIDMap: troubleIDMap, sourceAniList: troubleNames} {
		if known[source].Missed != "" {
			add(code, "", nil)
		}
	}
	for _, kind := range troubles() {
		if kind.Code == serve.CallersUnseen {
			continue // the server says that one
		}
		var ids []string
		for id, values := range open[kind.Code] {
			ids = append(ids, id)
			a.open.Set(kind.Code, id, values)
		}
		a.open.Keep(kind.Code, ids...)
	}
}

// troublesNow tells the problems from the store: at the start of the app, and
// after a change of the servers.
func (a *App) troublesNow(ctx context.Context, servers []LibraryServer) error {
	known := map[string]Reading{}
	err := a.db.View(ctx, func(r *bolttable.ReadTx) error {
		return each(r, readings, func(source string, v *Reading) { known[source] = *v })
	})
	if err == nil {
		a.tellTroubles(known, servers)
	}
	return err
}

// lastProblems are the problems as they stood when the app ended, so that an
// old one does not look new after a restart.
func (a *App) lastProblems(ctx context.Context) (last []problem.Problem, err error) {
	err = a.db.View(ctx, func(r *bolttable.ReadTx) error {
		last, _, err = openProblems.Get(r, theProblems)
		return err
	})
	return last, err
}

func (a *App) saveProblems(open []problem.Problem) error {
	return a.db.Update(context.Background(), func(tx *bolttable.Tx) error { return openProblems.Put(tx, theProblems, &open) })
}
