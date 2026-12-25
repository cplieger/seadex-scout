package arrwalk

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/go/slogx/capture"
)

const retryMsg = "library walk failed; retrying"

// pinError is the error the real Sonarr client's Pin returns from url on one
// attempt, so a failure carries the chain production classifies.
func pinError(t *testing.T, url string) error {
	t.Helper()
	c, err := sonarr.New(url, "test-key", sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	defer c.Close()
	if _, err := c.Pin(t.Context()); err != nil {
		return err
	}
	t.Fatalf("Pin(%s) answered, want an error", url)
	return nil
}

// refusedError is Pin's error against a port nothing listens on.
func refusedError(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return pinError(t, "http://"+addr)
}

// pinAnswer is one Pin's answer: err when set, else pass.
type pinAnswer struct {
	pass SonarrPass
	err  error
}

// scriptedSonarr answers the n-th Pin with pins[n], and with its last entry
// once the script ends, and records when each Pin came.
type scriptedSonarr struct {
	pins []pinAnswer
	at   []time.Time
}

func (s *scriptedSonarr) Pin(context.Context) (SonarrPass, error) {
	s.at = append(s.at, time.Now())
	a := s.pins[min(len(s.at), len(s.pins))-1]
	return a.pass, a.err
}

func frierenPass(epErr error) *fakeSonarr {
	f := &fakeSonarr{
		series: []sonarr.Series{{ID: 1, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 424536}}},
		files:  map[int][]sonarr.EpisodeFile{1: {epFile(1, "Erai-raws")}},
	}
	if epErr != nil {
		f.epErr = map[int]error{1: epErr}
	}
	return f
}

// TestWalkReadsEachSideOnce pins that Walk, the one-read form the report and an
// outside scheduler's pass take, never reads a refused side again.
func TestWalkReadsEachSideOnce(t *testing.T) {
	logger, recorder := capture.New()
	son := &scriptedSonarr{pins: []pinAnswer{{err: refusedError(t)}, {pass: frierenPass(nil)}}}

	_, _, err := NewWalker(&Config{Sonarr: son, Logger: logger}).Walk(t.Context())

	if err == nil {
		t.Fatal("Walk error = nil, want the refusal")
	}
	if len(son.at) != 1 {
		t.Errorf("Pins = %d, want 1", len(son.at))
	}
	if n := recorder.CountExact(retryMsg); n != 0 {
		t.Errorf("%q lines = %d, want 0", retryMsg, n)
	}
}
