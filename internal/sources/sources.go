// Package sources contains independent adapters for public search result formats.
package sources

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/web"
	"golang.org/x/net/html"
)

type adapter struct {
	name, ua string
	bingRSS  bool
	weight   float64
	client   *http.Client
	browser  SearchBrowser
	parse    func([]byte) ([]engine.Hit, error)
	mu       sync.Mutex
	until    time.Time
}

var unavailable = errors.New("unavailable")

type Options struct {
	Engines, UserAgent, ProxyURL, ProxyEngines string
	Browser                                    SearchBrowser
	BingFormat, BrowserEngines                 string
	EngineProxies                              map[string]string
	EngineBrowsers                             map[string]SearchBrowser
}

type SearchBrowser interface {
	SearchResults(context.Context, *url.URL, *http.Client) ([]web.SearchEntry, error)
}

// An explicit proxy is only used for fixed search provider URLs. Never
// forward a redirect, a user-supplied document URL or model credentials.
func PageProxy(raw string) (*http.Client, error) { return searchProxy(raw, true) }

func searchProxy(raw string, perEngine bool) (*http.Client, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid search proxy, expected an HTTP(S) proxy URL")
	}
	if perEngine {
		port, e := strconv.Atoi(u.Port())
		if e != nil || port < 1 || port > 65535 || u.User != nil || strings.ContainsAny(raw, "?#") {
			return nil, errors.New("GW_ENGINE_PROXIES requires direct or HTTP(S) host:port without credentials")
		}
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(u), MaxConnsPerHost: 4, IdleConnTimeout: 45 * time.Second,
			TLSHandshakeTimeout: 4 * time.Second, MaxResponseHeaderBytes: 128 << 10,
			ForceAttemptHTTP2: true,
		},
		CheckRedirect: web.NoRedirect,
	}, nil
}

func New(direct *http.Client, opt Options) ([]engine.Provider, error) {
	if opt.BingFormat != "" && opt.BingFormat != "html" && opt.BingFormat != "rss" {
		return nil, errors.New("GW_BING_FORMAT must be rss or html")
	}
	var proxy *http.Client
	if opt.ProxyURL != "" {
		var err error
		proxy, err = searchProxy(opt.ProxyURL, false)
		if err != nil {
			return nil, err
		}
	}
	selected := make(map[string]bool)
	if opt.ProxyEngines != "" {
		if proxy == nil {
			return nil, errors.New("GW_PROXY_ENGINES requires GW_SEARCH_PROXY")
		}
		for name := range strings.SplitSeq(opt.ProxyEngines, ",") {
			selected[strings.TrimSpace(name)] = true
		}
	}
	var providers []engine.Provider
	seen := map[string]bool{}
	for item := range strings.SplitSeq(opt.Engines, ",") {
		name, value, has := strings.Cut(strings.TrimSpace(item), ":")
		if !has {
			value = "1"
		}
		w, e := strconv.ParseFloat(value, 64)
		if e != nil || w <= 0 || w > 10 || math.IsNaN(w) || seen[name] {
			return nil, fmt.Errorf("invalid GW_ENGINES entry for %q", name)
		}
		seen[name] = true
		a := &adapter{name: name, ua: opt.UserAgent, weight: w, client: direct}
		if proxy != nil && (len(selected) == 0 || selected[name]) {
			a.client = proxy
		}
		if route, ok := opt.EngineProxies[name]; ok {
			a.client = direct
			if route != "direct" {
				a.client, e = PageProxy(route)
				if e != nil {
					return nil, e
				}
			}
		}
		page, known := web.LookupSearchPage(name)
		if !known {
			return nil, fmt.Errorf("unknown engine %q", name)
		}
		a.parse = func(raw []byte) ([]engine.Hit, error) {
			rows, err := page.HTMLResults(raw)
			return entries(rows, false), err
		}
		switch name {
		case "bing":
			a.bingRSS = opt.BingFormat != "html"
			if a.bingRSS {
				a.parse = rss
			} else if direct != nil && a.client == direct {
				a.client = &http.Client{Transport: direct.Transport, Timeout: direct.Timeout, CheckRedirect: BingRegionalRedirect}
			}
		case "duckduckgo":
			a.parse = duck
		case "sogou":
			a.parse = sogou
		case "so360":
			a.parse = so360
		}
		providers = append(providers, a)
	}
	for name := range selected {
		if !seen[name] {
			return nil, errors.New("GW_PROXY_ENGINES must be a subset of GW_ENGINES")
		}
	}
	for name := range opt.EngineProxies {
		if !seen[name] {
			return nil, errors.New("GW_ENGINE_PROXIES must be a subset of GW_ENGINES")
		}
	}
	names := map[string]bool{}
	if opt.BrowserEngines != "none" {
		if opt.BrowserEngines == "" || opt.BrowserEngines == "auto" {
			if opt.Browser != nil {
				for name := range seen {
					page, _ := web.LookupSearchPage(name)
					names[name] = !page.OptIn
				}
			}
		} else {
			for v := range strings.SplitSeq(opt.BrowserEngines, ",") {
				name := strings.TrimSpace(v)
				if opt.Browser == nil || !seen[name] || names[name] {
					return nil, errors.New("GW_BROWSER_ENGINES requires Moltskin and distinct enabled sources")
				}
				names[name] = true
			}
		}
	}
	for name := range opt.EngineBrowsers {
		if !names[name] || opt.EngineProxies[name] == "" {
			return nil, errors.New("dedicated profile needs a browser engine with an explicit route")
		}
	}
	for _, p := range providers {
		name := p.Name()
		if !names[name] {
			continue
		}
		b := opt.Browser
		if opt.EngineProxies[name] != "" {
			b = opt.EngineBrowsers[name]
			if b == nil {
				return nil, fmt.Errorf("missing dedicated GW_MOLTSKIN_ENGINE_PROFILES entry for %s", name)
			}
		}
		p.(*adapter).browser = b
	}
	return providers, nil
}

