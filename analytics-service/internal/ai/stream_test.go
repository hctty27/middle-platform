package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/settings"
)

func TestStreamCompletion(t *testing.T) {
	const content = `data: {"choices":[{"delta":{"content":"第一段"}}]}` + "\n\n"
	const stop = `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	const done = "data: [DONE]\n\n"
	const tool = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t","function":{"name":"get_overview","arguments":"{"}}]}}]}` + "\n\n"
	const toolEnd = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	for _, test := range []struct {
		name, stream string
		ok           bool
		calls        int
	}{
		{"completed", content + stop + done, true, 0},
		{"usage", content + stop + "data: {\"usage\":{},\"choices\":[]}\n\n" + done, true, 0},
		{"empty", stop + done, false, 0},
		{"eof", content, false, 0},
		{"no done", content + stop, false, 0},
		{"no reason", content + done, false, 0},
		{"malformed", content + "data: {\n\n" + stop + done, false, 0},
		{"length", content + strings.Replace(stop, "stop", "length", 1) + done, false, 0},
		{"filtered", content + strings.Replace(stop, "stop", "content_filter", 1) + done, false, 0},
		{"function", tool + toolEnd + done, true, 1},
		{"incomplete arguments", tool + strings.Replace(stop, "stop", "tool_calls", 1) + done, false, 0},
		{"truncated function", tool + toolEnd, false, 0},
		{"empty choices without usage", `data: {"choices":[]}` + "\n\n" + content + stop + `data: {"choices":[],"usage":null}` + "\n\n" + done, true, 0},
		{"trailing empty chunk after stop", content + stop + `data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{}}` + "\n\n" + `data: {"choices":[{"delta":{},"finish_reason":null}]}` + "\n\n" + done, true, 0},
		{"content after stop rejected", content + stop + content + done, false, 0},
		{"empty error object ignored", `data: {"error":{},"choices":[]}` + "\n\n" + content + stop + done, true, 0},
		{"real error message rejected", `data: {"error":{"message":"bad request"}}` + "\n\n" + done, false, 0},
		{"real error type rejected", `data: {"error":{"type":"rate_limit_error"}}` + "\n\n" + done, false, 0},
		{"tool calls with stop finish reason", tool + strings.Replace(toolEnd, `"finish_reason":"tool_calls"`, `"finish_reason":"stop"`, 1) + done, true, 1},
		{"tool calls empty rejected", `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" + done, false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, test.stream) }))
			defer server.Close()
			client := NewOpenAIClient(server.URL, "", time.Second*5)
			res, err := client.ChatStream(context.Background(), ChatCompletionRequest{}, nil)
			if (err == nil) != test.ok || len(res.ToolCalls) != test.calls {
				t.Fatalf("result=%+v err=%v", res, err)
			}
		})
	}
}

func TestSQLResultOnlyVisibleAsLocalEvidence(t *testing.T) {
	llm := &mockLLM{turns: []ChatCompletionResponse{{ToolCalls: []ToolCall{{ID: "a", Function: ToolCallFunction{Name: "query_semantic_sql", Arguments: `{"sql":"SELECT product_name FROM v_orders"}`}}}}, {Content: "完成"}}}
	s := NewServiceWithClient(settings.AI{Enabled: true}, llm, nil, nil, &mockSQLExec{calls: 1})
	var evidence map[string]any
	err := s.RunChatStream(context.Background(), auth.Principal{}, ChatRequest{Context: ChatContext{GameID: 1}, Message: "查商品"}, func(event string, p any) error {
		if event == "tool_result" {
			evidence = p.(map[string]any)
		}
		return nil
	})
	if err != nil || len(llm.reqs) != 2 {
		t.Fatalf("requests=%d err=%v", len(llm.reqs), err)
	}
	if !strings.Contains(fmt.Sprint(evidence["rows"]), "月卡") || evidence["original_sql"] != "SELECT product_name FROM v_orders" {
		t.Fatal("missing local evidence")
	}
	sent := fmt.Sprint(llm.reqs[1].Messages)
	if strings.Contains(sent, "月卡") || strings.Contains(sent, "648礼包") || !strings.Contains(sent, "row_count") {
		t.Fatal("expected metadata without raw rows")
	}
}
