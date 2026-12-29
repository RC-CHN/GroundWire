package web

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Only explicit provenance links are evidence of attribution. They remain
// untrusted hints and are never followed by the metadata reader.
func (p *Page) meta(key, value string) {
	if len(value) > 65536 {
		return
	}
	v := Clip(Clean(Clip(value, 512)), 120)
	if v == "" {
		return
	}
	switch strings.ToLower(key) {
	case "article:published_time", "datepublished", "pubdate", "date", "time":
		if p.Published == "" || key == "article:published_time" {
			p.Published = Clip(v, 80)
		}
	case "article:modified_time", "datemodified", "lastmod":
		p.Modified = Clip(v, 80)
	case "startdate":
		p.EventTime = Clip(v, 80)
	case "publisher", "og:site_name":
		if p.Publisher == "" || key == "publisher" {
			p.Publisher = v
		}
	case "cite", "citation", "isbasedon":
		if len(p.Citations) >= 8 || len(value) > 4096 {
			return
		}
		u, e := url.Parse(p.URL)
		if e != nil {
			return
		}
		ref, e := u.Parse(value)
		if e != nil {
			return
		}
		dest, e := URL(ref.String())
		if e == nil && dest.String() != p.URL && !slices.Contains(p.Citations, dest.String()) {
			p.Citations = append(p.Citations, dest.String())
		}
	case "ld":
		if len(value) <= 64<<10 {
			var tree any
			if json.Unmarshal([]byte(value), &tree) == nil {
				p.schema(tree, 0)
			}
		}
	}
}

// Traverse top-level records and graphs only, never nested recommendations.
func (p *Page) schema(v any, depth int) {
	if depth > 5 {
		return
	}
	switch x := v.(type) {
	case []any:
		for _, obj := range x {
			p.schema(obj, depth+1)
		}
	case map[string]any:
		if items, ok := x["@graph"]; ok {
			p.schema(items, depth+1)
		}
		kind, _ := x["@type"].(string)
		if kind != "" && !(strings.HasSuffix(kind, "Article") || strings.HasSuffix(kind, "Posting") || strings.HasSuffix(kind, "Event") || kind == "WebPage" || kind == "Report") {
			return
		}
		for _, k := range []string{"datePublished", "dateModified", "publisher", "isBasedOn", "citation", "startDate"} {
			if k == "startDate" && !strings.HasSuffix(kind, "Event") {
				continue
			}
			values, ok := x[k].([]any)
			if !ok {
				values = []any{x[k]}
			}
			for _, obj := range values {
				if record, ok := obj.(map[string]any); ok {
					obj = record["url"]
					if k == "publisher" {
						obj = record["name"]
					}
				}
				if val, ok := obj.(string); ok {
					p.meta(k, val)
				}
			}
		}
	}
}

func (p *Page) nodeMetadata(n *html.Node) {
	switch n.Data {
	case "script":
		if strings.EqualFold(Attr(n, "type"), "application/ld+json") && n.FirstChild != nil && len(n.FirstChild.Data) <= 64<<10 {
			p.meta("ld", n.FirstChild.Data)
		}
	case "meta":
		k := Attr(n, "property")
		if k == "" {
			k = Attr(n, "name")
		}
		if k == "" {
			k = Attr(n, "itemprop")
		}
		if !strings.EqualFold(k, "ld") {
			p.meta(k, Attr(n, "content"))
		}
	case "time":
		switch strings.ToLower(Attr(n, "itemprop")) {
		case "datemodified", "datepublished":
			p.meta(Attr(n, "itemprop"), Attr(n, "datetime"))
		default:
			if Attr(n, "pubdate") != "" {
				p.meta("time", Attr(n, "datetime"))
			}
		}
	case "blockquote", "q":
		p.meta("cite", Attr(n, "cite"))
	case "a", "link":
		if slices.Contains(strings.Fields(Attr(n, "rel")), "cite") || Attr(n, "itemprop") == "citation" {
			p.meta("cite", Attr(n, "href"))
		}
	}
}

const readMetadata = `(()=>{
 const items=[];
 let remaining=120000;
 for(const el of document.querySelectorAll('meta, time[itemprop], blockquote[cite], q[cite], [rel~="cite"], a[itemprop="citation"], script[type="application/ld+json"]')){
 let key=el.getAttribute('property')||el.name||el.getAttribute('itemprop'), value=el.content||el.dateTime;
 if(el.tagName==='SCRIPT'){key='ld';value=el.textContent}
 else if(el.cite||el.href){key='cite';value=el.cite||el.href}
 if(!key||!value||key.length>80||value.length>65536||value.length>remaining)continue;
 remaining-=value.length;
 items.push([key,value]);
 if(items.length>=100)break;
 }
 return {url:location.href,items};
})()`

// A denied/slow evaluation must not invalidate a successful text snapshot.
func (m *Moltskin) metadata(ctx context.Context, path, target string, p *Page) {
	c, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	var response struct {
		Result struct {
			URL   string
			Items [][2]string
		}
	}
	if m.call(c, "POST", path+"/evaluate", map[string]any{"target_id": target, "isolated": true, "expression": readMetadata}, &response) != nil {
		return
	}
	u, err := URL(response.Result.URL)
	if err != nil || u.String() != p.URL {
		return
	}
	for _, item := range response.Result.Items {
		p.meta(item[0], item[1])
	}
}
