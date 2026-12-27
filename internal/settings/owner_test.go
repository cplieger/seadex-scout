package settings_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/settings"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, settings.Owner) }
