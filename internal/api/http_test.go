package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RC-CHN/GroundWire/internal/engine"
	"github.com/RC-CHN/GroundWire/internal/web"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type testSource struct{}

func (testSource) Name() string { return "demo" }

func (testSource) Weight() float64 { return 1 }

func (testSource) Search(context.Context, string, string) ([]engine.Hit, error) {
	return []engine.Hit{{URL: "https://example.org/", Title: "Example", Snippet: "A real result."}}, nil
}

func service() *engine.Service {
	return engine.New([]engine.Provider{testSource{}}, nil, nil, nil, nil, engine.Options{SourceTimeout: time.Second})
}

func TestREST(t *testing.T) {
	h := New(service(), "test", "secret", time.Second, 2, nil)
	for _, tc := range []struct {
		path, key, body string
		want            int
	}{
		{"search", "", `{"query":"k"}`, 401},
		{"search", "secret", `{"query":"k","mode":"fast"}`, 200},
		{"search", "secret", `{"query":"k","bad":43}`, 400},
		{"search", "secret", `{"query":"k","language":"bad tag"}`, 400},
		{"search", "secret", `{"query":"k"}{}`, 400},
		{"extract", "secret", `{"url":"http://localhost/"}`, 400},
		{"search", "secret", `{"query":"k","limit":50}`, 400},
	} {
		r := httptest.NewRequest("POST", "/v1/"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

type stalledFetcher struct{}

func (stalledFetcher) Fetch(ctx context.Context, _, _, _ string) (web.Page, error) {
	<-ctx.Done()
	return web.Page{}, web.ErrContent
}

func TestFetchTimeout(t *testing.T) {
	s := engine.New(nil, stalledFetcher{}, nil, nil, nil, engine.Options{FetchTimeout: 5 * time.Millisecond})
	h := New(s, "test", "", time.Second, 1, nil)
	for _, action := range []string{"extract", "crawl"} {
		req := httptest.NewRequest("POST", "/v1/"+action, strings.NewReader(`{"url":"https://example.org/"}`))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusGatewayTimeout {
			t.Errorf("%s got %d, expected 504", action, w.Code)
		}
	}
}

func TestMCP(t *testing.T) {
	h := New(service(), "test", "", 3*time.Second, 2, nil)
	server := httptest.NewServer(h)
	defer server.Close()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v1"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	session, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 4 {
		t.Fatal(err, tools)
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: map[string]any{"query": "go", "mode": "fast"}})
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	body, _ := json.Marshal(res.StructuredContent)
	if !strings.Contains(string(body), "https://example.org/") {
		t.Fatal(string(body))
	}
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: map[string]any{
		"query": "example", "mode": "fast", "search_languages": []string{"en-US", "es"},
		"translations": map[string]string{"es": "ejemplo"}, "freshness": "3d", "timezone": "Asia/Shanghai",
	}})
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	body, _ = json.Marshal(res.StructuredContent)
	if !strings.Contains(string(body), `"matched_languages":["en-US","es"]`) {
		t.Fatal(string(body))
	}
	resp, e := http.Get(server.URL + "/readyz")
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
}
