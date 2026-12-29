// Package feeds implements a bounded, operator-selected public feed reader.
// No remote document can add a new allowed origin or recurring feed.
package feeds

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

const maxItems = 2048

var errFormat = errors.New("invalid or unsupported feed")
var namePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type Source struct {
	Name                                  string   `json:"name"`
	URL                                   string   `json:"url"`
	Kind                                  string   `json:"kind"`
	Origins                               []string `json:"origins,omitempty"`
	Prefix                                string   `json:"path_prefix,omitempty"`
	Interval                              string   `json:"interval,omitempty"`
	MaxInterval                           string   `json:"max_interval,omitempty"`
	Refresh                               string   `json:"refresh,omitempty"`
	Delay                                 string   `json:"delay,omitempty"`
	Limit                                 int      `json:"limit,omitempty"`
	interval, maxInterval, refresh, delay time.Duration
	origin                                string
}

func ReadConfig(r io.Reader) ([]Source, error) {
	var feeds []Source
	b, e := web.Read(r, 256<<10)
	if e != nil {
		return nil, e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&feeds) != nil || d.Decode(new(any)) != io.EOF || len(feeds) == 0 || len(feeds) > 100 {
		return nil, errFormat
	}
	seen := map[string]bool{}
	for i := range feeds {
		f := &feeds[i]
		u, e := web.URL(f.URL)
		if e != nil || !namePattern.MatchString(f.Name) || seen[f.Name] || len(f.Origins) > 12 || f.Prefix != "" && !strings.HasPrefix(f.Prefix, "/") {
			return nil, errFormat
		}
		seen[f.Name] = true
		f.URL = u.String()
		f.origin = u.Scheme + "://" + u.Host
		for j, raw := range f.Origins {
			v, e := web.URL(raw)
			if e != nil || v.Path != "/" || v.RawQuery != "" {
				return nil, errFormat
			}
			f.Origins[j] = v.Scheme + "://" + v.Host
		}
		switch f.Kind {
		case "rss", "atom", "sitemap", "list":
		default:
			return nil, errFormat
		}
		if f.Limit == 0 {
			f.Limit = 8
		}
		if f.Limit < 1 || f.Limit > 32 {
			return nil, errFormat
		}
		duration := func(value string, fallback time.Duration) time.Duration {
			if value == "" {
				return fallback
			}
			v, _ := time.ParseDuration(value)
			return v
		}
		f.interval = duration(f.Interval, 5*time.Minute)
		f.maxInterval = duration(f.MaxInterval, max(time.Hour, f.interval))
		f.refresh = duration(f.Refresh, 24*time.Hour)
		f.delay = duration(f.Delay, time.Second)
		if f.interval < time.Minute || f.maxInterval < f.interval || f.maxInterval > 7*24*time.Hour || f.refresh < time.Minute || f.refresh > 30*24*time.Hour || f.delay < 250*time.Millisecond || f.delay > 30*time.Second {
			return nil, errFormat
		}
	}
	return feeds, nil
}

type entry struct {
	URL                       string
	Title, Published, Version string
	Sitemap                   bool
}
type xmlItem struct {
	Title     string `xml:"title"`
	NewsTitle string `xml:"news>title"`
	NewsDate  string `xml:"news>publication_date"`
	Location  string `xml:"loc"`
	LastMod   string `xml:"lastmod"`
	Date      string `xml:"pubDate"`
	Published string `xml:"published"`
	Updated   string `xml:"updated"`
	Links     []struct {
		URL  string `xml:",chardata"`
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
	} `xml:"link"`
}

func (f Source) accepts(u *url.URL, child bool) bool {
	origin := u.Scheme + "://" + u.Host
	if child {
		return origin == f.origin
	}
	return (origin == f.origin || slices.Contains(f.Origins, origin)) && strings.HasPrefix(u.Path, f.Prefix)
}
func (f Source) parse(res web.Resource, child bool) ([]entry, error) {
	base, e := web.URL(res.URL)
	if e != nil || base.Scheme+"://"+base.Host != f.origin {
		return nil, errFormat
	}
	var out []entry
	seen := map[string]bool{}
	add := func(item entry) {
		ref := strings.TrimSpace(item.URL)
		if ref == "" || len(ref) > 4096 || len(out) >= maxItems || item.Sitemap && len(out) >= 64 {
			return
		}
		link, e := base.Parse(ref)
		if e != nil {
			return
		}
		u, e := web.URL(link.String())
		if e != nil || !f.accepts(u, item.Sitemap) {
			return
		}
		key := web.Canonical(u)
		if seen[key] || key == web.Canonical(base) || u.String() == f.URL {
			return
		}
		seen[key] = true
		item.URL = u.String()
		item.Title = web.Clip(web.Clean(item.Title), 320)
		item.Published = web.Clip(web.Clean(item.Published), 80)
		item.Version = web.Clip(web.Clean(item.Version), 100)
		out = append(out, item)
	}
	if f.Kind == "list" {
		page, e := web.ParseHTML(res.Body, base)
		if e != nil || len(page.Links) == 0 {
			return nil, errFormat
		}
		for _, raw := range page.Links {
			add(entry{URL: raw})
		}
		return out, nil
	}
	d := xml.NewDecoder(bytes.NewReader(res.Body))
	root, record := "", ""
	depth := 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errFormat
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > 40 {
				return nil, errFormat
			}
			if depth == 1 {
				if root != "" {
					return nil, errFormat
				}
				root = t.Name.Local
				switch {
				case f.Kind == "rss" && root == "rss":
					record = "item"
				case f.Kind == "atom" && root == "feed":
					record = "entry"
				case f.Kind == "sitemap" && root == "urlset":
					record = "url"
				case f.Kind == "sitemap" && root == "sitemapindex" && !child:
					record = "sitemap"
				default:
					return nil, errFormat
				}
				continue
			}
			if t.Name.Local != record {
				continue
			}
			var v xmlItem
			if d.DecodeElement(&v, &t) != nil {
				return nil, errFormat
			}
			depth--
			it := entry{Title: v.Title, Published: v.Date}
			if f.Kind == "sitemap" {
				it = entry{URL: v.Location, Title: v.NewsTitle, Published: v.NewsDate, Version: v.LastMod, Sitemap: record == "sitemap"}
			} else {
				if f.Kind == "atom" {
					it.Published = v.Published
					it.Version = v.Updated
				}
				for _, l := range v.Links {
					if l.Rel != "" && l.Rel != "alternate" {
						continue
					}
					if l.Href != "" {
						it.URL = l.Href
					} else {
						it.URL = l.URL
					}
					if strings.TrimSpace(it.URL) != "" {
						break
					}
				}
			}
			add(it)
		case xml.EndElement:
			depth--
		}
	}
	if root == "" || depth != 0 {
		return nil, errFormat
	}
	return out, nil
}
