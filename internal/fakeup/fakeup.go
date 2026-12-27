//go:build functional || seadex_scout_e2e

package fakeup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
)

// ControlPath is every fake's control endpoint. A GET answers the fake's
// state as JSON; a PUT replaces it with the body, which must be one JSON
// value of the state's shape with no unknown member, and answers 204, or 400
// leaving the state as it was.
const ControlPath = "/fakeup/state"

// maxControlBytes bounds a control PUT's body.
const maxControlBytes = 8 << 20

// fake is one upstream's server and the state it answers from.
type fake[S any] struct {
	srv   *httptest.Server
	state S
	mu    sync.Mutex
}

// URL is the fake's origin.
func (f *fake[S]) URL() string { return f.srv.URL }

// Set replaces the fake's state through the decoder a control PUT uses, so
// s is copied and a state the endpoint would refuse is refused here too.
func (f *fake[S]) Set(s S) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return f.put(b)
}

func (f *fake[S]) put(b []byte) error {
	var s S
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return fmt.Errorf("fakeup: state: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("fakeup: state: data after the JSON value")
	}
	f.mu.Lock()
	f.state = s
	f.mu.Unlock()
	return nil
}

// current is the state a request answers from. put replaces the state
// whole and nothing writes into it afterwards, so the slices this shallow
// copy shares are never written while a handler reads them.
func (f *fake[S]) current() S {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

// handler routes ControlPath to the control endpoint and every other
// request to serve, which reads the state without holding the lock, so a
// slow answer never blocks a control call.
func (f *fake[S]) handler(serve func(http.ResponseWriter, *http.Request, *S)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ControlPath {
			f.control(w, r)
			return
		}
		s := f.current()
		serve(w, r, &s)
	})
}

func (f *fake[S]) control(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, "", f.current())
	case http.MethodPut:
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxControlBytes))
		if err == nil {
			err = f.put(body)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// Fakes are the six upstream fakes, each on its own loopback origin.
type Fakes struct {
	SeaDex   *SeaDex
	AniList  *AniList
	Animap   *Animap
	Sonarr   *Sonarr
	Radarr   *Radarr
	Prowlarr *Prowlarr
}

// Start starts every fake with an empty state: no SeaDex entry, no AniList
// media, an empty animap document, no series, no movie and no Torznab
// result. The caller calls Close.
func Start() *Fakes {
	return &Fakes{
		SeaDex:   newSeaDex(),
		AniList:  newAniList(),
		Animap:   newAnimap(),
		Sonarr:   newSonarr(),
		Radarr:   newRadarr(),
		Prowlarr: newProwlarr(),
	}
}

// Close stops every fake, waiting for the requests in flight.
func (f *Fakes) Close() {
	f.SeaDex.srv.Close()
	f.AniList.srv.Close()
	f.Animap.srv.Close()
	f.Sonarr.srv.Close()
	f.Radarr.srv.Close()
	f.Prowlarr.srv.Close()
}

// The JSON members more than one upstream's answer carries.
const (
	keyTitle = "title"
	keyYear  = "year"
)

// writeJSON answers v as JSON, with the arr version header when version is
// set.
func writeJSON(w http.ResponseWriter, version string, v any) {
	w.Header().Set("Content-Type", "application/json")
	if version != "" {
		w.Header().Set(headerAppVersion, version)
	}
	_ = json.NewEncoder(w).Encode(v)
}
