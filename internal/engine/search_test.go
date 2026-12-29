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

type provider struct {
	name string
	fn   func(context.Context) ([]Hit, error)
}

func (p provider) Name() string { return p.name }

func (p provider) Weight() float64 { return 1 }

func (p provider) Search(ctx context.Context, _, _ string) ([]Hit, error) { return p.fn(ctx) }

type fetchFunc func(string) web.Page

func (f fetchFunc) Fetch(_ context.Context, u, _, _ string) (web.Page, error) {
	p := f(u)
	p.URL = u
	p.Via = "http"
	p.Fetched = time.Now()
	return p, nil
}

type fakeModels struct{ fail bool }

func (m fakeModels) Embed(_ context.Context, v []string) ([][]float32, error) {
	if m.fail {
		return nil, errors.New("down")
	}
	var a [][]float32
	for _, s := range v {
		if strings.Contains(s, "probe") {
			a = append(a, []float32{1, 0})
		} else {
			a = append(a, []float32{0, 1})
		}
	}
	return a, nil
}

func (m fakeModels) Rank(_ context.Context, _ string, docs []string) ([]float64, error) {
	if m.fail {
		return nil, errors.New("down")
	}
	out := make([]float64, len(docs))
	for i, d := range docs {
		if strings.Contains(d, "probe") {
			out[i] = .99
		}
	}
	return out, nil
}

func settings() Options {
	return Options{SourceTimeout: 50 * time.Millisecond, FetchTimeout: time.Second, ModelTimeout: time.Second, TTL: time.Minute, CacheEntries: 8, Language: "zh-CN"}
}

func TestFusionAndRank(t *testing.T) {
	a := Hit{URL: "https://example.org/1", Title: "first", Snippet: "a"}
	b := Hit{URL: "https://example.com/b?utm_source=s", Title: "second", Snippet: "b"}
	dup := Hit{URL: "https://example.com/b", Title: "repeat", Snippet: "longer snippet"}
	list := fuse([]batch{{"a", 1, []Hit{a, b, dup}, nil}, {"b", 1, []Hit{dup, {URL: "http://127.0.0.1/", Title: "private"}}, nil}})
	if len(list) != 2 || !slices.Equal(list[0].Sources, []string{"a", "b"}) || list[0].Evidence != "longer snippet" {
		t.Fatal(list)
	}
	slow := provider{"slow", func(ctx context.Context) ([]Hit, error) { <-ctx.Done(); return nil, ctx.Err() }}
	source := provider{"source", func(context.Context) ([]Hit, error) { return []Hit{a, b}, nil }}
	var count atomic.Int32
	fetch := fetchFunc(func(raw string) web.Page {
		count.Add(1)
		if strings.Contains(raw, "org") {
			return web.Page{Text: "food"}
		}
		return web.Page{Text: strings.Repeat("早", 1200) + "probe 后半段"}
	})
	for _, fail := range []bool{false, true} {
		s := New([]Provider{slow, source}, fetch, fakeModels{fail}, fakeModels{fail}, nil, settings())
		prev := count.Load()
		fast, e := s.Search(t.Context(), SearchRequest{Query: "probe", Mode: "fast"})
		if e != nil || len(fast.Results) != 2 || fast.Results[0].Kind != "snippet" || count.Load() != prev {
			t.Fatal(fast, e)
		}
		for i := 0; i < 2; i++ {
			v, e := s.Search(t.Context(), SearchRequest{Query: "probe"})
			if e != nil || len(v.Results) != 2 || !strings.Contains(v.Results[0].Evidence, "后半段") || v.Results[0].Kind != "http" || !slices.Contains(v.Warnings, "slow_unavailable") {
				t.Fatal(v, e)
			}
			if fail && (!slices.Contains(v.Warnings, "rerank_unavailable") || !slices.Contains(v.Warnings, "embedding_unavailable")) {
				t.Fatal(v)
			}
		}
		if count.Load() != prev+2 {
			t.Fatal("cache miss")
		}
	}
}

