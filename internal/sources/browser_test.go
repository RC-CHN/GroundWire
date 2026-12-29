package sources

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/web"
)

type browserStub struct{ target *url.URL }

func (b *browserStub) SearchResults(_ context.Context, u *url.URL, _ *http.Client) ([]web.SearchEntry, error) {
	b.target = u
	return []web.SearchEntry{{URL: "https://example.org/article", Title: "test", Snippet: "snippet"}}, nil
}

func TestBrowserDiscovery(t *testing.T) {
	b := &browserStub{}
	providers, err := New(nil, Options{Engines: "bing,so360,sogou", Browser: b})
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"zh-CN", "en-US"} {
		h, e := providers[0].Search(t.Context(), "one & two", tag)
		if e != nil || len(h) != 1 || !h[0].Browser {
			t.Fatal(e, h)
		}
		q := b.target.Query()
		if q.Get("setlang") != tag || q.Get("mkt") != tag || q.Has("cc") || q.Has("format") || q.Get("q") != "one & two" {
			t.Error(b.target)
		}
	}
	if providers[2].(*adapter).browser != nil {
		t.Fatal("unsupported source sent to browser")
	}
	if _, err := New(nil, Options{Engines: "bing", BrowserEngines: "bing"}); err == nil {
		t.Fatal("missing browser")
	}
}

type noResultsBrowser struct{ calls int }

func (b *noResultsBrowser) SearchResults(context.Context, *url.URL, *http.Client) ([]web.SearchEntry, error) {
	b.calls++
	return nil, web.ErrResults
}

// An unusable browser page suppresses the next query to the same source,
// even if the second query has a different language and text.
func TestBrowserSourceCooldown(t *testing.T) {
	b := &noResultsBrowser{}
	providers, err := New(nil, Options{Engines: "bing", Browser: b})
	if err != nil {
		t.Fatal(err)
	}
	s := engine.New(providers, nil, nil, nil, nil, engine.Options{SourceTimeout: time.Second})
	for i, lang := range []string{"zh-CN", "en-US", "zh-CN"} {
		if i == 2 {
			// Advance past cooldown without sleeping or contacting a real service.
			adapter := providers[0].(*adapter)
			adapter.mu.Lock()
			adapter.until = time.Now().Add(-time.Second)
			adapter.mu.Unlock()
		}
		_, err = s.Search(t.Context(), engine.SearchRequest{Query: "example " + lang, Language: lang, Mode: "fast"})
		if !errors.Is(err, engine.ErrSources) || b.calls != []int{1, 1, 2}[i] {
			t.Fatalf("step %d: %d browser calls, err %v", i, b.calls, err)
		}
	}
}

func TestEngineRoutes(t *testing.T) {
	direct := web.Client()
	base, one := &browserStub{}, &browserStub{}
	opt := Options{
		Engines: "bing,google,baidu,duckduckgo", Browser: base, ProxyURL: "http://default.example.org:3142",
		EngineProxies:  map[string]string{"google": "http://proxy.example.org:1087", "duckduckgo": "direct"},
		EngineBrowsers: map[string]SearchBrowser{"google": one},
	}
	ps, e := New(direct, opt)
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range ps[:3] {
		if _, e = p.Search(t.Context(), "a&b", "zh-CN"); e != nil {
			t.Fatal(e)
		}
	}
	if base.target.Host != "www.baidu.com" || base.target.Query().Get("wd") != "a&b" || one.target.Host != "www.google.com" || one.target.Query().Get("gl") != "cn" {
		t.Fatal(base.target, one.target)
	}
	if ps[3].(*adapter).client != direct || ps[1].(*adapter).client == ps[0].(*adapter).client {
		t.Fatal("per engine override lost")
	}
	for _, bad := range []string{"http://host", "http://host:70000", "http://user@host:80", "https://proxy:8080/?key=x", "socks5://proxy:1087"} {
		if _, e := New(direct, Options{Engines: "bing", EngineProxies: map[string]string{"bing": bad}}); e == nil {
			t.Error("bad route", bad)
		}
	}
	for _, invalid := range []Options{
		{Engines: "bing", Browser: base, EngineProxies: map[string]string{"bing": "direct"}},
		{Engines: "bing", EngineProxies: map[string]string{"google": "direct"}},
		{Engines: "bing", Browser: base, EngineBrowsers: map[string]SearchBrowser{"bing": one}},
		{Engines: "bing", Browser: base, BrowserEngines: "none", EngineProxies: map[string]string{"bing": "direct"}, EngineBrowsers: map[string]SearchBrowser{"bing": one}},
	} {
		if _, e := New(direct, invalid); e == nil {
			t.Error("accepted inconsistent profile assignment")
		}
	}
}

func TestEchoIsNotEvidence(t *testing.T) {
	h := withoutEcho([]engine.Hit{{Title: "title", Snippet: "title"}, {Title: "new", Snippet: " What   is this? "}, {Title: "title", Snippet: "informative excerpt"}}, "what is this?")
	if h[0].Snippet != "" || h[1].Snippet != "" || h[2].Snippet == "" {
		t.Fatal(h)
	}
}
