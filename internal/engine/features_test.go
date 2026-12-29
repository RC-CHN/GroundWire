package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

func TestTimeWindowAndSources(t *testing.T) {
	now := time.Date(2026, 4, 10, 12, 30, 0, 0, time.UTC)
	w, err := parseWindow(SearchRequest{Timezone: "Asia/Shanghai", After: "2026-04-10", Before: "2026-04-11", Freshness: "1d"}, now)
	if err != nil || w.span != 24*time.Hour || !w.accepts(w.parse("2026-04-09T16:00:00Z")) || w.accepts(w.parse("2026-04-10T16:00:00Z")) || w.accepts(time.Time{}) {
		t.Fatal(w, err)
	}
	for _, value := range []string{"3 minutes ago · new", "3分钟前 · news", "hace 3 minutos · hora"} {
		if !w.infer(value, true).Equal(now.Add(-3 * time.Minute)) {
			t.Error(value)
		}
	}
	for _, r := range []SearchRequest{{After: "yesterday"}, {Before: "2026-02-29"}, {After: "2026-01-01", Before: "2026-01-01"}, {Freshness: "-4h"}, {Freshness: "0d"}, {Timezone: "no_zone"}} {
		if _, err = parseWindow(r, now); !errors.Is(err, ErrInput) {
			t.Error(r)
		}
	}
	var c candidate
	c.page = web.Page{Text: "标题\n发布时间：2026年4月10日 12:05\n正文"}
	w.annotate(&c)
	if c.Published != "2026-04-10T12:05:00+08:00" || c.DateSource != "text" {
		t.Fatal(c)
	}
}

func TestFreshnessAndBoundedSearch(t *testing.T) {
	now := time.Now()
	p := provider{"source", func(ctx context.Context) ([]Hit, error) {
		return []Hit{
			{URL: "https://a.test/old", Snippet: "storm", Published: now.Add(-48 * time.Hour).Format(time.RFC3339)},
			{URL: "https://b.test/untimed", Snippet: "storm"},
			{URL: "https://c.test/new", Snippet: "5 minutes ago · storm"},
		}, nil
	}}
	s := New([]Provider{p}, fetchFunc(func(raw string) web.Page {
		return web.Page{Text: "storm", Modified: now.Format(time.RFC3339)}
	}), nil, nil, nil, settings())
	r := SearchRequest{Query: "storm", Mode: "fast", Freshness: "3h"}
	out, e := s.Search(t.Context(), r)
	if e != nil || len(out.Results) != 3 || out.Results[0].URL != "https://c.test/new" {
		t.Fatal(out, e)
	}
	r.After = now.Add(-time.Hour).Format(time.RFC3339)
	r.Mode = "balanced"
	out, e = s.Search(t.Context(), r)
	if e != nil || len(out.Results) != 1 || out.Results[0].DateSource != "snippet" || out.Results[0].Modified == "" {
		t.Fatal(out, e)
	}
}

type parallelLanes struct {
	received chan string
	release  chan struct{}
}

