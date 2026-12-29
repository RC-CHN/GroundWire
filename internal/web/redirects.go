package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

// Some Google results contain only a first-party redirect. Do not guess an
// address from a breadcrumb. Read one Location from the original search
// host, using the source's transport, without cookies or redirect following.
func googleLink(raw string) bool {
	if !strings.HasPrefix(raw, "https://www.google.com/goto?url=") || len(raw) > 8192 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || strings.Contains(u.RawQuery, "&") {
		return false
	}
	token := u.Query().Get("url")
	return len(token) > 0 && !strings.ContainsAny(token, ":/ \t\n\r")
}

func resolveGoogle(ctx context.Context, route *http.Client, rows []SearchEntry) bool {
	if route == nil {
		return false
	}
	c := http.Client{Transport: route.Transport, CheckRedirect: NoRedirect}
	ctx, cancel := context.WithTimeout(ctx, 2300*time.Millisecond)
	defer cancel()
	var jobs []int
	seen := map[string]bool{}
	for i, row := range rows {
		if googleLink(row.URL) && !seen[row.URL] {
			seen[row.URL] = true
			jobs = append(jobs, i)
			if len(jobs) == 5 {
				break
			}
		}
	}
	var wg sync.WaitGroup
	limit := make(chan struct{}, 3)
	for _, i := range jobs {
		wg.Go(func() {
			select {
			case limit <- struct{}{}:
				defer func() { <-limit }()
			case <-ctx.Done():
				return
			}
			req, e := http.NewRequestWithContext(ctx, "GET", rows[i].URL, nil)
			if e != nil {
				return
			}
			req.Header.Set("User-Agent", "GroundWire/0.1")
			resp, e := c.Do(req)
			if e != nil {
				return
			}
			defer resp.Body.Close()
			var landing string
			switch resp.StatusCode {
			case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
				landing = resp.Header.Get("Location")
			case http.StatusOK:
				if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
					landing = refreshURL(resp.Body)
				}
			case http.StatusForbidden, http.StatusTooManyRequests:
				cancel()
			}
			if u, e := URL(landing); e == nil && u.Host != "google.com" && !strings.HasSuffix(u.Host, ".google.com") {
				rows[i].URL = u.String()
			}
		})
	}
	wg.Wait()
	return len(jobs) > 0
}

// Some link intermediaries use an immediate HTML refresh instead of a
// Location header. Ignore delayed redirects, scripts and arbitrary anchors.
func refreshURL(body io.Reader) string {
	z := html.NewTokenizer(io.LimitReader(body, 64<<10))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			if t.Data == "body" {
				return ""
			}
			if t.Data != "meta" {
				continue
			}
			n := html.Node{Attr: t.Attr}
			if !strings.EqualFold(Attr(&n, "http-equiv"), "refresh") {
				continue
			}
			delay, rest, ok := strings.Cut(Attr(&n, "content"), ";")
			if !ok || strings.TrimSpace(delay) != "0" {
				return ""
			}
			key, raw, ok := strings.Cut(rest, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
				return ""
			}
			return strings.Trim(strings.TrimSpace(raw), "\"'")
		}
	}
}
