// Copyright 2024 kubelet-wuhrai Contributors
//
// Licensed under the kubelet-wuhrai Custom License.

package improve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"k8s.io/klog/v2"
)

// EmbeddingClient 是把文本批量转向量的最小抽象。
//
// 实现可选：
//   - NullEmbeddingClient        — 返回零向量，store 退化为 glob+scope 过滤
//   - OpenAICompatEmbeddingClient — OpenAI / 百川 / 阿里通义 / vLLM / ollama 全部走这个
type EmbeddingClient interface {
	// Embed 把 texts 批量转向量。返回向量数量必须等于 texts 数量。
	// 上游应该负责重试 / 限流 / 分批；调用方只期望成功或失败。
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	// Model 返回当前使用的模型名（如 "text-embedding-3-small"）。
	// 用于失效检测：lesson 存的 embedding model 与当前 model 不一致时重算。
	Model() string
}

// NullEmbeddingClient 是 fallback 实现：返回零向量，cosine 始终为 0。
// 用于：① 没配 API key 时 ② 测试。
//
// 配合 LessonStore 时，retrieval 退化为"按 skill_pattern + scope 过滤 + 时间倒序"，
// 仍然能用，只是失去语义检索。
type NullEmbeddingClient struct{}

func (NullEmbeddingClient) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0}
	}
	return out, nil
}
func (NullEmbeddingClient) Model() string { return "null" }

// OpenAICompatEmbeddingClient 调用 OpenAI 兼容的 /v1/embeddings 端点。
// 兼容供应商：OpenAI、百川、阿里通义 (DashScope OpenAI-compat 端点)、vLLM、ollama (openai mode)。
//
// 配置示例：
//
//	NewOpenAICompatEmbeddingClient(
//	    "https://api.openai.com/v1",  // BaseURL，末尾不带 /
//	    "sk-xxx",                      // APIKey
//	    "text-embedding-3-small",      // Model
//	)
//
// 错误处理：429 / 5xx 会立刻抛出，由调用方决定降级到 NullEmbeddingClient。
type OpenAICompatEmbeddingClient struct {
	baseURL    string
	apiKey     string
	model      string
	httpClient *http.Client
}

// NewOpenAICompatEmbeddingClient 构造一个 OpenAI 兼容的 embedding 客户端。
// baseURL 应该是不含 /embeddings 后缀的根（如 https://api.openai.com/v1）。
func NewOpenAICompatEmbeddingClient(baseURL, apiKey, model string) *OpenAICompatEmbeddingClient {
	return &OpenAICompatEmbeddingClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// SetHTTPClient 用于测试覆盖底层 HTTP 行为。
func (c *OpenAICompatEmbeddingClient) SetHTTPClient(h *http.Client) {
	if h != nil {
		c.httpClient = h
	}
}

func (c *OpenAICompatEmbeddingClient) Model() string { return c.model }

// embeddingsRequest / Response 对应 OpenAI /v1/embeddings 的 schema 子集。
type embeddingsRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}
type embeddingsResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Model string `json:"model,omitempty"`
	Error *struct {
		Message string `json:"message,omitempty"`
		Type    string `json:"type,omitempty"`
	} `json:"error,omitempty"`
}

func (c *OpenAICompatEmbeddingClient) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, _ := json.Marshal(embeddingsRequest{Model: c.model, Input: texts})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build embeddings request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embeddings request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		// 调用方应捕获并降级，klog 一行作为信号
		klog.V(1).Infof("[embedding] http %d: %s", resp.StatusCode, string(raw))
		return nil, fmt.Errorf("embeddings http %d: %s", resp.StatusCode, string(raw))
	}
	var er embeddingsResponse
	if err := json.Unmarshal(raw, &er); err != nil {
		return nil, fmt.Errorf("decode embeddings: %w", err)
	}
	if er.Error != nil && er.Error.Message != "" {
		return nil, fmt.Errorf("embeddings error: %s", er.Error.Message)
	}
	if len(er.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings count mismatch: got %d want %d", len(er.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, d := range er.Data {
		if d.Index < 0 || d.Index >= len(texts) {
			return nil, fmt.Errorf("embeddings index out of range: %d", d.Index)
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}

// Cosine 计算两向量余弦相似度，结果在 [-1, 1]。
// 任一向量长度为 0、模为 0、维度不等 → 返回 0（"不相关"）。
// 这样 NullEmbeddingClient 的零向量自然得到 0，与正常向量比较时也为 0，不会误命中。
func Cosine(a, b []float32) float32 {
	if len(a) == 0 || len(b) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		na += fa * fa
		nb += fb * fb
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return float32(dot / (math.Sqrt(na) * math.Sqrt(nb)))
}
