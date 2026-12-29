package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestURL(t *testing.T) {
	for _, raw := range []string{
		"ftp://example.org/a", "http://u:p@example.org/", "http://localhost/foo", "http://foo.svc.cluster.local/", "http://127.0.0.1/", "http://127.1/", "http://169.254.169.254/", "https://100.100.100.200/", "https://10.0.0.1/", "https://[::ffff:192.168.0.1]/", "http://[::1]/", "http://[fd00::42]/", "http://[64:ff9b::a00:1]/", "https://example.org:444/", "file:///etc/passwd", "http://[fe80::20%25eth0]/",
	} {
		if _, err := URL(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	u, e := URL("https://EXAMPLE.org:443/docs?z=9&utm_source=track&a=1#ref")
	if e != nil || Canonical(u) != "https://example.org/docs?a=1&z=9" || !strings.Contains(u.String(), "utm_source") {
		t.Fatal(u, e)
	}
}

func TestDocument(t *testing.T) {
	u, _ := URL("https://example.org/docs/")
	p, e := ParseHTML([]byte(`<html><head><title> C &amp; Go </title><meta property="article:published_time" content="2026-06-01"></head>
 <body><nav><a href="/other">outside</a></nav><main>Visible <strong>words</strong><p>中文内容</p>
 <script>bad()</script><p hidden>unsafe</p><a href="x">more</a><a href="x#foo">dup</a><a href="http://localhost">bad</a></main></body></html>`), u)
	if e != nil || p.Title != "C & Go" || p.Published != "2026-06-01" || !strings.Contains(p.Text, "中文内容") || strings.Contains(p.Text, "outside") || strings.Contains(p.Text, "unsafe") || strings.Contains(p.Text, "bad()") {
		t.Fatal(p, e)
	}
	if !slices.Equal(p.Links, []string{"https://example.org/other", "https://example.org/docs/x"}) {
		t.Fatal(p.Links)
	}
	if Clip("安全Go", 2) != "安全" {
		t.Fatal("split rune")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestFetchPolicy(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		body := "User-agent: *\nDisallow: /private\n"
		resp := &http.Response{StatusCode: 200, Request: r, Header: http.Header{}}
		switch r.URL.Path {
		case "/robots.txt":
		case "/redirect":
			resp.StatusCode = 302
			resp.Header.Set("Location", "http://127.0.0.1/admin")
		case "/other":
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://other.org/")
		case "/page":
			body = "<main>some content</main>"
			resp.Header.Set("Content-Type", "text/html")
		default:
			t.Fatalf("unexpected fetch %s", r.URL.Path)
		}
		resp.Body = io.NopCloser(strings.NewReader(body))
		return resp, nil
	})}
	f := NewFetcher(client, nil, FetchOptions{UserAgent: "GroundWire/0.1", Parallel: 1})
	for path, want := range map[string]error{"private": ErrRobots, "redirect": ErrURL, "other": ErrURL, "page": nil} {
		p, e := f.Fetch(t.Context(), "https://example.org/"+path, "http", "https://example.org")
		if !errors.Is(e, want) || e == nil && p.Text != "some content" {
			t.Errorf("%s %+v %v", path, p, e)
		}
	}
	if calls != 4 {
		t.Fatalf("want 1 robots + 3 pages, got %d", calls)
	}
}

func TestMoltskinProtocol(t *testing.T) {
	for _, fail := range []bool{true, false} {
		closed := make(chan bool, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer test-key" {
				t.Error("auth missing")
			}
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/profiles/pf_test/") {
			case "POST pages":
				if m["url"] != "https://1.1.1.1/" {
					t.Error("unexpected initial URL")
				}
				io.WriteString(w, `{"data":{"target_id":"tab1"}}`)
			case "POST pages/snapshot":
				if fail {
					w.WriteHeader(504)
					return
				}
				if m["target_id"] != "tab1" {
					t.Error("wrong target")
				}
				if m["text_offset"] == float64(0) {
					io.WriteString(w, `{"data":{"url":"https://1.1.1.1/","title":"doc","text":"Part ","next_text_offset":5,"elements":[{"href":"/help"}]}}`)
				} else {
					io.WriteString(w, `{"data":{"url":"https://1.1.1.1/","text":"two"}}`)
				}
			case "POST pages/evaluate":
				if m["isolated"] != true {
					t.Error("expected isolated metadata")
				}
				io.WriteString(w, `{"data":{"result":{"url":"https://1.1.1.1/","items":[["article:published_time","2026-04-04"]]}}}`)
			case "DELETE pages/tab1":
				closed <- true
			default:
				t.Errorf("unknown path %s", r.URL.Path)
				w.WriteHeader(404)
			}
		}))
		m := NewMoltskin(server.URL, "test-key", []string{"pf_test"})
		target, _ := url.Parse("https://1.1.1.1/")
		p, e := m.Render(context.Background(), target)
		server.Close()
		if fail != (e != nil) || !fail && (p.Published != "2026-04-04" || p.Text != "Part two" || len(p.Links) != 1 || p.Truncated) {
			t.Fatal(p, e)
		}
		if len(closed) != 1 || len(m.profiles) != 1 {
			t.Fatal("resource not released")
		}
	}
}

