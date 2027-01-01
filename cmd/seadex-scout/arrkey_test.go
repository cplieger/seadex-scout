package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/cplieger/go/core/masked/maskedtest"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// keyHolder holds an arr key on both routes a printer treats differently:
// fmt walks an unexported field raw, and JSON encodes an exported one.
type keyHolder struct {
	key any
	Key any
}

// TestArrKeyPrintsNoKey pins that the key the arr clients are built with
// renders no key through fmt, slog or JSON, alone or held in a struct.
func TestArrKeyPrintsNoKey(t *testing.T) {
	t.Parallel()
	arr := settings.ArrConnection{Enabled: true, URL: "http://sonarr.example:8989"}
	key, ok := arrKey("sonarr", &arr, sentinelKeys.outbound()[settings.SecretSonarrAPIKey])
	if !ok {
		t.Fatal("arrKey refused an enabled arr with a URL and a key")
	}
	h := keyHolder{key: key, Key: key}
	js, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var text, jsonLog bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("probe", "key", key, "holder", h)
	slog.New(slog.NewJSONHandler(&jsonLog, nil)).Info("probe", "key", key, "holder", h)
	for name, got := range map[string]string{
		"the key through %v":     fmt.Sprintf("%v", key),
		"the holder through %v":  fmt.Sprintf("%v", h),
		"the holder through %+v": fmt.Sprintf("%+v", h),
		"the holder through %#v": fmt.Sprintf("%#v", h),
		"the holder's JSON":      string(js),
		"slog's text handler":    text.String(),
		"slog's JSON handler":    jsonLog.String(),
	} {
		if maskedtest.Leak(got, sentinelKeys.sonarrKey) {
			t.Errorf("%s rendered %q, which holds the key", name, got)
		}
	}
}
