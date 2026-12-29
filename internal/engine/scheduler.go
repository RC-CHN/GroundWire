package engine

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

// One service instance has a fixed egress per provider. No request text,
// document URLs or proxy addresses are retained in the scheduler.
type sourceKey struct{ name, language string }
type health struct {
	samples, round                       int
	success, useful, speed, unique, body float64
}
type scheduler struct {
	mu    sync.Mutex
	stats map[sourceKey]health
}
type plan struct {
	quality float64
	delay   time.Duration
}

func smooth(a, b float64) float64 { return .8*a + .2*b }
func (s *Service) schedule(lang, mode string) []plan {
	plans := make([]plan, len(s.providers))
	if !s.opts.AdaptiveSources {
		return plans
	}
	h := &s.health
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stats == nil || len(h.stats) > 2048 {
		h.stats = map[sourceKey]health{}
	}
	order := make([]int, len(plans))
	for i, p := range s.providers {
		k := sourceKey{p.Name(), lang}
		v, ok := h.stats[k]
		if !ok {
			v = health{success: .75, useful: .75, speed: .75, unique: .5, body: .5}
		}
		v.round++
		h.stats[k] = v
		if v.samples >= 5 {
			plans[i].quality = math.Round((.3*v.success+.3*v.useful+.15*v.speed+.15*v.unique+.1*v.body)*1000) / 1000
		}
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return plans[order[i]].quality > plans[order[j]].quality })
	// Keep two independent providers instant. Run all on deep searches and
	// probe slow lanes periodically. All delayed calls share the same deadline.
	for pos, i := range order {
		v := h.stats[sourceKey{s.providers[i].Name(), lang}]
		if pos >= 2 && mode == "balanced" && v.samples >= 5 && v.round%8 != 0 &&
			plans[i].quality < .5 && plans[order[1]].quality >= .55 {
			plans[i].delay = min(s.opts.SourceTimeout/2, s.opts.SourceGrace+250*time.Millisecond)
		}
	}
	return plans
}

func (s *Service) observe(batches []batch, stats []SourceTiming, x intent) {
	if !s.opts.AdaptiveSources {
		return
	}
	keys := make([]map[string]bool, len(stats))
	counts := map[string]int{}
	for i := range stats {
		keys[i] = map[string]bool{}
		for _, hit := range batches[i].hits {
			u, e := web.URL(hit.URL)
			if e != nil {
				continue
			}
			k := web.Canonical(u)
			if !keys[i][k] {
				keys[i][k] = true
				counts[k]++
			}
		}
	}
	h := &s.health
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, t := range stats {
		if t.Status == "canceled" || t.Status == "cooldown" {
			continue
		}
		k := sourceKey{t.Name, t.Language}
		v, ok := h.stats[k]
		if !ok {
			continue
		}
		good, unique, okRate := 0, 0, 0.
		if t.Status == "ok" {
			okRate = 1
		}
		for _, hit := range batches[i].hits {
			text := hit.Title + " " + hit.Snippet
			if validHit(hit) && x.contextual(text) && coverage(x.tokens, text) >= .25 {
				good++
			}
		}
		for key := range keys[i] {
			if counts[key] == 1 {
				unique++
			}
		}
		v.success = smooth(v.success, okRate)
		v.useful = smooth(v.useful, float64(good)/float64(max(1, len(batches[i].hits))))
		v.speed = smooth(v.speed, okRate/(1+float64(t.MS)/1500))
		v.unique = smooth(v.unique, float64(unique)/float64(max(1, len(keys[i]))))
		v.samples++
		h.stats[k] = v
	}
}
func (s *Service) observeBodies(list []candidate) {
	if !s.opts.AdaptiveSources {
		return
	}
	h := &s.health
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range list {
		if c.FetchStatus == "canceled" {
			continue
		}
		for _, key := range c.routes {
			k := sourceKey{strings.TrimSuffix(key.name, ":moltskin"), key.language}
			if v, ok := h.stats[k]; ok {
				rate := 0.
				if c.page.Text != "" {
					rate = 1
				}
				v.body = smooth(v.body, rate)
				h.stats[k] = v
			}
		}
	}
}
