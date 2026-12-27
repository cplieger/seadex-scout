package inputs

import "github.com/cplieger/seadex-scout/internal/seadex"

// Gone answers whether SeaDex still lists a release, decided against one full
// check's completed fetch. Only GoneFrom
// builds one; the zero value reports nothing gone, so a publish that holds no
// completed full fetch prunes nothing.
type Gone struct {
	listed map[string]struct{}
}

// GoneFrom builds the Gone of a full check whose SeaDex fetch completed, over
// that fetch's entries. identities names each torrent's release identities in
// the form the ledgers key on. A quick check, an entry re-check or a failed
// or partial fetch must not call it.
func GoneFrom(entries []seadex.Entry, identities func(*seadex.Torrent) []string) Gone {
	listed := map[string]struct{}{}
	for i := range entries {
		for j := range entries[i].Torrents {
			for _, id := range identities(&entries[i].Torrents[j]) {
				listed[id] = struct{}{}
			}
		}
	}
	return Gone{listed: listed}
}

// Has reports whether the fetch Gone was built from lists identity in no
// entry.
func (g Gone) Has(identity string) bool {
	if g.listed == nil {
		return false
	}
	_, ok := g.listed[identity]
	return !ok
}
