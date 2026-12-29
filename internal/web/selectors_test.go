package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDisplayPathIsNotAnExcerpt(t *testing.T) {
	if IsBreadcrumb("https://example.org/path", "example.org › guide › how to read a map") ||
		IsBreadcrumb("https://example.org/path", "other.org › guide › path") {
		t.Fatal("real text must not be suppressed")
	}
	p := pages["abcnyheter"]
	start := `<ul class="results__list"><li class="result"><a href="https://example.org/guide/path"><h3>Guide</h3></a><div>www.example.org › guide › path</div>`
	for _, excerpt := range []string{"", "A detailed explanation follows here."} {
		rows, err := p.HTMLResults([]byte(start + "<div>" + excerpt + "</div></li></ul>"))
		if err != nil || len(rows) != 1 || rows[0].Snippet != excerpt {
			t.Fatal(rows, err)
		}
	}
}

func TestRegisteredSearchPages(t *testing.T) {
	for name, p := range pages {
		if !knownSearchPage(p.base) || p.Param == "" {
			t.Fatal(name)
		}
		if _, err := p.HTMLResults([]byte("<html><h3>not organic</h3></html>")); !errors.Is(err, ErrResults) {
			t.Fatal(name)
		}
	}
	for _, raw := range []string{"http://www.google.com/search", "https://user@www.google.com/search", "https://www.google.com/sorry/", "https://www.google.com:8443/search", "https://www.google.com/%73earch", "https://search.yahoo.com.evil.org/search"} {
		u, _ := url.Parse(raw)
		if knownSearchPage(u) {
			t.Error(raw)
		}
	}
}

func TestFormHTML(t *testing.T) {
	for name, html := range map[string]string{
		"abcnyheter":   `<ul class="results__list"><li class="result"><a href="https://example.org/"><h3>Title</h3></a><div>Excerpt</div></li></ul>`,
		"searchmysite": `<div class="search-result"><a class="result-link" href="https://example.org/"><span class="result-title-txt">Title</span></a><p id="result-hightlight">Excerpt</p></div>`,
		"baidu":        `<div id="content_left"><div class="result" mu="https://example.org/"><h3><a href="/link?opaque">Title</a></h3><p class="c-abstract">Excerpt</p></div></div>`,
		"google":       `<div id="search"><div class="tF2Cxc"><div class="yuRUbf"><a href="/url?q=https%3A%2F%2Fexample.org%2F"><h3>Title</h3></a></div><span class="VwiC3b">Excerpt</span></div></div>`,
		"brave":        `<div id="results"><div class="snippet" data-type="web"><div class="result-content"><a class="l1" href="https://example.org/"><span class="title">Title</span></a><p class="generic-snippet">Excerpt</p></div></div></div>`,
		"yahoo":        `<div class="algo-sr"><div class="compTitle"><a href="https://rd.search.yahoo.com/abc/RU=https%3A%2F%2Fexample.org%2F/RK=1/RS=x"><h3>Title</h3></a></div><p class="compText">Excerpt</p></div>`,
		"startpage":    `<div class="w-gl"><div class="result h"><a class="result-title" href="https://ad.org/">Ad</a></div><div class="result"><a class="result-title" href="https://example.org/">Title</a><p class="description">Excerpt</p></div></div>`,
		"privacywall":  `<div id="pw-results-main"><div class="result-card"><a href="https://example.org/" class="result-url-anchor">Site</a><div class="result_title">Title</div><div class="result-description">Excerpt</div></div></div>`,
		"reloado":      `<div class="result-item"><h2 class="result-title"><a href="https://example.org/">Title</a></h2><p class="result-excerpt">Excerpt</p></div>`,
		"naver":        `<div class="total_wrap"><a class="link_tit" href="https://example.org/">Title</a><p class="dsc_txt">Excerpt</p></div>`,
	} {
		rows, err := pages[name].HTMLResults([]byte(html + html))
		if err != nil || len(rows) != 1 || rows[0] != (SearchEntry{"https://example.org/", "Title", "Excerpt"}) {
			t.Errorf("%s: %+v %v", name, rows, err)
		}
	}
}

func TestRejectTrackingAndUnsafeLinks(t *testing.T) {
	for host, raw := range map[string]string{
		"www.google.com":      "https://www.google.com/url?q=http://localhost",
		"search.brave.com":    "https://search.brave.com/go/v1#opaque",
		"html.duckduckgo.com": "https://duckduckgo.com/l/?uddg=http%3A%2F%2F127.0.0.1",
		"search.yahoo.com":    "https://rd.search.yahoo.com/opaque",
		"www.baidu.com":       "https://image.baidu.com/search?word=test",
	} {
		if _, err := resultURL(host, raw); !errors.Is(err, ErrURL) {
			t.Errorf("%s: %v", host, err)
		}
	}
}

func TestFixedProfileRejectsOtherTargets(t *testing.T) {
	m := NewProxiedSearchProfile("http://127.0.0.1:1", "", "unique", "google")
	if _, err := m.Render(t.Context(), pages["google"].base); !errors.Is(err, ErrURL) {
		t.Error(err)
	}
	if _, err := m.SearchResults(t.Context(), pages["bing"].base, nil); !errors.Is(err, ErrURL) {
		t.Error(err)
	}
}

func TestBoundedLocationResolution(t *testing.T) {
	var n atomic.Int32
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		n.Add(1)
		if r.URL.Host != "www.google.com" || r.URL.Path != "/goto" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("request outside fixed resolver")
			return nil, ErrURL
		}
		landing := "https://example.org/doc"
		if r.URL.Query().Get("url") == "bad" {
			landing = "http://127.0.0.1/"
		}
		return &http.Response{Request: r, StatusCode: 302, Header: http.Header{"Location": {landing}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	const prefix = "https://www.google.com/goto?url="
	var rows []SearchEntry
	for _, name := range []string{"bad", "ok", "ok", "third", "fourth", "fifth", "sixth"} {
		rows = append(rows, SearchEntry{URL: prefix + name})
	}
	if !resolveGoogle(t.Context(), client, rows) || n.Load() != 5 || rows[0].URL != prefix+"bad" || rows[1].URL != "https://example.org/doc" || rows[6].URL != prefix+"sixth" {
		t.Fatal(rows, n.Load())
	}
	for _, v := range []string{prefix + "x&other=a", prefix + "https://localhost", "https://www.google.com.evil.org/goto?url=x", "https://evil.org/"} {
		if googleLink(v) {
			t.Error(v)
		}
	}
}

func TestImmediateRefresh(t *testing.T) {
	for raw, want := range map[string]string{
		`<meta http-equiv="Refresh" content="0; URL='https://example.org/?a=b&amp;c=d'">`: "https://example.org/?a=b&c=d",
		`<meta http-equiv="refresh" content="3;url=https://example.org">`:                 "",
		`<body><a href="https://example.org">Continue</a></body>`:                         "",
		`<script>location.href="https://example.org";</script>`:                           "",
	} {
		if got := refreshURL(strings.NewReader(raw)); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
