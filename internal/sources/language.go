package sources

import (
	"net/url"
	"strings"

	"github.com/RC-CHN/GroundWire/internal/web"
	"golang.org/x/text/language"
)

// Location settings are hints, not hard filters on the language of results.
func setLanguage(name string, q url.Values, lang string) {
	tag, err := language.Parse(lang)
	if err != nil {
		return
	}
	base, _, region := tag.Raw()
	if name == "google" {
		q.Set("hl", lang)
		if region.IsCountry() {
			q.Set("gl", strings.ToLower(region.String()))
		}
	}
	if name == "bing" {
		q.Set("setlang", lang)
		if region.IsCountry() {
			q.Set("mkt", base.String()+"-"+region.String())
		}
	}
	if name == "duckduckgo" && region.IsCountry() {
		market := strings.ToLower(region.String()) + "-" + base.String()
		switch market {
		case "cn-zh", "tw-zh", "us-en", "de-de", "fr-fr", "jp-ja", "es-es", "kr-ko", "au-en", "ca-en", "ca-fr", "it-it", "br-pt":
			q.Set("kl", market)
		case "gb-en":
			q.Set("kl", "uk-en")
		}
	}
}

// PageURL constructs the public search form URL. Browser and HTTP diagnostics
// must use the same form, including region and language.
func PageURL(name, query, lang string) (*url.URL, error) {
	page, ok := web.LookupSearchPage(name)
	if !ok {
		return nil, web.ErrURL
	}
	u, _ := url.Parse(page.URL)
	q := url.Values{page.Param: {query}}
	setLanguage(name, q, lang)
	u.RawQuery = q.Encode()
	return u, nil
}
