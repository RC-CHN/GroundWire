// Command sourcecheck compares public search forms before fusion or fetching.
// Run via scripts/bench_browser.py --sections candidates --engines ...
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RC-CHN/GroundWire/internal/config"
	"github.com/RC-CHN/GroundWire/internal/sources"
	"github.com/RC-CHN/GroundWire/internal/web"
)

type redirectStats struct {
	http.RoundTripper
	mu    sync.Mutex
	codes []int
}

func (t *redirectStats) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if r.URL.Path == "/goto" {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.mu.Lock()
		t.codes = append(t.codes, code)
		t.mu.Unlock()
	}
	return resp, err
}

type sample struct{ id, query, lang, domain, term string }

var probes = []sample{
	{"python", "Python asyncio TaskGroup documentation", "en-US", "python.org", "taskgroup"},
	{"museum", "故宫博物院 午门 参观入口", "zh-CN", "dpm.org.cn", "午门"},
}

func rawPage(ctx context.Context, c *http.Client, u *url.URL, page web.SearchPage, ua, lang string) ([]web.SearchEntry, int) {
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("Accept-Language", web.AcceptLanguage(lang))
	req.Header.Set("User-Agent", ua)
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, resp.StatusCode
	}
	b, err := web.Read(resp.Body, 2<<20)
	if err != nil {
		return nil, 200
	}
	b, err = web.Decode(b, resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, 200
	}
	rows, _ := page.HTMLResults(b)
	return rows, 200
}

func probe(cfg config.Config, name string) {
	page, ok := web.LookupSearchPage(name)
	if !ok {
		panic("unknown search engine")
	}
	ids := cfg.Profiles
	if pid := cfg.EngineProfiles[name]; pid != "" {
		ids = []string{pid}
	}
	m := web.NewMoltskin(cfg.BrowserURL, cfg.BrowserKey, ids)
	c := web.Client()
	c.CheckRedirect = web.NoRedirect
	route := cfg.SearchProxy
	if override := cfg.EngineProxies[name]; override != "" {
		if cfg.EngineProfiles[name] == "" {
			panic("explicit source route needs a dedicated browser profile")
		}
		route = override
	}
	proxied := route != "" && route != "direct"
	if proxied {
		m = web.NewProxiedSearchProfile(cfg.BrowserURL, cfg.BrowserKey, ids[0], name)
		var err error
		c, err = sources.PageProxy(route)
		if err != nil {
			panic(err)
		}
	}
	// As in Moltskin, permit the fixed mainland Bing results endpoint.
	// Do not follow redirects to arbitrary hosts or to consent pages.
	if name == "bing" && !proxied {
		c.CheckRedirect = sources.BingRegionalRedirect
	}
	defer c.CloseIdleConnections()
	// The first pair starts together. Suppress subsequent probes on an
	// arm with zero usable links, including challenges and connection errors.
	stopped := map[string]bool{}
	for i, test := range probes {
		if len(stopped) == 2 {
			break
		}
		if i > 0 {
			time.Sleep(3 * time.Second)
		}
		u, _ := sources.PageURL(name, test.query, test.lang)
		type result struct {
			mode    string
			failure string
			rows    []web.SearchEntry
			status  int
			ms      int64
		}
		counter := &redirectStats{RoundTripper: c.Transport}
		browserClient := &http.Client{Transport: counter}
		done := make(chan result, 2)
		for _, mode := range []string{"http", "moltskin"} {
			if stopped[mode] {
				continue
			}
			go func() {
				start := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				var rows []web.SearchEntry
				var failure string
				var status int
				if mode == "http" {
					rows, status = rawPage(ctx, c, u, page, cfg.UserAgent, test.lang)
				} else {
					var err error
					rows, err = m.SearchResults(ctx, u, browserClient)
					switch {
					case err == nil:
					case errors.Is(err, web.ErrURL):
						failure = "url_or_dns_policy"
					case errors.Is(err, web.ErrSearchInterstitial):
						failure = "blocked_or_changed_location"
					case errors.Is(err, web.ErrNoDestinations):
						failure = "no_valid_destination"
					case errors.Is(err, web.ErrResults):
						failure = "no_usable_results"
					case errors.Is(err, context.DeadlineExceeded):
						failure = "timeout"
					default:
						failure = "connection_or_browser"
					}
				}
				done <- result{mode, failure, rows, status, time.Since(start).Milliseconds()}
			}()
		}
		for range 2 - len(stopped) {
			r := <-done
			official, terms, summary := false, 0, 0
			for _, row := range r.rows {
				dest, _ := url.Parse(row.URL)
				official = official || dest.Hostname() == test.domain || strings.HasSuffix(dest.Hostname(), "."+test.domain)
				if strings.Contains(strings.ToLower(row.Title+" "+row.Snippet), test.term) {
					terms++
				}
				if utf8.RuneCountInString(row.Snippet) >= 40 {
					summary++
				}
			}
			record := map[string]any{"stage": "candidates", "source": name, "case": test.id, "mode": r.mode, "ms": r.ms, "links": len(r.rows), "marker": terms, "snippets": summary, "official": official, "proxy": proxied}
			if r.failure != "" {
				record["error"] = r.failure
			}
			if r.mode == "http" {
				record["status"] = r.status
			} else if len(counter.codes) > 0 {
				record["redirect_statuses"] = counter.codes
			}
			b, _ := json.Marshal(record)
			fmt.Println(string(b))
			if len(r.rows) == 0 {
				stopped[r.mode] = true
			}
		}
	}
}

func main() {
	cfg, err := config.Load()
	if err != nil || cfg.BrowserURL == "" {
		panic("expected a running benchmark browser")
	}
	for raw := range strings.SplitSeq(cfg.Engines, ",") {
		name, _, _ := strings.Cut(strings.TrimSpace(raw), ":")
		probe(cfg, name)
	}
}
