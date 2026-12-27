package feedkeys_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, feedkeys.Owner) }
