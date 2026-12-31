package seadexapi

import (
	"os"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/again"
)

func TestMain(m *testing.M) {
	again.Pause = time.Millisecond
	os.Exit(m.Run())
}
