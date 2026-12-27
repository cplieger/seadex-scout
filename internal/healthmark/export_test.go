package healthmark

import "context"

// Verdict is the verdict the owner last set, which the image's probe reads
// through /healthz.
func Verdict(s *Status) bool { return s.st.Healthy() }

// RunOwnerOnly runs the owner without Run's drain at the end, as an owner
// that stopped while the daemon ran.
func RunOwnerOnly(ctx context.Context, s *Status) error { return s.loops.Run(ctx) }
