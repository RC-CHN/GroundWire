package api

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/web"
)

type gatedPage chan struct{}

func (g gatedPage) Fetch(ctx context.Context, u, render, scope string) (web.Page, error) {
	select {
	case <-g:
		return web.Page{Text: "Detailed answer", URL: u, Via: "http", Fetched: time.Now()}, nil
	case <-ctx.Done():
		return web.Page{}, ctx.Err()
	}
}

func TestPreviewFlushedBeforeFetch(t *testing.T) {
	gate := make(gatedPage)
	s := engine.New([]engine.Provider{testSource{}}, gate, nil, nil, nil, engine.Options{SourceTimeout: time.Second, FetchTimeout: 3 * time.Second})
	server := httptest.NewServer(New(s, "test", "auth", 4*time.Second, 2, nil))
	defer server.Close()
	client := &http.Client{Timeout: 2 * time.Second}
	post := func(key, data string) *http.Response {
		r, _ := http.NewRequest("POST", server.URL+"/v1/search/stream", strings.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+key)
		resp, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		return resp
	}
	resp := post("bad", "{}")
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal(resp.Status)
	}
	resp = post("auth", `{"query":"demo","after":"bad"}`)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatal(resp.Status)
	}
	resp = post("auth", `{"query":"example"}`)
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	line, e := reader.ReadString('\n')
	if e != nil || line != "event: preview\n" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal(line, e)
	}
	close(gate)
	b, e := io.ReadAll(reader)
	if e != nil || !strings.Contains(string(b), "event: final\n") || !strings.Contains(string(b), "Detailed answer") {
		t.Fatal(string(b), e)
	}
}
