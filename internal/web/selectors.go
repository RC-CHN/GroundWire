package web

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

// The same fixed set of pages and selectors drives both transports. There
// is no API for clients to supply an endpoint, selector or JS expression.
//
//go:embed results.json
var definitions string

//go:embed results.js
var expressionTemplate string

var resultsExpression = strings.Replace(expressionTemplate, "/*definitions*/", definitions, 1)

type SearchPage struct {
	URL, Param, Row, Link, Title, Snippet, RowDest, Dest string
	OptIn                                                bool
	rows, links, titles, summaries                       cascadia.Selector
	base                                                 *url.URL
}

var pages = loadPages()

func loadPages() map[string]SearchPage {
	var all map[string]SearchPage
	if err := json.Unmarshal([]byte(definitions), &all); err != nil {
		panic(err)
	}
	for key, page := range all {
		u, err := URL(page.URL)
		if err != nil || u.Scheme != "https" || page.Param == "" {
			panic("invalid built-in search page")
		}
		page.base = u
		page.rows = cascadia.MustCompile(page.Row)
		page.links = cascadia.MustCompile(page.Link)
		if page.Title != "" {
			page.titles = cascadia.MustCompile(page.Title)
		}
		page.summaries = cascadia.MustCompile(page.Snippet)
		all[key] = page
	}
	return all
}

func LookupSearchPage(name string) (SearchPage, bool) {
	page, ok := pages[name]
	return page, ok
}

func knownSearchPage(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawPath != "" {
		return false
	}
	for _, page := range pages {
		if u.Host == page.base.Host && u.Path == page.base.Path {
			return true
		}
	}
	return false
}

// Parse the initial server response without executing scripts. Relative
// provider redirects must be decoded and validated before use.
func (p SearchPage) HTMLResults(raw []byte) ([]SearchEntry, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrResults
	}
	var out []SearchEntry
	seen := map[string]bool{}
	for _, row := range cascadia.QueryAll(doc, p.rows) {
		link := cascadia.Query(row, p.links)
		if link == nil {
			continue
		}
		title := link
		if p.titles != nil {
			title = cascadia.Query(row, p.titles)
		}
		for link != nil && link != row && link.Data != "a" {
			link = link.Parent
		}
		if link == nil || link.Data != "a" || title == nil {
			continue
		}
		href := Attr(link, "href")
		if p.RowDest != "" {
			href = Attr(row, p.RowDest)
		}
		if p.Dest != "" {
			href = Attr(link, p.Dest)
		}
		ref, e := p.base.Parse(href)
		if e != nil || href == "" {
			continue
		}
		dest, e := resultURL(p.base.Host, ref.String())
		if e != nil || seen[dest.String()] {
			continue
		}
		label := Clip(Clean(Text(title)), 320)
		if label == "" {
			continue
		}
		seen[dest.String()] = true
		summary := Clip(Clean(Text(cascadia.Query(row, p.summaries))), 700)
		if IsBreadcrumb(dest.String(), summary) {
			// A broad selector can match the display URL before the excerpt.
			summary = ""
			nodes := cascadia.QueryAll(row, p.summaries)
			for _, node := range nodes[1:min(len(nodes), 5)] {
				value := Clip(Clean(Text(node)), 700)
				if value != "" && value != label && !IsBreadcrumb(dest.String(), value) {
					summary = value
					break
				}
			}
		}
		out = append(out, SearchEntry{dest.String(), label, summary})
		if len(out) >= 20 {
			break
		}
	}
	if len(out) == 0 {
		return nil, ErrResults
	}
	return out, nil
}

// IsBreadcrumb recognizes a display path made of the result hostname
// and individual path components. A genuine excerpt can contain arrows.
func IsBreadcrumb(raw, text string) bool {
	host, path, ok := strings.Cut(text, " › ")
	if !ok {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !strings.EqualFold(
		strings.TrimPrefix(host, "www."), strings.TrimPrefix(u.Hostname(), "www.")) {
		return false
	}
	for part := range strings.SplitSeq(path, " › ") {
		if len(strings.Fields(part)) != 1 {
			return false
		}
	}
	return true
}
