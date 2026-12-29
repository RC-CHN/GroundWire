package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/temoto/robotstxt"
)

type Renderer interface {
	Render(context.Context, *url.URL) (Page, error)
}

type rule struct {
	data  *robotstxt.RobotsData
	until time.Time
}

type ruleLoad struct {
	done  chan struct{}
	rules rule
	err   error
}

type Fetcher struct {
	client             *http.Client
	browser, alternate Renderer
	adaptive           bool
	staticUntil        map[string]time.Time
	ua                 string
	language           string
	browserFirst       bool
	slots              chan struct{}
	mu                 sync.Mutex
	robots             map[string]rule
	loads              map[string]*ruleLoad
}

type FetchOptions struct {
	UserAgent, Language    string
	BrowserFirst, Adaptive bool
	Alternate              Renderer
	Parallel               int
}

func NewFetcher(c *http.Client, b Renderer, opts FetchOptions) *Fetcher {
	return &Fetcher{client: c, ua: opts.UserAgent, language: opts.Language,
		alternate: opts.Alternate, adaptive: opts.Adaptive, staticUntil: make(map[string]time.Time),
		browser: b, browserFirst: opts.BrowserFirst, slots: make(chan struct{}, opts.Parallel), robots: map[string]rule{}, loads: make(map[string]*ruleLoad)}
}

func Read(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, ErrContent
	}
	return b, nil
}

func (f *Fetcher) request(ctx context.Context, target string) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err == nil {
		r.Header.Set("User-Agent", f.ua)
		if f.language != "" {
			r.Header.Set("Accept-Language", AcceptLanguage(f.language))
		}
	}
	return r, err
}

func (f *Fetcher) downloadRules(ctx context.Context, key string) (rule, error) {
	req, err := f.request(ctx, key+"/robots.txt")
	if err != nil {
		return rule{}, ErrURL
	}
	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return rule{}, ctx.Err()
		}
		return rule{}, ErrRules
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return rule{}, ErrRules
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return rule{}, ErrRobots
	}
	body, err := Read(resp.Body, 512<<10)
	if err != nil {
		return rule{}, ErrRules
	}
	rules, err := robotstxt.FromStatusAndBytes(resp.StatusCode, body)
	if err != nil || rules == nil {
		return rule{}, ErrRules
	}
	return rule{rules, time.Now().Add(20 * time.Minute)}, nil
}

// Share the rule file, never the allow/deny decision. Each waiter still
// checks its own path and can stop waiting independently.
func (f *Fetcher) rules(ctx context.Context, key string) (rule, error) {
	for {
		f.mu.Lock()
		if r := f.robots[key]; time.Now().Before(r.until) {
			f.mu.Unlock()
			return r, nil
		}
		if pending := f.loads[key]; pending != nil {
			f.mu.Unlock()
			select {
			case <-ctx.Done():
				return rule{}, ctx.Err()
			case <-pending.done:
				if ctx.Err() == nil && (errors.Is(pending.err, context.Canceled) || errors.Is(pending.err, context.DeadlineExceeded)) {
					continue
				}
				return pending.rules, pending.err
			}
		}
		pending := &ruleLoad{done: make(chan struct{})}
		f.loads[key] = pending
		f.mu.Unlock()
		pending.rules, pending.err = f.downloadRules(ctx, key)
		f.mu.Lock()
		if pending.err == nil {
			if len(f.robots) >= 256 {
				clear(f.robots)
			}
			f.robots[key] = pending.rules
		}
		delete(f.loads, key)
		close(pending.done)
		f.mu.Unlock()
		return pending.rules, pending.err
	}
}

func (f *Fetcher) allowed(ctx context.Context, u *url.URL) error {
	start := time.Now()
	r, err := f.rules(ctx, u.Scheme+"://"+u.Host)
	if trace := traceFor(ctx); trace != nil {
		trace.RulesMS += time.Since(start).Milliseconds()
	}
	if err != nil {
		return err
	}
	agent, _, _ := strings.Cut(f.ua, "/")
	if !r.data.TestAgent(u.RequestURI(), agent) {
		return ErrRobots
	}
	return nil
}

// The initial page host, not the originating search engine, determines the
// browser profile. Never send an explicitly routed page to the other pool.
func (f *Fetcher) renderer(ctx context.Context, u *url.URL) Renderer {
	if routes, ok := f.client.Transport.(*documentRoutes); ok {
		via := routes.preferProxy(u.Hostname())
		traceFor(ctx).setRoute(via, false)
		if via {
			return f.alternate
		}
	}
	return f.browser
}

func (f *Fetcher) static(host string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return time.Now().Before(f.staticUntil[host])
}
func (f *Fetcher) rememberStatic(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.staticUntil) >= 1024 {
		clear(f.staticUntil)
	}
	f.staticUntil[host] = time.Now().Add(10 * time.Minute)
}

func renderPage(ctx context.Context, b Renderer, u *url.URL, wait bool) (Page, error) {
	if trace := traceFor(ctx); trace != nil {
		at := time.Now()
		defer func() { trace.BrowserMS += time.Since(at).Milliseconds() }()
	}
	if m, ok := b.(*Moltskin); ok && !wait {
		return m.render(ctx, u, false)
	}
	return b.Render(ctx, u)
}

