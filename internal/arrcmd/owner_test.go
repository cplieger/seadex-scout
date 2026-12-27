package arrcmd_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, arrcmd.Owner) }
