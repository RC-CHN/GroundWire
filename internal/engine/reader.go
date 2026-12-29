package engine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

type Service struct {
	providers []Provider
	fetch     Fetcher
	embed     Embedder
	rerank    Reranker
	store     Store
	opts      Options
	mu        sync.Mutex
	cache     map[string]web.Page
	health    scheduler
}

func New(p []Provider, f Fetcher, e Embedder, r Reranker, store Store, opts Options) *Service {
	return &Service{providers: p, fetch: f, embed: e, rerank: r, store: store, opts: opts, cache: make(map[string]web.Page)}
}

func (s *Service) read(ctx context.Context, raw, render, scope string) (web.Page, error) {
	return s.readAge(ctx, raw, render, scope, 0)
}
func (s *Service) readAge(ctx context.Context, raw, render, scope string, age time.Duration) (web.Page, error) {
	u, err := web.URL(raw)
	if err != nil {
		return web.Page{}, err
	}
	if render == "" {
		render = "auto"
	}
	if render != "http" && render != "auto" && render != "browser" {
		return web.Page{}, fmt.Errorf("%w: render must be auto, http or browser", ErrInput)
	}
	key := u.String()
	useCache := render == "auto" && scope == ""
	if useCache {
		s.mu.Lock()
		p, ok := s.cache[key]
		s.mu.Unlock()
		if ok && time.Since(p.Fetched) < s.opts.TTL && (age == 0 || time.Since(p.Fetched) < age) {
			return p, nil
		}
		if s.store != nil {
			c, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
			p, found, _ := s.store.Load(c, key)
			cancel()
			if found && (age == 0 || time.Since(p.Fetched) < age) {
				return p, nil
			}
		}
	}
	c, cancel := context.WithTimeout(ctx, s.opts.FetchTimeout)
	defer cancel()
	p, e := s.fetch.Fetch(c, key, render, scope)
	if e != nil {
		if c.Err() != nil {
			return web.Page{}, c.Err()
		}
		return web.Page{}, e
	}
	if useCache && s.opts.CacheEntries > 0 {
		s.mu.Lock()
		if len(s.cache) >= s.opts.CacheEntries {
			var oldest string
			for k, v := range s.cache {
				if oldest == "" || v.Fetched.Before(s.cache[oldest].Fetched) {
					oldest = k
				}
			}
			delete(s.cache, oldest)
		}
		s.cache[key] = p
		s.mu.Unlock()
	}
	return p, nil
}

func (s *Service) Extract(ctx context.Context, r PageRequest) (web.Page, error) {
	var t web.FetchTrace
	p, e := s.read(web.WithFetchTrace(ctx, &t), r.URL, r.Render, "")
	if e == nil && t != (web.FetchTrace{}) {
		p.Trace = &t
	}
	return p, e
}

func sameOriginLinks(p web.Page, scope string) []string {
	out := []string{}
	for _, link := range p.Links {
		if u, err := web.URL(link); err == nil && u.Scheme+"://"+u.Host == scope && u.String() != p.URL {
			out = append(out, u.String())
		}
	}
	return out
}

func (s *Service) Map(ctx context.Context, r PageRequest) (Mapping, error) {
	p, e := s.Extract(ctx, r)
	if e != nil {
		return Mapping{}, e
	}
	u, e := web.URL(p.URL)
	if e != nil {
		return Mapping{}, e
	}
	return Mapping{URL: p.URL, Links: sameOriginLinks(p, u.Scheme+"://"+u.Host)}, nil
}

func (s *Service) Crawl(ctx context.Context, r CrawlRequest) (CrawlResponse, error) {
	if r.Limit == 0 {
		r.Limit = 5
	}
	if r.Depth == 0 {
		r.Depth = 1
	}
	if r.Limit < 1 || r.Limit > 12 || r.Depth < 1 || r.Depth > 2 {
		return CrawlResponse{}, fmt.Errorf("%w: limit 1..12 and depth 1..2", ErrInput)
	}
	root, err := web.URL(r.URL)
	if err != nil {
		return CrawlResponse{}, err
	}
	scope := root.Scheme + "://" + root.Host
	type step struct {
		u     *url.URL
		depth int
	}
	queue := []step{{root, 0}}
	seen := map[string]bool{web.Canonical(root): true}
	out := CrawlResponse{Pages: []web.Page{}}
	// Count failed attempts too. Walk in breadth-first order, one request per
	// origin at a time, with no cross-site redirects or browser subrequests.
	for i := 0; i < len(queue) && i < r.Limit; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				out.Skipped += len(queue) - i
				return out, nil
			case <-time.After(250 * time.Millisecond):
			}
		}
		next := queue[i]
		p, e := s.read(ctx, next.u.String(), "http", scope)
		if e != nil {
			if i == 0 {
				return out, e
			}
			out.Skipped++
			continue
		}
		if next.depth < r.Depth {
			for _, v := range sameOriginLinks(p, scope) {
				if len(queue) >= r.Limit {
					break
				}
				u, _ := web.URL(v)
				key := web.Canonical(u)
				if !seen[key] {
					queue = append(queue, step{u, next.depth + 1})
					seen[key] = true
				}
			}
		}
		p.Links = nil
		p.Truncated = p.Truncated || len([]rune(p.Text)) > 10000
		p.Text = web.Clip(p.Text, 10000)
		out.Pages = append(out.Pages, p)
	}
	return out, nil
}

// PageText is the stable, query-independent representation persisted by
// the index. Bump the index version when changing this representation.
func PageText(p web.Page) string { return strings.TrimSpace(p.Title + "\n" + web.Clip(p.Text, 720)) }

func (s *Service) IndexPages(ctx context.Context, pages []web.Page) error {
	if s.store == nil || len(pages) == 0 {
		return nil
	}
	var vectors [][]float32
	var err error
	if s.embed != nil {
		texts := make([]string, len(pages))
		for i, p := range pages {
			texts[i] = PageText(p)
		}
		// Allow the lexical write to complete if the embedding service stalls.
		budget := s.opts.ModelTimeout
		if end, ok := ctx.Deadline(); ok && budget > 0 {
			budget = min(budget, time.Until(end)*3/4)
		}
		c := ctx
		if budget > 0 {
			var cancel context.CancelFunc
			c, cancel = context.WithTimeout(ctx, budget)
			defer cancel()
		}
		vectors, err = s.embed.Embed(c, texts)
		if err != nil {
			vectors = nil
		}
	}
	for i, p := range pages {
		var v []float32
		if len(vectors) == len(pages) {
			v = vectors[i]
		}
		if e := s.store.Save(ctx, p, v); e != nil {
			return errors.New("index save failed")
		}
	}
	return err
}
