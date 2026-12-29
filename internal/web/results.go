package web

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrResults = errors.New("browser returned no usable search results")
var ErrSearchInterstitial = errors.Join(ErrResults, errors.New("unexpected search location or blocked page"))
var ErrNoDestinations = errors.Join(ErrResults, errors.New("no usable destinations in search rows"))

type SearchEntry struct{ URL, Title, Snippet string }

func bingHost(host string) bool { return host == "www.bing.com" || host == "cn.bing.com" }

// Bing can select its mainland site after navigation. Do not accept arbitrary
// subdomains or provider redirects to login, consent or verification pages.
func searchLocation(u *url.URL, origin, path string) bool {
	if path != u.Path {
		return false
	}
	return origin == "https://"+u.Host ||
		(u.Host == "www.bing.com" && origin == "https://cn.bing.com")
}

// Some Bing markets wrap original URLs in a tracking link. Extract the
// public destination locally and validate it just like any direct URL.
func resultURL(engineHost, raw string) (*url.URL, error) {
	if bingHost(engineHost) && (strings.HasPrefix(raw, "https://www.bing.com/ck/a?") ||
		strings.HasPrefix(raw, "https://cn.bing.com/ck/a?")) {
		if len(raw) > 16<<10 {
			return nil, ErrURL
		}
		link, err := url.Parse(raw)
		if err != nil {
			return nil, ErrURL
		}
		encoded, ok := strings.CutPrefix(link.Query().Get("u"), "a1")
		if !ok {
			return nil, ErrURL
		}
		data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
		if err != nil || !utf8.Valid(data) {
			return nil, ErrURL
		}
		raw = string(data)
	}
	// Accept only explicit destinations. Opaque tracking IDs and consent
	// pages must never become evidence or be passed to document fetchers.
	if link, err := url.Parse(raw); err == nil {
		switch {
		case engineHost == "www.google.com" && link.Host == engineHost && (link.Path == "/url" || link.Path == "/goto"):
			raw = link.Query().Get("url")
			if raw == "" {
				raw = link.Query().Get("q")
			}
		case engineHost == "html.duckduckgo.com" && (link.Host == "duckduckgo.com" || link.Host == engineHost):
			raw = link.Query().Get("uddg")
		case engineHost == "search.yahoo.com" && (link.Host == "r.search.yahoo.com" || link.Host == "rd.search.yahoo.com"):
			_, rest, ok := strings.Cut(link.EscapedPath(), "/RU=")
			if !ok {
				return nil, ErrURL
			}
			raw, _, _ = strings.Cut(rest, "/RK=")
			raw, _, _ = strings.Cut(raw, "/RS=")
			raw, err = url.PathUnescape(raw)
			if err != nil {
				return nil, ErrURL
			}
		}
	}
	dest, err := URL(raw)
	if err != nil || dest.Host == engineHost || (engineHost == "www.baidu.com" && dest.Host == "image.baidu.com") || (engineHost == "search.yahoo.com" && strings.HasSuffix(dest.Host, ".search.yahoo.com")) || (bingHost(engineHost) && bingHost(dest.Host)) {
		return nil, ErrURL
	}
	return dest, nil
}

// SearchResults only accepts the fixed provider pages supported by results.js.
// A changed origin, challenge page or empty response never triggers a retry
// against the same engine from a different network.
func (m *Moltskin) SearchResults(ctx context.Context, u *url.URL, route *http.Client) ([]SearchEntry, error) {
	if !knownSearchPage(u) {
		return nil, ErrURL
	}
	var hits []SearchEntry
	err := m.withTab(ctx, u, func(path, target string) error {
		for i := 0; i < 32; i++ {
			var response struct {
				Result struct {
					Origin, Path string
					Items        []SearchEntry
					Blocked      bool
				}
			}
			err := m.call(ctx, "POST", path+"/evaluate", map[string]any{
				"target_id": target, "isolated": true, "expression": resultsExpression,
			}, &response)
			if err != nil {
				return err
			}
			r := response.Result
			if r.Origin != "" && r.Origin != "null" {
				if !searchLocation(u, r.Origin, r.Path) || r.Blocked {
					return ErrSearchInterstitial
				}
				// A search page may render placeholder anchors before filling
				// their destinations. Resolve each redirect batch only once.
				attempted := len(r.Items) > 0 && u.Host == "www.google.com" && resolveGoogle(ctx, route, r.Items)
				seen := map[string]bool{}
				for _, it := range r.Items {
					dest, e := resultURL(u.Host, it.URL)
					if e != nil || Clean(it.Title) == "" || seen[dest.String()] {
						continue
					}
					seen[dest.String()] = true
					hits = append(hits, SearchEntry{dest.String(), Clip(Clean(it.Title), 320), Clip(Clean(it.Snippet), 700)})
					if len(hits) == 20 {
						break
					}
				}
				if len(hits) > 0 {
					return nil
				}
				if attempted {
					return ErrNoDestinations
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(220 * time.Millisecond):
			}
		}
		return ErrResults
	})
	return hits, err
}
