// Package config reads process configuration once. Public web traffic and
// trusted internal service clients have independent network policies.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

type Endpoint struct{ URL, Key, Model string }

type Config struct {
	AdaptiveSources, Diversity                              bool
	FeedRetention                                           time.Duration
	FreshCacheTTL                                           time.Duration
	DocumentProxy, FeedsFile                                string
	DocumentRoutes                                          map[string]string
	DocumentFallback, FallbackProfile                       string
	Listen, Token, Engines, DB, UserAgent                   string
	SearchProxy, ProxyEngines, BingFormat                   string
	EngineProxies, EngineProfiles                           map[string]string
	Language, RenderPolicy, BrowserEngines                  string
	Embed, Rerank                                           Endpoint
	Revision                                                string
	BrowserURL, BrowserKey                                  string
	Profiles                                                []string
	Timeout, SourceTimeout, FetchTimeout, ModelTimeout, TTL time.Duration
	BalancedFetch, SourceGrace, FetchGrace                  time.Duration
	QueryRefinement                                         bool
	Parallel, MaxRequests, CacheEntries                     int
}

func assignments(key, value string) (map[string]string, error) {
	out := make(map[string]string)
	if value == "" {
		return out, nil
	}
	for pair := range strings.SplitSeq(value, ",") {
		name, v, ok := strings.Cut(pair, "=")
		name, v = strings.TrimSpace(name), strings.TrimSpace(v)
		if !ok || name == "" || v == "" || out[name] != "" {
			return nil, fmt.Errorf("expected unique engine=value pairs in GW_%s", key)
		}
		out[name] = v
	}
	return out, nil
}

func Load() (Config, error) { return load(true) }

// LoadWorker reads indexing and feed settings without requiring a server token
// or resolving unused search routes. These commands never bind a socket.
func LoadWorker() (Config, error) { return load(false) }

