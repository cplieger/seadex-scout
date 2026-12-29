package cycle

import (
	"context"
	"log/slog"

	"github.com/cplieger/go/health/v2"
)

// MarkerPath is the file the image's healthcheck reads. It stays off /dev/shm,
// because the shipped hardened profile mounts a tmpfs at /tmp for it.
const MarkerPath = "/tmp/.healthy"

// NewStatus returns the daemon's health verdict, mirrored to the marker at path.
// Creating one removes the marker, so the verdict starts unhealthy.
func NewStatus(path string) *health.Status {
	return health.NewStatus(health.WithMarker(path),
		health.WithLogger(slog.New(markerFaults{slog.Default().Handler()})))
}

// OutsideDaemon returns the verdict writer of a `poll` process, which shares the
// marker with a running daemon: the Status lives only for the write, since
// creating it earlier would leave the container unhealthy for the whole cycle.
// The cycle lock orders it against the daemon's own writes.
func OutsideDaemon(path string) func(healthy bool) {
	return func(healthy bool) { NewStatus(path).Set(healthy) }
}

// markerFaults raises health's WARN about a failed marker write to ERROR, the
// level the shipped cycle-error alert reads: the fault does not clear by itself.
// That line carries `effect`. A marker that could not be written from the start
// carries `hint` beside it and stays a WARN, since the healthcheck then passes.
type markerFaults struct{ slog.Handler }

func (h markerFaults) Handle(ctx context.Context, r slog.Record) error {
	effect, hint := false, false
	r.Attrs(func(a slog.Attr) bool {
		effect = effect || a.Key == "effect"
		hint = hint || a.Key == "hint"
		return true
	})
	if r.Level == slog.LevelWarn && effect && !hint {
		r.Level = slog.LevelError
	}
	return h.Handler.Handle(ctx, r)
}
