package indexer

import (
	"log/slog"
	"testing"
)

func TestNewSetsSearchReadBudget(t *testing.T) {
	if got := New(&Config{}, slog.New(slog.DiscardHandler), nil).searchReads; got != searchReadBudget {
		t.Errorf("New's search read budget = %+v, want searchReadBudget %+v", got, searchReadBudget)
	}
}
