package settings_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/settings"
)

func TestSecondFactorSwitch(t *testing.T) {
	t.Run("a second factor is required before the first save", func(t *testing.T) {
		if s := read(t, openSettings(t), (*settings.Tables).Security); s.SecondFactorOff {
			t.Error("the default Security part has the second factor off")
		}
	})
	t.Run("a part that does not name the switch requires a second factor", func(t *testing.T) {
		p, err := settings.DecodePart(settings.PartSecurity, []byte(`{"public_url":"https://seadex.example.com"}`))
		if err != nil {
			t.Fatal(err)
		}
		if p.(*settings.Security).SecondFactorOff {
			t.Error("a part without second_factor_off decoded with the second factor off")
		}
	})
	t.Run("a save turning it off reads back off and names the field", func(t *testing.T) {
		f := openSettings(t)
		off := settings.DefaultOf[settings.Security]()
		off.SecondFactorOff = true
		f.mustApply(t, &off, 0, t0)
		got := read(t, f, (*settings.Tables).Security)
		if !got.SecondFactorOff {
			t.Error("the saved switch reads back on")
		}
		on := settings.DefaultOf[settings.Security]()
		if c := settings.Changed(&on, &got); !slices.Equal(c, []string{"second_factor_off"}) {
			t.Errorf("Changed = %v, want [second_factor_off]", c)
		}
	})
}
