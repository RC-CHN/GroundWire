package engine

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/RC-CHN/GroundWire/internal/web"
)

// Settle the candidate once. Snippets remain available for every fetch
// failure, including cancellation. Only accepted bodies can start a grace period.
func (c *candidate) prepare(x intent, p web.Page, err error) string {
	status := documentStatus(p, err, x)
	if err == nil && p.Text != "" && x.allows(p.URL) {
		if preferSnippet(x.tokens, c.Evidence, p.Text) {
			status = "snippet"
		} else {
			c.page = p
			if p.Title != "" {
				c.Title = p.Title
			}
			c.URL, c.Kind = p.URL, p.Via
			if p.Published != "" {
				c.Published = p.Published
				c.DateSource = "page"
			}
			c.Modified, c.EventTime, c.Citations, c.Publisher = p.Modified, p.EventTime, p.Citations, p.Publisher
			if p.Feed != "" {
				c.Feed = p.Feed
			}
			c.FetchedAt = p.Fetched.Format(time.RFC3339)
		}
	}
	text := c.page.Text
	if text == "" {
		text = c.Evidence
	}
	if text == "" {
		text = c.Title
	}
	c.spans = passages(x.tokens, text)
	c.FetchStatus = status
	return status
}

type embeddingBatch struct {
	start, end time.Time
	ok         bool
}

// Only finalized candidates enter a batch. A failed batch invalidates all
// semantic scores for the request so lexical and semantic scores never mix
// across candidates with different model availability.
func (s *Service) scoreBatch(ctx context.Context, qv []float32, group []*candidate, budget time.Duration) embeddingBatch {
	var inputs []string
	for _, c := range group {
		for _, span := range c.spans {
			inputs = append(inputs, c.Title+"\n"+span.body)
		}
	}
	if len(inputs) == 0 {
		return embeddingBatch{ok: true}
	}
	if budget <= 0 || ctx.Err() != nil {
		return embeddingBatch{}
	}
	b := embeddingBatch{start: time.Now()}
	call, cancel := context.WithTimeout(ctx, budget)
	vectors, err := s.embed.Embed(call, inputs)
	cancel()
	b.end = time.Now()
	if err != nil || len(vectors) != len(inputs) {
		return b
	}
	i := 0
	for _, c := range group {
		for j := range c.spans {
			v := vectors[i]
			i++
			if len(v) != len(qv) {
				return b
			}
			var sim float64
			for k, value := range v {
				sim += float64(value) * float64(qv[k])
			}
			if j == 0 {
				c.vec = v
			}
			c.spans[j].similarity = max(0., min(1., sim))
		}
	}
	b.ok = true
	return b
}

// fetchCandidates streams completion events while keeping the list and
// indexing order fixed. The parent context governs embeddings independently
// of the shorter fetch context. A canceled fetch still releases its tab.
func (s *Service) fetchCandidates(ctx context.Context, x intent, qv []float32, list []candidate, balanced bool, limit int, timing *Timing, w window) bool {
	wait := s.opts.FetchTimeout
	if balanced && s.opts.BalancedFetch > 0 {
		wait = min(wait, s.opts.BalancedFetch)
	}
	at := time.Now()
	fetch, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	type result struct {
		index   int
		page    web.Page
		err     error
		elapsed time.Duration
	}
	done := make(chan result, len(list))
	timing.Documents = make([]DocumentTiming, len(list))
	age := time.Duration(0)
	if w.span > 0 {
		age = s.opts.FreshCacheTTL
		if age == 0 {
			age = time.Minute
		}
		age = min(age, w.span)
	}
	traces := make([]web.FetchTrace, len(list))
	for i := range list {
		go func(i int, raw string) {
			p, err := s.readAge(web.WithFetchTrace(fetch, &traces[i]), raw, "auto", "", age)
			done <- result{i, p, err, time.Since(at)}
		}(i, list[i].URL)
	}

	var timer *time.Timer
	var stop <-chan time.Time
	useful := make(map[string]bool)
	strong := false
	var running chan embeddingBatch
	ready := make([]*candidate, 0, len(list))
	bodies := 0
	for n := 0; n < len(list); {
		select {
		case <-stop:
			stop = nil
			if fetch.Err() == nil {
				timing.FetchCutShort = true
				cancel()
			}
		case r := <-done:
			n++
			c := &list[r.index]
			match := c.intentFor(x)
			status := c.prepare(match, r.page, r.err)
			w.annotate(c)
			timing.Documents[r.index] = DocumentTiming{FetchTrace: traces[r.index], Status: status, MS: r.elapsed.Milliseconds()}
			ready = append(ready, c)
			if c.page.Text != "" {
				bodies++
			}
			if !balanced || n == len(list) || fetch.Err() != nil {
				continue
			}

			// Count distinct, substantive excerpts, not duplicate mirrors,
			// titles, snippets or pages that happen to match in the menus.
			if s.opts.FetchGrace > 0 && timer == nil && w.accepts(c.stamp) && (w.span == 0 || !c.stamp.IsZero() && w.now.Sub(c.stamp) <= w.span && !c.stamp.After(w.now.Add(5*time.Minute))) && c.page.Text != "" && len(c.spans) > 0 {
				best := c.spans[0]
				if best.score >= .25 && utf8.RuneCountInString(best.body) >= 80 && match.contextual(c.Title+" "+best.body) {
					useful[web.Clean(best.body)] = true
					strong = strong || best.score >= .4
				}
				if strong && len(useful) >= min(limit, 2) {
					grace := s.opts.FetchGrace
					// Give even a fast first pair a second window for slow pages.
					if grace < wait/2 {
						delay := max(grace, 2*grace-time.Since(at))
						timer = time.NewTimer(delay)
						stop = timer.C
					}
				}
			}
			// Limit to one in-flight batch and one final batch. Every
			// passage is embedded at most once, without increasing the
			// total time budget for the model.
			if len(qv) > 0 && running == nil && bodies >= 2 && n >= 3 {
				running = make(chan embeddingBatch, 1)
				go func(group []*candidate) { running <- s.scoreBatch(ctx, qv, group, s.opts.ModelTimeout) }(ready)
				ready = nil
			}
		}
	}
	if timer != nil {
		timer.Stop()
	}
	cancel()
	end := time.Now()
	timing.Fetch = end.Sub(at).Milliseconds()
	if len(qv) == 0 {
		return false
	}
	var used time.Duration
	if running != nil {
		b := <-running
		used = b.end.Sub(b.start)
		timing.PassageEmbed = used.Milliseconds()
		timing.EmbedOverlap = max(0, min(used, end.Sub(b.start)).Milliseconds())
		if !b.ok {
			return false
		}
	}
	b := s.scoreBatch(ctx, qv, ready, s.opts.ModelTimeout-used)
	timing.PassageEmbed = (used + b.end.Sub(b.start)).Milliseconds()
	return b.ok
}
