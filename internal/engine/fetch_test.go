package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

type timedFetch func(context.Context, string) (web.Page, error)

func (f timedFetch) Fetch(ctx context.Context, raw, _, _ string) (web.Page, error) {
	p, err := f(ctx, raw)
	p.URL = raw
	p.Via = "http"
	p.Fetched = time.Now()
	return p, err
}

func fixedPages(count int) []Provider {
	return []Provider{provider{"test", func(context.Context) ([]Hit, error) {
		rows := make([]Hit, count)
		for i := range rows {
			rows[i] = Hit{URL: fmt.Sprintf("https://example.org/%d", i), Title: "probe", Snippet: fmt.Sprintf("probe snippet %d", i)}
		}
		return rows, nil
	}}}
}

func TestFetchGracePreservesSnippetAndJoinsCanceledReads(t *testing.T) {
	var active atomic.Int32
	f := timedFetch(func(ctx context.Context, raw string) (web.Page, error) {
		active.Add(1)
		defer active.Add(-1)
		if strings.HasSuffix(raw, "/2") {
			<-ctx.Done()
			return web.Page{}, ctx.Err()
		}
		return web.Page{Text: raw + strings.Repeat(" useful probe", 9)}, nil
	})
	opts := settings()
	opts.FetchGrace = 10 * time.Millisecond
	s := New(fixedPages(3), f, nil, nil, nil, opts)
	out, err := s.Search(t.Context(), SearchRequest{Query: "probe", Limit: 3})
	if err != nil || !out.Timing.FetchCutShort || out.Timing.Fetched != 2 || len(out.Results) != 3 || active.Load() != 0 || !slices.Contains(out.Warnings, "partial_extraction") {
		t.Fatal(err, out, active.Load())
	}
	if out.Timing.Documents[2].Status != "canceled" || !slices.ContainsFunc(out.Results, func(r Result) bool { return r.Kind == "snippet" && r.Evidence == "probe snippet 2" }) {
		t.Fatal(out)
	}
}

func TestWaitForSlowRelevantBody(t *testing.T) {
	match := strings.Repeat("probe and data ", 8)
	for _, tc := range []struct {
		name, mode, a, b string
		grace            time.Duration
	}{
		{"deep", "deep", match + "a", match + "b", 5 * time.Millisecond},
		{"off", "balanced", match + "a", match + "b", 0},
		{"duplicate", "balanced", match, match, 5 * time.Millisecond},
		{"weak", "balanced", match, strings.Repeat("unrelated topic ", 8), 5 * time.Millisecond},
		{"short", "balanced", match, "probe", 5 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := timedFetch(func(ctx context.Context, raw string) (web.Page, error) {
				switch raw[len(raw)-1] {
				case '0':
					return web.Page{Text: tc.a}, nil
				case '1':
					return web.Page{Text: tc.b}, nil
				}
				select {
				case <-ctx.Done():
					return web.Page{}, ctx.Err()
				case <-time.After(40 * time.Millisecond):
					return web.Page{Text: match + " delayed"}, nil
				}
			})
			opts := settings()
			opts.FetchGrace = tc.grace
			s := New(fixedPages(3), f, nil, nil, nil, opts)
			out, err := s.Search(t.Context(), SearchRequest{Query: "probe", Mode: tc.mode, Limit: 3})
			if err != nil || out.Timing.FetchCutShort || out.Timing.Fetched != 3 || !slices.ContainsFunc(out.Results, func(r Result) bool { return strings.HasSuffix(r.Evidence, " delayed") }) {
				t.Fatal(err, out)
			}
		})
	}
}

// The final page waits until the model starts. A sequential implementation
// loses it. Use synchronization rather than a wall-clock performance threshold.
type overlapModel struct {
	started chan struct{}
	batches [][]string
	fail    int
}

func (m *overlapModel) Embed(_ context.Context, texts []string) ([][]float32, error) {
	m.batches = append(m.batches, texts)
	if len(m.batches) == 2 {
		close(m.started)
	}
	if len(m.batches) == m.fail {
		return nil, errors.New("offline")
	}
	v := make([][]float32, len(texts))
	for i, t := range texts {
		if t == "probe" || strings.Contains(t, "/3") {
			v[i] = []float32{1, 0}
		} else {
			v[i] = []float32{0, 1}
		}
	}
	return v, nil
}

func TestPassageBatchesOverlapAndFailTogether(t *testing.T) {
	for _, fail := range []int{0, 2, 3} {
		m := &overlapModel{started: make(chan struct{}), fail: fail}
		f := timedFetch(func(ctx context.Context, raw string) (web.Page, error) {
			if strings.HasSuffix(raw, "/3") {
				select {
				case <-ctx.Done():
					return web.Page{}, ctx.Err()
				case <-m.started:
				}
			}
			return web.Page{Text: "probe body at " + raw}, nil
		})
		opts := settings()
		opts.FetchTimeout = 500 * time.Millisecond
		s := New(fixedPages(4), f, m, nil, nil, opts)
		out, err := s.Search(t.Context(), SearchRequest{Query: "probe", Limit: 4})
		if err != nil || out.Timing.Fetched != 4 || len(m.batches) < 2 || len(m.batches[1]) != 3 || slices.Contains(out.Warnings, "embedding_unavailable") != (fail != 0) {
			t.Fatal(fail, err, out, m.batches)
		}
		if fail == 0 && (len(m.batches) != 3 || len(m.batches[2]) != 1 || !strings.HasSuffix(out.Results[0].URL, "/3")) {
			t.Fatal(out, m.batches)
		}
		if fail != 0 && !strings.HasSuffix(out.Results[0].URL, "/0") {
			t.Fatal("partial semantic ranking leaked after error", out)
		}
	}
}
