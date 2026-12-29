package index

import (
	"os"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

func TestPersistentRevision(t *testing.T) {
	dsn := os.Getenv("GW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires an isolated GW_TEST_DATABASE_URL")
	}
	ctx := t.Context()
	s, err := Open(ctx, dsn, time.Hour, "endpoint", "test", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := web.Page{URL: "https://example.org/gw-integration-test", Title: "Unusual", Text: "检索样本 zeta-rho", Fetched: time.Now().UTC()}
	defer s.pool.Exec(ctx, "DELETE FROM groundwire.pages WHERE url=$1", p.URL)
	if err = s.Save(ctx, p, []float32{1, 0}); err != nil {
		t.Fatal(err)
	}
	cached, ok, err := s.Load(ctx, p.URL)
	if err != nil || !ok || cached.Title != p.Title {
		t.Fatal(err, cached)
	}
	found := func(v []float32, q string) bool {
		results, err := s.Find(ctx, q, v, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if r.URL == p.URL {
				return true
			}
		}
		return false
	}
	if !found(nil, "检索") || !found([]float32{1, 0}, "unmatchedquery") {
		t.Error("expected index hit")
	}
	if found([]float32{1, 0, 0}, "unmatchedquery") {
		t.Fatal("different dimensions should not compare")
	}
	s.profile = "new-revision"
	if found([]float32{1, 0}, "unmatchedquery") {
		t.Error("mixed embeddings from different revisions")
	}
	if !found(nil, "检索") {
		t.Error("lost lexical index")
	}
	if e := s.Save(ctx, cached, []float32{0, 1}); e != nil {
		t.Fatal(e)
	}
	if !found([]float32{0, 1}, "unmatchedquery") {
		t.Error("new revision not searchable")
	}
}
