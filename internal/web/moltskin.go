package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Moltskin leases an already running profile for one document. Each request
// owns a fresh tab; it must never read a tab from a previous request.
type Moltskin struct {
	base, token string
	proxyEngine string
	profiles    chan string
	client      *http.Client
}

func NewMoltskin(base, token string, profiles []string) *Moltskin {
	m := &Moltskin{base: base, token: token, profiles: make(chan string, len(profiles)), client: ServiceClient()}
	for _, id := range profiles {
		m.profiles <- id
	}
	return m
}

// A proxied search profile is reserved for exactly one built-in HTTPS
// search form. Its proxy resolves that host. It cannot render documents.
func NewProxiedSearchProfile(base, token, id, engine string) *Moltskin {
	m := NewMoltskin(base, token, []string{id})
	m.proxyEngine = engine
	return m
}

func (m *Moltskin) call(ctx context.Context, method, path string, payload, output any) error {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, method, m.base+path, bytes.NewReader(body))
	if err != nil {
		return ErrBrowser
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Moltskin-Agent", "groundwire")
	if m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return ErrBrowser
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return ErrBrowser
	}
	if output != nil {
		raw, e := Read(resp.Body, 1<<20)
		if e != nil {
			return ErrBrowser
		}
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &env) != nil || json.Unmarshal(env.Data, output) != nil {
			return ErrBrowser
		}
	}
	return nil
}

func (m *Moltskin) withTab(ctx context.Context, u *url.URL, read func(path, target string) error) error {
	return m.lease(ctx, u, true, read)
}

var errProfileBusy = fmt.Errorf("%w: pool busy", ErrBrowser)

func (m *Moltskin) lease(ctx context.Context, u *url.URL, wait bool, read func(path, target string) error) error {
	var profile string
	if wait {
		select {
		case profile = <-m.profiles:
		case <-ctx.Done():
			return ctx.Err()
		}
	} else {
		select {
		case profile = <-m.profiles:
		default:
			return errProfileBusy
		}
	}
	defer func() { m.profiles <- profile }()
	if m.proxyEngine != "" {
		page, ok := LookupSearchPage(m.proxyEngine)
		if !ok || !knownSearchPage(u) || page.base.Host != u.Host || page.base.Path != u.Path {
			return ErrURL
		}
	} else if err := checkPublic(ctx, u); err != nil {
		return err
	}
	path := "/api/v1/profiles/" + url.PathEscape(profile) + "/pages"
	var tab struct {
		Target string `json:"target_id"`
	}
	err := m.call(ctx, "POST", path, map[string]any{"url": u.String(), "background": true}, &tab)
	if err != nil || tab.Target == "" || strings.ContainsAny(tab.Target, "./?#") {
		return ErrBrowser
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 1500*time.Millisecond)
		defer cancel()
		_ = m.call(clean, "DELETE", path+"/"+url.PathEscape(tab.Target), nil, nil)
	}()
	select {
	case <-time.After(300 * time.Millisecond):
	case <-ctx.Done():
		return ctx.Err()
	}
	return read(path, tab.Target)
}

func (m *Moltskin) Render(ctx context.Context, u *url.URL) (Page, error) {
	return m.render(ctx, u, true)
}

func (m *Moltskin) render(ctx context.Context, u *url.URL, wait bool) (page Page, err error) {
	if m.proxyEngine != "" {
		return Page{}, ErrURL
	}
	err = m.lease(ctx, u, wait, func(path, target string) error {
		var e error
		page, e = m.snapshot(ctx, path, target)
		if e == nil {
			m.metadata(ctx, path, target, &page)
		}
		return e
	})
	return page, err
}

func (m *Moltskin) snapshot(ctx context.Context, path, target string) (Page, error) {
	p := Page{Via: "moltskin"}
	offset := 0
	seen := map[string]bool{}
	for i, waits := 0, 0; i < 8; {
		var snap struct {
			URL, Title, Text string
			Ready            string `json:"ready_state"`
			Next             *int   `json:"next_text_offset"`
			Elements         []struct {
				Href string `json:"href"`
			} `json:"elements"`
		}
		err := m.call(ctx, "POST", path+"/snapshot", map[string]any{"target_id": target, "include_text": true, "max_elements": 120, "text_offset": offset, "scope": "all"}, &snap)
		if err != nil {
			return Page{}, err
		}
		// A newly-created target may still contain the initial about:blank document.
		thin := snap.Title != "" && len(snap.Elements) == 0 && snap.Next == nil && utf8.RuneCountInString(Clean(snap.Text)) < 32
		if i == 0 && waits < 12 && (snap.URL == "about:blank" || snap.Ready == "loading" || snap.Text == "" || (thin && waits < 4)) {
			waits++
			select {
			case <-ctx.Done():
				return Page{}, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
			continue
		}
		dest, e := URL(snap.URL)
		if e != nil || i > 0 && p.URL != dest.String() {
			return Page{}, ErrBrowser
		}
		if i == 0 {
			if err := checkPublic(ctx, dest); err != nil {
				return Page{}, err
			}
			p.URL = dest.String()
			p.Title = Clip(Clean(snap.Title), 320)
			for _, a := range snap.Elements {
				p.Links = appendLink(p.Links, dest, a.Href, seen)
			}
		}
		p.Text += snap.Text
		p.Truncated = snap.Next != nil
		if snap.Next == nil || *snap.Next <= offset || len(p.Text) > 120000 {
			break
		}
		offset = *snap.Next
		i++
	}
	if strings.TrimSpace(p.Text) == "" {
		return Page{}, ErrContent
	}
	return limitText(p), nil
}
