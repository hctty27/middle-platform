// Package ai 提供零第三方 SDK 依赖的 OpenAI 兼容流式 AI 分析引擎（三层防幻觉工具路由）。
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type ToolDefinition struct {
	Type     string         `json:"type"`
	Function ToolFuncSchema `json:"function"`
}

type ToolFuncSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ChatCompletionRequest struct {
	Model       string           `json:"model"`
	Messages    []ChatMessage    `json:"messages"`
	Tools       []ToolDefinition `json:"tools,omitempty"`
	ToolChoice  string           `json:"tool_choice,omitempty"`
	MaxTokens   int              `json:"max_tokens,omitempty"`
	Temperature float64          `json:"temperature"`
	Stream      bool             `json:"stream"`
}

type ChatCompletionResponse struct {
	Content   string
	ToolCalls []ToolCall
}

type StreamDelta struct {
	Content string
}

// LLMClient 抽象 OpenAI 兼容流式对话客户端，便于单元测试 Mock。
type LLMClient interface {
	ChatStream(ctx context.Context, req ChatCompletionRequest, onDelta func(StreamDelta) error) (ChatCompletionResponse, error)
}

type OpenAIClient struct {
	endpoint   string
	apiKey     string
	httpClient *http.Client
}

func ResolveChatEndpoint(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return ""
	}
	if strings.HasSuffix(trimmed, "/chat/completions") {
		return trimmed
	}
	if strings.HasSuffix(trimmed, "/v1") {
		return trimmed + "/chat/completions"
	}
	return trimmed + "/v1/chat/completions"
}

func NewOpenAIClient(baseURL, apiKey string, timeout time.Duration) *OpenAIClient {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &OpenAIClient{
		endpoint: ResolveChatEndpoint(baseURL),
		apiKey:   strings.TrimSpace(apiKey),
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

type sseChunk struct {
	Usage   map[string]any `json:"usage"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *OpenAIClient) ChatStream(ctx context.Context, req ChatCompletionRequest, onDelta func(StreamDelta) error) (ChatCompletionResponse, error) {
	if c.endpoint == "" {
		return ChatCompletionResponse{}, errors.New("未配置 AI 服务 baseUrl")
	}
	req.Stream = true
	payload, err := json.Marshal(req)
	if err != nil {
		return ChatCompletionResponse{}, fmt.Errorf("编码 AI 请求失败: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return ChatCompletionResponse{}, fmt.Errorf("构造 AI 请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return ChatCompletionResponse{}, fmt.Errorf("调用上游 AI 模型失败（请检查网络与地址配置）")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 仅读取少量错误摘要并确保绝不泄漏 apiKey
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := sanitizeUpstreamError(string(raw), c.apiKey)
		return ChatCompletionResponse{}, fmt.Errorf("上游 AI 模型返回异常状态 HTTP %d: %s", resp.StatusCode, msg)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var contentBuf strings.Builder
	callsByIdx := map[int]*ToolCall{}
	finished, done := "", false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			done = true
			break
		}
		var chunk sseChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return ChatCompletionResponse{}, errors.New("上游 AI 响应格式错误，回答未完成")
		}
		if chunk.Error != nil {
			return ChatCompletionResponse{}, fmt.Errorf("上游 AI 模型报错: %s", sanitizeUpstreamError(chunk.Error.Message, c.apiKey))
		}
		if len(chunk.Choices) == 0 && chunk.Usage != nil {
			continue
		}
		if len(chunk.Choices) != 1 || finished != "" {
			return ChatCompletionResponse{}, errors.New("上游 AI 响应片段异常，回答未完成")
		}
		finished = chunk.Choices[0].FinishReason
		switch finished {
		case "", "stop", "tool_calls":
		case "length":
			return ChatCompletionResponse{}, errors.New("回答已达到模型输出长度上限，内容不完整")
		default:
			return ChatCompletionResponse{}, errors.New("上游模型未正常结束，回答不完整")
		}
		delta := chunk.Choices[0].Delta
		if delta.Content != "" {
			contentBuf.WriteString(delta.Content)
			if onDelta != nil {
				if err := onDelta(StreamDelta{Content: delta.Content}); err != nil {
					return ChatCompletionResponse{}, err
				}
			}
		}
		for _, tc := range delta.ToolCalls {
			entry, ok := callsByIdx[tc.Index]
			if !ok {
				entry = &ToolCall{Type: "function"}
				callsByIdx[tc.Index] = entry
			}
			if tc.ID != "" {
				entry.ID = tc.ID
			}
			if tc.Type != "" {
				entry.Type = tc.Type
			}
			if tc.Function.Name != "" {
				entry.Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				entry.Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ChatCompletionResponse{}, fmt.Errorf("读取 AI 流式响应失败: %w", err)
	}

	if !done || finished == "" {
		return ChatCompletionResponse{}, errors.New("上游 AI 流提前中断，回答未完成")
	}
	if (finished == "tool_calls") != (len(callsByIdx) > 0) || (finished == "stop" && strings.TrimSpace(contentBuf.String()) == "") {
		return ChatCompletionResponse{}, errors.New("上游 AI 回答为空或工具调用不完整")
	}
	calls := make([]ToolCall, 0, len(callsByIdx))
	for i := 0; i < len(callsByIdx); i++ {
		call := callsByIdx[i]
		var args map[string]any
		if call == nil || call.Type != "function" || call.ID == "" || call.Function.Name == "" || json.Unmarshal([]byte(call.Function.Arguments), &args) != nil || args == nil {
			return ChatCompletionResponse{}, errors.New("上游 AI 工具调用不完整，已停止执行")
		}
		calls = append(calls, *call)
	}

	return ChatCompletionResponse{
		Content:   contentBuf.String(),
		ToolCalls: calls,
	}, nil
}

func sanitizeUpstreamError(raw, apiKey string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\n", " "))
	if apiKey != "" {
		s = strings.ReplaceAll(s, apiKey, "***")
	}
	if len(s) > 220 {
		s = s[:220] + "..."
	}
	if s == "" {
		return "无详细信息"
	}
	return s
}
