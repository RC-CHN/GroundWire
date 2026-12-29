package engine

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RC-CHN/GroundWire/internal/web"
)

// The source still gets the user's original query. Operators and host names
// should not compete with its subject when selecting passages or reranking.
type intent struct {
	text         string
	tokens       []string
	sites        []string
	phrases      []string
	parts        []string
	alternatives bool
}

func parseIntent(q string) intent {
	var x intent
	var words []string
	quoted := false
	for _, part := range strings.Fields(q) {
		low := strings.ToLower(part)
		if !quoted && strings.HasPrefix(low, "site:") {
			host := strings.TrimSuffix(strings.TrimPrefix(low, "site:"), "/")
			if u, err := web.URL("https://" + host); err == nil && u.Path == "/" && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(host, "/?#@") {
				x.sites = append(x.sites, u.Hostname())
				continue
			}
		}
		if !quoted && part == "OR" {
			x.alternatives = true
			continue
		}
		if strings.Count(part, "\"")%2 == 1 {
			quoted = !quoted
		}
		words = append(words, strings.Trim(part, "\""))
	}
	x.text = web.Clean(strings.Join(words, " "))
	if x.text == "" {
		x.text = q
	}
	for i, p := range strings.Split(q, "\"") {
		if i%2 == 1 && len(p) > 1 {
			x.phrases = append(x.phrases, strings.ToLower(p))
		}
	}
	x.tokens = terms(x.text)
	x.parts = distinctParts(words)
	return x
}

// Count separate words in the request. A long CJK name may contribute
// many overlapping bigrams to coverage, but it is still only one part.
// Keep model numbers intact and ignore punctuation, exclusions and repeats.
func distinctParts(words []string) []string {
	var parts []string
	seen := make(map[string]bool)
	for _, w := range words {
		if strings.HasPrefix(w, "-") || w == "AND" || w == "NOT" {
			continue
		}
		w = strings.ToLower(strings.TrimFunc(w, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		}))
		if utf8.RuneCountInString(w) < 2 || seen[w] {
			continue
		}
		seen[w] = true
		parts = append(parts, w)
	}
	if len(parts) < 3 {
		return nil
	}
	return parts
}

// Match independent parts, not an acronym embedded in an unrelated word.
// Scripts without spaces between words still need substring matching.
func containsPart(lower, part string) bool {
	r, _ := utf8.DecodeRuneInString(part)
	if r >= utf8.RuneSelf {
		return strings.Contains(lower, part)
	}
	word := func(r rune) bool { return r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) }
	for off := 0; off < len(lower); {
		k := strings.Index(lower[off:], part)
		if k < 0 {
			return false
		}
		start := off + k
		off = start + len(part)
		left, _ := utf8.DecodeLastRuneInString(lower[:start])
		right, _ := utf8.DecodeRuneInString(lower[off:])
		if !word(left) && !word(right) {
			return true
		}
	}
	return false
}

func (x intent) partCount(text string) int {
	if len(x.parts) == 0 {
		return 0
	}
	lower := strings.ToLower(text)
	n := 0
	for _, part := range x.parts {
		if containsPart(lower, part) {
			n++
		}
	}
	return n
}

func (x intent) contextual(text string) bool {
	return len(x.parts) == 0 || x.alternatives || x.partCount(text) >= 2
}

// A batch dominated by the leading term with no multi-part hit is a
// poor signal of consensus. Do not reject translations or OR branches
// solely because they have little literal overlap.
func (x intent) assess(hits []Hit) (multi int, narrow bool) {
	if len(x.parts) == 0 {
		return 0, false
	}
	lead := terms(x.parts[0])[0]
	repeated := 0
	for _, h := range hits {
		text := h.Title + " " + h.Snippet
		if x.partCount(text) >= 2 {
			multi++
		} else if containsPart(strings.ToLower(text), lead) {
			repeated++
		}
	}
	return multi, !x.alternatives && multi == 0 && repeated >= 3 && repeated*2 >= len(hits)
}

// Check again after extraction. A page with more context, or a result
// corroborated by a healthy source, must survive a weak search snippet.
func (x intent) onlyLeading(c candidate, narrow map[string]bool) bool {
	if len(x.parts) == 0 || x.alternatives || len(c.Sources) == 0 {
		return false
	}
	for _, s := range c.Sources {
		if !narrow[strings.TrimSuffix(s, ":moltskin")] {
			return false
		}
	}
	text := strings.ToLower(c.Title + " " + c.Evidence)
	if !containsPart(text, terms(x.parts[0])[0]) {
		return false
	}
	for _, part := range x.parts[1:] {
		if containsPart(text, part) {
			return false
		}
	}
	return true
}

func (x intent) allows(raw string) bool {
	if len(x.sites) == 0 {
		return true
	}
	u, err := web.URL(raw)
	if err != nil {
		return false
	}
	for _, site := range x.sites {
		if u.Hostname() == site || strings.HasSuffix(u.Hostname(), "."+site) {
			return true
		}
	}
	return false
}

func (x intent) keep(hits []Hit) []Hit {
	if len(x.sites) == 0 {
		return hits
	}
	out := make([]Hit, 0, len(hits))
	for _, h := range hits {
		if x.allows(h.URL) {
			out = append(out, h)
		}
	}
	return out
}

