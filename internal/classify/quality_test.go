package classify

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/release"
)

// TestQualityWithTakesOnlyWhatIsMissing: a second name completes the first
// and never overrules it.
func TestQualityWithTakesOnlyWhatIsMissing(t *testing.T) {
	const bd, web = release.SourceBluray, release.SourceWebDL
	for name, tc := range map[string]struct{ q, other, want Quality }{
		"all missing":            {Quality{}, Quality{Resolution: "1080p", Source: bd, Remux: true}, Quality{Resolution: "1080p", Source: bd, Remux: true}},
		"the source missing":     {Quality{Resolution: "1080p"}, Quality{Source: web}, Quality{Resolution: "1080p", Source: web}},
		"the resolution missing": {Quality{Source: bd}, Quality{Resolution: "720p", Source: bd}, Quality{Resolution: "720p", Source: bd}},
		"another resolution":     {Quality{Resolution: "1080p"}, Quality{Resolution: "720p", Source: bd}, Quality{Resolution: "1080p"}},
		"another source":         {Quality{Source: bd}, Quality{Resolution: "720p", Source: web}, Quality{Source: bd}},
		"nothing missing":        {Quality{Resolution: "1080p", Source: bd}, Quality{Remux: true}, Quality{Resolution: "1080p", Source: bd}},
		"two sources":            {Quality{Split: true}, Quality{Source: bd}, Quality{Split: true}},
		"a DVD needs no size":    {Quality{Source: release.SourceDVD}, Quality{Resolution: "480p"}, Quality{Source: release.SourceDVD}},
	} {
		if got := tc.q.With(tc.other); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
	split := TitleQuality([]string{"Show - 01 [BD 1080p]", "Show - 02 [WEB-DL 1080p]"})
	if !split.Split || split.Source != "" || split.Silent() {
		t.Errorf("two sources read as %+v, want split and not silent", split)
	}
}
