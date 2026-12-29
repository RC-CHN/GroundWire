package models

import (
	"encoding/json"
	"github.com/RC-CHN/GroundWire/internal/config"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProtocol(t *testing.T) {
	cases := []struct {
		body     string
		rank, ok bool
	}{
		{`{"data":[{"index":1,"embedding":[0,3]},{"index":0,"embedding":[2,0]}]}`, false, true},
		{`{"data":[{"index":0,"embedding":[2,0]},{"index":0,"embedding":[1,1]}]}`, false, false},
		{`{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[1,1]}]}`, false, false},
		{`{"results":[{"index":1,"relevance_score":0.8},{"index":0,"relevance_score":0.1}]}`, true, true},
		{`{"results":[{"index":2,"relevance_score":0.8}]}`, true, false},
	}
	for _, tt := range cases {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != "my-model" || r.Header.Get("Authorization") != "Bearer abc" {
				t.Error("request contract")
			}
			io.WriteString(w, tt.body)
		}))
		client := New(config.Endpoint{URL: s.URL, Model: "my-model", Key: "abc"})
		docs := []string{"A", "B"}
		if tt.rank {
			v, e := client.Rank(t.Context(), "Q", docs)
			if (e == nil) != tt.ok || tt.ok && v[1] != .8 {
				t.Fatal(e, v)
			}
		} else {
			v, e := client.Embed(t.Context(), docs)
			if (e == nil) != tt.ok || tt.ok && (v[0][0] != 1 || v[1][1] != 1) {
				t.Fatal(e, v)
			}
		}
		s.Close()
	}
}
