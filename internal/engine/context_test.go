package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

func TestIndependentQueryParts(t *testing.T) {
	if containsPart("airair", "air") || !containsPart("airair + air", "air") {
		t.Fatal("repeated substrings must preserve their original word boundaries")
	}
	for _, tc := range []struct {
		query, lead string
		narrow      bool
	}{
		{"orbital mechanics inclination", "Orbital", true},
		{"气象观测站 建成 年份", "气象", true},
		{"site:example.org 气象观测站 建成 年份", "气象", true},
		{"forest OR grassland OR desert", "forest", false},
		{"crystal crystal growth -demo", "crystal", false},
		{"short title", "short", false},
		{"ocean orbital inclination", "山川水文", false},
	} {
		x := parseIntent(tc.query)
		hits := []Hit{{Title: tc.lead}, {Snippet: tc.lead}, {Title: tc.lead}}
		multi, narrow := x.assess(hits)
		if narrow != tc.narrow || multi != 0 {
			t.Errorf("%s: multi=%d narrow=%v", tc.query, multi, narrow)
		}
	}
	x := parseIntent("Mercury air AI")
	if x.partCount("Mercury railway and chair") != 1 || x.partCount("AI: mercury air") != 3 {
		t.Error("partial words must not add support")
	}
	if n, limited := x.assess([]Hit{{Title: "Mercury"}, {Title: "Mercury"}, {Title: "Mercury"}, {Title: "mercury air"}}); n != 1 || limited {
		t.Error(n, limited)
	}
}

func TestLeadingTermOnlyKeepsIndependentSupport(t *testing.T) {
	leading := provider{"limited", func(context.Context) ([]Hit, error) {
		var hits []Hit
		for i := range 4 {
			hits = append(hits, Hit{URL: fmt.Sprintf("https://example.org/%d", i), Title: "Orion", Snippet: "Orion is a name.", Browser: true})
		}
		return hits, nil
	}}
	other := provider{"other", func(context.Context) ([]Hit, error) {
		return []Hit{{URL: "https://example.org/1", Title: "Orion", Snippet: "An independent observation of Orion."}}, nil
	}}
	s := New([]Provider{leading, other}, fetchFunc(func(raw string) web.Page {
		if strings.HasSuffix(raw, "/0") {
			return web.Page{Text: "Orion components include the flight module."}
		}
		return web.Page{}
	}), nil, nil, nil, settings())
	out, err := s.Search(t.Context(), SearchRequest{Query: "Orion flight schedule"})
	if err != nil || len(out.Results) != 2 || !out.Timing.Sources[0].Narrow || !slices.Contains(out.Warnings, "partial_query_match") {
		t.Fatal(err, out)
	}
	for _, r := range out.Results {
		if !strings.HasSuffix(r.URL, "/0") && !strings.HasSuffix(r.URL, "/1") {
			t.Error(r)
		}
	}
}

func TestLongLeadCannotStopDiscovery(t *testing.T) {
	old := provider{"first", func(context.Context) ([]Hit, error) {
		var hits []Hit
		for i := range 3 {
			hits = append(hits, Hit{URL: fmt.Sprintf("https://a.org/%d", i), Title: "海洋生物研究中心", Snippet: "海洋生物研究中心简介"})
		}
		return hits, nil
	}}
	later := provider{"second", func(ctx context.Context) ([]Hit, error) {
		select {
		case <-time.After(40 * time.Millisecond):
			return []Hit{{URL: "https://b.org/", Title: "海洋生物研究中心", Snippet: "研究中心开放时间与预约办法"}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	opts := settings()
	opts.SourceGrace = 5 * time.Millisecond
	opts.SourceTimeout = time.Second
	s := New([]Provider{old, later}, fetchFunc(func(raw string) web.Page { return web.Page{} }), nil, nil, nil, opts)
	out, err := s.Search(t.Context(), SearchRequest{Query: "海洋生物研究中心 开放时间 预约"})
	if err != nil || len(out.Results) != 1 || out.Results[0].URL != "https://b.org/" || out.Timing.Sources[1].MultiPart != 1 {
		t.Fatal(out, err)
	}
}
