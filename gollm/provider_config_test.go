package gollm

import (
	"context"
	"os"
	"testing"
)

func TestDeepSeekRequiresRealAPIKey(t *testing.T) {
	original := os.Getenv("DEEPSEEK_API_KEY")
	t.Cleanup(func() { _ = os.Setenv("DEEPSEEK_API_KEY", original) })
	_ = os.Unsetenv("DEEPSEEK_API_KEY")

	if _, err := NewDeepSeekClient(context.Background(), ClientOptions{}); err == nil {
		t.Fatal("缺少 DeepSeek API key 时必须立即失败")
	}
}

func TestOpenAIClientPreservesVersionedBaseURL(t *testing.T) {
	client, err := NewOpenAIClient(context.Background(), ClientOptions{
		APIKey:  "test-key",
		BaseURL: "https://example.test/api/v4",
	})
	if err != nil || client == nil {
		t.Fatalf("创建 OpenAI 兼容客户端失败: %v", err)
	}
	// URL 拼接行为由 openai-go 负责；本测试至少锁定带版本路径的配置可被接受，
	// 防止未来再次因字符串裁剪拒绝有效端点。
}

func TestDynamicProviderKeysDoNotRequireProcessEnvironment(t *testing.T) {
	tests := []struct {
		name      string
		newClient func() (Client, error)
	}{
		{name: "qwen", newClient: func() (Client, error) {
			return NewQwenClient(context.Background(), ClientOptions{APIKey: "request-key", BaseURL: "https://example.test/v1"})
		}},
		{name: "doubao", newClient: func() (Client, error) {
			return NewDoubaoClient(context.Background(), ClientOptions{APIKey: "request-key", BaseURL: "https://example.test/api/v3"})
		}},
		{name: "gemini", newClient: func() (Client, error) {
			return geminiFactory(context.Background(), ClientOptions{APIKey: "request-key"})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, err := test.newClient()
			if err != nil || client == nil {
				t.Fatalf("请求级密钥创建客户端失败: %v", err)
			}
		})
	}
}

func TestOpenAICompatibleLocalEndpointAllowsMissingKey(t *testing.T) {
	client, err := NewOpenAIClient(context.Background(), ClientOptions{BaseURL: "http://127.0.0.1:11434/v1"})
	if err != nil || client == nil {
		t.Fatalf("本地兼容端点不应强制 API key: %v", err)
	}
}
