package anilist

// Stats is a snapshot of client activity for cycle observability logs. Calls counts
// outbound HTTP attempts (retries included), so it exceeds the number of logical
// fetches during a 429 episode; RateLimitWaits counts 429s plus proactive backoffs.
type Stats struct {
	Calls          int64
	RateLimitWaits int64
}

// Stats returns a snapshot of the cumulative HTTP-attempt and rate-limit-wait
// counts.
func (c *Client) Stats() Stats {
	return Stats{Calls: c.calls.Load(), RateLimitWaits: c.rlWaits.Load()}
}
