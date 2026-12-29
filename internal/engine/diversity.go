package engine

import (
	"crypto/sha256"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/RC-CHN/GroundWire/internal/web"
	"golang.org/x/net/publicsuffix"
)

func domain(raw string) string {
	u, e := web.URL(raw)
	if e != nil {
		return ""
	}
	host, e := publicsuffix.EffectiveTLDPlusOne(u.Hostname())
	if e != nil {
		return u.Hostname()
	}
	return host
}

// Five-rune shingles work on mixed scripts. Compare bounded literal excerpts,
// and never hard-merge on similarity, changes can be a single negation.
func shingles(text string) map[string]bool {
	if utf8.RuneCountInString(text) < 60 {
		return nil
	}
	r := []rune(strings.ToLower(web.Clean(web.Clip(text, 700))))
	words := make(map[string]bool, len(r))
	for i := 5; i <= len(r); i++ {
		words[string(r[i-5:i])] = true
	}
	return words
}
func overlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return 2 * float64(n) / float64(len(a)+len(b))
}
func closeVectors(a, b []float32) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	var sim float64
	for i := range a {
		sim += float64(a[i]) * float64(b[i])
	}
	return sim > .94
}

// Greedy soft diversity over the fetch window or the final visible rows.
// Keys and penalties are temporary and don't modify the relevance scores.
func diversify(list []candidate, limit int, semantic bool) {
	if len(list) < 2 {
		return
	}
	type feature struct {
		host    string
		words   map[string]bool
		penalty float64
	}
	f := make([]feature, len(list))
	for i, c := range list {
		f[i] = feature{domain(c.URL), shingles(c.Evidence), 1}
	}
	languages := map[string]bool{}
	top := 0.
	for _, c := range list {
		top = max(top, c.Score)
	}
	for i := 0; i < min(limit, len(list)); i++ {
		best, value := i, -math.MaxFloat64
		for j := i; j < len(list); j++ {
			score := list[j].Score * f[j].penalty
			if i > 0 && slices.ContainsFunc(list[j].MatchedLanguages, func(l string) bool { return !languages[l] }) {
				score *= 1.12
				// Leave room for a relevant translated result even when
				// the model strongly prefers the original query script.
				c := list[j]
				if c.match != nil && c.Score >= .4*top && f[j].penalty >= .75 {
					text := c.Title + " " + c.Evidence
					if c.match.contextual(text) && coverage(c.match.tokens, text) >= .45 {
						score += top
					}
				}
			}
			if score > value {
				best, value = j, score
			}
		}
		list[i], list[best] = list[best], list[i]
		f[i], f[best] = f[best], f[i]
		c := list[i]
		for _, l := range c.MatchedLanguages {
			languages[l] = true
		}
		for j := i + 1; j < len(list); j++ {
			other := list[j]
			similarity := overlap(f[i].words, f[j].words)
			switch {
			case similarity > .80 || similarity > .50 && semantic && closeVectors(c.vec, other.vec):
				f[j].penalty = min(f[j].penalty, .55)
			case len(c.Citations) > 0 && slices.ContainsFunc(other.Citations, func(link string) bool { return slices.Contains(c.Citations, link) }):
				f[j].penalty = min(f[j].penalty, .76)
			case f[i].host == f[j].host:
				f[j].penalty = min(f[j].penalty, .90)
			}
		}
	}
}

func (s *Service) selectResults(list []candidate, w window, x intent, limit int, out *Response) {
	narrow := map[sourceKey]bool{}
	for _, t := range out.Timing.Sources {
		narrow[sourceKey{t.Name, t.Language}] = t.Narrow
	}
	seen := map[string]int{}
	copies := map[[32]byte]int{}
	kept := list[:0]
	excluded, suppressed := 0, false
	for _, c := range list {
		if strings.TrimSpace(c.Evidence) == "" {
			continue
		}
		if !w.accepts(c.stamp) {
			excluded++
			continue
		}
		if len(c.routes) > 0 && !slices.ContainsFunc(c.routes, func(k sourceKey) bool { return !narrow[sourceKey{strings.TrimSuffix(k.name, ":moltskin"), k.language}] }) {
			names := map[string]bool{}
			for _, n := range c.Sources {
				names[strings.TrimSuffix(n, ":moltskin")] = true
			}
			if c.intentFor(x).onlyLeading(c, names) {
				suppressed = true
				continue
			}
		}
		u, e := web.URL(c.URL)
		if e != nil {
			continue
		}
		urlKey := web.Canonical(u)
		idx, dup := seen[urlKey]
		if !dup && !s.opts.DisableDiversity {
			body := c.page.Text
			if c.Kind == "snippet" {
				body = c.Evidence
			}
			if utf8.RuneCountInString(body) >= 100 {
				// Include title for summaries and truncated texts: one shared
				// quotation is insufficient to identify the underlying article.
				if c.Kind == "snippet" || c.page.Truncated {
					body = c.Title + " " + body
				}
				hash := sha256.Sum256([]byte(web.Clean(body)))
				idx, dup = copies[hash]
				if !dup {
					copies[hash] = len(kept)
				}
			}
		}
		if dup {
			rep := &kept[idx]
			if c.URL != rep.URL && len(rep.AlsoAt) < 8 {
				rep.AlsoAt = union(rep.AlsoAt, []string{c.URL})
			}
			rep.MatchedLanguages = union(rep.MatchedLanguages, c.MatchedLanguages)
			seen[urlKey] = idx
			continue
		}
		seen[urlKey] = len(kept)
		kept = append(kept, c)
	}
	if !s.opts.DisableDiversity {
		semantic := !slices.Contains(out.Warnings, "embedding_unavailable")
		diversify(kept, limit, semantic)
	}
	for _, c := range kept[:min(limit, len(kept))] {
		c.Score = math.Round(c.Score*1e6) / 1e6
		out.Results = append(out.Results, c.Result)
	}
	if excluded > 0 {
		out.Warnings = append(out.Warnings, "publication_window_filtered")
	}
	if suppressed {
		out.Warnings = append(out.Warnings, "partial_query_match")
	}
}
