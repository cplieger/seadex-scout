package obs

import (
	"context"

	"github.com/cplieger/go/measure/v3"
)

// Gather reads every family as the page serves it.
func (m *Metrics) Gather(ctx context.Context) ([]measure.Family, error) { return m.reg.Gather(ctx) }
