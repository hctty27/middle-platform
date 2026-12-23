package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignFeishu(t *testing.T) {
	secret := "test-secret-123"
	ts := int64(1700000000)
	got := SignFeishu(secret, ts)

	mac := hmac.New(sha256.New, []byte("1700000000\ntest-secret-123"))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if got != want {
		t.Fatalf("SignFeishu mismatch: got %q want %q", got, want)
	}
	if SignFeishu(secret, ts+1) == got {
		t.Fatal("different timestamp should produce different signature")
	}
}

func TestValidateFeishuWebhookURL(t *testing.T) {
	valid := []string{
		"https://open.feishu.cn/open-apis/bot/v2/hook/12345678-abcd-ef00",
		"https://open.larksuite.com/open-apis/bot/v2/hook/abcdefgh123456",
	}
	for _, u := range valid {
		if err := ValidateFeishuWebhookURL(u); err != nil {
			t.Fatalf("expected valid URL %q, got err: %v", u, err)
		}
	}

	invalid := []string{
		"",
		"http://open.feishu.cn/open-apis/bot/v2/hook/12345678",
		"https://127.0.0.1/open-apis/bot/v2/hook/12345678",
		"https://evil.example.com/open-apis/bot/v2/hook/12345678",
		"https://open.feishu.cn/other/path/12345678",
		"https://open.feishu.cn/open-apis/bot/v2/hook/short",
		"https://user:pass@open.feishu.cn/open-apis/bot/v2/hook/12345678",
	}
	for _, u := range invalid {
		if err := ValidateFeishuWebhookURL(u); err == nil {
			t.Fatalf("expected invalid URL %q to be rejected", u)
		}
	}
}

func TestSendFeishuCard(t *testing.T) {
	var received map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
	}))
	defer srv.Close()

	sender := &Sender{
		HTTPClient:   srv.Client(),
		AllowAnyHost: true,
		NowFunc:      func() time.Time { return time.Unix(1700000123, 0) },
	}
	err := sender.SendFeishuCard(context.Background(), srv.URL, "sec-abc", CardMessage{
		Title:      "测试告警",
		Template:   TemplateForSeverity("firing", "critical"),
		SummaryMD:  "5分钟新增创角 88",
		Fields:     []CardField{{Label: "游戏", Value: "XL-1"}, {Label: "当前值", Value: "88"}},
		FooterNote: "运营分析监控中心",
		MentionAll: true,
	})
	if err != nil {
		t.Fatalf("SendFeishuCard failed: %v", err)
	}
	if received["msg_type"] != "interactive" {
		t.Fatalf("expected interactive, got %v", received["msg_type"])
	}
	if received["timestamp"] != "1700000123" {
		t.Fatalf("expected timestamp 1700000123, got %v", received["timestamp"])
	}
	wantSign := SignFeishu("sec-abc", 1700000123)
	if received["sign"] != wantSign {
		t.Fatalf("sign mismatch: got %v want %v", received["sign"], wantSign)
	}
	raw, _ := json.Marshal(received)
	if (!strings.Contains(string(raw), `\u003cat id=all\u003e\u003c/at\u003e`) && !strings.Contains(string(raw), "<at id=all></at>")) || !strings.Contains(string(raw), `"template":"red"`) {
		t.Fatalf("unexpected card payload: %s", string(raw))
	}
}

func TestSendFeishuCardErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":19021,"msg":"sign match fail"}`))
	}))
	defer srv.Close()
	sender := &Sender{HTTPClient: srv.Client(), AllowAnyHost: true}
	err := sender.SendFeishuCard(context.Background(), srv.URL, "bad", CardMessage{Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "19021") {
		t.Fatalf("expected feishu error 19021, got %v", err)
	}
}

func TestMaskWebhookURL(t *testing.T) {
	got := MaskWebhookURL("https://open.feishu.cn/open-apis/bot/v2/hook/12345678-abcd-ef99")
	if !strings.Contains(got, "...d-ef99") || strings.Contains(got, "12345678") {
		t.Fatalf("unexpected masked webhook: %q", got)
	}
}