func entries(rows []web.SearchEntry, browser bool) []engine.Hit {
	hits := make([]engine.Hit, 0, len(rows))
	for _, row := range rows {
		hits = append(hits, engine.Hit{URL: row.URL, Title: row.Title, Snippet: row.Snippet, Browser: browser})
	}
	return hits
}

func (a *adapter) Name() string { return a.name }

func (a *adapter) Weight() float64 { return a.weight }

func (a *adapter) Search(ctx context.Context, query, lang string) (hits []engine.Hit, err error) {
	a.mu.Lock()
	paused := time.Now().Before(a.until)
	a.mu.Unlock()
	if paused {
		return nil, engine.ErrCooldown
	}
	// Do not retry a rate limit or challenge within this search.
	pause := func(d time.Duration) { a.mu.Lock(); defer a.mu.Unlock(); a.until = time.Now().Add(d) }
	u, err := PageURL(a.name, query, lang)
	if err != nil {
		return nil, err
	}
	if a.browser != nil {
		rows, err := a.browser.SearchResults(ctx, u, a.client)
		if err == nil && len(rows) > 0 {
			return withoutEcho(entries(rows, true), query), nil
		}
		// A denied evaluation or unavailable profile can fall back to the
		// normal HTTP adapter. Do not replay challenges or empty result pages.
		if ctx.Err() != nil && !errors.Is(err, web.ErrResults) {
			return nil, ctx.Err()
		}
		if !errors.Is(err, web.ErrBrowser) || ctx.Err() != nil {
			if errors.Is(err, web.ErrResults) {
				pause(45 * time.Second)
			}
			return nil, unavailable
		}
	}
	if a.bingRSS {
		u.RawQuery += "&format=rss"
	}
	r, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, unavailable
	}
	r.Header.Set("User-Agent", a.ua)
	r.Header.Set("Accept-Language", web.AcceptLanguage(lang))
	resp, e := a.client.Do(r)
	if e != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		pause(15 * time.Second)
		return nil, unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		d := time.Minute
		if n, _ := strconv.Atoi(resp.Header.Get("Retry-After")); n > 0 {
			d = time.Duration(min(n, 3600)) * time.Second
		}
		pause(d)
		return nil, unavailable
	}
	b, e := web.Read(resp.Body, 2<<20)
	if e != nil {
		return nil, unavailable
	}
	b, e = web.Decode(b, resp.Header.Get("Content-Type"))
	if e != nil {
		return nil, unavailable
	}
	hits, err = a.parse(b)
	if err != nil {
		pause(45 * time.Second)
		return nil, unavailable
	}
	return withoutEcho(hits[:min(len(hits), 20)], query), nil
}

// A title or a search-box echo is not an independent excerpt. Retain
// the URL for extraction, but do not label those strings as evidence.
func withoutEcho(hits []engine.Hit, query string) []engine.Hit {
	key := web.Clean(query)
	for i, h := range hits {
		if s := web.Clean(h.Snippet); strings.EqualFold(s, key) || strings.EqualFold(s, web.Clean(h.Title)) || web.IsBreadcrumb(h.URL, s) {
			hits[i].Snippet = ""
		}
	}
	return hits
}

