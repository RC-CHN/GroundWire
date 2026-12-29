// Package models supports OpenAI embeddings and Cohere-style reranking.
// All endpoints are complete URLs, supplied by the operator.
package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"

	"github.com/RC-CHN/GroundWire/internal/config"
	"github.com/RC-CHN/GroundWire/internal/web"
)

var errResponse = errors.New("invalid model response")

type Client struct {
	endpoint config.Endpoint
	http     *http.Client
	gate     chan struct{}
}

func New(e config.Endpoint) *Client {
	return &Client{endpoint: e, http: web.ServiceClient(), gate: make(chan struct{}, 1)}
}

func (c *Client) post(ctx context.Context, body, out any) error {
	select {
	case c.gate <- struct{}{}:
		defer func() { <-c.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	b, err := json.Marshal(body)
	if err != nil {
		return errResponse
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint.URL, bytes.NewReader(b))
	if err != nil {
		return errResponse
	}
	req.Header.Set("Content-Type", "application/json")
	if c.endpoint.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.endpoint.Key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return errResponse
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errResponse
	}
	raw, err := web.Read(resp.Body, 4<<20)
	if err != nil || json.Unmarshal(raw, out) != nil {
		return errResponse
	}
	return nil
}

func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	vectors := make([][]float32, 0, len(texts))
	dims := 0
	for start := 0; start < len(texts); start += 8 {
		b := texts[start:min(start+8, len(texts))]
		var out struct {
			Data []struct {
				Index     *int      `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		e := c.post(ctx, map[string]any{"model": c.endpoint.Model, "input": b, "encoding_format": "float"}, &out)
		if e != nil || len(out.Data) != len(b) {
			return nil, errResponse
		}
		ordered := make([][]float32, len(b))
		for _, v := range out.Data {
			if v.Index == nil || *v.Index < 0 || *v.Index >= len(b) || ordered[*v.Index] != nil {
				return nil, errResponse
			}
			if dims == 0 {
				dims = len(v.Embedding)
			}
			if dims < 1 || dims > 16000 || len(v.Embedding) != dims {
				return nil, errResponse
			}
			norm := 0.
			for _, x := range v.Embedding {
				norm += float64(x) * float64(x)
			}
			if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
				return nil, errResponse
			}
			norm = math.Sqrt(norm)
			for i, x := range v.Embedding {
				v.Embedding[i] = float32(float64(x) / norm)
			}
			ordered[*v.Index] = v.Embedding
		}
		vectors = append(vectors, ordered...)
	}
	return vectors, nil
}

func (c *Client) Rank(ctx context.Context, query string, docs []string) ([]float64, error) {
	var out struct {
		Results []struct {
			Index *int     `json:"index"`
			Score *float64 `json:"relevance_score"`
		} `json:"results"`
	}
	e := c.post(ctx, map[string]any{"model": c.endpoint.Model, "query": query, "documents": docs, "top_n": len(docs)}, &out)
	if e != nil || len(out.Results) != len(docs) {
		return nil, errResponse
	}
	scores := make([]float64, len(docs))
	seen := make([]bool, len(docs))
	for _, v := range out.Results {
		if v.Index == nil || *v.Index < 0 || *v.Index >= len(docs) || seen[*v.Index] || v.Score == nil || math.IsInf(*v.Score, 0) || math.IsNaN(*v.Score) {
			return nil, errResponse
		}
		seen[*v.Index] = true
		scores[*v.Index] = *v.Score
	}
	return scores, nil
}
