package classify

import (
	"maps"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestFileSizes: a file with no size, and a torrent with no files, stand as 0.
func TestFileSizes(t *testing.T) {
	full := seadex.Torrent{Files: []seadex.File{{Length: 10}, {Length: 20}}}
	for name, tc := range map[string]struct {
		torrents []seadex.Torrent
		want     map[int64]bool
	}{
		"every size known":        {torrents: []seadex.Torrent{full}, want: map[int64]bool{10: true, 20: true}},
		"a file with none":        {torrents: []seadex.Torrent{full, {Files: []seadex.File{{Name: "Show - 03.mkv"}}}}, want: map[int64]bool{0: true, 10: true, 20: true}},
		"a torrent with no files": {torrents: []seadex.Torrent{full, {}}, want: map[int64]bool{0: true, 10: true, 20: true}},
	} {
		if got := FileSizes(tc.torrents); !maps.Equal(got, tc.want) {
			t.Errorf("%s: FileSizes = %v, want %v", name, got, tc.want)
		}
	}
}
