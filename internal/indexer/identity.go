package indexer

// identities groups the identity signals one pass or one projection holds,
// tracker keys and info hashes, into release identities: a key and a hash
// are one release wherever one listing carries both, and the join is
// transitive. It is the one rule of which listings are one release: the
// pass's holders (passEvidence.identity) and the search projection
// (projectCuration) both read it, so RSS, the harvest audit, search and the
// catalogue fold the same holders.
type identities struct {
	parent map[string]string
}

func newIdentities() *identities { return &identities{parent: make(map[string]string)} }

// keySignal and hashSignal name a key and a hash apart in one map: the
// prefix keeps a key from ever spelling a hash.
func keySignal(key string) string   { return "k" + key }
func hashSignal(hash string) string { return "h" + hash }

// add joins the signals one listing carries; a signal it holds alone is its
// own identity until another listing joins it.
func (s *identities) add(key, hash string) {
	var root string
	if key != "" {
		root = s.node(keySignal(key))
	}
	if hash == "" {
		return
	}
	if h := s.node(hashSignal(hash)); root != "" && h != root {
		s.parent[h] = root
	}
}

// of is the identity of a listing that carries key, hash or both: a name
// shared by every signal of its identity, "" for a listing with neither.
func (s *identities) of(key, hash string) string {
	switch {
	case key != "":
		return s.find(keySignal(key))
	case hash != "":
		return s.find(hashSignal(hash))
	}
	return ""
}

// node registers signal x and returns its identity.
func (s *identities) node(x string) string {
	if _, ok := s.parent[x]; !ok {
		s.parent[x] = x
	}
	return s.find(x)
}

// find is x's identity, shortening the path it walked.
func (s *identities) find(x string) string {
	root := x
	for p, ok := s.parent[root]; ok && p != root; p, ok = s.parent[root] {
		root = p
	}
	for x != root {
		next := s.parent[x]
		s.parent[x] = root
		x = next
	}
	return root
}