func load(serve bool) (Config, error) {
	var err error
	get := func(key, fallback string) string {
		if v, ok := os.LookupEnv("GW_" + key); ok {
			return strings.TrimSpace(v)
		}
		return fallback
	}
	number := func(k string, d, max int) int {
		n, e := strconv.Atoi(get(k, strconv.Itoa(d)))
		if e != nil || n < 1 || n > max {
			err = fmt.Errorf("GW_%s must be between 1 and %d", k, max)
		}
		return n
	}
	duration := func(k, d string) time.Duration {
		v, e := time.ParseDuration(get(k, d))
		if e != nil || v <= 0 {
			err = fmt.Errorf("invalid GW_%s duration", k)
		}
		return v
	}
	endpoint := func(k string) Endpoint { return Endpoint{get(k+"_URL", ""), get(k+"_KEY", ""), get(k+"_MODEL", "")} }
	c := Config{
		FeedRetention:    duration("FEED_RETENTION", "720h"),
		FreshCacheTTL:    duration("FRESH_CACHE_TTL", "60s"),
		DocumentProxy:    get("DOCUMENT_PROXY", ""),
		DocumentFallback: get("DOCUMENT_FALLBACK_PROXY", ""),
		FeedsFile:        get("FEEDS_FILE", ""),
		Listen:           get("LISTEN", "127.0.0.1:8080"),
		Token:            get("API_KEY", ""),
		DB:               get("DATABASE_URL", ""),
		Engines:          get("ENGINES", "bing:1,so360:1,sogou:1,duckduckgo:1"),
		SearchProxy:      get("SEARCH_PROXY", ""),
		ProxyEngines:     get("PROXY_ENGINES", ""),
		BingFormat:       get("BING_FORMAT", "rss"),
		RenderPolicy:     get("RENDER_POLICY", "browser-first"),
		BrowserEngines:   get("BROWSER_ENGINES", "auto"),
		UserAgent:        get("USER_AGENT", "GroundWire/0.1 (+https://github.com/RC-CHN/GroundWire)"),
		Embed:            endpoint("EMBED"),
		Rerank:           endpoint("RERANK"),
		Revision:         get("EMBED_REVISION", ""),
		BrowserURL:       strings.TrimRight(get("MOLTSKIN_URL", ""), "/"),
		BrowserKey:       get("MOLTSKIN_KEY", ""),
		Timeout:          duration("TIMEOUT", "28s"),
		SourceTimeout:    duration("SOURCE_TIMEOUT", "4s"),
		FetchTimeout:     duration("FETCH_TIMEOUT", "8s"),
		BalancedFetch:    duration("BALANCED_FETCH_TIMEOUT", "4500ms"),
		SourceGrace:      duration("SOURCE_GRACE", "1200ms"),
		ModelTimeout:     duration("MODEL_TIMEOUT", "4s"),
		TTL:              duration("CACHE_TTL", "6h"),
		Parallel:         number("FETCH_CONCURRENCY", 6, 64),
		MaxRequests:      number("MAX_REQUESTS", 12, 128),
		CacheEntries:     number("CACHE_ENTRIES", 128, 2048),
	}
	if err != nil {
		return c, err
	}
	c.DocumentRoutes, err = assignments("DOCUMENT_ROUTES", get("DOCUMENT_ROUTES", ""))
	if !serve {
		c.Listen, c.Token = "127.0.0.1:8080", ""
		c.BrowserURL, c.BrowserKey, c.Rerank = "", "", Endpoint{}
	}
	if err != nil {
		return c, err
	}
	if c.AdaptiveSources, err = strconv.ParseBool(get("ADAPTIVE_SOURCES", "true")); err != nil {
		return c, fmt.Errorf("invalid GW_ADAPTIVE_SOURCES")
	}
	if c.Diversity, err = strconv.ParseBool(get("DIVERSITY", "true")); err != nil {
		return c, fmt.Errorf("invalid GW_DIVERSITY")
	}
	c.QueryRefinement, err = strconv.ParseBool(get("QUERY_REFINEMENT", "true"))
	if err != nil {
		return c, fmt.Errorf("invalid GW_QUERY_REFINEMENT")
	}
	c.FetchGrace, err = time.ParseDuration(get("FETCH_GRACE", "850ms"))
	if err != nil || c.FetchGrace < 0 {
		return c, fmt.Errorf("invalid GW_FETCH_GRACE duration")
	}
	if c.Language, err = web.Language(get("LANGUAGE", "")); err != nil {
		return c, fmt.Errorf("GW_LANGUAGE: %w", err)
	}
	if c.RenderPolicy != "browser-first" && c.RenderPolicy != "http-first" && c.RenderPolicy != "adaptive" {
		return c, fmt.Errorf("GW_RENDER_POLICY must be browser-first, http-first or adaptive")
	}
	host, _, e := net.SplitHostPort(c.Listen)
	if e != nil {
		return c, fmt.Errorf("invalid GW_LISTEN")
	}
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && c.Token == "" {
		return c, fmt.Errorf("set GW_API_KEY before listening outside loopback")
	}
	if c.UserAgent == "" {
		return c, fmt.Errorf("empty GW_USER_AGENT")
	}
	for name, ep := range map[string]Endpoint{"EMBED": c.Embed, "RERANK": c.Rerank, "MOLTSKIN": {URL: c.BrowserURL, Key: c.BrowserKey}} {
		if ep.URL == "" && ep.Model == "" && ep.Key == "" {
			continue
		}
		u, e := url.Parse(ep.URL)
		if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Fragment != "" {
			return c, fmt.Errorf("invalid GW_%s_URL", name)
		}
		if name != "MOLTSKIN" && ep.Model == "" {
			return c, fmt.Errorf("missing GW_%s_MODEL", name)
		}
	}
	if c.DB != "" && c.Embed.URL != "" && c.Revision == "" {
		return c, fmt.Errorf("GW_EMBED_REVISION is required with persistent embeddings")
	}
	if !serve {
		return c, nil
	}
	seen := map[string]bool{}
	for s := range strings.SplitSeq(get("MOLTSKIN_PROFILES", ""), ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if seen[s] || strings.ContainsAny(s, "./?#%\\") {
			return c, fmt.Errorf("invalid or duplicate Moltskin profile")
		}
		seen[s] = true
		c.Profiles = append(c.Profiles, s)
	}
	if (len(c.Profiles) > 0) != (c.BrowserURL != "") {
		return c, fmt.Errorf("configure GW_MOLTSKIN_URL and GW_MOLTSKIN_PROFILES together")
	}
	c.EngineProxies, err = assignments("ENGINE_PROXIES", get("ENGINE_PROXIES", ""))
	if err != nil {
		return c, err
	}
	c.EngineProfiles, err = assignments("MOLTSKIN_ENGINE_PROFILES", get("MOLTSKIN_ENGINE_PROFILES", ""))
	if err != nil {
		return c, err
	}
	for _, id := range c.EngineProfiles {
		if c.BrowserURL == "" || seen[id] || strings.ContainsAny(id, "./?#%\\= \t\r\n") {
			return c, fmt.Errorf("invalid or shared GW_MOLTSKIN_ENGINE_PROFILES profile")
		}
		seen[id] = true
	}
	c.FallbackProfile = get("MOLTSKIN_FALLBACK_PROFILE", "")
	if id := c.FallbackProfile; id != "" && (c.BrowserURL == "" || c.DocumentFallback == "" || seen[id] || strings.ContainsAny(id, "./?#%\\= \t\r\n")) {
		return c, fmt.Errorf("invalid or shared GW_MOLTSKIN_FALLBACK_PROFILE")
	}
	if len(c.DocumentRoutes) > 0 && get("BROWSER_PROXY", "") != "" {
		return c, fmt.Errorf("GW_DOCUMENT_ROUTES requires a direct default browser pool")
	}
	return c, nil
}
