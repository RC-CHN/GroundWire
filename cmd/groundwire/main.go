package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/RC-CHN/GroundWire/internal/api"
	"github.com/RC-CHN/GroundWire/internal/config"
	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/feeds"
	"github.com/RC-CHN/GroundWire/internal/index"
	"github.com/RC-CHN/GroundWire/internal/models"
	"github.com/RC-CHN/GroundWire/internal/sources"
	"github.com/RC-CHN/GroundWire/internal/web"
)

var version = "0.1.0-dev"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("groundwire stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "version":
		fmt.Println(version)
		return nil
	case "serve", "reindex", "feeds", "feeds-once":
	default:
		return errors.New("usage: groundwire [serve|reindex|feeds|feeds-once|version]")
	}
	load := config.LoadWorker
	if cmd == "serve" {
		load = config.Load
	}
	cfg, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	var browser, secondary web.Renderer
	var providers []engine.Provider
	if cmd == "serve" {
		client := web.Client()
		defer client.CloseIdleConnections()
		var searchBrowser sources.SearchBrowser
		engineBrowsers := make(map[string]sources.SearchBrowser)
		if cfg.BrowserURL != "" {
			m := web.NewMoltskin(cfg.BrowserURL, cfg.BrowserKey, cfg.Profiles)
			browser, searchBrowser = m, m
			if cfg.FallbackProfile != "" {
				secondary = web.NewMoltskin(cfg.BrowserURL, cfg.BrowserKey, []string{cfg.FallbackProfile})
			}
			for name, id := range cfg.EngineProfiles {
				if route := cfg.EngineProxies[name]; route != "" && route != "direct" {
					engineBrowsers[name] = web.NewProxiedSearchProfile(cfg.BrowserURL, cfg.BrowserKey, id, name)
				} else {
					engineBrowsers[name] = web.NewMoltskin(cfg.BrowserURL, cfg.BrowserKey, []string{id})
				}
			}
		}
		providers, err = sources.New(client, sources.Options{
			Engines: cfg.Engines, BingFormat: cfg.BingFormat, UserAgent: cfg.UserAgent,
			ProxyURL: cfg.SearchProxy, ProxyEngines: cfg.ProxyEngines,
			EngineProxies: cfg.EngineProxies, EngineBrowsers: engineBrowsers,
			Browser: searchBrowser, BrowserEngines: cfg.BrowserEngines,
		})
		if err != nil {
			return err
		}
	}
	var embed engine.Embedder
	var rank engine.Reranker
	if cfg.Embed.URL != "" {
		embed = models.New(cfg.Embed)
	}
	if cfg.Rerank.URL != "" {
		rank = models.New(cfg.Rerank)
	}
	var store engine.Store
	var db *index.Store
	var ready func(context.Context) error
	if cfg.DB != "" {
		initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		db, err = index.Open(initCtx, cfg.DB, cfg.TTL, cfg.Embed.URL, cfg.Embed.Model, cfg.Revision)
		cancel()
		if err != nil {
			return err
		}
		defer db.Close()
		db.SetFeedRetention(cfg.FeedRetention)
		ready = db.Ping
		store = db
	}
	opts := engine.Options{
		FreshCacheTTL: cfg.FreshCacheTTL, AdaptiveSources: cfg.AdaptiveSources, DisableDiversity: !cfg.Diversity,
		Language:        cfg.Language,
		SourceTimeout:   cfg.SourceTimeout,
		SourceGrace:     cfg.SourceGrace,
		FetchGrace:      cfg.FetchGrace,
		BalancedFetch:   cfg.BalancedFetch,
		QueryRefinement: cfg.QueryRefinement,
		FetchTimeout:    cfg.FetchTimeout,
		ModelTimeout:    cfg.ModelTimeout,
		TTL:             cfg.TTL,
		CacheEntries:    cfg.CacheEntries,
	}
	documents, err := web.RoutedDocuments(cfg.DocumentProxy, cfg.DocumentFallback, cfg.DocumentRoutes)
	if err != nil {
		return err
	}
	defer documents.CloseIdleConnections()
	fetch := web.NewFetcher(documents, browser, web.FetchOptions{
		UserAgent: cfg.UserAgent, Language: cfg.Language, Parallel: cfg.Parallel,
		BrowserFirst: cfg.RenderPolicy != "http-first",
		Adaptive:     cfg.RenderPolicy == "adaptive", Alternate: secondary,
	})
	service := engine.New(providers, fetch, embed, rank, store, opts)
	if cmd == "feeds" || cmd == "feeds-once" {
		if db == nil || cfg.FeedsFile == "" {
			return errors.New("feeds needs GW_DATABASE_URL and GW_FEEDS_FILE")
		}
		file, e := os.Open(cfg.FeedsFile)
		if e != nil {
			return errors.New("cannot open feed configuration")
		}
		sources, err := feeds.ReadConfig(file)
		file.Close()
		if err != nil {
			return err
		}
		worker := feeds.Worker{Store: db, Client: fetch, Index: service, Timeout: cfg.Timeout}
		return worker.Run(ctx, sources, cmd == "feeds-once")
	}
	if cmd == "reindex" {
		if db == nil || embed == nil {
			return errors.New("reindex needs a database and an embedding provider")
		}
		count := 0
		for {
			pages, e := db.Pending(ctx)
			if e != nil {
				return errors.New("failed to enumerate unindexed pages")
			}
			if len(pages) == 0 {
				break
			}
			c, cancel := context.WithTimeout(ctx, cfg.Timeout)
			err = service.IndexPages(c, pages)
			cancel()
			if err != nil {
				return err
			}
			count += len(pages)
			slog.Info("reindexed", "pages", count)
		}
		slog.Info("index up to date", "processed", count)
		return nil
	}
	if db != nil {
		go prune(ctx, db)
	}
	server := &http.Server{Addr: cfg.Listen, Handler: api.New(service, version, cfg.Token, cfg.Timeout, cfg.MaxRequests, ready),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: cfg.Timeout + 10*time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	slog.Info("serving", "listen", cfg.Listen, "version", version, "engines", cfg.Engines, "embedding", embed != nil, "rerank", rank != nil, "browser", browser != nil, "postgres", db != nil)
	select {
	case e := <-done:
		return e
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), cfg.Timeout+time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func prune(ctx context.Context, db *index.Store) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		if db.Prune(c) != nil && ctx.Err() == nil {
			slog.Warn("cache cleanup skipped")
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
