// Package live is the change feed's browser half: the event stream every tab
// holds, and its frames.
package live

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// The replay ring lets a short drop resume with no refetch.
const (
	replayFrames = 256
	replayTTL    = 5 * time.Minute
)

// topicPeople is what a person's stream has beside every other one's: the
// frames that name security_log, which no key reads.
const (
	topicPeople = "people"
	topicKeys   = "keys"
)

// Live is the event stream's hub.
type Live struct {
	hub   *sse.Hub
	log   *slog.Logger
	epoch string
	mu    sync.Mutex
}

// New builds the feed; a nil log is slog.Default().
func New(log *slog.Logger) (*Live, error) {
	if log == nil {
		log = slog.Default()
	}
	hub, err := sse.New(sse.WithLogger(log), sse.WithReplay(replayFrames), sse.WithReplayTTL(replayTTL))
	if err != nil {
		return nil, err
	}
	return &Live{hub: hub, log: log}, nil
}

// SetEpoch names the open store's epoch, which every frame carries; no frame
// is sent before it.
func (l *Live) SetEpoch(epoch string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch = epoch
}

// OnSaved sends the changed frame of one write; it never blocks.
func (l *Live) OnSaved(c store.Change) {
	if len(c.Topics) == 0 || c.Epoch == "" {
		return
	}
	kinds := make([]wire.ChangeKind, len(c.Topics))
	for i, t := range c.Topics {
		kinds[i] = wire.ChangeKind(t)
	}
	l.publish(wire.Changed{StoreEpoch: c.Epoch, Kinds: kinds, Rev: wire.FromStore[wire.StoreSeq](c.Rev)})
}

// Moved sends the frame of a kind whose facts lie outside the store, so no
// write tells of them: the running check, an upstream's gate, what an arr
// downloads, the store's own health, and what happens to an account.
func (l *Live) Moved(kind wire.ChangeKind) {
	l.mu.Lock()
	epoch := l.epoch
	l.mu.Unlock()
	if epoch != "" {
		l.publish(wire.Changed{StoreEpoch: epoch, Kinds: []wire.ChangeKind{kind}})
	}
}

// publish sends c to every stream, or a frame that names the security log to
// the people alone, and to the keys what else it names.
func (l *Live) publish(c wire.Changed) {
	if !slices.Contains(c.Kinds, wire.KindSecurityLog) {
		l.send("", &c)
		return
	}
	l.send(topicPeople, &c)
	c.Kinds = slices.DeleteFunc(slices.Clone(c.Kinds), func(k wire.ChangeKind) bool { return k == wire.KindSecurityLog })
	if len(c.Kinds) > 0 {
		l.send(topicKeys, &c)
	}
}

func (l *Live) send(topic string, c *wire.Changed) {
	data, err := json.Marshal(c)
	if err == nil {
		err = l.hub.Publish(sse.Event{Topic: topic, Name: wirespec.EventChanged, Data: data})
	}
	if err != nil {
		l.log.Error("live: changed frame not sent", "rev", c.Rev, "err", err)
	}
}

// Serve streams the frames to r until its context ends, which access ends
// with the session, the key or its rights, or until the feed shuts down.
func (l *Live) Serve(w http.ResponseWriter, r *http.Request, person bool) {
	topic := topicKeys
	if person {
		topic = topicPeople
	}
	l.hub.Serve(w, r, sse.Topics(topic))
}

// Shutdown ends every stream and waits for each to return, or for ctx.
func (l *Live) Shutdown(ctx context.Context) error { return l.hub.Shutdown(ctx) }
