package index

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/web"
)

func TestFeedLeaseAndRetention(t *testing.T) {
	dsn := os.Getenv("GW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated GW_TEST_DATABASE_URL required")
	}
	ctx := t.Context()
	s, e := Open(ctx, dsn, time.Hour, "", "", "")
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	name := "test_feed_replay"
	p := web.Page{URL: "https://isolated.example.org/test-feed", Title: "fresh", Text: "terrestrial76", Feed: name, Published: "2026-04-12", Fetched: time.Now().Add(-2 * time.Hour)}
	defer s.pool.Exec(context.Background(), "DELETE FROM groundwire.feed_state WHERE name=$1", name)
	defer s.pool.Exec(context.Background(), "DELETE FROM groundwire.pages WHERE url=$1", p.URL)
	_, rev, e := s.LeaseFeed(ctx, name, false)
	if e != nil || rev < 1 {
		t.Fatal(rev, e)
	}
	_, dup, e := s.LeaseFeed(ctx, name, true)
	if e != nil || dup != 0 {
		t.Fatal(dup, e)
	}
	if s.FinishFeed(ctx, name, rev+1, []byte("{}"), time.Now()) == nil {
		t.Fatal("stale lease accepted")
	}
	if e = s.FinishFeed(ctx, name, rev, []byte(`{"etag":"x"}`), time.Now().Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	_, dup, e = s.LeaseFeed(ctx, name, false)
	if e != nil || dup != 0 {
		t.Fatal(dup, e)
	}
	data, rev, e := s.LeaseFeed(ctx, name, true)
	if e != nil || rev < 2 || len(data) < 8 {
		t.Fatal(rev, e)
	}
	if e = s.Save(ctx, p, nil); e != nil {
		t.Fatal(e)
	}
	if e = s.Prune(ctx); e != nil {
		t.Fatal(e)
	}
	if _, ok, e := s.Load(ctx, p.URL); e != nil || ok {
		t.Fatal("expired cache used", e)
	}
	search := engine.New(nil, nil, nil, nil, s, engine.Options{})
	out, e := search.Search(ctx, engine.SearchRequest{Mode: "fast", Query: p.Text, After: "2026-04-01"})
	if e != nil || len(out.Results) != 1 || out.Results[0].Feed != name || out.Results[0].DateSource == "" {
		t.Fatal(e, out)
	}
	if ok, e := s.RenewPage(ctx, p.URL, p.Title, p.Text); e != nil || !ok {
		t.Fatal(e)
	}
	p.Fetched = time.Now().UTC()
	p.Feed = ""
	if e = s.Save(ctx, p, []float32{0, 1}); e != nil {
		t.Fatal(e)
	}
	cached, ok, e := s.Load(ctx, p.URL)
	if e != nil || !ok || cached.Feed != name {
		t.Fatal(e, cached)
	}
}
