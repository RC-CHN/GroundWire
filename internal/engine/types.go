// Package engine orchestrates discovery, extraction, ranking and bounded site walks.
package engine

import (
	"context"
	"errors"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

var (
	ErrInput    = errors.New("invalid input")
	ErrCooldown = errors.New("source in cooldown")
	ErrSources  = errors.New("all search sources unavailable")
)

type SearchRequest struct {
	Freshness       string            `json:"freshness,omitempty" jsonschema:"Recency preference such as 2h or 7d"`
	After           string            `json:"after,omitempty" jsonschema:"Inclusive publication date or RFC3339 time"`
	Before          string            `json:"before,omitempty" jsonschema:"Exclusive publication date or RFC3339 time"`
	Timezone        string            `json:"timezone,omitempty" jsonschema:"IANA time zone for dates without an offset. Defaults to UTC"`
	SearchLanguages []string          `json:"search_languages,omitempty" jsonschema:"One to three BCP 47 search locales"`
	Translations    map[string]string `json:"translations,omitempty" jsonschema:"Optional translated queries keyed by search locale"`
	Query           string            `json:"query" jsonschema:"Web search query (1 to 512 characters)"`
	Language        string            `json:"language,omitempty" jsonschema:"Preferred search language as a BCP 47 tag such as zh-CN or en-US"`
	Mode            string            `json:"mode,omitempty" jsonschema:"fast for snippets, balanced for evidence, deep for more pages"`
	Limit           int               `json:"limit,omitempty" jsonschema:"Maximum results, 1 to 10, default 5"`
}

type PageRequest struct {
	URL    string `json:"url" jsonschema:"Public HTTP or HTTPS page URL"`
	Render string `json:"render,omitempty" jsonschema:"auto, http, or browser"`
}

type CrawlRequest struct {
	URL   string `json:"url"`
	Limit int    `json:"limit,omitempty" jsonschema:"Page budget, 1 to 12"`
	Depth int    `json:"depth,omitempty" jsonschema:"Maximum link depth, 1 or 2"`
}

type Mapping struct {
	URL   string   `json:"url"`
	Links []string `json:"links"`
}

type CrawlResponse struct {
	Pages   []web.Page `json:"pages"`
	Skipped int        `json:"skipped"`
}

type Result struct {
	Modified         string   `json:"modified,omitempty"`
	EventTime        string   `json:"event_time,omitempty"`
	DateSource       string   `json:"date_source,omitempty"`
	Publisher        string   `json:"publisher,omitempty"`
	Citations        []string `json:"citations,omitempty"`
	Feed             string   `json:"feed,omitempty"`
	AlsoAt           []string `json:"also_at,omitempty"`
	MatchedLanguages []string `json:"matched_languages,omitempty"`
	FetchStatus      string   `json:"fetch_status,omitempty"`
	URL              string   `json:"url"`
	Title            string   `json:"title"`
	Evidence         string   `json:"evidence"`
	Kind             string   `json:"kind"`
	Sources          []string `json:"sources"`
	Score            float64  `json:"score"`
	Published        string   `json:"published,omitempty"`
	FetchedAt        string   `json:"fetched_at,omitempty"`
}

type Response struct {
	Query     string   `json:"query"`
	Language  string   `json:"language"`
	Mode      string   `json:"mode"`
	Results   []Result `json:"results"`
	Warnings  []string `json:"warnings,omitempty"`
	ElapsedMS int64    `json:"elapsed_ms"`
	Timing    Timing   `json:"timing"`
}

// Query embedding overlaps discovery. All values are durations in milliseconds.
type SourceTiming struct {
	Language   string  `json:"language,omitempty"`
	DelayMS    int64   `json:"delay_ms,omitempty"`
	Quality    float64 `json:"quality,omitempty"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	Via        string  `json:"via,omitempty"`
	MS         int64   `json:"ms"`
	Candidates int     `json:"candidates"`
	MultiPart  int     `json:"multi_part,omitempty"`
	Narrow     bool    `json:"narrow,omitempty"`
}

// DocumentTiming is in pre-rank order. No target URL or text is exported.
type DocumentTiming struct {
	web.FetchTrace
	Status string `json:"status"`
	MS     int64  `json:"ms"`
}

type Timing struct {
	FetchCutShort bool             `json:"fetch_cut_short,omitempty"`
	EmbedOverlap  int64            `json:"embed_overlap_ms"`
	Documents     []DocumentTiming `json:"documents,omitempty"`
	Sources       []SourceTiming   `json:"sources,omitempty"`
	Refine        int64            `json:"refine_ms"`
	Discovery     int64            `json:"discovery_ms"`
	QueryEmbed    int64            `json:"query_embed_ms"`
	PreRank       int64            `json:"pre_rank_ms"`
	Fetch         int64            `json:"fetch_ms"`
	PassageEmbed  int64            `json:"passage_embed_ms"`
	Rerank        int64            `json:"rerank_ms"`
	Candidates    int              `json:"candidates"`
	Fetched       int              `json:"fetched"`
}

type Hit struct {
	URL, Title, Snippet string
	Browser             bool
	Published, Feed     string
}

type Provider interface {
	Name() string
	Weight() float64
	Search(ctx context.Context, query, language string) ([]Hit, error)
}

type Fetcher interface {
	Fetch(ctx context.Context, rawURL, render, scope string) (web.Page, error)
}

type Embedder interface {
	Embed(context.Context, []string) ([][]float32, error)
}

type Reranker interface {
	Rank(context.Context, string, []string) ([]float64, error)
}

// Store is optional. An absent store never disables live search.
type Store interface {
	Find(context.Context, string, []float32, int) ([]Hit, error)
	Save(context.Context, web.Page, []float32) error
	Load(context.Context, string) (web.Page, bool, error)
}

type Options struct {
	SourceTimeout, FetchTimeout, ModelTimeout, TTL time.Duration
	CacheEntries                                   int
	Language                                       string
	BalancedFetch, SourceGrace, FetchGrace         time.Duration
	QueryRefinement                                bool
	AdaptiveSources                                bool
	DisableDiversity                               bool
	FreshCacheTTL                                  time.Duration
}
