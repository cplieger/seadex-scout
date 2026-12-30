package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// downloadWriteTimeout is a backup download's write deadline: the copy is
// the whole store, which the UI tree's 30 seconds may not carry.
const downloadWriteTimeout = 10 * time.Minute

// dataRoutes are Settings → Data's store verify and backup download, which
// run one at a time: a verify is refused while the slot is taken, a download
// waits for it.
type dataRoutes struct {
	rd  *Reads
	log *slog.Logger
	one chan struct{}
}

func newDataRoutes(rd *Reads, log *slog.Logger) *dataRoutes {
	return &dataRoutes{rd: rd, log: log, one: make(chan struct{}, 1)}
}

// acquire waits for the running verify or backup, or for ctx.
func (dr *dataRoutes) acquire(ctx context.Context) (release func(), err error) {
	select {
	case dr.one <- struct{}{}:
		return dr.release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (dr *dataRoutes) release() { <-dr.one }

func (dr *dataRoutes) verify(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.StoreVerify, error) {
	select {
	case dr.one <- struct{}{}:
		defer dr.release()
	default:
		return wire.StoreVerify{}, &httpwire.Error{Code: wire.CodeJobRunning, Message: "a store verify or backup download is running"}
	}
	faults, err := dr.rd.Store.Check(ctx)
	return wire.StoreVerify{Faults: append([]string{}, faults...)}, err
}

// backup streams a backup of the store made now as an attachment.
func (dr *dataRoutes) backup(w http.ResponseWriter, r *http.Request, _ httpwire.NoParts) error {
	release, err := dr.acquire(r.Context())
	if err != nil {
		return err
	}
	defer release()
	f, err := dr.rd.Store.Snapshot(r.Context())
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(downloadWriteTimeout))
	h, name := w.Header(), filepath.Base(f.Name())
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	p, _ := accesswire.Principal(r.Context())
	dr.log.InfoContext(r.Context(), "store backup download", "by", actorOf(r.Context()), "session_id", p.SessionID, "file", name)
	if _, err := io.Copy(w, f); err != nil {
		dr.log.WarnContext(r.Context(), "store backup download ended early", "by", actorOf(r.Context()), "session_id", p.SessionID, "err", err)
	}
	return nil
}
