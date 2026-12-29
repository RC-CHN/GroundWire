package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func routed(t *testing.T) (*http.Client, *documentRoutes) {
	t.Helper()
	c, e := RoutedDocuments("", "http://proxy.test:8080", map[string]string{"CN": "direct", "example.org": "auto", "edge.example.org": "proxy", "docs.edge.example.org": "direct"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.CloseIdleConnections)
	return c, c.Transport.(*documentRoutes)
}
func TestHostRules(t *testing.T) {
	_, rt := routed(t)
	for host, want := range map[string]route{
		"edge.example.org": proxyRoute, "news.edge.example.org": proxyRoute, "docs.edge.example.org": directRoute, "www.docs.edge.example.org": directRoute, "anotherexample.org": directRoute, "example.org.external.test": directRoute,
		"example.org": autoRoute, "test.example.org": autoRoute, "site.cn": directRoute, "1.1.1.1": directRoute} {
		if rt.rule(host) != want {
			t.Error(host)
		}
	}
	for _, rules := range []map[string]string{
		nil, {"cn": "proxy"}, {"*": "direct"}, {"a.com:80": "proxy"}, {"a..com": "auto"}, {"a.com/x": "direct"}, {"HTTPS://a.com": "direct"}, {"127.0.0.1": "auto"}, {"other.test": "x"}, {"ex.com": "auto", "EX.COM": "auto"},
	} {
		if _, e := RoutedDocuments("", "http://proxy.test:8080", rules); e == nil {
			t.Errorf("accepted %v", rules)
		}
	}
	if _, e := RoutedDocuments("http://one.test:1080", "http://two.test:1080", map[string]string{"example.org": "direct"}); e == nil {
		t.Fatal("ambiguous global proxy")
	}
}

func docResponse(r *http.Request, code int, body string) *http.Response {
	return &http.Response{Request: r, StatusCode: code, Header: http.Header{"Content-Type": []string{"text/plain"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func TestAdaptiveConnections(t *testing.T) {
	c, rt := routed(t)
	var direct, proxy int
	broken := true
	rt.direct = roundTrip(func(r *http.Request) (*http.Response, error) {
		direct++
		if broken {
			return nil, io.EOF
		}
		return docResponse(r, 200, "direct"), nil
	})
	rt.proxy = roundTrip(func(r *http.Request) (*http.Response, error) {
		proxy++
		if !broken {
			return nil, io.ErrUnexpectedEOF
		}
		return docResponse(r, 200, "proxy"), nil
	})
	get := func(host string) FetchTrace {
		var trace FetchTrace
		req, _ := http.NewRequestWithContext(WithFetchTrace(t.Context(), &trace), "GET", "https://"+host+"/item", nil)
		res, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		return trace
	}
	tr := get("a.example.org")
	if !tr.Switched || tr.Route != "proxy" || direct != 1 || proxy != 1 || rt.preferProxy("b.example.org") {
		t.Fatal(direct, proxy, tr)
	}
	tr = get("a.example.org")
	if tr.Switched || tr.Route != "proxy" || direct != 1 || proxy != 2 {
		t.Fatal(direct, proxy, tr)
	}
	broken = false
	tr = get("a.example.org")
	if !tr.Switched || tr.Route != "direct" || rt.preferProxy("a.example.org") {
		t.Fatal(tr)
	}
	rt.preferred["a.example.org"] = time.Now().Add(-time.Second)
	tr = get("a.example.org")
	if tr.Route != "direct" || tr.Switched {
		t.Fatal(tr)
	}
}
func TestNoRetryOnPolicyOrHTTPResponse(t *testing.T) {
	c, rt := routed(t)
	rt.proxy = roundTrip(func(r *http.Request) (*http.Response, error) { t.Fatal("unexpected alternate route"); return nil, nil })
	for _, code := range []int{401, 403, 429, 500, 503} {
		rt.direct = roundTrip(func(r *http.Request) (*http.Response, error) { return docResponse(r, code, "refused"), nil })
		res, e := c.Get("https://example.org/doc")
		if e != nil || res.StatusCode != code {
			t.Fatal(e)
		}
		res.Body.Close()
	}
	for _, err := range []error{ErrURL, context.Canceled, errors.New("certificate error")} {
		rt.direct = roundTrip(func(r *http.Request) (*http.Response, error) { return nil, err })
		if _, e := c.Get("https://example.org/"); !errors.Is(e, err) {
			t.Fatal(e)
		}
	}
	rt.direct = roundTrip(func(r *http.Request) (*http.Response, error) { return nil, io.EOF })
	if _, e := c.Get("https://site.cn/info"); !errors.Is(e, io.EOF) {
		t.Fatal(e)
	}
}
func TestRouteAcrossRedirectAndBrowser(t *testing.T) {
	c, rt := routed(t)
	var calls []string
	responder := func(label string) roundTrip {
		return func(r *http.Request) (*http.Response, error) {
			calls = append(calls, label+" "+r.URL.Hostname()+r.URL.Path)
			if r.URL.Path == "/robots.txt" {
				return docResponse(r, 200, "User-agent: *\nDisallow: /deny"), nil
			}
			if r.URL.Path == "/link" {
				resp := docResponse(r, 302, "")
				resp.Header.Set("Location", "https://docs.edge.example.org/news")
				return resp, nil
			}
			return docResponse(r, 200, "article"), nil
		}
	}
	rt.direct, rt.proxy = responder("direct"), responder("proxy")
	browser := func(label string) renderFunc {
		return func(u *url.URL) (Page, error) { return Page{URL: u.String(), Via: "moltskin", Text: label}, nil }
	}
	f := NewFetcher(c, browser("primary"), FetchOptions{Alternate: browser("secondary"), UserAgent: "Example", Parallel: 1})
	_, e := f.Fetch(t.Context(), "https://edge.example.org/link", "http", "")
	if e != nil || strings.Join(calls, ",") != "proxy edge.example.org/robots.txt,proxy edge.example.org/link,direct docs.edge.example.org/robots.txt,direct docs.edge.example.org/news" {
		t.Fatal(calls, e)
	}
	for host, want := range map[string]string{"edge.example.org": "secondary", "docs.edge.example.org": "primary", "other.test": "primary"} {
		p, e := f.Fetch(t.Context(), "https://"+host+"/article", "browser", "")
		if e != nil || p.Text != want {
			t.Fatal(host, p, e)
		}
	}
	if _, e := f.Fetch(t.Context(), "https://edge.example.org/deny", "auto", ""); !errors.Is(e, ErrRobots) {
		t.Fatal(e)
	}
}
func TestAdaptiveRenderer(t *testing.T) {
	var calls int
	primary := renderFunc(func(u *url.URL) (Page, error) {
		calls++
		if calls == 1 {
			return Page{}, ErrBrowser
		}
		return Page{URL: u.String(), Via: "moltskin", Text: strings.Repeat("interactive ", 30)}, nil
	})
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := strings.Repeat("news ", 40)
		if r.URL.Path == "/robots.txt" {
			body = "User-agent: *\nAllow: /"
		}
		if r.URL.Path == "/app" {
			body = "loading"
		}
		return docResponse(r, 200, body), nil
	})}
	f := NewFetcher(client, primary, FetchOptions{BrowserFirst: true, Adaptive: true, Parallel: 1})
	for _, x := range []struct {
		path, mode, want string
		calls            int
	}{
		{"/first", "auto", "http", 1}, {"/next", "auto", "http", 1}, {"/app", "auto", "moltskin", 2}, {"/manual", "browser", "moltskin", 3}, {"/raw", "http", "http", 3},
	} {
		p, e := f.Fetch(t.Context(), "https://other.test"+x.path, x.mode, "")
		if e != nil || p.Via != x.want || calls != x.calls {
			t.Fatal(x, p, e, calls)
		}
	}
}

func TestTunnelFamilyChoice(t *testing.T) {
	v4, v6 := netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("2606:4700:4700::1111")
	original := []netip.Addr{v6, v4, v4}
	ordered := ipv4First(original)
	if !slices.Equal(ordered, []netip.Addr{v4, v4, v6}) || original[0] != v6 {
		t.Fatal(ordered)
	}
	for _, tc := range []struct {
		result error
		want   int
	}{{nil, 1}, {ErrRobots, 1}, {errGateway, 2}, {errors.New("refused"), 1}} {
		var tried []netip.Addr
		_, _ = connectFamilies(ordered, func(ip netip.Addr) (net.Conn, error) { tried = append(tried, ip); return nil, tc.result })
		if len(tried) != tc.want || tried[0] != v4 || tc.want == 2 && tried[1] != v6 {
			t.Fatal(tried)
		}
	}
	_, e := connectFamilies([]netip.Addr{v6}, func(ip netip.Addr) (net.Conn, error) {
		if ip != v6 {
			t.Fatal(ip)
		}
		return nil, errGateway
	})
	if !errors.Is(e, errGateway) {
		t.Fatal(e)
	}
}
func TestDualDial(t *testing.T) {
	for _, immediate := range []bool{false, true} {
		left, right := net.Pipe()
		closed := make(chan struct{})
		c, e := dualDial(t.Context(), func(ctx context.Context, second bool) (net.Conn, error) {
			if second {
				return left, nil
			}
			defer close(closed)
			if immediate {
				return nil, io.EOF
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if c != left || e != nil {
			t.Fatal(c, e)
		}
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("dial did not stop")
		}
		c.Close()
		right.Close()
	}
}
func TestWildcardAndParentCancellation(t *testing.T) {
	c, e := RoutedDocuments("", "http://proxy.test:8080", map[string]string{"*": "auto", "cn": "direct", "example.com": "direct"})
	if e != nil {
		t.Fatal(e)
	}
	rt := c.Transport.(*documentRoutes)
	if rt.rule("site.cn") != directRoute || rt.rule("s.example.com") != directRoute || rt.rule("remote.test") != autoRoute || rt.rule("1.1.1.1") != directRoute {
		t.Fatal("bad wildcard policy")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rt.direct = roundTrip(func(r *http.Request) (*http.Response, error) { cancel(); return nil, io.EOF })
	rt.proxy = roundTrip(func(r *http.Request) (*http.Response, error) { t.Fatal("retried canceled request"); return nil, io.EOF })
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://remote.test/", nil)
	if _, e = c.Do(req); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestRecoveryBeforeDeadline(t *testing.T) {
	c, rt := routed(t)
	rt.direct = roundTrip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })
	rt.proxy = roundTrip(func(r *http.Request) (*http.Response, error) { return docResponse(r, 200, "alternate"), nil })
	ctx, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer stop()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://example.org/robots.txt", nil)
	res, e := c.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if !rt.preferProxy("example.org") {
		t.Fatal("failed to promote backup")
	}
}
