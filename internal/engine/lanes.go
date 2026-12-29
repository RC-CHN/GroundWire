package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RC-CHN/GroundWire/internal/web"
)

type lane struct {
	lang, q string
	x       intent
}

func lanes(r SearchRequest, lang string) ([]lane, error) {
	if len(r.SearchLanguages) > 3 || len(r.Translations) > 3 {
		return nil, fmt.Errorf("%w: at most three search locales", ErrInput)
	}
	translations := map[string]string{}
	for k, q := range r.Translations {
		tag, e := web.Language(k)
		q = web.Clean(q)
		if e != nil || strings.TrimSpace(k) == "" || q == "" || utf8.RuneCountInString(q) > 512 || translations[tag] != "" {
			return nil, fmt.Errorf("%w: invalid translations", ErrInput)
		}
		translations[tag] = q
	}
	locales := r.SearchLanguages
	if len(locales) == 0 {
		locales = []string{lang}
	}
	base := parseIntent(r.Query)
	seen := map[string]bool{}
	var out []lane
	for _, raw := range locales {
		tag, e := web.Language(raw)
		if e != nil || strings.TrimSpace(raw) == "" || seen[tag] {
			return nil, fmt.Errorf("%w: invalid or repeated search language", ErrInput)
		}
		seen[tag] = true
		q := translations[tag]
		delete(translations, tag)
		if q == "" {
			q = r.Query
		}
		x := parseIntent(q)
		// Never widen a site restriction when using a translation.
		if len(base.sites) > 0 {
			if !slices.Equal(x.sites, base.sites) {
				if len(x.sites) > 0 {
					return nil, fmt.Errorf("%w: conflicting translated site filters", ErrInput)
				}
				// Preserve the restriction in the upstream query too.
				q += " site:" + strings.Join(base.sites, " OR site:")
				if utf8.RuneCountInString(q) > 512 {
					return nil, fmt.Errorf("%w: translated query with site filters exceeds 512 characters", ErrInput)
				}
			}
			x.sites = base.sites
		}
		out = append(out, lane{tag, q, x})
	}
	if len(translations) > 0 {
		return nil, fmt.Errorf("%w: translation outside search_languages", ErrInput)
	}
	return out, nil
}

type Preview struct {
	Language  string   `json:"language"`
	Results   []Result `json:"results"`
	ElapsedMS int64    `json:"elapsed_ms"`
}
type report func(Preview)
type discovery struct {
	window     window
	preview    report
	start      time.Time
	modelQuery string
	sources    context.Context
	onUseful   func()
}

func (d discovery) show(b batch, lang string, x intent) {
	if d.preview == nil || b.err != nil || len(b.hits) == 0 {
		return
	}
	list := fuse([]batch{b})
	prioritize(list, x)
	d.window.prioritize(list, false)
	var results []Result
	for _, c := range list {
		if c.Evidence == "" || !d.window.accepts(c.stamp) || !x.contextual(c.Title+" "+c.Evidence) {
			continue
		}
		c.MatchedLanguages = []string{lang}
		results = append(results, c.Result)
		if len(results) == 3 {
			break
		}
	}
	if len(results) > 0 {
		d.preview(Preview{lang, results, time.Since(d.start).Milliseconds()})
	}
}

func (c candidate) intentFor(fallback intent) intent {
	if c.match != nil {
		return *c.match
	}
	return fallback
}
func union(a, b []string) []string {
	for _, v := range b {
		if !slices.Contains(a, v) {
			a = append(a, v)
		}
	}
	return a
}

func (s *Service) collect(ctx context.Context, r SearchRequest, lang string, out *Response, d discovery) ([]candidate, []float32, error) {
	branches, e := lanes(r, lang)
	if e != nil {
		return nil, nil, e
	}
	type response struct {
		list     []candidate
		qv       []float32
		warnings []string
		err      error
		timing   Timing
	}
	// Give slower translations additional time, but once one locale has
	// usable evidence, bound the wait for all remaining web requests.
	// The shared deadline never cancels the local index or model calls.
	if len(branches) > 1 && r.Mode == "balanced" && s.opts.SourceGrace > 0 && s.opts.SourceGrace < s.opts.SourceTimeout/3 {
		var cancel context.CancelFunc
		d.sources, cancel = context.WithCancel(ctx)
		defer cancel()
		var deadline *time.Timer
		d.onUseful = sync.OnceFunc(func() { deadline = time.AfterFunc(3*s.opts.SourceGrace, cancel) })
		defer func() {
			if deadline != nil {
				deadline.Stop()
			}
		}()
	}
	answers := make([]response, len(branches))
	var wg sync.WaitGroup
	start := time.Now()
	for i, b := range branches {
		wg.Go(func() {
			a := &answers[i]
			local := d
			if i > 0 {
				local.modelQuery = ""
			}
			a.list, a.qv, a.warnings, a.err = s.discover(ctx, b.q, r.Mode, b.lang, b.x, &a.timing, local)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	t := &out.Timing
	t.Discovery = time.Since(start).Milliseconds()
	var list []candidate
	byURL := map[string]int{}
	healthy := false
	for i, a := range answers {
		b := &branches[i]
		t.Sources = append(t.Sources, a.timing.Sources...)
		t.QueryEmbed = max(t.QueryEmbed, a.timing.QueryEmbed)
		t.Refine = max(t.Refine, a.timing.Refine)
		out.Warnings = union(out.Warnings, a.warnings)
		if a.err != nil {
			if !errors.Is(a.err, ErrSources) {
				return nil, nil, a.err
			}
			out.Warnings = union(out.Warnings, []string{"language_unavailable:" + b.lang})
			continue
		}
		healthy = true
		for _, c := range a.list {
			c.match = &b.x
			c.MatchedLanguages = []string{b.lang}
			for _, name := range c.Sources {
				c.routes = append(c.routes, sourceKey{name, b.lang})
			}
			u, _ := web.URL(c.URL)
			key := web.Canonical(u)
			if idx, ok := byURL[key]; ok {
				old := &list[idx]
				// Overlapping locales don't earn additional provider votes.
				if (c.Score > old.Score && (c.Evidence != "" || old.Evidence == "")) || old.Evidence == "" && c.Evidence != "" {
					*old, c = c, *old
				}
				old.MatchedLanguages = union(old.MatchedLanguages, c.MatchedLanguages)
				old.Sources = union(old.Sources, c.Sources)
				old.routes = append(old.routes, c.routes...)
				if old.Feed == "" {
					old.Feed = c.Feed
				}
				if old.Published == "" {
					old.Published, old.DateSource = c.Published, c.DateSource
				}
				continue
			}
			byURL[key] = len(list)
			list = append(list, c)
		}
	}
	if !healthy {
		return nil, nil, ErrSources
	}
	t.Candidates = len(list)
	if len(branches) > 1 {
		sort.SliceStable(list, func(i, j int) bool { return list[i].Score > list[j].Score })
		preferScript(list, lang)
	}
	d.window.prioritize(list, false)
	return list, answers[0].qv, nil
}
