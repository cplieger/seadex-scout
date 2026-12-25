package indexer

import (
	"context"
	"net/url"
)

// search is one query with its retries and the check of the download links,
// the two halves the feed and the questions use apart.
func (u *upstream) search(ctx context.Context, params url.Values) ([]item, error) {
	items, feedURL, err := u.fetch(ctx, params)
	if err != nil {
		return nil, err
	}
	return u.filterDownloadURLs(items, feedURL), nil
}

func (u *upstream) filterDownloadURLs(items []item, feedURL *url.URL) []item {
	return u.filterPages(feedURL, items)[0]
}