// scope confines a crawl to the original origin, including HTTP redirects.
func (f *Fetcher) Fetch(ctx context.Context, raw, render, scope string) (Page, error) {
	u, err := URL(raw)
	if err != nil {
		return Page{}, err
	}
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	case <-ctx.Done():
		return Page{}, ctx.Err()
	}
	origin := func(u *url.URL) bool { return scope == "" || u.Scheme+"://"+u.Host == scope }
	if !origin(u) {
		return Page{}, ErrURL
	}
	if render == "browser" && f.browser == nil {
		return Page{}, ErrBrowser
	}
	if err = f.allowed(ctx, u); err != nil {
		return Page{}, err
	}
	browser := f.renderer(ctx, u)
	if render == "browser" && browser == nil {
		return Page{}, ErrBrowser
	}
	initialHost := u.Hostname()
	adaptive := render == "auto" && f.adaptive
	autoBrowser := render == "auto" && browser != nil && f.browserFirst && (!adaptive || !f.static(initialHost))
	busy := false
	if render == "browser" || autoBrowser {
		// Keep a portion of the deadline for HTTP if the browser pool is busy.
		c := ctx
		if deadline, ok := ctx.Deadline(); ok && autoBrowser {
			var cancel context.CancelFunc
			budget := time.Until(deadline) * 3 / 5
			if adaptive {
				// On a cold host, protect enough time for a useful HTTP fallback.
				budget = min(time.Until(deadline)*2/5, 2*time.Second)
			}
			c, cancel = context.WithTimeout(ctx, budget)
			defer cancel()
		}
		p, e := renderPage(c, browser, u, !autoBrowser)
		busy = errors.Is(e, errProfileBusy)
		if e == nil {
			dest, err := URL(p.URL)
			if err != nil || !origin(dest) {
				return Page{}, ErrURL
			}
			if interstitial(p) {
				return Page{}, ErrBlocked
			}
			if err = f.allowed(ctx, dest); err != nil {
				return Page{}, err
			}
			// A partially hydrated page can contain just a skip link. In
			// auto mode, try the ordinary document before caching that shell.
			if !autoBrowser || p.Title == "" || len(p.Links) > 0 || utf8.RuneCountInString(Clean(p.Text)) >= 32 {
				p.Fetched = time.Now().UTC()
				return p, nil
			}
		}
		if render == "browser" || errors.Is(e, ErrBlocked) || errors.Is(e, ErrURL) || errors.Is(e, ErrRobots) {
			return Page{}, e
		}
	}
	page := Page{}
	client := *f.client
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		dest, e := URL(req.URL.String())
		if e != nil || len(via) > 4 || !origin(dest) {
			return ErrURL
		}
		return f.allowed(ctx, dest)
	}
	req, e := f.request(ctx, u.String())
	if e != nil {
		return Page{}, ErrURL
	}
	resp, e := client.Do(req)
	if e != nil {
		if errors.Is(e, ErrRobots) {
			return Page{}, ErrRobots
		}
		if errors.Is(e, ErrURL) {
			return Page{}, ErrURL
		}
		return Page{}, errors.New("document request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Page{}, fmt.Errorf("document HTTP %d", resp.StatusCode)
	}
	u = resp.Request.URL
	body, e := Read(resp.Body, 3<<20)
	if e != nil {
		return Page{}, e
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(body)
	}
	mt, _, _ := mime.ParseMediaType(ct)
	switch mt {
	case "text/html", "application/xhtml+xml", "text/plain", "text/markdown":
	default:
		return Page{}, ErrContent
	}
	body, e = Decode(body, ct)
	if e != nil {
		return Page{}, ErrContent
	}
	if mt == "text/plain" || mt == "text/markdown" {
		page = limitText(Page{URL: u.String(), Text: string(body), Via: "http"})
	} else {
		page, e = ParseHTML(body, u)
		if e != nil {
			return Page{}, e
		}
	}
	if interstitial(page) {
		return Page{}, ErrBlocked
	}
	if adaptive && autoBrowser && !busy && u.Hostname() == initialHost && utf8.RuneCountInString(page.Text) >= 160 {
		f.rememberStatic(initialHost)
	}
	// A slot may have opened while HTTP was loading a script shell. Try once,
	// without queuing and without invoking a renderer twice on the same page.
	if render == "auto" && (!autoBrowser || adaptive && busy) && utf8.RuneCountInString(page.Text) < 100 {
		if browser = f.renderer(ctx, u); browser != nil {
			p, e := renderPage(ctx, browser, u, !adaptive)
			if e == nil {
				dest, bad := URL(p.URL)
				if bad != nil || !origin(dest) {
					return Page{}, ErrURL
				}
				if interstitial(p) {
					return Page{}, ErrBlocked
				}
				if e = f.allowed(ctx, dest); e != nil {
					return Page{}, e
				}
				if len(p.Text) > len(page.Text) {
					page = p
				}
			} else if page.Text == "" {
				return Page{}, ErrBrowser
			}
		}
	}
	if page.Text == "" && len(page.Links) == 0 {
		return Page{}, ErrContent
	}
	page.Fetched = time.Now().UTC()
	return page, nil
}
