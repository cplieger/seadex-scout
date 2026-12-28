package accounts

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/bolttable"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

var (
	errLogLimit = errors.New("accounts: log limit below 1")
	errLogPrune = errors.New("accounts: a log prune sets exactly one of a positive Keep and a non-zero Before")
	errLogIP    = errors.New("accounts: a stored log IP does not parse")
)

// logRow is one security-log entry; its key is the entry's Seq, so the row
// holds no Seq.
type logRow struct {
	Class          string         `json:"class"`
	IP             string         `json:"ip,omitempty"`
	ActorLabel     string         `json:"actor_label,omitempty"`
	ActorUserAgent string         `json:"actor_user_agent,omitempty"`
	ActorKeySuffix string         `json:"actor_key_suffix,omitempty"`
	Detail         string         `json:"detail,omitempty"`
	Kind           string         `json:"kind"`
	Method         string         `json:"method,omitempty"`
	Role           string         `json:"role,omitempty"`
	ActorSession   string         `json:"actor_session,omitempty"`
	ActorOutOfBand string         `json:"actor_out_of_band,omitempty"`
	SessionIDs     []item[string] `json:"session_ids,omitempty"`
	At             store.Millis   `json:"at"`
	EventAt        store.Millis   `json:"event_at"`
	ActorUserID    int64          `json:"actor_user_id,omitempty"`
	ActorKeyID     int64          `json:"actor_key_id,omitempty"`
	UserID         int64          `json:"user_id,omitempty"`
	KeyID          int64          `json:"key_id,omitempty"`
	PasskeyID      int64          `json:"passkey_id,omitempty"`
	SSOMode        int            `json:"sso_mode,omitempty"`
	PrevSSOMode    int            `json:"previous_sso_mode,omitempty"`
	Trusted        bool           `json:"trusted,omitempty"`
}

func (r *logRow) Canonicalize() { r.SessionIDs = sortItems(r.SessionIDs) }

func logRowOf(e *account.LogEntry) logRow {
	ev := &e.Event
	return logRow{
		At:             millis(e.At),
		IP:             ipText(e.IP),
		Class:          string(e.Class),
		ActorLabel:     e.ActorLabel,
		ActorUserAgent: e.ActorUserAgent,
		ActorKeySuffix: e.ActorKeySuffix,
		Detail:         e.Detail,
		EventAt:        millis(ev.At),
		Kind:           string(ev.Kind),
		Method:         string(ev.Method),
		Role:           string(ev.Role),
		SessionIDs:     itemsOf(ev.SessionIDs),
		ActorSession:   ev.Actor.SessionID,
		ActorOutOfBand: ev.Actor.OutOfBand,
		ActorUserID:    ev.Actor.UserID,
		ActorKeyID:     ev.Actor.KeyID,
		UserID:         ev.UserID,
		KeyID:          ev.KeyID,
		PasskeyID:      ev.PasskeyID,
		SSOMode:        int(ev.SSOMode),
		PrevSSOMode:    int(ev.PreviousSSOMode),
		Trusted:        ev.Trusted,
	}
}

func (r *logRow) entry(seq uint64) (account.LogEntry, error) {
	ip, err := parseIP(r.IP)
	if err != nil {
		return account.LogEntry{}, fmt.Errorf("%w: table %s.%s, key %d: %w",
			bolttable.ErrCorrupt, store.SecurityLog.Namespace.Name, store.SecurityLog.Name, seq, err)
	}
	return account.LogEntry{
		At:             r.At.Time(),
		IP:             ip,
		Class:          account.LogClass(r.Class),
		ActorLabel:     r.ActorLabel,
		ActorUserAgent: r.ActorUserAgent,
		ActorKeySuffix: r.ActorKeySuffix,
		Detail:         r.Detail,
		Event: account.Event{
			At:         r.EventAt.Time(),
			Kind:       account.EventKind(r.Kind),
			Method:     access.Method(r.Method),
			Role:       access.Role(r.Role),
			SessionIDs: valuesOf(r.SessionIDs),
			Actor: account.EventActor{
				SessionID: r.ActorSession,
				OutOfBand: r.ActorOutOfBand,
				UserID:    r.ActorUserID,
				KeyID:     r.ActorKeyID,
			},
			UserID:          r.UserID,
			KeyID:           r.KeyID,
			PasskeyID:       r.PasskeyID,
			SSOMode:         account.SSOMode(r.SSOMode),
			PreviousSSOMode: account.SSOMode(r.PrevSSOMode),
			Seq:             seq,
			Trusted:         r.Trusted,
		},
	}, nil
}

// ipText is the zero Addr as "", since Addr.String writes "invalid IP" for it.
func ipText(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	return ip.String()
}

func parseIP(s string) (netip.Addr, error) {
	if s == "" {
		return netip.Addr{}, nil
	}
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: %w", errLogIP, err)
	}
	return ip, nil
}

// logClassRow is one class's entry count and its cap evictions, kept in the
// Update that adds or removes the class's entries.
type logClassRow struct {
	Count   int    `json:"count,omitempty"`
	Evicted uint64 `json:"evicted,omitempty"`
}

func (*logClassRow) Canonicalize() {}

func classKey(c account.LogClass) []byte { return []byte(c) }

// logClassIndexKey is the by_class key of an entry: its class, length
// prefixed. A non-unique index visits one key's rows in primary-key order,
// so a class's entries come back lowest Seq first.
func logClassIndexKey(c string) []byte { return lengthPrefixed(nil, c) }

func logAt(seq uint64, proj []byte) (time.Time, error) {
	if len(proj) != 8 {
		return time.Time{}, fmt.Errorf("%w: index %s.%s, key %d: an At of %d bytes, want 8",
			bolttable.ErrCorrupt, store.SecurityLog.Namespace.Name, logByClassName, seq, len(proj))
	}
	return store.Millis(int64(binary.BigEndian.Uint64(proj))).Time(), nil //nolint:gosec // the bits as stored
}

