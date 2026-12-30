package server

import (
	"cmp"
	"context"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// actorOf is who a write is made by, as the history names them: a person's
// name, or an API key's label with its person's name; "" for nobody.
func actorOf(ctx context.Context) string {
	p, ok := accesswire.Principal(ctx)
	switch {
	case !ok || p.User == nil:
		return ""
	case p.IsAPIKey():
		return logattr.Text(cmp.Or(p.KeyLabel, "API key") + " (" + p.User.Username + ")")
	}
	return logattr.Text(p.User.Username)
}

// visitorOf is the person whose last visit the request reads or moves.
func visitorOf(ctx context.Context) triage.Visitor {
	p, _ := accesswire.Principal(ctx)
	if p.User == nil {
		return triage.Visitor{}
	}
	return triage.Visitor{ID: account.PersonID(p.User.ID), Since: p.User.CreatedAt}
}

// mayPart refuses a settings part to a caller without the right it needs:
// connections for where Sonarr, Radarr and Prowlarr are and their keys, and
// settings for every other part.
func mayPart(ctx context.Context, name settings.PartName) error {
	right := access.RightSettings
	if name == settings.PartConnections || name == settings.PartIndexer {
		right = access.RightConnections
	}
	if p, ok := accesswire.Principal(ctx); ok && p.May(right) {
		return nil
	}
	return &httpwire.Error{Code: wire.CodeAuthRightRequired, Reason: right, Message: `the settings part ` + string(name) + ` needs the right "` + right + `"`}
}
