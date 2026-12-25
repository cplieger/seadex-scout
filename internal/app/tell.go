package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/cplieger/access/door"
	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/parts/messages"
	"github.com/cplieger/seadex-scout/internal/audit"
)

// What the app tells people by itself.
const (
	tellBetter  = "better_release"
	tellOther   = "other_release"
	tellRefused = "server_refuses"
)

// newLinesAt is where the page shows what is new.
const newLinesAt = "/library?new=yes"

// contact is whom the services that carry a browser's messages may ask.
const contact = "https://github.com/cplieger/seadex-scout"

func (a *App) openMessages(ctx context.Context, changes *api.Changes, sealer *sealed.Sealer) (calls []api.Call, err error) {
	a.told, calls, err = messages.New(ctx, said, messages.Config{
		DB: a.db, Changes: changes, Log: a.log, Holders: a.door.Holders, PersonOf: door.PersonOf, SessionOf: door.SessionOf,
		App: appName, Site: a.conf.URL, Contact: contact, Sealer: sealer,
		Kinds: []messages.Kind{
			{Name: tellBetter, About: "SeaDex recommends something better than what is in the library.", Level: messages.Important, Needs: libraryRead},
			{Name: tellOther, About: "SeaDex recommends other releases for titles without a file, or where one of its alternatives is there.", Level: messages.Ordinary, Needs: libraryRead, Off: true},
			{Name: tellRefused, About: "Sonarr or Radarr refuses the API key.", Level: messages.Urgent, Needs: "connections.edit"},
		},
	})
	return calls, err
}

// tell raises what a check found, in its own save. last are the readings of
// the check before.
func (a *App) tell(tx *bolttable.Tx, w *world, rows map[string]Title, last map[string]Reading, servers []LibraryServer) error {
	if err := a.tellNew(tx, w.newLines, rows); err != nil {
		return err
	}
	for i := range servers {
		s := &servers[i]
		var err error
		switch {
		case w.readings[s.ID].Missed != missedKey:
			err = a.told.Settle(tx, tellRefused, s.ID)
		case last[s.ID].Missed != missedKey: // it begins now
			err = a.told.Raise(tx, messages.Message{Kind: tellRefused, Subject: s.ID, To: "/settings/connections", Values: map[string]any{"server": string(s.Kind)}})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// tellNew tells of fresh lines, together with those nobody has seen yet: the
// message takes the place of the one before.
func (a *App) tellNew(tx *bolttable.Tx, fresh []Title, rows map[string]Title) error {
	if len(fresh) == 0 {
		return nil
	}
	var better, other []Title
	if err := each(tx.Read(), newPicks, func(id string, _ *newPick) {
		if t, there := rows[id]; there && t.better() {
			better = append(better, t)
		} else if there {
			other = append(other, t)
		}
	}); err != nil {
		return err
	}
	if slices.ContainsFunc(fresh, func(t Title) bool { return t.better() }) {
		if err := a.tellLines(tx, tellBetter, better); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(fresh, func(t Title) bool { return !t.better() }) {
		return a.tellLines(tx, tellOther, other)
	}
	return nil
}

// untell takes the messages about new lines back when none is left.
func (a *App) untell(tx *bolttable.Tx) error {
	left := 0
	if err := each(tx.Read(), newPicks, func(string, *newPick) { left++ }); err != nil || left > 0 {
		return err
	}
	return cmp.Or(a.told.Settle(tx, tellBetter, ""), a.told.Settle(tx, tellOther, ""))
}

// tellLines says in one message how many lines are new and names the first.
func (a *App) tellLines(tx *bolttable.Tx, kind string, lines []Title) error {
	slices.SortFunc(lines, func(a, b Title) int { return strings.Compare(a.sortKey(), b.sortKey()) })
	names := []string{}
	for i := range lines {
		if n := lines[i].Name; len(names) < 3 && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return a.told.Raise(tx, messages.Message{Kind: kind, To: newLinesAt, Values: map[string]any{"count": len(lines), "names": strings.Join(names, ", ")}})
}

// better reports whether every release SeaDex lists is better than what is
// there. An alternative of its list is good enough.
func (t *Title) better() bool {
	return t.Verdict == Verdict(audit.VerdictUnlisted) || t.Verdict == Verdict(audit.VerdictOlderRevision)
}

var errStarting = errors.New("the app is still starting")

// ended and signedOut take the messages from browsers that were signed out.
func (a *App) ended(sessions []int64) error {
	if a.told == nil {
		return errStarting
	}
	return a.told.Ended(sessions)
}

func (a *App) signedOut(person, except int64) error {
	if a.told == nil {
		return errStarting
	}
	return a.told.SignedOut(person, except)
}