func (p parallelLanes) Name() string    { return "docs" }
func (p parallelLanes) Weight() float64 { return 1 }
func (p parallelLanes) Search(ctx context.Context, q, lang string) ([]Hit, error) {
	p.received <- lang + " " + q
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
	}
	return []Hit{{URL: "https://outside.test/a", Snippet: "wrong"}, {URL: "https://guide.test/start", Snippet: "guide"}, {URL: "https://guide.test/" + lang, Snippet: q}}, nil
}
func TestParallelTranslatedSearch(t *testing.T) {
	opts := settings()
	opts.SourceTimeout = 2 * time.Second
	p := parallelLanes{make(chan string, 2), make(chan struct{})}
	s := New([]Provider{p}, nil, nil, nil, nil, opts)
	r := SearchRequest{Query: "手册 site:guide.test", SearchLanguages: []string{"zh-CN", "es"}, Translations: map[string]string{"es": "manual"}, Mode: "fast"}
	done := make(chan Response, 1)
	go func() { out, _ := s.Search(t.Context(), r); done <- out }()
	for range 2 {
		select {
		case got := <-p.received:
			if !slices.Contains([]string{"es manual site:guide.test", "zh-CN 手册 site:guide.test"}, got) {
				t.Fatal(got)
			}
		case <-time.After(time.Second):
			t.Fatal("serial language requests")
		}
	}
	close(p.release)
	out := <-done
	if len(out.Results) != 3 || len(out.Timing.Sources) != 2 {
		t.Fatal(out)
	}
	for _, v := range out.Results {
		if strings.Contains(v.URL, "outside") || len(v.Sources) != 1 || strings.HasSuffix(v.URL, "/start") && len(v.MatchedLanguages) != 2 {
			t.Fatal(v)
		}
	}
	for _, bad := range [][]string{{"es", "ES"}, {"invalid tag"}, {"de"}, {"fr", "en", "es", "zh"}} {
		r.SearchLanguages = bad
		if _, e := s.Search(t.Context(), r); !errors.Is(e, ErrInput) {
			t.Fatal(bad, e)
		}
	}
}

