package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// Restore is when a backup took the place of the file and when that backup was
// made, both zero for a store no backup was restored into. A return to an earlier state has
// At alone, and only with FeedKeysOff.
type Restore struct {
	At, BackupAt time.Time
	// FeedKeysOff is that its feed keys came back revoked: FeedKeysOffSays.
	FeedKeysOff bool
}

// FeedKeysOffSays is what a person has to know of a restore with Restore.FeedKeysOff.
const FeedKeysOffSays = "The feed keys of this backup are off, because nobody can tell which of them were revoked since. Make a new one in Settings, Indexer, and put it into Sonarr and Radarr."

// restored is the app part's hook of a restore: it leaves the restore to be told
// at the next start, and takes over from the file of today what a backup leaves out.
func restored(ctx context.Context, today, tx *sqlitestore.Tx) error {
	if _, err := tx.ExecContext(ctx, emptied); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "update meta set restore_told = 0"); err != nil {
		return err
	}
	return wentBack(ctx, today, tx)
}

// wentBack is the app part's hook of a return to an earlier state, and the end of a restore's.
func wentBack(ctx context.Context, today, tx *sqlitestore.Tx) error {
	if err := forgetEnds(ctx, tx); err != nil {
		return err
	}
	return keepFeedKeys(ctx, today, tx)
}

// keepFeedKeys puts today's feed keys in the place of those of then: one made since still
// reads the feed, one revoked since stays revoked, and one planted in a backup opens nothing.
// Where today has none, or nobody can read it, nobody can tell which were revoked since, and a
// feed key opens links that carry the key of Prowlarr. So all of then come back revoked.
func keepFeedKeys(ctx context.Context, today, tx *sqlitestore.Tx) error {
	some := false
	if today != nil {
		var err error
		if _, some, err = sqlitestore.One(ctx, today, func(*sql.Rows) (struct{}, error) { return struct{}{}, nil }, "select 1 from feed_keys"); err != nil {
			return err
		}
	}
	if !some {
		return revokeFeedKeys(ctx, tx)
	}
	for _, statement := range []string{"delete from feed_keys", "update meta set feed_keys_off_at = 0"} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return copyRows(ctx, today, tx, 7, "select id, name, prefix, suffix, hash, created_at, revoked_at from feed_keys",
		"insert into feed_keys (id, name, prefix, suffix, hash, created_at, revoked_at) values (?, ?, ?, ?, ?, ?, ?)")
}

func revokeFeedKeys(ctx context.Context, tx *sqlitestore.Tx) error {
	now := MillisOf(time.Now())
	res, err := tx.ExecContext(ctx, "update feed_keys set revoked_at = ? where revoked_at = 0", now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = tx.ExecContext(ctx, "update meta set feed_keys_off_at = 0")
		return err
	}
	_, err = tx.ExecContext(ctx, "update meta set feed_keys_off_at = ?, restore_told = 0", now)
	return err
}

// copyRows runs insert in tx with each row of query in today, of n columns.
func copyRows(ctx context.Context, today, tx *sqlitestore.Tx, n int, query, insert string) error {
	rows, err := sqlitestore.All(ctx, today, func(rows *sql.Rows) ([]any, error) {
		values, dest := make([]any, n), make([]any, n)
		for i := range values {
			dest[i] = &values[i]
		}
		err := rows.Scan(dest...)
		return values, err
	}, query)
	if err != nil {
		return err
	}
	for _, values := range rows {
		if _, err := tx.ExecContext(ctx, insert, values...); err != nil {
			return err
		}
	}
	return nil
}

// NoticeKept is how long after a restore its record stands as a health
// notice.
const NoticeKept = 7 * 24 * time.Hour

// Restored is the newest restore, as the store was opened with it.
func (st *Store) Restored() Restore { return st.restored }

// opStart is the start transaction's op.
var opStart = Op{Name: "start.close"}

// Start runs closers in the first write after Open: each closes what the
// last process left open. After a restore one WARN says when the backup was made.
func (st *Store) Start(ctx context.Context, closers ...func(*Tx) error) error {
	return st.Write(ctx, opStart, func(tx *Tx) error {
		n, err := tx.Exec("update meta set restore_told = 1 where restore_told = 0")
		if err != nil {
			return err
		}
		if n > 0 {
			attrs := []any{"backup_at", st.restored.BackupAt}
			if st.restored.FeedKeysOff {
				attrs = append(attrs, "detail", FeedKeysOffSays)
			}
			tx.Log().Warn("store.restore.done", attrs...)
		}
		for _, c := range closers {
			if err := c(tx); err != nil {
				return err
			}
		}
		return countEnd(tx)
	})
}
