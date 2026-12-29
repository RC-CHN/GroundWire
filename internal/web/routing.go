package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// A route is selected anew on each HTTP hop, including robots and redirects.
// Browser profiles use the route of their initial navigation only.
type route uint8

const (
	directRoute route = iota
	proxyRoute
	autoRoute
)

type documentRoutes struct {
	direct, proxy http.RoundTripper
	rules         map[string]route
	mu            sync.Mutex
	preferred     map[string]time.Time
}

// RoutedDocuments keeps the existing global proxy mode separate. Adaptive
// uplinks are opt-in per DNS suffix and start with a direct connection.
func RoutedDocuments(global, alternate string, rules map[string]string) (*http.Client, error) {
	if alternate == "" && len(rules) == 0 {
		return DocumentClient(global)
	}
	if global != "" || alternate == "" || len(rules) == 0 || len(rules) > 256 {
		return nil, errors.New("use GW_DOCUMENT_ROUTES with GW_DOCUMENT_FALLBACK_PROXY and no global document proxy")
	}
	other, err := DocumentClient(alternate)
	if err != nil {
		return nil, errors.New("invalid GW_DOCUMENT_FALLBACK_PROXY")
	}
	client, _ := DocumentClient("")
	t := &documentRoutes{direct: client.Transport, proxy: other.Transport, rules: make(map[string]route), preferred: make(map[string]time.Time)}
	for raw, value := range rules {
		// URL normalizes DNS case and internationalized labels. Match full labels,
		// not arbitrary strings or IP suffixes.
		if raw == "*" && value == "auto" {
			t.rules["*"] = autoRoute
			continue
		}
		if strings.ContainsAny(raw, "@:/?#%*\\") {
			return nil, errors.New("expected DNS suffix in GW_DOCUMENT_ROUTES")
		}
		u, e := URL("https://gw." + raw)
		if e != nil || !strings.HasPrefix(u.Host, "gw.") {
			return nil, errors.New("invalid GW_DOCUMENT_ROUTES domain")
		}
		key := strings.TrimPrefix(u.Host, "gw.")
		if _, ok := t.rules[key]; ok || key == "" || strings.Contains(key, "..") || strings.HasPrefix(key, ".") || strings.Trim(key, "0123456789.") == "" {
			return nil, errors.New("invalid or duplicate GW_DOCUMENT_ROUTES domain")
		}
		switch value {
		case "direct":
			t.rules[key] = directRoute
		case "auto", "proxy":
			if !strings.Contains(key, ".") {
				return nil, errors.New("alternate route requires a qualified domain")
			}
			if value == "auto" {
				t.rules[key] = autoRoute
			} else {
				t.rules[key] = proxyRoute
			}
		default:
			return nil, errors.New("expected direct, auto or proxy in GW_DOCUMENT_ROUTES")
		}
	}
	client.Transport = t
	return client, nil
}

func (t *documentRoutes) CloseIdleConnections() {
	for _, rt := range []http.RoundTripper{t.direct, t.proxy} {
		if closer, ok := rt.(interface{ CloseIdleConnections() }); ok {
			closer.CloseIdleConnections()
		}
	}
}
func (t *documentRoutes) rule(host string) route {
	if _, e := netip.ParseAddr(host); e == nil {
		return directRoute
	}
	for name := host; name != ""; {
		if r, ok := t.rules[name]; ok {
			return r
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return t.rules["*"]
}
func (t *documentRoutes) preferProxy(host string) bool {
	switch t.rule(host) {
	case proxyRoute:
		return true
	case autoRoute:
		t.mu.Lock()
		defer t.mu.Unlock()
		return time.Now().Before(t.preferred[host])
	}
	return false
}

func (t *documentRoutes) remember(host string, proxy bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !proxy {
		delete(t.preferred, host)
		return
	}
	if len(t.preferred) >= 1024 {
		clear(t.preferred)
	}
	t.preferred[host] = time.Now().Add(5 * time.Minute)
}

// Only connection failures before any HTTP response qualify. Never switch
// on a site response, a URL policy decision, or a certificate failure.
func connectionFailure(err error) bool {
	if err == nil || errors.Is(err, ErrURL) || errors.Is(err, context.Canceled) {
		return false
	}
	var op *net.OpError
	var timeout net.Error
	return errors.Is(err, errGateway) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &op) || errors.As(err, &timeout) && timeout.Timeout()
}

func (t *documentRoutes) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := URL(req.URL.String())
	if err != nil {
		return nil, err
	}
	host := u.Hostname()
	via := t.preferProxy(host)
	first, second := t.direct, t.proxy
	if via {
		first, second = second, first
	}
	trace := traceFor(req.Context())
	trace.setRoute(via, false)
	if t.rule(host) != autoRoute || req.Method != http.MethodGet || req.Body != nil {
		return first.RoundTrip(req)
	}
	// Reserve a tail of the caller's deadline for a second connection. Stop
	// the timer at response headers so a streamed body keeps the parent budget.
	ctx := req.Context()
	budget := 2500 * time.Millisecond
	if at, ok := ctx.Deadline(); ok {
		left := time.Until(at)
		if left < time.Second {
			return first.RoundTrip(req)
		}
		budget = min(budget, left*3/5)
	}
	attempt, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(budget, cancel)
	resp, e := first.RoundTrip(req.WithContext(attempt))
	expired := !timer.Stop()
	if resp != nil && e == nil {
		resp.Body = &cancelBody{resp.Body, cancel}
		return resp, nil
	}
	cancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !connectionFailure(e) && !(expired && errors.Is(e, context.Canceled)) {
		return nil, e
	}
	trace.setRoute(!via, true)
	resp, e = second.RoundTrip(req)
	if e == nil && (resp.StatusCode >= 200 && resp.StatusCode < 300 || u.Path == "/robots.txt" && resp.StatusCode == http.StatusNotFound) {
		t.remember(host, !via)
	}
	return resp, e
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }

// Diagnostics are request-local. Do not expose hosts, paths or proxy addresses.
type FetchTrace struct {
	Route     string `json:"route,omitempty"`
	Switched  bool   `json:"switched,omitempty"`
	RulesMS   int64  `json:"rules_ms,omitempty"`
	BrowserMS int64  `json:"browser_ms,omitempty"`
}
type traceKey struct{}

func WithFetchTrace(ctx context.Context, t *FetchTrace) context.Context {
	return context.WithValue(ctx, traceKey{}, t)
}
func traceFor(ctx context.Context) *FetchTrace {
	t, _ := ctx.Value(traceKey{}).(*FetchTrace)
	return t
}
func (t *FetchTrace) setRoute(proxy, switched bool) {
	if t == nil {
		return
	}
	t.Route = "direct"
	if proxy {
		t.Route = "proxy"
	}
	t.Switched = t.Switched || switched
}
