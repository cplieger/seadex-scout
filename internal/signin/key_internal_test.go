package signin

import (
	"bytes"
	"testing"

	"github.com/cplieger/go/core/sealed"
)

// TestKeysOfTheKeyFile: one key file gives the same keys at each start, another one others, and
// none leaves the authenticator apps away.
func TestKeysOfTheKeyFile(t *testing.T) {
	file := sealed.NewEphemeral()
	codes, failures, err := keysOf(file)
	if err != nil || codes.Sealer == nil || codes.Away || len(failures) != 32 {
		t.Fatalf("keysOf = %+v, %d bytes, %v", codes, len(failures), err)
	}
	kept, err := codes.Sealer.SealAtRest("made-up", []byte("made-up"))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		file *sealed.Sealer
		same bool
	}{"the same file": {file, true}, "another file": {sealed.NewEphemeral(), false}} {
		now, then, err := keysOf(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := now.Sealer.OpenAtRest("made-up", kept); (err == nil) != tc.same || bytes.Equal(then, failures) != tc.same {
			t.Errorf("%s: opens what was sealed: %v, the same key for failures: %t; want both %t", name, err, bytes.Equal(then, failures), tc.same)
		}
	}
	if none, failures, err := keysOf(&sealed.Sealer{}); err != nil || !none.Away || none.Sealer != nil || len(failures) != 32 {
		t.Errorf("without a key file keysOf = %+v, %d bytes, %v; want the authenticator apps away", none, len(failures), err)
	}
}
