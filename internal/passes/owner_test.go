package passes_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/passes"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, passes.Owner) }
