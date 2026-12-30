package store

import "crypto/rand"

// Unsaved is the tag of a thing that was never saved.
const Unsaved = "unsaved"

// Against is what a save names: the tag of the state it was made over, and
// httpwire's mark of the request, which a client's second sending shares.
type Against struct{ Tag, Attempt string }

// Stamp is what a thing keeps of its newest save: its tag, new with every
// save, and what that save named.
type Stamp struct {
	Tag  string
	From Against
}

// Next is the stamp of a save that named a.
func Next(a Against) Stamp { return Stamp{Tag: rand.Text(), From: a} }

// Judge reports whether a save naming a is on the disk already, or else
// whether another save came before it.
func (s *Stamp) Judge(a Against) (here, stale bool) {
	if a.Tag == s.Tag {
		return false, false
	}
	here = a.Attempt != "" && s.From == a
	return here, !here
}
