package web

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPublicationAndCitations(t *testing.T) {
	u, _ := URL("https://example.org/story")
	p, e := ParseHTML([]byte(`<html><head>
 <meta property="og:site_name" content="Portal">
 <script type="application/ld+json">{"@graph":[{"@type":"NewsArticle","datePublished":"2026-01-01","dateModified":"2026-02-02","publisher":{"name":"Press"},"citation":[{"url":"https://a.test/data"},"http://127.0.0.1/"]},{"@type":"Event","startDate":"2025-12-30"}]}</script></head>
 <body><blockquote cite="/report">Statement</blockquote><a href="/more">Not a citation</a></body></html>`), u)
	if e != nil || p.Published != "2026-01-01" || p.Modified != "2026-02-02" || p.EventTime != "2025-12-30" || p.Publisher != "Press" || !slices.Equal(p.Citations, []string{"https://a.test/data", "https://example.org/report"}) {
		t.Fatal(p, e)
	}
}

func TestFeedResourceScopeAndValidators(t *testing.T) {
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		var body string
		code := 200
		header := make(http.Header)
		switch r.URL.Path {
		case "/robots.txt":
			body = "User-agent: *\nDisallow: /deny"
		case "/one":
			code = 302
			header.Set("Location", "https://b.test/news")
		case "/busy":
			code = 429
		case "/two":
			if r.Header.Get("If-None-Match") != "v1" || r.Header.Get("If-Modified-Since") == "" {
				t.Fatal("no validators")
			}
			code = 304
		default:
			t.Fatal(r.URL)
		}
		return &http.Response{Request: r, Header: header, Body: io.NopCloser(strings.NewReader(body)), StatusCode: code}, nil
	})}
	f := NewFetcher(client, nil, FetchOptions{UserAgent: "Example/1", Parallel: 1})
	if _, e := f.Resource(t.Context(), "https://a.test/deny", "", ""); !errors.Is(e, ErrRobots) {
		t.Fatal(e)
	}
	if _, e := f.Resource(t.Context(), "https://a.test/one", "", ""); e == nil {
		t.Fatal("cross-origin redirect")
	}
	if _, e := f.Resource(t.Context(), "https://a.test/busy", "", ""); FailureCode(e) != "http_429" {
		t.Fatal(e)
	}
	if res, e := f.Resource(t.Context(), "https://a.test/two", "v1", "Sun, 06 Nov 1994 08:49:37 GMT"); e != nil || !res.NotModified {
		t.Fatal(res, e)
	}
}

func TestDocumentProxy(t *testing.T) {
	for _, raw := range []string{"socks5://proxy.test:1080", "http://user:pass@proxy.test", "http://proxy.test/path"} {
		if _, e := DocumentClient(raw); e == nil {
			t.Fatal("unexpected proxy", raw)
		}
	}
	c, e := DocumentClient("http://proxy.test:8888")
	if e != nil {
		t.Fatal(e)
	}
	dial := c.Transport.(*http.Transport).DialContext
	if _, e = dial(t.Context(), "tcp", "127.0.0.1:443"); !errors.Is(e, ErrURL) {
		t.Fatal(e)
	}
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		req, e := http.ReadRequest(bufio.NewReader(server))
		if e != nil || req.Host != "1.1.1.1:443" || req.Method != "CONNECT" {
			t.Error(e)
			return
		}
		io.WriteString(server, "HTTP/1.1 200 Connection Established\r\n\r\n")
		io.Copy(io.Discard, server)
	}()
	if e = tunnel(context.Background(), client, "1.1.1.1:443"); e != nil {
		t.Fatal(e)
	}
}
