package feeds

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/RC-CHN/GroundWire/internal/web"
)

// The DB lease is longer than the hard poll deadline. A stale worker cannot
// overwrite a newer checkpoint. Page writes themselves are idempotent.
type Repository interface {
	LeaseFeed(context.Context, string, bool) ([]byte, int64, error)
	FinishFeed(context.Context, string, int64, []byte, time.Time) error
	RenewPage(context.Context, string, string, string) (bool, error)
}
type Reader interface {
	Resource(context.Context, string, string, string) (web.Resource, error)
	Fetch(context.Context, string, string, string) (web.Page, error)
}
type Indexer interface {
	IndexPages(context.Context, []web.Page) error
}
type Worker struct {
	Store   Repository
	Client  Reader
	Index   Indexer
	Timeout time.Duration
}
type item struct {
	entry
	Due                      time.Time
	Failures                 int
	ETag, LastModified, Hash string
}
type state struct {
	Config, ETag, LastModified string
	Period                     time.Duration
	Items                      []item
}
type Stats struct {
	Checked, Updated, Failed int
	Unchanged, Skipped       bool
	Next                     time.Time
	Failures                 map[string]int
}

func (s *Stats) fail(stage string, e error) {
	if s.Failures == nil {
		s.Failures = map[string]int{}
	}
	reason := web.FailureCode(e)
	switch {
	case errors.Is(e, errFormat):
		reason = "format"
	case errors.Is(e, web.ErrURL):
		reason = "scope"
	case errors.Is(e, web.ErrContent):
		reason = "content"
	case errors.Is(e, errIndex):
		reason = "index"
	}
	s.Failed++
	s.Failures[stage+"_"+reason]++
}

var errIndex = errors.New("feed indexing failed")

func merge(old []item, updates []entry) []item {
	index := map[string]item{}
	for _, v := range old {
		index[v.URL] = v
	}
	out := make([]item, 0, min(maxItems, len(old)+len(updates)))
	for _, e := range updates {
		v := index[e.URL]
		if v.entry != e {
			v.Due = time.Time{}
			v.Failures = 0
			v.ETag = ""
			v.LastModified = ""
		}
		v.entry = e
		out = append(out, v)
		delete(index, e.URL)
	}
	for _, v := range old {
		if len(out) >= maxItems {
			break
		}
		if _, ok := index[v.URL]; ok {
			out = append(out, v)
		}
	}
	return out
}

func (w Worker) resource(ctx context.Context, url, etag, last string) (web.Resource, error) {
	c, cancel := context.WithTimeout(ctx, w.Timeout)
	defer cancel()
	return w.Client.Resource(c, url, etag, last)
}

func (w Worker) process(ctx context.Context, f Source, it *item) ([]entry, bool, error) {
	u, e := web.URL(it.URL)
	if e != nil || !f.accepts(u, it.Sitemap) {
		return nil, false, errFormat
	}
	if it.Sitemap {
		res, e := w.resource(ctx, it.URL, it.ETag, it.LastModified)
		if e != nil || res.NotModified {
			return nil, false, e
		}
		items, e := f.parse(res, true)
		if e != nil {
			return nil, false, e
		}
		it.ETag, it.LastModified = res.ETag, res.LastModified
		return items, false, nil
	}
	origin := u.Scheme + "://" + u.Host
	c, cancel := context.WithTimeout(ctx, w.Timeout)
	page, e := w.Client.Fetch(c, it.URL, "http", origin)
	cancel()
	if e != nil {
		return nil, false, e
	}
	if web.Clean(page.Text) == "" {
		return nil, false, web.ErrContent
	}
	dest, e := web.URL(page.URL)
	if e != nil || dest.Scheme+"://"+dest.Host != origin || !f.accepts(dest, false) {
		return nil, false, errFormat
	}
	if page.Title == "" {
		page.Title = it.Title
	}
	if page.Published == "" {
		page.Published = it.Published
	}
	if page.Modified == "" && (f.Kind == "sitemap" || f.Kind == "atom") {
		page.Modified = it.Version
	}
	page.Feed = f.Name
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(page.URL+"\x00"+page.Title+"\x00"+page.Published+"\x00"+page.Modified+"\x00"+page.Publisher+"\x00"+page.EventTime+"\x00"+strings.Join(page.Citations, "\x00")+"\x00"+page.Text)))
	if hash == it.Hash {
		ok, e := w.Store.RenewPage(ctx, page.URL, page.Title, page.Text)
		if e != nil {
			return nil, false, errors.Join(errIndex, e)
		}
		if ok {
			return nil, false, nil
		}
	}
	c, cancel = context.WithTimeout(ctx, w.Timeout)
	defer cancel()
	if err := w.Index.IndexPages(c, []web.Page{page}); err != nil {
		return nil, false, errors.Join(errIndex, err)
	}
	it.Hash = hash
	return nil, true, nil
}

