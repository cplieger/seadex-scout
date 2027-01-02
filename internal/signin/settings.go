package signin

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	libsignin "github.com/cplieger/access/accesswire/signin"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/reachapi"
	"github.com/cplieger/go/storewire/settingsapi"
)

// appName is the app in a passkey's window and in an authenticator app.
const appName = "seadex-scout"

// Settings are the settings of the sign-in, which lie beside the people: the address people
// open the app by, what they need to sign in, and how long they stay signed in.
type Settings struct {
	*libsignin.Set
	// Reach is the section of the proxies, the certificate from outside and the names for
	// monitoring, which opens the ports by what is saved.
	Reach *reachapi.Section
	db    atomic.Pointer[sqlitestore.DB]
	// home and named are what Open was given, before it reads the settings first.
	home  account.Locality
	named func(libsignin.Address)
}

// SectionNames are the names of the sections of Settings.
func SectionNames() []string { return []string{"address", "factors", "reach", "stay"} }

// NewSettings are the settings of a file that Open opens.
func NewSettings() *Settings {
	s := &Settings{}
	reach, err := reachapi.New(&reachapi.Config{
		File: s.file, Names: s.names,
		Save: httpwire.Access{
			Class: httpwire.Session, Schemes: []string{accesswire.SchemeSession}, Scope: access.RightOwner,
			PersonOnly: true, RecentAuth: httpwire.RecentFullSignIn,
		},
	})
	if err != nil {
		panic(err) // it refuses a Config that does not change
	}
	s.Reach = reach
	set, err := libsignin.New(libsignin.Config{
		Sections: []settings.Definition{reach.Definition()}, Rows: []settingsapi.Row{reach.Row()}, Landed: reach.Apply,
		App: appName, Title: appName, ReadRight: access.RightSettings,
		Rules: account.Rules{
			SetupTokenRequired: func(ctx context.Context, c account.Client) bool { return s.home.TokenRequired(ctx, c) },
			KeyPrefix:          keyPrefix,
			ForbiddenWords:     []string{"seadex"},
		},
		Named: func(a libsignin.Address) {
			if s.named != nil {
				s.named(a)
			}
		},
	})
	if err != nil {
		panic(err) // it refuses a Config that does not change
	}
	s.Set = set
	return s
}

var errNotOpen = errors.New("signin: the accounts are not open")

func (s *Settings) file() (*sqlitestore.DB, error) {
	if db := s.db.Load(); db != nil {
		return db, nil
	}
	return nil, errNotOpen
}

// names are the address and the other names of the app, for the ports.
func (s *Settings) names(ctx context.Context) (public, others []string, err error) {
	db, err := s.file()
	if err != nil {
		return nil, nil, err
	}
	err = db.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		var at libsignin.Address
		if at, err = s.Address(ctx, tx); err != nil {
			return err
		}
		if at.Address != "" {
			public = []string{string(at.Address)}
		}
		for _, name := range at.Aliases {
			others = append(others, string(name))
		}
		return nil
	})
	return public, others, err
}
