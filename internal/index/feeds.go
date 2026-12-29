package index

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// SetFeedRetention is a startup-only option. It controls search visibility
// independently from the short URL response cache.
func (s *Store) SetFeedRetention(d time.Duration) { s.retention = d }

func (s *Store) LeaseFeed(ctx context.Context, name string, force bool) ([]byte, int64, error) {
	var data []byte
	var generation int64
	e := s.pool.QueryRow(ctx, `INSERT INTO groundwire.feed_state AS old(name,revision,leased_until)
 VALUES ($1,1,now()+interval '3 minutes')
 ON CONFLICT(name) DO UPDATE SET revision=old.revision+1,leased_until=now()+interval '3 minutes'
 WHERE old.leased_until<=now() AND ($2 OR old.next_poll<=now())
 RETURNING checkpoint,revision`, name, force).Scan(&data, &generation)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	return data, generation, e
}
func (s *Store) FinishFeed(ctx context.Context, name string, revision int64, data []byte, next time.Time) error {
	result, e := s.pool.Exec(ctx, `UPDATE groundwire.feed_state SET checkpoint=$3,next_poll=$4,leased_until='-infinity'
 WHERE name=$1 AND revision=$2 AND leased_until>now()`, name, revision, data, next)
	if e != nil {
		return e
	}
	if result.RowsAffected() != 1 {
		return errors.New("feed lease expired")
	}
	return nil
}
func (s *Store) RenewPage(ctx context.Context, url, title, text string) (bool, error) {
	result, e := s.pool.Exec(ctx, `UPDATE groundwire.pages SET feed_until=$4
 WHERE url=$1 AND page->>'title'=$2 AND page->>'text'=$3 AND page ? 'feed'`, url, title, text, time.Now().Add(s.retention))
	return result.RowsAffected() == 1, e
}
