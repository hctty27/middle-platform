package ai

import (
	"context"
	"errors"
	"testing"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/analytics-service/internal/sqlguard"
)

type mockLLM struct {
	turns []ChatCompletionResponse
	idx   int
	reqs  []ChatCompletionRequest
}

func (m *mockLLM) ChatStream(_ context.Context, req ChatCompletionRequest, onDelta func(StreamDelta) error) (ChatCompletionResponse, error) {
	m.reqs = append(m.reqs, req)
	if m.idx >= len(m.turns) {
		return ChatCompletionResponse{Content: "完成"}, nil
	}
	resp := m.turns[m.idx]
	m.idx++
	if resp.Content != "" && onDelta != nil {
		_ = onDelta(StreamDelta{Content: resp.Content})
	}
	return resp, nil
}

type mockSQLExec struct {
	calls int
}

func (m *mockSQLExec) Execute(_ context.Context, rawSQL string, scope sqlguard.Scope) (sqlguard.QueryResult, error) {
	m.calls++
	if m.calls == 1 {
		return sqlguard.QueryResult{OriginalSQL: rawSQL}, errors.New("Unknown column bad_col")
	}
	return sqlguard.QueryResult{
		OriginalSQL: rawSQL,
		ExecutedSQL: "SELECT * FROM (SELECT product_name, sum(paid_amount_yuan) AS rev FROM (SELECT * FROM sdk_ops_analytics.v_orders WHERE game_id = 1) AS v_orders GROUP BY product_name) AS _ai_res LIMIT 500",
		Columns:     []string{"product_name", "rev"},
		Rows: []map[string]any{
			{"product_name": "月卡", "rev": 300.0},
			{"product_name": "648礼包", "rev": 648.0},
		},
		RowCount:   2,
		DurationMs: 12,
	}, nil
}

func TestResolveChatEndpoint(t *testing.T) {
	cases := map[string]string{
		"https://api.deepseek.com":                       "https://api.deepseek.com/v1/chat/completions",
		"https://dashscope.aliyuncs.com/compatible/v1":   "https://dashscope.aliyuncs.com/compatible/v1/chat/completions",
		"http://127.0.0.1:8000/v1/chat/completions/":     "http://127.0.0.1:8000/v1/chat/completions",
	}
	for in, want := range cases {
		if got := ResolveChatEndpoint(in); got != want {
			t.Fatalf("ResolveChatEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAgentSQLSelfHealAndChartBinding(t *testing.T) {
	llm := &mockLLM{
		turns: []ChatCompletionResponse{
			{
				ToolCalls: []ToolCall{{
					ID:   "c1",
					Type: "function",
					Function: ToolCallFunction{
						Name:      "query_semantic_sql",
						Arguments: `{"title":"商品排行","sql":"SELECT bad_col FROM v_orders"}`,
					},
				}},
			},
			{
				ToolCalls: []ToolCall{{
					ID:   "c2",
					Type: "function",
					Function: ToolCallFunction{
						Name:      "query_semantic_sql",
						Arguments: `{"title":"商品排行","sql":"SELECT product_name, sum(paid_amount_yuan) AS rev FROM v_orders GROUP BY product_name"}`,
					},
				}},
			},
			{
				ToolCalls: []ToolCall{{
					ID:   "c3",
					Type: "function",
					Function: ToolCallFunction{
						Name:      "render_chart",
						Arguments: `{"artifact_id":"art_2","chart_type":"bar","title":"商品营收对比","x_field":"product_name","y_fields":["rev"],"y_labels":["营收(元)"]}`,
					},
				}},
			},
			{
				Content: "648礼包营收 648 元，月卡营收 300 元。",
			},
		},
	}
	sqlExec := &mockSQLExec{}
	svc := NewServiceWithClient(settings.AI{
		Enabled:   true,
		Model:     "test-model",
		Timeout:   "30s",
		MaxSteps:  6,
		MaxTokens: 2048,
	}, llm, nil, nil, sqlExec)

	var events []string
	var chartEmitted bool
	var doneEmitted bool
	err := svc.RunChatStream(context.Background(), auth.Principal{AllowedGameIDs: []int64{1}}, ChatRequest{
		Context: ChatContext{GameID: 1, StartDate: "2026-12-01", EndDate: "2026-12-22"},
		Message: "看下商品营收排行",
	}, func(event string, payload any) error {
		events = append(events, event)
		if event == "chart" {
			chartEmitted = true
		}
		if event == "done" {
			doneEmitted = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("RunChatStream failed: %v", err)
	}
	if sqlExec.calls != 2 {
		t.Fatalf("expected 2 sql calls (1 fail + 1 self-heal), got %d", sqlExec.calls)
	}
	if !chartEmitted || !doneEmitted {
		t.Fatalf("expected chart and done events, got: %v", events)
	}
}

func TestAgentDisabledReturnsErrNotEnabled(t *testing.T) {
	svc := NewService(settings.AI{Enabled: false}, nil, nil, nil)
	err := svc.RunChatStream(context.Background(), auth.Principal{}, ChatRequest{
		Context: ChatContext{GameID: 1},
		Message: "hello",
	}, func(string, any) error { return nil })
	if !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("got %v, want ErrNotEnabled", err)
	}
}
