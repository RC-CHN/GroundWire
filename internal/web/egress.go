package web

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"time"
)

// Use the complete validated DNS answer. The local resolver's preferred
// family need not be reachable from a remote CONNECT gateway.
func ipv4First(ips []netip.Addr) []netip.Addr {
	ips = slices.Clone(ips)
	slices.SortStableFunc(ips, func(a, b netip.Addr) int {
		if a.Is4() == b.Is4() {
			return 0
		}
		if a.Is4() {
			return -1
		}
		return 1
	})
	return ips
}

func directDocumentDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return nil, e
	}
	ips, e := addresses(ctx, host)
	if e != nil {
		return nil, e
	}
	ips = ipv4First(ips)
	split := slices.IndexFunc(ips, netip.Addr.Is6)
	if split <= 0 {
		return dialAddresses(ctx, network, port, ips)
	}
	return dualDial(ctx, func(c context.Context, second bool) (net.Conn, error) {
		if second {
			return dialAddresses(c, network, port, ips[split:])
		}
		return dialAddresses(c, network, port, ips[:split])
	})
}

// Stagger TCP handshakes for dual-stack documents. No second HTTP request
// is sent. The losing connection is closed even on concurrent cancellation.
func dualDial(ctx context.Context, connect func(context.Context, bool) (net.Conn, error)) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type attempt struct {
		conn net.Conn
		err  error
	}
	done := make(chan attempt)
	start := func(other bool) {
		go func() {
			conn, e := connect(ctx, other)
			select {
			case done <- attempt{conn, e}:
			case <-ctx.Done():
				if conn != nil {
					conn.Close()
				}
			}
		}()
	}
	start(false)
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	remaining := 2
	second := false
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case a := <-done:
			remaining--
			if a.err == nil || remaining == 0 {
				return a.conn, a.err
			}
		case <-timer.C:
		}
		if !second {
			start(true)
			second = true
		}
	}
}

var errGateway = errors.New("document proxy could not reach the destination")

// DocumentClient can optionally route public HTTP reads (including robots
// and feeds) through a trusted HTTP CONNECT proxy. Resolve locally and pin
// each tunnel to a validated address. TLS still verifies the original host.
func DocumentClient(raw string) (*http.Client, error) {
	c := Client()
	if raw == "" {
		c.Transport.(*http.Transport).DialContext = directDocumentDial
		return c, nil
	}
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return nil, errors.New("GW_DOCUMENT_PROXY must be a credential-free HTTP proxy URL")
	}
	proxy := u.Host
	if u.Port() == "" {
		proxy = net.JoinHostPort(u.Hostname(), "80")
	}
	tr := c.Transport.(*http.Transport)
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, e := net.SplitHostPort(address)
		if e != nil || (port != "80" && port != "443") {
			return nil, ErrURL
		}
		ips, e := addresses(ctx, host)
		if e != nil {
			return nil, e
		}
		d := net.Dialer{Timeout: 2300 * time.Millisecond}
		return connectFamilies(ipv4First(ips), func(ip netip.Addr) (net.Conn, error) {
			conn, err := d.DialContext(ctx, "tcp", proxy)
			if err != nil {
				return nil, err
			}
			if err = tunnel(ctx, conn, net.JoinHostPort(ip.String(), port)); err != nil {
				conn.Close()
				return nil, err
			}
			return conn, nil
		})
	}
	return c, nil
}

func connectFamilies(ips []netip.Addr, connect func(netip.Addr) (net.Conn, error)) (net.Conn, error) {
	if len(ips) == 0 {
		return nil, ErrURL
	}
	conn, e := connect(ips[0])
	if !errors.Is(e, errGateway) {
		return conn, e
	}
	for _, ip := range ips[1:] {
		if ip.Is4() != ips[0].Is4() {
			return connect(ip)
		}
	}
	return nil, e
}

func tunnel(ctx context.Context, conn net.Conn, dest string) error {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return err
	}
	if _, e := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", dest, dest); e != nil {
		return e
	}
	reader := bufio.NewReader(io.LimitReader(conn, 32<<10))
	resp, e := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if e == nil && (resp.StatusCode == 502 || resp.StatusCode == 504) {
		return errGateway
	}
	if e != nil || resp.StatusCode != 200 || reader.Buffered() != 0 {
		return errors.New("document proxy rejected tunnel")
	}
	return conn.SetDeadline(time.Time{})
}
