package sources

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAdapters(t *testing.T) {
	for _, tc := range []struct{ name, source, link string }{
		{"bing", `<rss><channel><item><title>A</title><link>https://example.org/</link><description>Short &amp; useful</description></item></channel></rss>`, "https://example.org/"},
		{"duckduckgo", `<div class="web-result result"><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2F">A</a><a class="result__snippet">Short &amp; useful</a></div>`, "https://example.org/"},
		{"sogou", `<div class="vrwrap"><h3><a href="https://example.org/">A</a></h3><div class="card_normal_result__summary_003">Short &amp; useful</div></div>`, "https://example.org/"},
		{"so360", `<li class="res-list"><h3 class="res-title"><a href="https://www.so.com/link?opaque" data-mdurl="https://example.org/">A</a></h3><p class="res-desc">Short &amp; useful</p></li>`, "https://example.org/"},
		{"so360", `<li class="res-list"><h3 class="res-title"><a data-mdurl="https://example.org/">A</a></h3><div class="res-rich"><p>2026</p><p></p><span class="res-list-summary">Short &amp; <em>useful</em></span></div></li>`, "https://example.org/"},
	} {
		ps, e := New(nil, Options{Engines: tc.name + ":0.8", UserAgent: "test"})
		if e != nil {
			t.Fatal(e)
		}
		a := ps[0].(*adapter)
		hits, e := a.parse([]byte(tc.source))
		if e != nil || len(hits) != 1 || hits[0].URL != tc.link || hits[0].Snippet != "Short & useful" || a.Weight() != .8 {
			t.Fatal(tc.name, hits, e)
		}
		if _, e = a.parse([]byte("<html>captcha</html>")); e == nil {
			t.Error("challenge accepted")
		}
	}
	for _, s := range []string{"bing:NaN", "bing:-1", "bing,bing", "foo"} {
		if _, e := New(nil, Options{Engines: s}); e == nil {
			t.Error(s)
		}
	}
}

func TestSearchProxy(t *testing.T) {
	requests := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.Host
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	direct := &http.Client{}
	opt := Options{Engines: "so360,bing", ProxyURL: proxy.URL, ProxyEngines: "bing"}
	providers, err := New(direct, opt)
	if err != nil || providers[0].(*adapter).client != direct || providers[1].(*adapter).client == direct {
		t.Fatal("proxy should only apply to Bing", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := providers[1].Search(ctx, "example", "en-US"); err == nil {
		t.Fatal("unavailable proxy should not fall back to direct access")
	}
	select {
	case req := <-requests:
		if req != "CONNECT www.bing.com:443" {
			t.Fatal(req)
		}
	case <-ctx.Done():
		t.Fatal("expected a CONNECT request")
	}
	for _, opt := range []Options{
		{Engines: "bing", ProxyEngines: "bing"},
		{Engines: "bing", ProxyURL: "socks5://invalid"},
		{Engines: "bing", ProxyURL: proxy.URL, ProxyEngines: "unknown"},
	} {
		if _, e := New(direct, opt); e == nil {
			t.Fatal("invalid proxy config accepted")
		}
	}
}

func TestBingHTMLRegionalRoute(t *testing.T) {
	direct := &http.Client{}
	ps, err := New(direct, Options{Engines: "bing", BingFormat: "html"})
	if err != nil {
		t.Fatal(err)
	}
	a := ps[0].(*adapter)
	if a.bingRSS || direct.CheckRedirect != nil {
		t.Fatal("unexpected shared client settings")
	}
	hits, err := a.parse([]byte(`<li class="b_algo"><h2><a href="https://example.org/">Site</a></h2><p>Result</p></li>`))
	if err != nil || len(hits) != 1 || hits[0].Browser || hits[0].Snippet != "Result" {
		t.Error(hits, err)
	}
	for raw, ok := range map[string]bool{"https://cn.bing.com/search?q=test": true, "https://cn.bing.com/other": false, "https://cn.bing.com.evil.org/search": false, "http://cn.bing.com/search": false} {
		req, _ := http.NewRequest("GET", raw, nil)
		if (a.client.CheckRedirect(req, []*http.Request{req}) == nil) != ok || a.client.CheckRedirect(req, []*http.Request{req, req}) == nil {
			t.Error(raw)
		}
	}
	if _, err = New(direct, Options{Engines: "bing", BingFormat: "bad"}); err == nil {
		t.Error("bad format")
	}
}
