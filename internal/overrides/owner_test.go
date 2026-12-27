package overrides_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/overrides"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, overrides.Owner) }