func rss(b []byte) ([]engine.Hit, error) {
	var feed struct {
		XMLName xml.Name `xml:"rss"`
		Items   []struct {
			URL       string `xml:"link"`
			Title     string `xml:"title"`
			Snippet   string `xml:"description"`
			Published string `xml:"pubDate"`
		} `xml:"channel>item"`
	}
	if xml.Unmarshal(b, &feed) != nil {
		return nil, unavailable
	}
	var hits []engine.Hit
	for _, v := range feed.Items {
		s := v.Snippet
		if strings.Contains(s, "<") {
			n, _ := html.Parse(strings.NewReader(s))
			s = web.Text(n)
		}
		hits = append(hits, engine.Hit{URL: strings.TrimSpace(v.URL), Title: web.Clean(v.Title), Snippet: web.Clean(s), Published: web.Clip(v.Published, 80)})
	}
	return hits, nil
}

func has(n *html.Node, s string) bool {
	for word := range strings.FieldsSeq(web.Attr(n, "class")) {
		if word == s {
			return true
		}
	}
	return false
}

func so360(b []byte) ([]engine.Hit, error) {
	root, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	var hits []engine.Hit
	for n := range root.Descendants() {
		if n.Data != "li" || !has(n, "res-list") {
			continue
		}
		title := web.First(n, func(v *html.Node) bool { return v.Data == "h3" && has(v, "res-title") })
		if title == nil {
			continue
		}
		link := web.First(title, func(v *html.Node) bool { return v.Data == "a" })
		if link == nil {
			continue
		}
		// data-mdurl holds the destination. The href is a tracking redirect.
		dest, e := web.URL(web.Attr(link, "data-mdurl"))
		if e != nil {
			continue
		}
		summary := web.First(n, func(v *html.Node) bool { return has(v, "res-list-summary") })
		if summary == nil {
			summary = web.First(n, func(v *html.Node) bool { return has(v, "res-desc") })
		}
		hits = append(hits, engine.Hit{URL: dest.String(), Title: web.Clean(web.Text(link)), Snippet: web.Clean(web.Text(summary))})
	}
	if len(hits) == 0 {
		return nil, unavailable
	}
	return hits, nil
}

func duck(b []byte) ([]engine.Hit, error) { return parseHTML(b, true) }

func sogou(b []byte) ([]engine.Hit, error) { return parseHTML(b, false) }

func parseHTML(b []byte, ddg bool) ([]engine.Hit, error) {
	root, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	var hits []engine.Hit
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		var link, snip *html.Node
		if ddg {
			if !has(n, "result") || has(n, "result--ad") {
				continue
			}
			link = web.First(n, func(v *html.Node) bool { return v.Data == "a" && has(v, "result__a") })
			snip = web.First(n, func(v *html.Node) bool { return has(v, "result__snippet") })
		} else {
			if n.Data != "h3" {
				continue
			}
			link = web.First(n, func(v *html.Node) bool { return v.Data == "a" })
			snip = web.First(n.Parent, func(v *html.Node) bool {
				return strings.Contains(web.Attr(v, "class"), "__summary") || has(v, "str-text-info")
			})
		}
		if link == nil {
			continue
		}
		raw := web.Attr(link, "href")
		if ddg {
			u, e := url.Parse(raw)
			if e != nil {
				continue
			}
			if u.Hostname() == "duckduckgo.com" || u.Hostname() == "" {
				if dest := u.Query().Get("uddg"); dest != "" {
					raw = dest
				}
			}
		}
		if strings.HasPrefix(raw, "//") {
			raw = "https:" + raw
		}
		dest, e := web.URL(raw)
		if e != nil {
			continue
		}
		if !ddg && strings.HasSuffix(dest.Hostname(), ".sogou.com") && dest.Path == "/link" {
			continue
		}
		hits = append(hits, engine.Hit{URL: dest.String(), Title: web.Clean(web.Text(link)), Snippet: web.Clean(web.Text(snip))})
	}
	if len(hits) == 0 {
		return nil, unavailable
	}
	return hits, nil
}

// BingRegionalRedirect permits one direct regional HTML search redirect.
func BingRegionalRedirect(r *http.Request, via []*http.Request) error {
	u := r.URL
	if len(via) == 1 && u.Scheme == "https" && u.User == nil && u.Host == "cn.bing.com" && u.Path == "/search" && u.RawPath == "" {
		return nil
	}
	return http.ErrUseLastResponse
}
