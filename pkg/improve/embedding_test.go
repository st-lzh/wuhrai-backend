// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCosine(t *testing.T) {
	// 平行向量 → 1
	if got := Cosine([]float32{1, 2, 3}, []float32{2, 4, 6}); got < 0.999 || got > 1.001 {
		t.Errorf("parallel vectors should give cosine ~1, got %v", got)
	}
	// 反向 → -1
	if got := Cosine([]float32{1, 0}, []float32{-1, 0}); got > -0.999 || got < -1.001 {
		t.Errorf("opposite vectors should give -1, got %v", got)
	}
	// 正交 → 0
	if got := Cosine([]float32{1, 0}, []float32{0, 1}); got != 0 {
		t.Errorf("orthogonal vectors should give 0, got %v", got)
	}
	// 维度不等 → 0
	if got := Cosine([]float32{1, 2}, []float32{1, 2, 3}); got != 0 {
		t.Errorf("dim mismatch should give 0, got %v", got)
	}
	// 零向量 → 0
	if got := Cosine([]float32{0, 0, 0}, []float32{1, 2, 3}); got != 0 {
		t.Errorf("zero vector should give 0, got %v", got)
	}
}

func TestNullEmbeddingClient(t *testing.T) {
	c := NullEmbeddingClient{}
	vecs, err := c.Embed(context.Background(), []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 3 {
		t.Errorf("expected 3 vectors, got %d", len(vecs))
	}
	if c.Model() != "null" {
		t.Errorf("model should be 'null', got %q", c.Model())
	}
}

func TestOpenAICompatEmbeddingClient_HappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			t.Errorf("wrong path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("missing/wrong auth: %q", r.Header.Get("Authorization"))
		}
		var req embeddingsRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		// 回 len(req.Input) 条 3 维向量
		resp := embeddingsResponse{Model: req.Model}
		for i := range req.Input {
			resp.Data = append(resp.Data, struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			}{Index: i, Embedding: []float32{float32(i + 1), 0, 0}})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := NewOpenAICompatEmbeddingClient(srv.URL, "sk-test", "test-model")
	vecs, err := c.Embed(context.Background(), []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != 2 {
		t.Fatalf("want 2 vectors, got %d", len(vecs))
	}
	if vecs[0][0] != 1 || vecs[1][0] != 2 {
		t.Errorf("wrong vector data: %v", vecs)
	}
}

func TestOpenAICompatEmbeddingClient_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"rate limit"}}`)
	}))
	defer srv.Close()
	c := NewOpenAICompatEmbeddingClient(srv.URL, "k", "m")
	_, err := c.Embed(context.Background(), []string{"x"})
	if err == nil {
		t.Fatal("expected error on 429")
	}
}

func TestOpenAICompatEmbeddingClient_CountMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 只返回 1 个，但请求传了 2 个
		_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[1]}]}`)
	}))
	defer srv.Close()
	c := NewOpenAICompatEmbeddingClient(srv.URL, "k", "m")
	_, err := c.Embed(context.Background(), []string{"x", "y"})
	if err == nil {
		t.Fatal("expected count-mismatch error")
	}
}

func TestOpenAICompatEmbeddingClient_EmptyInputNoCall(t *testing.T) {
	// Embed([]) 不应该发请求
	c := NewOpenAICompatEmbeddingClient("http://127.0.0.1:1", "k", "m")
	vecs, err := c.Embed(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if vecs != nil {
		t.Errorf("expected nil for empty input, got %v", vecs)
	}
}