// Rerank a bounded pool before spending the document budget. If the
// optional model is busy or absent, keep lexical and fusion order.
func (s *Service) preRank(ctx context.Context, x intent, list []candidate, budget int, timing *Timing) bool {
	if s.rerank == nil || len(list) <= budget {
		return true
	}
	start := time.Now()
	defer func() { timing.PreRank = time.Since(start).Milliseconds() }()
	pool := list[:min(len(list), max(12, budget*2))]
	if len(x.parts) > 0 {
		pool = list[:min(len(list), max(24, budget*2))]
	}
	docs := make([]string, len(pool))
	for i, c := range pool {
		docs[i] = c.Title + "\n" + web.Clip(c.Evidence, 300)
	}
	c, cancel := context.WithTimeout(ctx, min(s.opts.ModelTimeout, 1100*time.Millisecond))
	defer cancel()
	scores, err := s.rerank.Rank(c, x.text, docs)
	if err != nil || len(scores) != len(pool) {
		return false
	}
	for i := range pool {
		pool[i].Score = .6*pool[i].Score + .4*relative(scores, i)
	}
	sort.SliceStable(pool, func(i, j int) bool { return pool[i].Score > pool[j].Score })
	return true
}

func relative(scores []float64, i int) float64 {
	above := 0
	for _, score := range scores {
		if score > scores[i] {
			above++
		}
	}
	return 1 - float64(above)/float64(max(1, len(scores)-1))
}

func validHit(h Hit) bool {
	_, err := web.URL(h.URL)
	return err == nil
}

func preferSnippet(tokens []string, snippet, body string) bool {
	if utf8.RuneCountInString(snippet) < 40 {
		return false
	}
	a := coverage(tokens, snippet)
	if a < .45 {
		return false
	}
	b := coverage(tokens, body)
	return b == 0 || a > b+.25 || (utf8.RuneCountInString(body) < 32 && a > b)
}

// Select a contiguous excerpt after a long prefix of short navigation
// labels. Preserve a short title or table row if it contains query terms.
func trimMenu(tokens []string, text string) string {
	start, labels := 0, 0
	for start < len(text) && start < 1500 {
		line, _, more := strings.Cut(text[start:], "\n")
		clean := strings.TrimSpace(line)
		if !more || utf8.RuneCountInString(clean) > 15 || coverage(tokens, clean) > 0 {
			break
		}
		if clean != "" {
			labels++
		}
		start += len(line) + 1
	}
	if labels >= 6 && utf8.RuneCountInString(text[start:]) >= 100 {
		return text[start:]
	}
	return text
}

// Never expand an operator-bearing query. For a plain multi-keyword list,
// anchor a single alternate query on a long phrase or a product identifier.
func focusQuery(q string) string {
	words := strings.Fields(q)
	if len(words) < 3 || strings.ContainsAny(q, "\"“”:()|") {
		return ""
	}
	best, score := -1, 0
	for i, w := range words {
		if w == "OR" || w == "AND" || w == "NOT" || strings.HasPrefix(w, "-") || strings.HasPrefix(w, "+") {
			return ""
		}
		hasLetter, hasNumber, han := false, false, false
		for _, r := range w {
			hasLetter = hasLetter || unicode.IsLetter(r)
			hasNumber = hasNumber || unicode.IsDigit(r)
			han = han || unicode.Is(unicode.Han, r)
		}
		if !hasLetter || (hasNumber && han) {
			continue
		}
		n := utf8.RuneCountInString(w)
		if n < 3 || n > 32 {
			continue
		}
		if hasNumber {
			n += 16
		}
		if n > score {
			best, score = i, n
		}
	}
	if best < 0 {
		return ""
	}
	out := []string{"\"" + words[best] + "\""}
	for i, w := range words {
		if i != best {
			out = append(out, w)
		}
		if len(out) >= 5 {
			break
		}
	}
	return strings.Join(out, " ")
}

func weak(x intent, list []candidate) bool {
	if (len(x.tokens) < 5 && len(x.parts) == 0) || len(list) < 3 {
		return false
	}
	for _, c := range list {
		text := c.Title + " " + c.Evidence
		if coverage(x.tokens, text) >= .30 && x.contextual(text) {
			return false
		}
	}
	return true
}

// Use only an already successful provider, never a refused or empty page.
// Stay within the original source deadline and keep one vote per provider.
func (s *Service) refine(ctx context.Context, x intent, q, lang string, batches []batch, list []candidate, timing *Timing, start time.Time) []candidate {
	alt := focusQuery(q)
	remaining := s.opts.SourceTimeout - time.Since(start)
	if alt == "" || remaining < time.Second || ctx.Err() != nil {
		return list
	}
	for i, p := range s.providers {
		b := &batches[i]
		if b.err != nil || len(b.hits) < 3 {
			continue
		}
		at := time.Now()
		c, cancel := context.WithTimeout(ctx, min(remaining, 3500*time.Millisecond))
		hits, err := p.Search(c, alt, lang)
		cancel()
		timing.Refine = max(1, time.Since(at).Milliseconds())
		if err == nil {
			for _, h := range hits {
				text := h.Title + " " + h.Snippet
				if validHit(h) && x.allows(h.URL) && coverage(x.tokens, text) >= .30 && x.contextual(text) {
					b.hits = append(append([]Hit(nil), x.keep(hits)...), b.hits...)
					return fuse(batches)
				}
			}
		}
		break
	}
	return list
}
