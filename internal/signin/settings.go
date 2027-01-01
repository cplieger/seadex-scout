package signin

import (
	"context"

	"github.com/cplieger/access"
	libsignin "github.com/cplieger/access/accesswire/signin"
	"github.com/cplieger/access/account"
)

// appName is the app in a passkey's window and in an authenticator app.
const appName = "seadex-scout"

// Settings are the settings of the sign-in, which lie beside the people: the address people
// open the app by, what they need to sign in, and how long they stay signed in.
type Settings struct {
	*libsignin.Set
	// home and named are what Open was given, before it reads the settings first.
	home  account.Locality
	named func(libsignin.Address)
}

// SectionNames are the names of the sections of Settings.
func SectionNames() []string { return []string{"address", "factors", "stay"} }

// NewSettings are the settings of a file that Open opens.
func NewSettings() *Settings {
	s := &Settings{}
	set, err := libsignin.New(libsignin.Config{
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
