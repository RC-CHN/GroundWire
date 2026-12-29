// Package index is an optional persistent index of already-read public pages.
// It owns only the groundwire schema. pgvector is used for exact cosine
// search so the first version does not assume a particular model dimension.
package index

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/web"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const schema = `
CREATE EXTENSION IF NOT EXISTS vector;
CREATE SCHEMA IF NOT EXISTS groundwire;
CREATE TABLE IF NOT EXISTS groundwire.pages (
 url text PRIMARY KEY, page jsonb NOT NULL, fetched_at timestamptz NOT NULL,
 embedding vector, profile text NOT NULL, terms tsvector NOT NULL
);
ALTER TABLE groundwire.pages ADD COLUMN IF NOT EXISTS feed_until timestamptz;
CREATE TABLE IF NOT EXISTS groundwire.feed_state (
 name text PRIMARY KEY, checkpoint jsonb NOT NULL DEFAULT '{}',
 revision bigint NOT NULL DEFAULT 0,
 next_poll timestamptz NOT NULL DEFAULT '-infinity',
 leased_until timestamptz NOT NULL DEFAULT '-infinity'
);
CREATE INDEX IF NOT EXISTS gw_pages_fetched ON groundwire.pages (fetched_at);
CREATE INDEX IF NOT EXISTS gw_pages_terms ON groundwire.pages USING gin (terms);
`

type Store struct {
	pool      *pgxpool.Pool
	ttl       time.Duration
	profile   string
	retention time.Duration
}

func Open(ctx context.Context, dsn string, ttl time.Duration, endpoint, model, revision string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid database configuration")
	}
	cfg.MaxConns = 5
	cfg.ConnConfig.RuntimeParams["application_name"] = "groundwire"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("database initialization failed")
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Serialize schema initialization across multiple starting replicas.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(715362110)"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		pool.Close()
		return nil, errors.New("database unavailable or schema setup failed, check pgvector and permissions")
	}
	profile := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{"title-intro-v1", endpoint, model, revision}, "\x00"))))
	return &Store{pool: pool, ttl: ttl, profile: profile, retention: 30 * 24 * time.Hour}, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func literal(v []float32) any {
	if len(v) == 0 {
		return nil
	}
	buf := []byte{'['}
	for i, x := range v {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendFloat(buf, float64(x), 'g', -1, 32)
	}
	return string(append(buf, ']'))
}

func (s *Store) Save(ctx context.Context, p web.Page, v []float32) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var until any
	if p.Feed != "" {
		until = p.Fetched.Add(s.retention)
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO groundwire.pages AS old (url,page,fetched_at,embedding,profile,terms,feed_until)
 VALUES ($1,$2,$3,$4::text::vector,$5,to_tsvector('simple', $6::text),$7)
 ON CONFLICT(url) DO UPDATE SET page=jsonb_strip_nulls(jsonb_build_object('feed',old.page->'feed'))||excluded.page,
 feed_until=greatest(old.feed_until,excluded.feed_until),fetched_at=excluded.fetched_at,
 embedding=excluded.embedding,profile=excluded.profile,terms=excluded.terms
 WHERE old.fetched_at < excluded.fetched_at OR
 (old.fetched_at = excluded.fetched_at AND excluded.embedding IS NOT NULL
 AND (old.profile <> excluded.profile OR old.embedding IS NULL))`, p.URL, b, p.Fetched, literal(v), s.profile, p.Title+" "+p.Text, until)
	return err
}

func (s *Store) Load(ctx context.Context, key string) (web.Page, bool, error) {
	var b []byte
	err := s.pool.QueryRow(ctx, "SELECT page FROM groundwire.pages WHERE url=$1 AND fetched_at>$2", key, time.Now().Add(-s.ttl)).Scan(&b)
	var p web.Page
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return p, false, err
	}
	return p, true, nil
}

func (s *Store) Find(ctx context.Context, q string, query []float32, limit int) ([]engine.Hit, error) {
	rows, err := s.pool.Query(ctx, `WITH scored AS (
 SELECT url,page->>'title' AS title,left(page->>'text',620) AS snippet, coalesce(page->>'published','') AS published, coalesce(page->>'feed','') AS feed, fetched_at,
 CASE WHEN $2::text IS NOT NULL AND profile=$3 AND vector_dims(embedding)=$4
 THEN 1 - (embedding <=> $2::text::vector) ELSE 0 END AS sim,
 (terms @@ plainto_tsquery('simple',$1) OR strpos(lower(page->>'text'),lower($1))>0 OR strpos(lower(page->>'title'),lower($1))>0) AS matches
 FROM groundwire.pages WHERE fetched_at>$5 OR feed_until>now())
 SELECT url,title,snippet,published,feed FROM scored WHERE matches OR sim>=0.58
 ORDER BY matches::int+sim DESC,fetched_at DESC,url LIMIT $6`, q, literal(query), s.profile, len(query), time.Now().Add(-s.ttl), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []engine.Hit
	for rows.Next() {
		var h engine.Hit
		if err := rows.Scan(&h.URL, &h.Title, &h.Snippet, &h.Published, &h.Feed); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) Pending(ctx context.Context) ([]web.Page, error) {
	rows, err := s.pool.Query(ctx, `SELECT page FROM groundwire.pages WHERE (fetched_at>$1 OR feed_until>now()) AND (embedding IS NULL OR profile<>$2) ORDER BY url LIMIT 8`, time.Now().Add(-s.ttl), s.profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []web.Page
	for rows.Next() {
		var b []byte
		var p web.Page
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Prune(ctx context.Context) error {
	_, e := s.pool.Exec(ctx, "DELETE FROM groundwire.pages WHERE fetched_at < $1 AND (feed_until IS NULL OR feed_until<=now())", time.Now().Add(-s.ttl))
	return e
}
