package web

import (
	"bytes"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const MaxLinks = 160

// Interstitials can arrive with HTTP 200, and a browser snapshot has no
// status code. Reject well-known error titles and short challenge screens
// before content reaches the cache, ranking model or persistent index.
func interstitial(p Page) bool {
	title := strings.ToLower(Clean(p.Title))
	text := strings.ToLower(Clean(Clip(p.Text, 512)))
	for _, label := range []string{
		"403 forbidden", "404 not found", "429 too many requests", "502 bad gateway",
		"503 service unavailable", "504 gateway time-out", "access denied",
		"just a moment...", "安全验证", "访问验证", "验证码", "人机验证",
	} {
		if title == label || (len(p.Text) < 1024 && strings.HasPrefix(text, label)) {
			return true
		}
	}
	return len(p.Text) < 2048 && (strings.Contains(text, "verify you are human") ||
		strings.HasPrefix(title, "请进行安全验证") ||
		(strings.Contains(text, "网站已开启安全防御") && strings.Contains(text, "继续访问")) ||
		(strings.Contains(text, "security defense enabled") && strings.Contains(text, "security verification")) ||
		strings.Contains(text, "验证这些请求") || strings.Contains(text, "此验证码用于确认"))
}

type Page struct {
	Trace     *FetchTrace `json:"fetch_trace,omitempty"`
	URL       string      `json:"url"`
	Title     string      `json:"title"`
	Text      string      `json:"text"`
	Links     []string    `json:"links,omitempty"`
	Modified  string      `json:"modified,omitempty"`
	EventTime string      `json:"event_time,omitempty"`
	Publisher string      `json:"publisher,omitempty"`
	Citations []string    `json:"citations,omitempty"`
	Feed      string      `json:"feed,omitempty"`
	Published string      `json:"published,omitempty"`
	Via       string      `json:"via"`
	Fetched   time.Time   `json:"fetched_at"`
	Truncated bool        `json:"truncated,omitempty"`
}

func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func Clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func Attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func First(n *html.Node, pred func(*html.Node) bool) *html.Node {
	if n == nil {
		return nil
	}
	for c := range n.Descendants() {
		if c.Type == html.ElementNode && pred(c) {
			return c
		}
	}
	return nil
}

func tag(n *html.Node, name string) *html.Node {
	return First(n, func(c *html.Node) bool { return c.Data == name })
}

func Text(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var visit func(*html.Node)
	visit = func(v *html.Node) {
		if b.Len() > 256<<10 {
			return
		}
		if v.Type == html.TextNode {
			b.WriteString(v.Data)
			return
		}
		if v.Type != html.ElementNode && v.Type != html.DocumentNode {
			return
		}
		if Attr(v, "aria-hidden") == "true" || Attr(v, "role") == "navigation" {
			return
		}
		for _, a := range v.Attr {
			if a.Key == "hidden" {
				return
			}
		}
		block := false
		switch v.Data {
		case "nav", "style", "script", "noscript", "template", "aside", "footer", "form", "iframe", "svg", "button", "canvas", "head":
			return
		case "p", "li", "pre", "h1", "h2", "h3", "h4", "h5", "h6", "br", "article", "section", "tr", "div", "blockquote", "td", "hr":
			block = true
			b.WriteByte('\n')
		}
		for c := v.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
		if block {
			b.WriteByte('\n')
		}
	}
	visit(n)
	lines := strings.Split(b.String(), "\n")
	out := lines[:0]
	for _, s := range lines {
		if s = Clean(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

func Decode(data []byte, ct string) ([]byte, error) {
	if utf8.Valid(data) {
		return data, nil
	}
	reader, err := charset.NewReader(bytes.NewReader(data), ct)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(reader, 8<<20))
}

func ParseHTML(raw []byte, at *url.URL) (Page, error) {
	root, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return Page{}, ErrContent
	}
	p := Page{URL: at.String(), Via: "http", Title: Clip(Clean(Text(tag(root, "title"))), 320)}
	if p.Title == "" {
		p.Title = Clip(Clean(Text(tag(root, "h1"))), 320)
	}
	main := tag(root, "main")
	if main == nil {
		main = First(root, func(n *html.Node) bool { return Attr(n, "role") == "main" })
	}
	if main == nil {
		main = tag(root, "article")
	}
	if main == nil {
		main = tag(root, "body")
	}
	p.Text = Text(main)
	if len(p.Text) > 0 {
		p = limitText(p)
	}
	base := at
	if b := tag(root, "base"); b != nil {
		if u, err := at.Parse(Attr(b, "href")); err == nil {
			base = u
		}
	}
	seen := map[string]bool{}
	for n := range root.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		p.nodeMetadata(n)
		if n.Data == "meta" {
			switch strings.ToLower(Attr(n, "property") + Attr(n, "name")) {
			case "og:title":
				if p.Title == "" {
					p.Title = Clip(Clean(Attr(n, "content")), 320)
				}
			}
		}
		if n.Data == "a" && len(p.Links) < MaxLinks && !strings.Contains(strings.ToLower(Attr(n, "rel")), "nofollow") {
			p.Links = appendLink(p.Links, base, Attr(n, "href"), seen)
		}
	}
	return p, nil
}

func appendLink(links []string, base *url.URL, raw string, seen map[string]bool) []string {
	if raw == "" || strings.HasPrefix(raw, "#") {
		return links
	}
	u, err := base.Parse(raw)
	if err != nil {
		return links
	}
	u, err = URL(u.String())
	if err != nil {
		return links
	}
	key := Canonical(u)
	if seen[key] || len(links) >= MaxLinks {
		return links
	}
	seen[key] = true
	return append(links, u.String())
}

func limitText(p Page) Page {
	t := Clip(strings.TrimSpace(p.Text), 40000)
	p.Truncated = p.Truncated || len(t) < len(strings.TrimSpace(p.Text))
	p.Text = t
	return p
}
