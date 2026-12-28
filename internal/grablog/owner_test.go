package grablog_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/grablog"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, grablog.Owner) }