func TestRequiresEvidence(t *testing.T) {
	source := provider{"source", func(context.Context) ([]Hit, error) {
		return []Hit{
			{URL: "https://example.org/empty", Title: "Title only", Snippet: ""},
			{URL: "https://example.org/ok", Title: "Article", Snippet: "Search snippet"},
		}, nil
	}}
	s := New([]Provider{source}, fetchFunc(func(string) web.Page {
		return web.Page{Text: "Extracted evidence"}
	}), nil, nil, nil, settings())
	fast, err := s.Search(t.Context(), SearchRequest{Query: "title", Mode: "fast"})
	if err != nil || len(fast.Results) != 1 || fast.Results[0].Evidence != "Search snippet" {
		t.Fatal(fast, err)
	}
	full, err := s.Search(t.Context(), SearchRequest{Query: "title"})
	if err != nil || len(full.Results) != 2 || full.Results[0].Evidence != "Extracted evidence" {
		t.Fatal(full, err)
	}
}

func TestPreferredLanguage(t *testing.T) {
	source := provider{"docs", func(context.Context) ([]Hit, error) {
		return []Hit{
			{URL: "https://example.org/en", Title: "Reference", Snippet: "English guide to probes"},
			{URL: "https://example.org/zh", Title: "参考资料", Snippet: "中文探针说明"},
		}, nil
	}}
	s := New([]Provider{source}, nil, nil, nil, nil, settings())
	for lang, want := range map[string]string{"": "参考资料", "en-US": "Reference"} {
		got, e := s.Search(t.Context(), SearchRequest{Query: "probe", Mode: "fast", Language: lang})
		if e != nil || len(got.Results) != 2 || got.Results[0].Title != want || got.Language == "" {
			t.Fatal(got, e)
		}
	}
}

func TestCrawlBounds(t *testing.T) {
	root := "https://example.org/"
	s := New(nil, fetchFunc(func(u string) web.Page {
		return web.Page{Text: "some text", Links: []string{root + "b", root + "b#dup", root, "https://outside.org/", root + "c"}}
	}), nil, nil, nil, settings())
	r, e := s.Crawl(t.Context(), CrawlRequest{URL: root, Limit: 2})
	if e != nil || len(r.Pages) != 2 || r.Pages[1].URL != root+"b" {
		t.Fatal(r, e)
	}
	if _, e := s.Crawl(t.Context(), CrawlRequest{URL: root, Limit: 13}); !errors.Is(e, ErrInput) {
		t.Fatalf("expected client error, got %v", e)
	}
}

func TestPrioritizeAndPreserveSnippet(t *testing.T) {
	const text = "This document explains CPU architecture and core scheduling in detail."
	source := provider{"docs", func(context.Context) ([]Hit, error) {
		return []Hit{
			{URL: "https://example.com/1", Title: "Guide", Snippet: "other"},
			{URL: "https://example.com/2", Title: "Guide", Snippet: "other"},
			{URL: "https://example.com/3", Title: "Guide", Snippet: "other"},
			{URL: "https://example.com/4", Title: "Guide", Snippet: text},
		}, nil
	}}
	s := New([]Provider{source}, fetchFunc(func(raw string) web.Page {
		return web.Page{Title: "Site menu", Text: "Skip to content"}
	}), nil, nil, nil, settings())
	resp, err := s.Search(t.Context(), SearchRequest{Query: "CPU architecture", Limit: 1})
	if err != nil || len(resp.Results) != 1 {
		t.Fatalf("missing result: %v %+v", err, resp)
	}
	r := resp.Results[0]
	if r.Kind != "snippet" || r.Title != "Guide" || r.URL != "https://example.com/4" || r.Evidence != text || r.FetchedAt != "" {
		t.Fatalf("misattributed provider evidence: %+v", r)
	}
}