func (w Worker) Poll(ctx context.Context, f Source, force bool) (Stats, error) {
	var stats Stats
	raw, lease, e := w.Store.LeaseFeed(ctx, f.Name, force)
	if e != nil || lease == 0 {
		stats.Skipped = lease == 0
		return stats, e
	}
	var s state
	if len(raw) > 0 && json.Unmarshal(raw, &s) != nil {
		return stats, errors.New("invalid feed checkpoint")
	}
	cfg, _ := json.Marshal(f)
	id := fmt.Sprintf("%x", sha256.Sum256(cfg))
	if s.Config != id {
		s = state{Config: id, Period: f.interval}
	}
	work, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := w.resource(work, f.URL, s.ETag, s.LastModified)
	if err == nil && !res.NotModified {
		var updates []entry
		updates, err = f.parse(res, false)
		if err == nil {
			s.Items = merge(s.Items, updates)
			// Retire removed articles on a full manifest. A sitemap index
			// only lists its children, not the previously discovered pages.
			if len(updates) == 0 || !updates[0].Sitemap {
				s.Items = s.Items[:len(updates)]
			} else {
				s.Items = append(s.Items[:len(updates)], slices.DeleteFunc(s.Items[len(updates):], func(v item) bool { return v.Sitemap })...)
			}
			s.ETag, s.LastModified = res.ETag, res.LastModified
		}
	}
	stats.Unchanged = res.NotModified
	if err != nil {
		stats.fail("manifest", err)
	}
	// A 304 refers only to the manifest. Pending articles and failed reads
	// remain independently due. Prefer untried articles over failed ones.
	now := time.Now()
	sort.SliceStable(s.Items, func(i, j int) bool { return s.Items[i].Due.Before(s.Items[j].Due) })
	var next []entry
	if err == nil {
		for i := range s.Items {
			it := &s.Items[i]
			if stats.Checked >= f.Limit || it.Due.After(now) || work.Err() != nil || len(next) >= maxItems {
				break
			}
			select {
			case <-work.Done():
				continue
			case <-time.After(f.delay):
			}
			rows, changed, failure := w.process(work, f, it)
			stats.Checked++
			if failure != nil {
				stage := "article"
				if it.Sitemap {
					stage = "sitemap"
				}
				stats.fail(stage, failure)
				it.Failures = min(8, it.Failures+1)
				it.Due = now.Add(min(f.interval<<(it.Failures-1), f.maxInterval))
				continue
			}
			if changed {
				stats.Updated++
			}
			it.Failures = 0
			it.Due = now.Add(f.refresh)
			if it.Sitemap {
				it.Due = now.Add(max(f.interval, 10*time.Minute))
			}
			next = append(next, rows[:min(len(rows), maxItems-len(next))]...)
		}
	}
	if len(next) > 0 {
		// Keep the sitemap index itself eligible to discover future changes.
		var parents, children []item
		for _, v := range s.Items {
			if v.Sitemap {
				parents = append(parents, v)
			} else {
				children = append(children, v)
			}
		}
		byURL := map[string]entry{}
		for _, parent := range parents {
			byURL[parent.URL] = parent.entry
		}
		var entries []entry
		for _, row := range next {
			if _, ok := byURL[row.URL]; !ok && len(entries) < maxItems-len(parents) {
				byURL[row.URL] = row
				entries = append(entries, row)
			}
		}
		merged := merge(children, entries)
		s.Items = append(parents, merged[:min(len(merged), maxItems-len(parents))]...)
	}
	s.Period = min(max(f.interval, s.Period*2), f.maxInterval)
	if stats.Updated > 0 || len(next) > 0 || stats.Checked >= f.Limit {
		s.Period = f.interval
	}
	stats.Next = time.Now().Add(s.Period)
	if err == nil {
		for _, it := range s.Items {
			stats.Next = minTime(stats.Next, maxTime(it.Due, time.Now().Add(f.interval)))
		}
	}
	b, e := json.Marshal(s)
	if e != nil {
		return stats, e
	}
	if e = w.Store.FinishFeed(ctx, f.Name, lease, b, stats.Next); e != nil {
		return stats, e
	}
	if stats.Failed > 0 || work.Err() != nil {
		return stats, errors.New("partial feed poll")
	}
	return stats, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (w Worker) Run(ctx context.Context, sources []Source, once bool) error {
	for {
		failed := false
		for _, f := range sources {
			if ctx.Err() != nil {
				return nil
			}
			stat, e := w.Poll(ctx, f, once)
			if e != nil {
				failed = true
				if stat.Failures == nil {
					stat.fail("checkpoint", e)
				}
				slog.Warn("feed poll incomplete", "source", f.Name, "failures", stat.Failures)
			}
			if !stat.Skipped {
				slog.Info("feed poll", "source", f.Name, "checked", stat.Checked, "updated", stat.Updated, "failed", stat.Failed, "unchanged", stat.Unchanged, "next", stat.Next)
			}
		}
		if once {
			if failed {
				return errors.New("one or more feeds incomplete")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(15 * time.Second):
		}
	}
}
