package web

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type renderFunc func(*url.URL) (Page, error)

func TestBrowserResultURL(t *testing.T) {
	const dest = "https://example.org/docs?q=foo&ref=two"
	wrap := func(raw string) string {
		return "https://www.bing.com/ck/a?!&&p=x&u=a1" + base64.RawURLEncoding.EncodeToString([]byte(raw))
	}
	for _, raw := range []string{dest, wrap(dest)} {
		if u, err := resultURL("www.bing.com", raw); err != nil || u.String() != dest {
			t.Fatal(u, err)
		}
	}
	for _, raw := range []string{wrap("http://localhost/"), wrap("http://127.0.0.1/"), "https://www.bing.com/ck/a?u=a1!", wrap("https://www.bing.com/search?q=loop")} {
		if _, err := resultURL("www.bing.com", raw); !errors.Is(err, ErrURL) {
			t.Error(raw, err)
		}
	}
}

func (f renderFunc) Render(_ context.Context, u *url.URL) (Page, error) { return f(u) }

func TestBrowserFirst(t *testing.T) {
	for _, tc := range []struct {
		render, text  string
		err, wantErr  error
		wantVia       string
		browser, http int
	}{
		{"auto", "Rendered useful text", nil, nil, "moltskin", 1, 0},
		{"auto", "", ErrBrowser, nil, "http", 1, 1},
		{"browser", "", ErrBrowser, ErrBrowser, "", 1, 0},
		{"http", "", nil, nil, "http", 0, 1},
		{"auto", "403 Forbidden", nil, ErrBlocked, "", 1, 0},
	} {
		browsers, pages := 0, 0
		c := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Accept-Language") != "zh-CN,zh;q=0.9" {
				t.Fatal("missing language preference")
			}
			body := "User-agent: *\nAllow: /\n"
			if r.URL.Path != "/robots.txt" {
				pages++
				body = "Plain text"
			}
			return &http.Response{Request: r, StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		b := renderFunc(func(u *url.URL) (Page, error) {
			browsers++
			return Page{URL: u.String(), Via: "moltskin", Text: tc.text}, tc.err
		})
		f := NewFetcher(c, b, FetchOptions{UserAgent: "GroundWire", Language: "zh-CN", BrowserFirst: true, Parallel: 1})
		got, err := f.Fetch(t.Context(), "https://example.org/page", tc.render, "")
		if !errors.Is(err, tc.wantErr) || got.Via != tc.wantVia || browsers != tc.browser || pages != tc.http {
			t.Errorf("%+v got %+v %v requests browser=%d http=%d", tc, got, err, browsers, pages)
		}
	}
}

func TestVerificationScreen(t *testing.T) {
	for _, p := range []Page{
		{Title: "请进行安全验证(Security Verification)", Text: "验证异常?"},
		{Text: "您访问的网站已开启安全防御，请完成验证后继续访问"},
		{Text: "Security defense enabled. Complete the security verification before continuing."},
	} {
		if !interstitial(p) {
			t.Errorf("verification page would have been indexed: %+v", p)
		}
	}
	if interstitial(Page{Title: "Security verification guide", Text: "How to test a verification page"}) {
		t.Error("normal document was treated as a verification screen")
	}
}

func TestLanguage(t *testing.T) {
	for _, tag := range []string{"en-US\r\nCookie: a", "invalid-tag-!", "zh-CN,en;q=0.5"} {
		if _, err := Language(tag); err == nil {
			t.Errorf("accepted %q", tag)
		}
	}
	for raw, want := range map[string]string{"": "zh-CN", "en-us": "en-US", "zh-cn": "zh-CN", "ja": "ja"} {
		if got, e := Language(raw); e != nil || got != want {
			t.Errorf("language %q got %q %v", raw, got, e)
		}
	}
}

func TestBingRegionalLocation(t *testing.T) {
	u, _ := URL("https://www.bing.com/search?q=example")
	for _, origin := range []string{"https://www.bing.com", "https://cn.bing.com"} {
		if !searchLocation(u, origin, "/search") || searchLocation(u, origin, "/challenge") {
			t.Fatal("unexpected Bing route handling", origin)
		}
	}
	for _, origin := range []string{"http://cn.bing.com", "https://www.so.com", "https://cn.bing.com.evil.org", "https://login.bing.com", "https://cn.bing.com:8443"} {
		if searchLocation(u, origin, "/search") {
			t.Fatal("accepted foreign result origin", origin)
		}
	}
	wrap := func(dest string) string {
		return "https://cn.bing.com/ck/a?u=a1" + base64.RawURLEncoding.EncodeToString([]byte(dest))
	}
	if res, e := resultURL(u.Host, wrap("https://example.org/doc")); e != nil || res.Host != "example.org" {
		t.Fatalf("did not resolve regional link: %v %v", res, e)
	}
	for _, raw := range []string{wrap("http://localhost/"), wrap("https://www.bing.com/search"), "https://cn.bing.com/search"} {
		if _, e := resultURL(u.Host, raw); !errors.Is(e, ErrURL) {
			t.Fatal(raw, e)
		}
	}
}

func TestBrowserThinPage(t *testing.T) {
	n := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := "User-agent: *\nAllow: /\n"
		if r.URL.Path != "/robots.txt" {
			n++
			body = "The full article discusses CPU architecture in detail."
		}
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	browser := renderFunc(func(u *url.URL) (Page, error) {
		return Page{URL: u.String(), Title: "CPU architecture", Text: "Skip to content", Via: "moltskin"}, nil
	})
	f := NewFetcher(client, browser, FetchOptions{Parallel: 1, BrowserFirst: true})
	for _, mode := range []string{"browser", "auto"} {
		page, err := f.Fetch(t.Context(), "https://example.org/doc", mode, "")
		if err != nil || (mode == "browser" && (page.Via != "moltskin" || n != 0)) || (mode == "auto" && (page.Via != "http" || n != 1)) {
			t.Error(mode, page, err, n)
		}
	}
}

func TestBusyPoolDoesNotQueueAuto(t *testing.T) {
	m := NewMoltskin("http://127.0.0.1", "", []string{"only"})
	lease := <-m.profiles
	defer func() { m.profiles <- lease }()
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := "User-agent: *\nAllow: /\n"
		if r.URL.Path != "/robots.txt" {
			body = "Detailed content"
		}
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	f := NewFetcher(client, m, FetchOptions{BrowserFirst: true, Parallel: 1})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	p, err := f.Fetch(ctx, "https://example.org/doc", "auto", "")
	if err != nil || p.Via != "http" || len(m.profiles) != 0 {
		t.Fatal(p, err)
	}
	cancel()
	if _, err = f.Fetch(ctx, "https://example.org/doc", "browser", ""); err == nil {
		t.Fatal("cancelled browser request succeeded")
	}
}
