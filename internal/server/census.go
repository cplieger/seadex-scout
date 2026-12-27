package server

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func (rd *Reads) tags(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.Tags, error) {
	out := wire.Tags{Tags: []wire.Tag{}}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		stored, err := rd.Inputs.Tags(r)
		if err != nil {
			return err
		}
		f, err := rd.Settings.Filters(r)
		if err != nil {
			return err
		}
		have := make(map[string]bool, len(stored))
		for i := range stored {
			t := &stored[i]
			have[t.Tag] = true
			state := wire.TagInUse
			if t.Torrents == 0 {
				state = wire.TagNoLongerUsed
			}
			out.Tags = append(out.Tags, wire.Tag{
				FirstSeen: timePtr(t.FirstSeen), GoneSince: timePtr(t.GoneSince),
				Tag: text(t.Tag), Label: text(t.Label), State: state, Count: wire.Count(t.Torrents),
			})
		}
		for tag := range f.ExcludeTags {
			if !have[tag] {
				out.Tags = append(out.Tags, wire.Tag{Tag: text(tag), Label: text(tag), State: wire.TagNotSeen})
			}
		}
		return nil
	})
	slices.SortFunc(out.Tags, func(a, b wire.Tag) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Tag, b.Tag))
	})
	return out, err
}

func (rd *Reads) arrTags(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.ArrTags, error) {
	out := wire.ArrTags{Tags: []wire.ArrTag{}}
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		conn, err := rd.Settings.Connections(r)
		if err != nil {
			return err
		}
		byLabel := map[string]int{}
		for _, arr := range arrs {
			if !conn.Enabled(string(arr)) {
				continue
			}
			meta, _, merr := rd.Inputs.LibraryMetaOf(r, string(arr))
			if merr != nil {
				return merr
			}
			addArrTags(&out, byLabel, arr, meta.Tags)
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
		ids := make([]uint64, 0, len(keys))
		for i := range keys {
			ids = append(ids, keys[i].ID)
		}
		used, err := rd.Telemetry.LastUses(r, ids)
		for i := range keys {
			out.Keys = append(out.Keys, projectFeedKey(&keys[i], used))
		}
		return err
	})
	return out, err
}
