package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RC-CHN/GroundWire/internal/web"
)

type batch struct {
	name   string
	weight float64
	hits   []Hit
	err    error
}

type candidate struct {
	Result
	page   web.Page
	spans  []passage
	match  *intent
	stamp  time.Time
	vec    []float32
	routes []sourceKey
}

// Merge only once per source, regardless of repeated URLs or tracking IDs.
func fuse(batches []batch) []candidate {
	byURL := map[string]int{}
	out := []candidate{}
	for _, b := range batches {
		seen := map[string]bool{}
		for i, hit := range b.hits {
			u, err := web.URL(hit.URL)
			if err != nil {
				continue
			}
			key := web.Canonical(u)
			if seen[key] {
				continue
			}
			seen[key] = true
			k, exists := byURL[key]
			if !exists {
				k = len(out)
				byURL[key] = k
				out = append(out, candidate{Result: Result{URL: u.String(), Kind: "snippet"}})
			}
			c := &out[k]
			if c.Published == "" && hit.Published != "" {
				c.Published = hit.Published
				c.DateSource = "index_or_feed"
			}
			if hit.Feed != "" {
				c.Feed = hit.Feed
			}
			if c.Title == "" {
				c.Title = web.Clip(web.Clean(hit.Title), 320)
			}
			if len(hit.Snippet) > len(c.Evidence) {
				c.Evidence = web.Clip(web.Clean(hit.Snippet), 700)
			}
			source := b.name
			if hit.Browser {
				source += ":moltskin"
			}
			c.Sources = append(c.Sources, source)
			c.Score += b.weight / float64(61+i)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 0 {
		top := out[0].Score
		for i := range out {
			out[i].Score /= top
		}
	}
	return out
}

func (s *Service) discover(ctx context.Context, q, mode, lang string, x intent, timing *Timing, d discovery) ([]candidate, []float32, []string, error) {
	start := time.Now()
	defer func() { timing.Discovery = time.Since(start).Milliseconds() }()
	batches := make([]batch, len(s.providers)+1)
	var wg sync.WaitGroup
	var queryVec []float32
	var embedFailed bool
	if d.sources == nil {
		d.sources = ctx
	}
	sourceCtx, finish := context.WithCancel(d.sources)
	defer finish()
	done := make(chan int, len(s.providers))
	timing.Sources = make([]SourceTiming, len(s.providers))
	plans := s.schedule(lang, mode)
	for i, p := range s.providers {
		wg.Go(func() {
			timeout := s.opts.SourceTimeout
			if mode == "fast" {
				timeout = min(timeout, 2200*time.Millisecond)
			}
			c, cancel := context.WithTimeout(sourceCtx, timeout)
			defer cancel()
			plan := plans[i]
			if plan.delay > 0 {
				select {
				case <-time.After(plan.delay):
				case <-c.Done():
				}
			}
			at := time.Now()
			var hits []Hit
			e := c.Err()
			if e == nil {
				hits, e = p.Search(c, q, lang)
			}
			stat := SourceTiming{Name: p.Name(), Language: lang, DelayMS: plan.delay.Milliseconds(), Quality: plan.quality, Status: "ok", MS: time.Since(at).Milliseconds(), Candidates: len(hits)}
			switch {
			case errors.Is(e, ErrCooldown):
				stat.Status = "cooldown"
			case e != nil && errors.Is(c.Err(), context.Canceled):
				stat.Status = "canceled"
			case e != nil && errors.Is(c.Err(), context.DeadlineExceeded):
				stat.Status = "timeout"
			case e != nil:
				stat.Status = "unavailable"
			case len(hits) == 0:
				stat.Status = "empty"
			case hits[0].Browser:
				stat.Via = "moltskin"
			default:
				stat.Via = "http"
			}
			kept := x.keep(hits)
			weight := p.Weight()
			if plan.quality > 0 {
				weight *= .75 + .4*plan.quality
			}
			if e == nil {
				stat.MultiPart, stat.Narrow = x.assess(kept)
				if stat.Narrow {
					weight *= .25
				}
			}
			timing.Sources[i] = stat
			batches[i] = batch{p.Name(), weight, kept, e}
			done <- i
			d.show(batches[i], lang, x)
		})
	}
	wg.Go(func() {
		if d.preview != nil && s.store != nil && mode != "fast" && s.embed != nil && d.modelQuery != "" {
			wg.Go(func() {
				c, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
				defer cancel()
				hits, e := s.store.Find(c, x.text, nil, 5)
				d.show(batch{"local", .94, x.keep(hits), e}, lang, x)
			})
		}
		if s.embed != nil && mode != "fast" && d.modelQuery != "" {
			c, cancel := context.WithTimeout(ctx, s.opts.ModelTimeout)
			at := time.Now()
			vectors, err := s.embed.Embed(c, []string{d.modelQuery})
			timing.QueryEmbed = time.Since(at).Milliseconds()
			cancel()
			if err == nil && len(vectors) == 1 {
				queryVec = vectors[0]
			} else {
				embedFailed = true
			}
		}
		if s.store != nil {
			c, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			defer cancel()
			hits, e := s.store.Find(c, x.text, queryVec, 10)
			batches[len(s.providers)] = batch{"local", .94, x.keep(hits), e}
			if mode == "fast" || s.embed == nil || d.modelQuery == "" || len(queryVec) > 0 {
				d.show(batches[len(s.providers)], lang, x)
			}
		}
	})
	// Only shorten the remaining wait when a provider has already
	// supplied a plausible, usable set. Never shorten deep searches.
	if mode == "balanced" && s.opts.SourceGrace > 0 {
		var grace, undated <-chan time.Time
	waitSources:
		for range s.providers {
			select {
			case i := <-done:
				b := batches[i]
				if grace != nil || b.err != nil || len(b.hits) < 3 {
					continue
				}
				for _, h := range b.hits {
					text := h.Title + " " + h.Snippet
					if h.Snippet == "" || coverage(x.tokens, text) < .45 || !x.contextual(text) || !validHit(h) {
						continue
					}
					if d.window.bounded() || d.window.span > 0 {
						stamp := d.window.parse(h.Published)
						if stamp.IsZero() {
							stamp = d.window.infer(h.Snippet, true)
						}
						if !d.window.accepts(stamp) {
							continue
						}
						// A missing date can be resolved by fetching. Give other
						// providers a longer chance to supply a dated result.
						if stamp.IsZero() {
							if undated == nil {
								if d.onUseful != nil {
									d.onUseful()
								}
								undated = time.After(2 * s.opts.SourceGrace)
							}
							continue
						}
						if d.window.span > 0 && (d.window.now.Sub(stamp) > d.window.span || stamp.After(d.window.now.Add(5*time.Minute))) {
							continue
						}
					}
					if d.onUseful != nil {
						d.onUseful()
					}
					grace = time.After(s.opts.SourceGrace)
					break
				}
			case <-undated:
				finish()
				break waitSources
			case <-grace:
				finish()
				break waitSources
			case <-ctx.Done():
				break waitSources
			}
		}
	}
	wg.Wait()
	s.observe(batches, timing.Sources, x)
	var warnings []string
	if embedFailed {
		warnings = append(warnings, "embedding_unavailable")
	}
	ok := false
	for i, b := range batches {
		if b.name == "" {
			continue
		}
		if b.err != nil {
			warnings = append(warnings, b.name+"_unavailable")
			continue
		}
		if i < len(s.providers) || len(b.hits) > 0 || len(s.providers) == 0 {
			ok = true
		}
	}
	if !ok {
		return nil, nil, warnings, ErrSources
	}
	list := fuse(batches)
	if mode != "fast" && weak(x, list) {
		if s.opts.QueryRefinement {
			list = s.refine(d.sources, x, q, lang, batches, list, timing, start)
		}
		if weak(x, list) {
			warnings = append(warnings, "low_term_overlap")
		}
	}
	timing.Candidates = len(list)
	preferScript(list, lang)
	if mode != "fast" || len(x.tokens) > 1 {
		prioritize(list, x)
	}
	return list, queryVec, warnings, nil
}

func (s *Service) Search(ctx context.Context, r SearchRequest) (Response, error) {
	return s.SearchStream(ctx, r, nil)
}

// SearchStream shares the full pipeline with Search and serializes preview callbacks.
func (s *Service) SearchStream(ctx context.Context, r SearchRequest, preview func(Preview) error) (Response, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var send report
	if preview != nil {
		var mu sync.Mutex
		posted := map[string]bool{}
		send = func(p Preview) {
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			key := p.Language
			if p.Results[0].Sources[0] == "local" {
				key += ":local"
			}
			if posted[key] {
				return
			}
			posted[key] = true
			if r.Limit > 0 {
				p.Results = p.Results[:min(len(p.Results), r.Limit)]
			}
			if preview(p) != nil {
				cancel()
			}
		}
	}
	start := time.Now()
	q := web.Clean(r.Query)
	r.Query = q
	if r.Limit == 0 {
		r.Limit = 5
	}
	if r.Mode == "" {
		r.Mode = "balanced"
	}
	if q == "" || utf8.RuneCountInString(q) > 512 || r.Limit < 1 || r.Limit > 10 {
		return Response{}, fmt.Errorf("%w: query 1..512 characters, limit 1..10", ErrInput)
	}
	budget := min(r.Limit+2, 8)
	switch r.Mode {
	case "fast":
		budget = 0
	case "balanced":
	case "deep":
		budget = min(r.Limit*2+3, 14)
	default:
		return Response{}, fmt.Errorf("%w: unknown search mode", ErrInput)
	}
	if r.Language == "" {
		r.Language = s.opts.Language
	}
	lang, err := web.Language(r.Language)
	if err != nil {
		return Response{}, fmt.Errorf("%w: language must be a BCP 47 tag", ErrInput)
	}
	x := parseIntent(q)
	out := Response{Query: q, Mode: r.Mode, Language: lang, Results: []Result{}}
	w, e := parseWindow(r, start)
	if e != nil {
		return out, e
	}
	d := discovery{window: w, preview: send, start: start, modelQuery: x.text}
	list, qv, e := s.collect(ctx, r, lang, &out, d)
	if e != nil {
		return out, e
	}
	if budget > 0 && len(list) > 0 {
		if !s.preRank(ctx, x, list, budget, &out.Timing) {
			out.Warnings = append(out.Warnings, "pre_rank_unavailable")
		}
		if !s.opts.DisableDiversity {
			diversify(list, budget, false)
		}
		cut := min(len(list), max(budget, r.Limit))
		reserve := list[cut:min(len(list), cut+r.Limit)]
		list = list[:cut]
		semantic := s.fetchCandidates(ctx, x, qv, list, r.Mode == "balanced", r.Limit, &out.Timing, w)
		s.observeBodies(list)
		pages := make([]web.Page, 0, len(list))
		for i := range list {
			if list[i].page.Text != "" {
				pages = append(pages, list[i].page)
			}
		}
		out.Timing.Fetched = len(pages)
		if len(pages) < len(list) {
			out.Warnings = append(out.Warnings, "partial_extraction")
		}
		if len(qv) > 0 && !semantic {
			out.Warnings = append(out.Warnings, "embedding_unavailable")
		}
		out.Warnings = append(out.Warnings, s.rank(ctx, x, semantic, list, &out.Timing)...)
		w.prioritize(list, true)
		// When filtering or exact duplicates deplete the requested rows,
		// permit a relevant unexpanded snippet to fill an empty position.
		// Keep its score below every ranked candidate.
		floor := list[len(list)-1].Score
		for _, c := range reserve {
			match := c.intentFor(x)
			text := c.Title + " " + c.Evidence
			if c.Evidence != "" && match.contextual(text) && coverage(match.tokens, text) >= .45 {
				c.Score = min(c.Score, floor*.35)
				c.FetchStatus = "budget"
				list = append(list, c)
			}
		}
		if s.store != nil && len(pages) > 0 {
			idx, stop := context.WithTimeout(ctx, s.opts.ModelTimeout)
			if err := s.IndexPages(idx, pages); err != nil {
				out.Warnings = append(out.Warnings, "partial_index")
			}
			stop()
		}
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	s.selectResults(list, w, x, r.Limit, &out)
	out.ElapsedMS = time.Since(start).Milliseconds()
	return out, nil
}

func terms(q string) []string {
	var out []string
	var prev rune
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	for _, c := range strings.ToLower(q) {
		if unicode.Is(unicode.Han, c) {
			flush()
			if prev != 0 {
				out = append(out, string([]rune{prev, c}))
			}
			prev = c
		} else {
			prev = 0
			if unicode.IsLetter(c) || unicode.IsDigit(c) {
				word.WriteRune(c)
			} else {
				flush()
			}
		}
	}
	flush()
	if len(out) == 0 {
		return []string{strings.ToLower(q)}
	}
	return out[:min(len(out), 48)]
}

type passage struct {
	body              string
	score, similarity float64
}

func coverage(tokens []string, text string) float64 {
	lower := strings.ToLower(text)
	hits := 0
	for _, word := range tokens {
		if strings.Contains(lower, word) {
			hits++
		}
	}
	return float64(hits) / float64(max(1, len(tokens)))
}

// Spend extraction slots on likely matches. Provider rank and cross-source
// agreement remain the main signal, even when a snippet is missing.
func prioritize(list []candidate, x intent) {
	for i := range list {
		c := &list[i]
		text := strings.ToLower(c.Title + " " + c.Evidence)
		c.Score *= .7 + .3*coverage(x.tokens, text)
		if len(x.tokens) > 1 && strings.EqualFold(web.Clean(c.Title), x.text) {
			c.Score *= 1.32
		}
		if len(x.parts) > 0 && !x.alternatives {
			c.Score *= .70 + .30*float64(min(3, x.partCount(text)))/3
		}
		for _, phrase := range x.phrases {
			if strings.Contains(text, phrase) {
				c.Score *= 1.12
				break
			}
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Score > list[j].Score })
}

// Keep literal windows of the source. Overlap prevents losing an answer at
// the boundary, then lexical filtering bounds the amount sent to the GPU.
func passages(tokens []string, text string) []passage {
	text = trimMenu(tokens, text)
	chars := []rune(text)
	var all []passage
	for i := 0; i < len(chars); i += 500 {
		end := min(i+650, len(chars))
		body := strings.TrimSpace(string(chars[i:end]))
		all = append(all, passage{body: body, score: coverage(tokens, body)})
		if end == len(chars) {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	return all[:min(len(all), 2)]
}

func (s *Service) rank(ctx context.Context, x intent, semantic bool, list []candidate, timing *Timing) []string {
	var warnings []string
	docs := make([]string, len(list))
	for i := range list {
		var best passage
		for _, p := range list[i].spans {
			if semantic {
				p.score = .5*p.score + .5*p.similarity
			}
			if best.body == "" || p.score > best.score {
				best = p
			}
		}
		if list[i].page.Text != "" {
			list[i].Evidence = best.body
		}
		list[i].Score = .46*list[i].Score + .5*best.score
		if list[i].page.Text != "" {
			list[i].Score += .04
		}
		docs[i] = list[i].Title + "\n" + best.body
	}
	if s.rerank != nil {
		at := time.Now()
		c, cancel := context.WithTimeout(ctx, s.opts.ModelTimeout)
		scores, e := s.rerank.Rank(c, x.text, docs)
		cancel()
		timing.Rerank = time.Since(at).Milliseconds()
		if e != nil || len(scores) != len(docs) {
			warnings = append(warnings, "rerank_unavailable")
		} else {
			// Use rank, not a provider-specific score scale. Ties stay tied.
			for i := range scores {
				// Explicit support in the passage matters even when an
				// attractive title would get the best model rank.
				list[i].Score = .36*list[i].Score + .44*relative(scores, i) + .20*coverage(list[i].intentFor(x).tokens, list[i].Evidence)
			}
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Score > list[j].Score })
	return warnings
}

func documentStatus(p web.Page, err error, x intent) string {
	switch {
	case err != nil:
		return web.FailureCode(err)
	case p.Text == "" || !x.allows(p.URL):
		return "unusable"
	default:
		return p.Via
	}
}
