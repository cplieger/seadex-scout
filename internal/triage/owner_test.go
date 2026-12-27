package triage_test

import (
	"testing"

	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/triage"
)

func TestOwner(t *testing.T) { httpwiretest.Sentinels(t, triage.Owner) }
