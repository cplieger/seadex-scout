package server

import (
	"cmp"
	"context"
	"iter"
	"slices"
	"strings"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// tags counts how often the stored catalogue's releases carry each tag, and
// adds every tag the filters name that none carries.
func (rd *Reads) tags(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.Tags, error) {
	out := wire.Tags{Tags: []wire.Tag{}}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		entries, err := rd.Inputs.Catalogue(r)
		if err != nil {
			return err
		}
		f, err := settings.Valid(rd.Settings.Filters.Get(r.SQL()))
		if err != nil {
			return err
		}
		counts := tagfilter.Census(tagLists(entries))
		used := make(map[string]bool, len(counts))
		for _, c := range counts {
			used[c.Key] = true
			out.Tags = append(out.Tags, wire.Tag{Tag: text(c.Key), Label: text(c.Label), State: wire.TagInUse, Count: wire.Count(c.Torrents)})
		}
		for key := range f.ExcludeTags {
			tag := string(key)
			if !used[tag] {
				out.Tags = append(out.Tags, wire.Tag{Tag: text(tag), Label: text(tag), State: wire.TagNotInSeaDex})
			}
		}
		return nil
	})
	slices.SortFunc(out.Tags, func(a, b wire.Tag) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Tag, b.Tag))
	})
	return out, err
}

// tagLists yields the tags of each release in entries.
func tagLists(entries []seadex.Entry) iter.Seq[[]string] {
	return func(yield func([]string) bool) {
		for i := range entries {
			for j := range entries[i].Torrents {
				if !yield(entries[i].Torrents[j].Tags) {
					return
				}
			}
		}
	}
}

func (rd *Reads) arrTags(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.ArrTags, error) {
	out := wire.ArrTags{Tags: []wire.ArrTag{}}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		conn, err := rd.Settings.Connections(r.SQL())
		if err != nil {
			return err
		}
		byLabel := map[string]int{}
		for _, arr := range arrs {
			if !conn.Enabled(string(arr)) {
				continue
			}
			labels, _, merr := rd.Inputs.LibraryTags(r, string(arr))
			if merr != nil {
				return merr
			}
			addArrTags(&out, byLabel, arr, labels)
		}
		return nil
	})
	slices.SortFunc(out.Tags, func(a, b wire.ArrTag) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), cmp.Compare(a.Label, b.Label))
	})
	return out, err
}

// addArrTags adds arr to each of labels' tags in out, a label read in the
// sanitized, trimmed form the Connections part stores and the walk matches,
// and matched case-insensitively; a label blank in that form is left out.
// byLabel indexes out.Tags by the lower-cased form.
func addArrTags(out *wire.ArrTags, byLabel map[string]int, arr wire.Arr, labels []string) {
	for _, raw := range labels {
		label := strings.TrimSpace(text(raw))
		if label == "" {
			continue
		}
		key := strings.ToLower(label)
		i, ok := byLabel[key]
		if !ok {
			i = len(out.Tags)
			byLabel[key] = i
			out.Tags = append(out.Tags, wire.ArrTag{Label: label})
		}
		if !slices.Contains(out.Tags[i].Arrs, arr) {
			out.Tags[i].Arrs = append(out.Tags[i].Arrs, arr)
		}
	}
}

func (rd *Reads) feedKeys(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.FeedKeys, error) {
	out := wire.FeedKeys{Keys: []wire.FeedKey{}}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		keys, err := rd.FeedKeys.List(r)
		if err != nil {
			return err
		}
		used := rd.Requests.LastUses()
		for i := range keys {
			out.Keys = append(out.Keys, projectFeedKey(&keys[i], used))
		}
		return nil
	})
	return out, err
}