func (v *txView) appendLog(e *account.LogEntry) (uint64, error) {
	seq, _, err := newID(v, v.t.log)
	if err != nil {
		return 0, err
	}
	row := logRowOf(e)
	err = v.t.log.Put(v.w.Tx, seq, &row)
	if err != nil {
		return 0, err
	}
	key := classKey(e.Class)
	cls, _, err := v.t.logClasses.Get(v.r, key)
	if err != nil {
		return 0, err
	}
	cls.Count++
	return seq, v.t.logClasses.Put(v.w.Tx, key, &cls)
}

// AppendLog implements account.LogStore. Seq comes from the log table's
// bucket sequence inside the one writer transaction, so Seq order is commit
// order and a rolled-back run persists no number, so no two committed
// entries share a Seq.
func (v *txView) AppendLog(_ context.Context, e *account.LogEntry) error {
	seq, err := v.appendLog(e)
	if err == nil {
		e.Event.Seq = seq
	}
	return err
}

func (v *txView) ListLog(_ context.Context, r account.LogRange) ([]account.LogEntry, error) {
	if r.Limit < 1 {
		return nil, errLogLimit
	}
	out := []account.LogEntry{}
	if r.AfterSeq == math.MaxUint64 {
		return out, nil
	}
	rg := bolttable.Range{From: binary.BigEndian.AppendUint64(nil, r.AfterSeq+1), Reverse: r.Descending}
	if r.BeforeSeq != 0 {
		rg.To = binary.BigEndian.AppendUint64(nil, r.BeforeSeq)
	}
	err := v.t.log.Scan(v.r, rg, func(seq uint64, row *logRow) (bool, error) {
		e, err := row.entry(seq)
		if err != nil {
			return false, err
		}
		out = append(out, e)
		return len(out) < r.Limit, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func validPrune(p *account.LogPrune) error {
	if p.Limit < 1 {
		return errLogLimit
	}
	if (p.Keep > 0) == !p.Before.IsZero() || p.Keep < 0 {
		return errLogPrune
	}
	return nil
}

// PruneLog implements account.LogStore. It walks the class's by_class
// entries lowest Seq first, so a cap trim reads only what it removes.
func (v *txView) PruneLog(_ context.Context, p account.LogPrune) (int, error) {
	if err := validPrune(&p); err != nil {
		return 0, err
	}
	key := classKey(p.Class)
	cls, found, err := v.t.logClasses.Get(v.r, key)
	if err != nil || !found {
		return 0, err
	}
	want := p.Limit
	if p.Keep > 0 {
		want = min(cls.Count-p.Keep, p.Limit)
		if want <= 0 {
			return 0, nil
		}
	}
	gone, err := v.pruned(&p, want)
	if err != nil {
		return 0, err
	}
	if len(gone) == 0 {
		return 0, nil
	}
	if err := deleteAll(v, v.t.log, gone); err != nil {
		return 0, err
	}
	cls.Count -= len(gone)
	if p.Keep > 0 {
		cls.Evicted += uint64(len(gone))
	}
	return len(gone), v.t.logClasses.Put(v.w.Tx, key, &cls)
}

func (v *txView) pruned(p *account.LogPrune, want int) ([]uint64, error) {
	var gone []uint64
	err := v.t.logByClass.Scan(v.r, bolttable.Exact(logClassIndexKey(string(p.Class))), func(_ []byte, seq uint64, proj []byte) (bool, error) {
		if p.Keep == 0 {
			at, err := logAt(seq, proj)
			if err != nil {
				return false, err
			}
			if !at.Before(p.Before) {
				return true, nil
			}
		}
		gone = append(gone, seq)
		return len(gone) < want, nil
	})
	return gone, err
}

func (v *txView) LogStats(context.Context) ([]account.LogClassStats, error) {
	out := []account.LogClassStats{}
	for _, c := range account.LogClasses() {
		row, found, err := v.t.logClasses.Get(v.r, classKey(c))
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, account.LogClassStats{Class: c, Count: row.Count, Evicted: row.Evicted})
		}
	}
	return out, nil
}

// AppendLog implements account.LogStore; e.Event.Seq is set once the write
// commits.
func (s *Store) AppendLog(ctx context.Context, e *account.LogEntry) error {
	var seq uint64
	err := s.write(ctx, func(v *txView) (err error) {
		seq, err = v.appendLog(e)
		return err
	})
	if err == nil {
		e.Event.Seq = seq
	}
	return err
}

// ListLog implements account.LogStore. It refuses a Limit below 1.
func (s *Store) ListLog(ctx context.Context, r account.LogRange) (entries []account.LogEntry, err error) {
	err = s.read(ctx, func(v *txView) error {
		entries, err = v.ListLog(ctx, r)
		return err
	})
	return entries, err
}

// PruneLog implements account.LogStore. It checks p before joining the
// grouped write, since a refused call inside a batch rolls back and re-runs
// every caller batched with it.
func (s *Store) PruneLog(ctx context.Context, p account.LogPrune) (n int, err error) {
	err = validPrune(&p)
	if err != nil {
		return 0, err
	}
	err = s.write(ctx, func(v *txView) (err error) {
		n, err = v.PruneLog(ctx, p)
		return err
	})
	return n, err
}

// LogStats implements account.LogStore.
func (s *Store) LogStats(ctx context.Context) (stats []account.LogClassStats, err error) {
	err = s.read(ctx, func(v *txView) error {
		stats, err = v.LogStats(ctx)
		return err
	})
	return stats, err
}
