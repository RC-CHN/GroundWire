package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

func TestSiteScopeAndTerms(t *testing.T) {
	x := parseIntent(`site:Example.org OR site:example.com "a OR b" OR 设计`)
	if x.text != "a OR b 设计" || !slices.Equal(x.phrases, []string{"a or b"}) || !slices.Equal(x.sites, []string{"example.org", "example.com"}) {
		t.Fatal(x)
	}
	for _, s := range []string{"https://example.org/a", "https://en.example.com/a"} {
		if !x.allows(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{"https://notexample.org/", "https://example.com.net", "http://127.0.0.1", "https://example.org@elsewhere.com"} {
		if x.allows(s) {
			t.Error(s)
		}
	}
	quote := parseIntent(`"site:example.com" manual`)
	if len(quote.sites) != 0 {
		t.Fatal(quote)
	}
}

type redirected struct{}

func (redirected) Fetch(_ context.Context, raw, render, scope string) (web.Page, error) {
	return web.Page{URL: "https://outside.net/a", Text: "new page", Via: "http"}, nil
}

func TestSiteRequestKeepsProvenance(t *testing.T) {
	source := provider{"test", func(context.Context) ([]Hit, error) {
		return []Hit{{URL: "https://example.org/a", Snippet: "allowed snippet"}, {URL: "https://example.net/a", Snippet: "outside"}}, nil
	}}
	s := New([]Provider{source}, redirected{}, nil, nil, nil, settings())
	for _, mode := range []string{"fast", "balanced", "deep"} {
		resp, err := s.Search(t.Context(), SearchRequest{Query: "site:example.org example", Mode: mode})
		if err != nil || len(resp.Results) != 1 || resp.Results[0].URL != "https://example.org/a" || resp.Results[0].Kind != "snippet" || resp.Timing.Candidates != 1 || resp.Timing.Fetched != 0 {
			t.Error(resp, err)
		}
	}
}

func TestBalancedGraceOnlyForUsableResults(t *testing.T) {
	for _, tc := range []struct {
		mode               string
		strong, wantCancel bool
	}{
		{"balanced", true, true}, {"balanced", false, false}, {"deep", true, false},
	} {
		slow := provider{"slow", func(ctx context.Context) ([]Hit, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(120 * time.Millisecond):
				return []Hit{{URL: "https://good.org/", Snippet: "late"}}, nil
			}
		}}
		first := provider{"one", func(ctx context.Context) ([]Hit, error) {
			snippet := "irrelevant"
			if tc.strong {
				snippet = "dark matter"
			}
			var hits []Hit
			for i := range 3 {
				hits = append(hits, Hit{URL: fmt.Sprintf("https://example.org/%d", i), Snippet: snippet})
			}
			return hits, nil
		}}
		opts := settings()
		opts.SourceGrace = 10 * time.Millisecond
		opts.SourceTimeout = time.Second
		s := New([]Provider{slow, first}, fetchFunc(func(raw string) web.Page { return web.Page{} }), nil, nil, nil, opts)
		resp, err := s.Search(t.Context(), SearchRequest{Query: "dark matter", Mode: tc.mode})
		if err != nil || slices.Contains(resp.Warnings, "slow_unavailable") != tc.wantCancel {
			t.Fatal(tc, resp, err)
		}
	}
}

type deadlineFetch struct{}

func (deadlineFetch) Fetch(ctx context.Context, raw, render, scope string) (web.Page, error) {
	<-ctx.Done()
	return web.Page{}, ctx.Err()
}

func TestBalancedFetchTimeoutKeepsSnippets(t *testing.T) {
	opts := settings()
	opts.BalancedFetch = 15 * time.Millisecond
	f := provider{"test", func(context.Context) ([]Hit, error) {
		return []Hit{{URL: "https://example.org/a", Snippet: "still useful"}}, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	s := New([]Provider{f}, deadlineFetch{}, nil, nil, nil, opts)
	resp, err := s.Search(ctx, SearchRequest{Query: "example"})
	if err != nil || ctx.Err() != nil || len(resp.Results) != 1 || resp.Results[0].Kind != "snippet" || !slices.Contains(resp.Warnings, "partial_extraction") {
		t.Error(resp, err)
	}
}

type preRanker struct{ fail bool }

func (p preRanker) Rank(_ context.Context, q string, docs []string) ([]float64, error) {
	if p.fail {
		return nil, errors.New("unavailable")
	}
	scores := make([]float64, len(docs))
	for i, d := range docs {
		if strings.Contains(d, "best") {
			scores[i] = 1
		}
	}
	return scores, nil
}

func TestModelMovesCandidateBeforeFetch(t *testing.T) {
	f := provider{"test", func(context.Context) ([]Hit, error) {
		var out []Hit
		for i := range 6 {
			out = append(out, Hit{URL: fmt.Sprintf("https://example.org/%d", i), Snippet: "reference"})
		}
		out[5].Title = "best"
		return out, nil
	}}
	for _, fail := range []bool{false, true} {
		s := New([]Provider{f}, fetchFunc(func(raw string) web.Page { return web.Page{Text: "a useful body"} }), nil, preRanker{fail}, nil, settings())
		resp, err := s.Search(t.Context(), SearchRequest{Query: "reference", Limit: 1})
		if err != nil || len(resp.Results) != 1 || (resp.Results[0].URL == "https://example.org/5") == fail || slices.Contains(resp.Warnings, "pre_rank_unavailable") != fail {
			t.Error(resp, err)
		}
	}
}

func TestMenuAndMirrors(t *testing.T) {
	article := strings.Repeat("A reference on distributed systems. ", 8)
	menu := strings.Repeat("Home\nHelp\nNews\n", 4)
	if trimMenu([]string{"distributed"}, menu+article) != article || trimMenu([]string{"help"}, menu+article) != menu+article {
		t.Fatal("navigation labels or short matching titles handled incorrectly")
	}
	src := provider{"test", func(context.Context) ([]Hit, error) {
		return []Hit{{URL: "https://example.org/a"}, {URL: "https://m.example.org/a"}, {URL: "https://example.org/b"}}, nil
	}}
	s := New([]Provider{src}, fetchFunc(func(raw string) web.Page {
		if strings.HasSuffix(raw, "/b") {
			return web.Page{Text: "Different material"}
		}
		return web.Page{Text: menu + article}
	}), nil, nil, nil, settings())
	got, err := s.Search(t.Context(), SearchRequest{Query: "distributed"})
	if err != nil || len(got.Results) != 2 || got.Results[0].Evidence != strings.TrimSpace(article) {
		t.Fatal(got, err)
	}
}

func TestRefinement(t *testing.T) {
	for _, q := range []string{"site:example.org a b c", "alpha OR bravo charlie", "alpha -bravo charlie", "alpha \"bravo charlie\" delta", "hello world"} {
		if focusQuery(q) != "" {
			t.Errorf("changed %q", q)
		}
	}
	const q = "alpha beta example42 delta epsilon"
	if focusQuery(q) != "\"example42\" alpha beta delta epsilon" {
		t.Error(focusQuery(q))
	}
	for _, refused := range []bool{false, true} {
		calls := 0
		p := provider{"test", func(context.Context) ([]Hit, error) {
			calls++
			if refused {
				return nil, errors.New("not available")
			}
			if calls == 1 {
				return []Hit{{URL: "https://a.org"}, {URL: "https://b.org"}, {URL: "https://c.org"}}, nil
			}
			return []Hit{{URL: "https://a.org", Title: q, Snippet: q}}, nil
		}}
		opts := settings()
		opts.SourceTimeout = 2 * time.Second
		opts.QueryRefinement = true
		s := New([]Provider{p}, nil, nil, nil, nil, opts)
		var timing Timing
		list, _, warnings, err := s.discover(t.Context(), q, "balanced", "en-US", parseIntent(q), &timing, discovery{})
		if refused {
			if !errors.Is(err, ErrSources) || calls != 1 || timing.Refine != 0 {
				t.Fatal(calls, err)
			}
		} else if err != nil || len(list) != 3 || len(list[0].Sources) != 1 || timing.Refine < 1 || len(warnings) > 0 || calls != 2 || list[0].Title != q {
			t.Fatal(list, calls, timing, err)
		}
	}
}
