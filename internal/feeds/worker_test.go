package feeds

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

func config(t *testing.T, kind string) Source {
	t.Helper()
	list, e := ReadConfig(strings.NewReader(`[{"name":"updates","url":"https://docs.example.org/feed","kind":"` + kind + `","limit":1}]`))
	if e != nil {
		t.Fatal(e)
	}
	list[0].delay = time.Millisecond
	return list[0]
}
func TestFeeds(t *testing.T) {
	for _, tc := range []struct{ kind, text, published string }{
		{"atom", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><published>2026-04-01</published><updated>2026-04-02</updated><link rel="self" href="/item"/><link rel="alternate" href="/story"/></entry></feed>`, "2026-04-01"},
		{"rss", `<rss><channel><item><link>/story</link><pubDate>2026-04-01</pubDate></item><item><link>https://private.lan/</link></item><item><link>https://untrusted.test/page</link></item></channel></rss>`, "2026-04-01"},
		{"sitemap", `<urlset xmlns:news="http://www.google.com/schemas/sitemap-news/0.9"><url><loc>/story</loc><news:news><news:publication_date>2026-04-01</news:publication_date><news:title>news</news:title></news:news><lastmod>2026-05-02</lastmod></url></urlset>`, "2026-04-01"},
		{"sitemap", `<urlset><url><loc>/story</loc><lastmod>2026-05-02</lastmod></url></urlset>`, ""},
		{"list", `<main><a href="/story">Article</a><a href="/story#dupe">Dupe</a><a href="//other.test/">Outside</a></main>`, ""},
	} {
		f := config(t, tc.kind)
		items, e := f.parse(web.Resource{URL: f.URL, Body: []byte(tc.text)}, false)
		if e != nil || len(items) != 1 || items[0].URL != "https://docs.example.org/story" || items[0].Published != tc.published {
			t.Fatal(tc, items, e)
		}
	}
	f := config(t, "sitemap")
	res := web.Resource{URL: f.URL, Body: []byte(`<sitemapindex><sitemap><loc>/child.xml</loc></sitemap></sitemapindex>`)}
	if rows, e := f.parse(res, false); e != nil || len(rows) != 1 || !rows[0].Sitemap {
		t.Fatal(rows, e)
	}
	if _, e := f.parse(res, true); e == nil {
		t.Fatal("accepted nested index")
	}
	for _, raw := range []string{`[]`, `[{"name":"x","url":"http://127.0.0.1/","kind":"rss"}]`, `[{"name":"a","url":"https://a.test","kind":"list","interval":"1s"}]`} {
		if _, e := ReadConfig(strings.NewReader(raw)); e == nil {
			t.Error("accepted", raw)
		}
	}
}

type fixture struct {
	data  []byte
	reads int
	fail  bool
	saved []web.Page
}

func (m *fixture) LeaseFeed(context.Context, string, bool) ([]byte, int64, error) {
	return m.data, 1, nil
}
func (m *fixture) FinishFeed(_ context.Context, _ string, _ int64, b []byte, _ time.Time) error {
	m.data = b
	return nil
}
func (m *fixture) RenewPage(context.Context, string, string, string) (bool, error) { return true, nil }
func (m *fixture) Resource(_ context.Context, url, etag, last string) (web.Resource, error) {
	m.reads++
	if etag == "v1" {
		return web.Resource{NotModified: true}, nil
	}
	return web.Resource{URL: url, ETag: "v1", Body: []byte(`<rss><channel><item><link>/one</link></item><item><link>/two</link></item></channel></rss>`)}, nil
}
func (m *fixture) Fetch(_ context.Context, url, render, scope string) (web.Page, error) {
	if m.fail {
		m.fail = false
		return web.Page{}, errors.New("failed")
	}
	return web.Page{URL: url, Text: "new docs", Via: "http", Fetched: time.Now().UTC()}, nil
}
func (m *fixture) IndexPages(_ context.Context, p []web.Page) error {
	m.saved = append(m.saved, p...)
	return nil
}

func TestCheckpointRetryAfter304(t *testing.T) {
	f := config(t, "rss")
	f.interval = time.Millisecond
	m := &fixture{fail: true}
	run := func() (Stats, error) {
		return (Worker{Store: m, Client: m, Index: m, Timeout: time.Second}).Poll(t.Context(), f, false)
	}
	if st, e := run(); st.Failed != 1 || e == nil {
		t.Fatal(st, e)
	}
	for range 2 {
		if st, e := run(); !st.Unchanged || st.Updated != 1 || e != nil {
			t.Fatal(st, e)
		}
	}
	if len(m.saved) != 2 || m.saved[0].URL == m.saved[1].URL || m.saved[1].Feed != "updates" {
		t.Fatal(m.saved)
	}
	if st, e := run(); st.Checked != 0 || e != nil {
		t.Fatal(st, e)
	}
}
func TestFingerprintAndRevisions(t *testing.T) {
	f := config(t, "rss")
	m := &fixture{}
	w := Worker{Store: m, Client: m, Index: m, Timeout: time.Second}
	it := item{entry: entry{URL: "https://docs.example.org/story"}}
	for _, want := range []bool{true, false} {
		_, changed, e := w.process(t.Context(), f, &it)
		if e != nil || changed != want {
			t.Fatal(changed, e)
		}
	}
	it.Due = time.Now().Add(time.Hour)
	vals := merge([]item{it}, []entry{{URL: it.URL, Version: "new"}})
	if len(vals) != 1 || !vals[0].Due.IsZero() {
		t.Fatal(vals)
	}
}

type sitemapFixture struct {
	*fixture
	failManifest bool
}

func (m *sitemapFixture) Resource(_ context.Context, url, etag, last string) (web.Resource, error) {
	if strings.HasSuffix(url, "/feed") && m.failManifest {
		return web.Resource{}, web.ResourceStatus(503)
	}
	if etag == "v1" {
		return web.Resource{NotModified: true}, nil
	}
	res := web.Resource{URL: url, ETag: "v1"}
	if strings.HasSuffix(url, "/feed") {
		res.Body = []byte(`<sitemapindex><sitemap><loc>/one.xml</loc></sitemap><sitemap><loc>/two.xml</loc></sitemap></sitemapindex>`)
	} else {
		res.Body = []byte(`<urlset><url><loc>/article</loc></url><url><loc>/two.xml</loc></url></urlset>`)
	}
	return res, nil
}

func TestSitemapRestartAfterManifestFailure(t *testing.T) {
	f := config(t, "sitemap")
	f.Limit = 2
	m := &sitemapFixture{fixture: &fixture{}}
	poll := func() (Stats, error) {
		return (Worker{Store: m, Client: m, Index: m, Timeout: time.Second}).Poll(t.Context(), f, true)
	}
	if st, e := poll(); e != nil || st.Checked != 2 || st.Updated != 0 {
		t.Fatal(st, e)
	}
	m.failManifest = true
	if st, e := poll(); e == nil || st.Failures["manifest_http_503"] != 1 || st.Checked != 0 {
		t.Fatal(st, e)
	}
	m.failManifest = false
	if st, e := poll(); e != nil || !st.Unchanged || st.Checked != 1 || st.Updated != 1 || len(m.saved) != 1 || m.saved[0].URL != "https://docs.example.org/article" {
		t.Fatal(st, e, m.saved)
	}
	if st, e := poll(); e != nil || st.Checked != 0 {
		t.Fatal(st, e)
	}
}
