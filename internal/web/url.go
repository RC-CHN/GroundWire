// Package web handles public documents. No application secrets or internal
// service credentials are ever attached to a public request.
package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

var (
	ErrURL     = errors.New("expected a public HTTP(S) URL on a standard port")
	ErrRules   = errors.New("unable to check robots.txt")
	ErrRobots  = errors.New("page unavailable under robots policy")
	ErrContent = errors.New("unsupported, empty or oversized document")
	ErrBrowser = errors.New("browser renderer unavailable")
	ErrBlocked = errors.New("site returned an error or verification page")
)

var special = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 240.0.0.0/4 168.63.129.16/32 2001::/23 2001:db8::/32 2002::/16 3fff::/20") {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// URL performs syntactic checks only. The dialer resolves again and connects
// to a validated literal IP, even when following a redirect.
func URL(raw string) (*url.URL, error) {
	if len(raw) > 4096 || strings.Contains(raw, "\\") {
		return nil, ErrURL
	}
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, ErrURL
	}
	if p := u.Port(); p != "" && !(p == "80" && u.Scheme == "http" || p == "443" && u.Scheme == "https") {
		return nil, ErrURL
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip, e := netip.ParseAddr(h); e == nil {
		if !public(ip) {
			return nil, ErrURL
		}
		h = ip.Unmap().String()
		if strings.Contains(h, ":") {
			h = "[" + h + "]"
		}
	} else {
		h, e = idna.Lookup.ToASCII(h)
		if e != nil || !strings.Contains(h, ".") || strings.HasSuffix(h, ".") || strings.Trim(h, "0123456789.") == "" {
			return nil, ErrURL
		}
		for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".svc", ".home.arpa", ".onion"} {
			if strings.HasSuffix(h, suffix) {
				return nil, ErrURL
			}
		}
	}
	u.Host = h
	u.Fragment = ""
	u.RawFragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// Canonical is a deduplication key. Signed and order-sensitive URLs are
// fetched as received, not with the canonicalized query string.
func Canonical(u *url.URL) string {
	v := *u
	q := v.Query()
	for k := range q {
		name := strings.ToLower(k)
		if strings.HasPrefix(name, "utm_") || name == "gclid" || name == "fbclid" || name == "msclkid" {
			q.Del(k)
		}
	}
	v.RawQuery = q.Encode()
	v.ForceQuery = false
	return v.String()
}

func addresses(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, ErrURL
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, ErrURL
		}
	}
	return ips, nil
}

func checkPublic(ctx context.Context, u *url.URL) error {
	_, err := addresses(ctx, u.Hostname())
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return nil, ErrURL
	}
	ips, e := addresses(ctx, host)
	if e != nil {
		return nil, e
	}
	return dialAddresses(ctx, network, port, ips)
}

func dialAddresses(ctx context.Context, network, port string, ips []netip.Addr) (net.Conn, error) {
	d := net.Dialer{Timeout: 2300 * time.Millisecond, KeepAlive: 30 * time.Second}
	err := ErrURL
	for _, ip := range ips {
		var c net.Conn
		c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

// Client deliberately ignores ambient HTTP proxies. They could resolve the
// destination differently or route an untrusted redirect into the cluster.
func Client() *http.Client {
	// Source and page requests have separate configurable context deadlines.
	// A shorter transport header timeout would silently override both.
	tr := &http.Transport{
		DialContext:            dial,
		MaxConnsPerHost:        4,
		MaxIdleConns:           64,
		IdleConnTimeout:        45 * time.Second,
		TLSHandshakeTimeout:    4 * time.Second,
		MaxResponseHeaderBytes: 128 << 10,
		ForceAttemptHTTP2:      true,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return ErrURL
		}
		_, err := URL(req.URL.String())
		return err
	}}
}

func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// ServiceClient is for configured internal APIs. It never inherits proxy
// environment variables or forwards credentials on redirects.
func ServiceClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			IdleConnTimeout: 45 * time.Second, MaxResponseHeaderBytes: 128 << 10,
			ForceAttemptHTTP2: true,
		},
		CheckRedirect: NoRedirect,
	}
}