func TestMoltskinCancellationReleasesTab(t *testing.T) {
	closed := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "POST":
			io.WriteString(w, `{"data":{"target_id":"owned"}}`)
		case "DELETE":
			closed <- r.URL.Path
		}
	}))
	defer server.Close()
	m := NewMoltskin(server.URL, "", []string{"pf_test"})
	target, _ := URL("https://1.1.1.1/")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := m.withTab(ctx, target, func(path, tab string) error {
		if tab != "owned" || len(m.profiles) != 0 {
			t.Fatal("expected an exclusive profile lease")
		}
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || len(m.profiles) != 1 || len(closed) != 1 {
		t.Fatal("cancellation leaked a tab or profile", err)
	}
	if path := <-closed; path != "/api/v1/profiles/pf_test/pages/owned" {
		t.Fatal(path)
	}
}

func TestMoltskinRejectsNavigationBetweenSnapshots(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Offset int `json:"text_offset"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if in.Offset == 0 {
			io.WriteString(w, `{"data":{"url":"https://1.1.1.1/a","text":"one","next_text_offset":3}}`)
		} else {
			io.WriteString(w, `{"data":{"url":"https://1.1.1.1/b","text":"another document"}}`)
		}
	}))
	defer server.Close()
	m := NewMoltskin(server.URL, "", []string{"pf_test"})
	p, err := m.snapshot(t.Context(), "/pages", "tab")
	if !errors.Is(err, ErrBrowser) || p.Text != "" {
		t.Fatal("mixed evidence after navigation", p, err)
	}
}

func TestConcurrentRobotsSeparatePathDecisions(t *testing.T) {
	loading := make(chan struct{})
	release := make(chan struct{})
	var n atomic.Int32
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if n.Add(1) == 1 {
			close(loading)
		}
		<-release
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /forbidden\n"))}, nil
	})}
	f := NewFetcher(client, nil, FetchOptions{UserAgent: "GroundWire", Parallel: 4})
	yes, _ := URL("https://example.org/doc")
	no, _ := URL("https://example.org/forbidden")
	first := make(chan error, 1)
	go func() { first <- f.allowed(t.Context(), yes) }()
	<-loading
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := f.allowed(ctx, yes); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	result := make(chan error, 10)
	for range 10 {
		go func() { result <- f.allowed(t.Context(), no) }()
	}
	close(release)
	if err := <-first; err != nil {
		t.Error(err)
	}
	for range 10 {
		if err := <-result; !errors.Is(err, ErrRobots) {
			t.Error(err)
		}
	}
	if n.Load() != 1 {
		t.Errorf("got %d requests", n.Load())
	}
}