func TestDiversityPreservesCorrectionsAndCredits(t *testing.T) {
	p := fixedPages(3)
	s := New(p, fetchFunc(func(raw string) web.Page {
		text := strings.Repeat("Annual station report with measurements. ", 8) + "Result: 16"
		if strings.HasSuffix(raw, "/2") {
			text += " (correction: 14)"
		}
		return web.Page{Text: text, Publisher: "Institute", Citations: []string{"https://a.test/report"}}
	}), nil, nil, nil, settings())
	out, e := s.Search(t.Context(), SearchRequest{Query: "measurements"})
	if e != nil || len(out.Results) != 2 || len(out.Results[0].AlsoAt) != 1 || !strings.Contains(out.Results[1].Evidence, "correction") || len(out.Results[0].Citations) != 1 {
		t.Fatal(out, e)
	}
}
func TestAdaptiveScheduleExploration(t *testing.T) {
	opts := settings()
	opts.AdaptiveSources = true
	opts.SourceTimeout = time.Second
	opts.SourceGrace = 10 * time.Millisecond
	var n atomic.Int32
	makeProvider := func(name string) provider {
		return provider{name, func(context.Context) ([]Hit, error) {
			if name == "failed" {
				n.Add(1)
				return nil, ErrSources
			}
			return []Hit{{URL: "https://" + name + ".test/1", Snippet: "search"}, {URL: "https://" + name + ".test/2", Snippet: "search"}, {URL: "https://" + name + ".test/3", Snippet: "search"}}, nil
		}}
	}
	s := New([]Provider{makeProvider("ok"), makeProvider("other"), makeProvider("failed")}, fetchFunc(func(string) web.Page { return web.Page{Text: "search"} }), nil, nil, nil, opts)
	for i := 1; i <= 8; i++ {
		out, e := s.Search(t.Context(), SearchRequest{Query: "search"})
		if e != nil {
			t.Fatal(e)
		}
		stat := out.Timing.Sources[2]
		if (i == 6 || i == 7) != (stat.DelayMS > 0) {
			t.Fatal(i, stat)
		}
	}
	if n.Load() != 6 || s.schedule("en", "balanced")[2].delay > 0 || s.schedule("zh-CN", "deep")[2].delay > 0 {
		t.Fatal(n.Load())
	}
}
func TestPreviewCancellation(t *testing.T) {
	slow := provider{"wait", func(ctx context.Context) ([]Hit, error) { <-ctx.Done(); return nil, ctx.Err() }}
	s := New(append(fixedPages(1), slow), nil, nil, nil, nil, settings())
	_, err := s.SearchStream(t.Context(), SearchRequest{Query: "probe"}, func(p Preview) error { return errors.New("closed") })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type fixedIndex struct{ Store }

func (fixedIndex) Find(context.Context, string, []float32, int) ([]Hit, error) {
	return []Hit{{URL: "https://docs.test/article", Title: "Shipboard observation methods", Snippet: "A field guide", Feed: "field"}}, nil
}
func TestExactTitleSurvivesFusion(t *testing.T) {
	s := New(fixedPages(8), nil, nil, nil, fixedIndex{}, settings())
	out, e := s.Search(t.Context(), SearchRequest{Query: "Shipboard observation methods", Mode: "fast", Limit: 2})
	if e != nil || len(out.Results) < 1 || out.Results[0].Feed != "field" {
		t.Fatal(e, out)
	}
}
func TestDiverseLocalesRequireEvidence(t *testing.T) {
	a, b := parseIntent("forest survey"), parseIntent("suivi des forêts")
	var list []candidate
	for _, raw := range []string{"https://a.test", "https://b.test", "https://c.test"} {
		list = append(list, candidate{match: &a, Result: Result{URL: raw, Score: .9, MatchedLanguages: []string{"en"}, Evidence: a.text}})
	}
	list = append(list, candidate{match: &b, Result: Result{URL: "https://z.test", Score: .5, MatchedLanguages: []string{"fr"}, Evidence: "irrelevant"}},
		candidate{match: &b, Result: Result{URL: "https://f.test", Score: .45, MatchedLanguages: []string{"fr"}, Evidence: b.text}})
	diversify(list, 2, false)
	if list[1].URL != "https://f.test" {
		t.Fatal(list)
	}
}

func TestBudgetFallbackAfterMirrorCollapse(t *testing.T) {
	s := New(fixedPages(6), fetchFunc(func(string) web.Page {
		return web.Page{Text: strings.Repeat("probe lab measurements and results ", 8)}
	}), nil, nil, nil, settings())
	out, e := s.Search(t.Context(), SearchRequest{Query: "probe", Limit: 2})
	if e != nil || len(out.Results) != 2 || len(out.Results[0].AlsoAt) != 3 || out.Results[1].Kind != "snippet" || out.Results[1].FetchStatus != "budget" || out.Timing.Fetched != 4 {
		t.Fatal(e, out)
	}
}
func TestUndatedSoftWindowDoesNotBlockDiscovery(t *testing.T) {
	slow := provider{"wait", func(ctx context.Context) ([]Hit, error) { <-ctx.Done(); return nil, ctx.Err() }}
	opts := settings()
	opts.SourceTimeout = time.Second
	opts.SourceGrace = 5 * time.Millisecond
	s := New(append(fixedPages(3), slow), fetchFunc(func(string) web.Page { return web.Page{Text: "probe"} }), nil, nil, nil, opts)
	out, e := s.Search(t.Context(), SearchRequest{Query: "probe", Freshness: "2h"})
	if e != nil || out.Timing.Sources[1].Status != "canceled" {
		t.Fatal(out, e)
	}
}

type slowTranslation struct{}

func (slowTranslation) Name() string    { return "remote" }
func (slowTranslation) Weight() float64 { return 1 }
func (slowTranslation) Search(ctx context.Context, q, lang string) ([]Hit, error) {
	if lang == "es" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []Hit{{URL: "https://one.test", Snippet: q}, {URL: "https://two.test", Snippet: q}, {URL: "https://three.test", Snippet: q}}, nil
}

func TestLocaleGraceKeepsCompletedEvidence(t *testing.T) {
	opts := settings()
	opts.SourceTimeout, opts.SourceGrace = time.Second, 10*time.Millisecond
	s := New([]Provider{slowTranslation{}}, fetchFunc(func(raw string) web.Page { return web.Page{Text: "station report"} }), nil, nil, nil, opts)
	out, err := s.Search(t.Context(), SearchRequest{Query: "station report", SearchLanguages: []string{"en", "es"}, Translations: map[string]string{"es": "informe"}, Freshness: "48h"})
	if err != nil || len(out.Results) == 0 || out.Timing.Fetched == 0 || out.Timing.Sources[1].Status != "canceled" || !slices.Contains(out.Warnings, "language_unavailable:es") {
		t.Fatal(out, err)
	}
}
