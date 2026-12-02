package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"qamem/internal/model"
)

type Summarizer interface {
	Summarize(ctx context.Context, text string) (*model.Summary, error)
}

const systemPrompt = "你是对话记忆压缩器。阅读用户给出的一问一答对话回合，仅输出一个JSON对象，字段为：" +
	"intent(用户意图，一句话)、conclusions(关键结论数组)、entities(核心实体数组)、open_items(未决事项数组)。" +
	"使用与对话相同的语言，不要输出任何其他内容。"

type HTTP struct {
	BaseURL string
	APIKey  string
	Model   string
	Client  *http.Client
}

func (h *HTTP) Summarize(ctx context.Context, text string) (*model.Summary, error) {
	body, err := json.Marshal(map[string]any{
		"model":           h.Model,
		"temperature":     0.1,
		"response_format": map[string]string{"type": "json_object"},
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": text},
		},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(h.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+h.APIKey)
	}
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("llm status %d: %s", resp.StatusCode, b)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("llm response empty")
	}
	return Parse(out.Choices[0].Message.Content)
}

func Parse(s string) (*model.Summary, error) {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return nil, fmt.Errorf("summary is not json")
	}
	var sm model.Summary
	if err := json.Unmarshal([]byte(s[i:j+1]), &sm); err != nil {
		return nil, err
	}
	if sm.Empty() {
		return nil, fmt.Errorf("summary is empty")
	}
	return &sm, nil
}
