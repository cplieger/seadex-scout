package align

// Numbers is the episode numbers of d's pairs, nil when it has none or they are of
// several seasons.
func Numbers(d *Decision) (out []int) {
	for _, p := range d.Pairs {
		if p.Season != d.Season {
			return nil
		}
		out = append(out, p.Episode)
	}
	return out
}
