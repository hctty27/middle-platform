package api

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

const testEventRecordID = "0123456789abcdef0123456789abcdef"

func TestEventRecordListFilter(t *testing.T) {
	start := "2026-12-06T00:00:00Z"
	end := "2026-12-07T00:00:00Z"
	valid := "gameId=11&channelAppId=22&env=prod&startTime=" + url.QueryEscape(start) +
		"&endTime=" + url.QueryEscape(end) + "&eventType=role_login"

	req := httptest.NewRequest(http.MethodGet, "/?"+valid, nil)
	filter, ok := eventRecordListFilter(req)
	if !ok {
		t.Fatal("valid event record filters were rejected")
	}
	if filter.GameID != 11 || filter.ChannelAppID != 22 || filter.Env != "prod" ||
		filter.EventType != "role_login" || !filter.StartTime.Equal(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)) ||
		!filter.EndTime.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected parsed filter: %+v", filter)
	}

	cursor := encodeEventRecordCursor(time.Date(2026, 12, 6, 12, 30, 0, 123000000, time.UTC), testEventRecordID)
	req = httptest.NewRequest(http.MethodGet, "/?"+valid+"&cursor="+url.QueryEscape(cursor), nil)
	filter, ok = eventRecordListFilter(req)
	if !ok || !filter.HasCursor || filter.CursorID != testEventRecordID ||
		!filter.CursorTime.Equal(time.Date(2026, 12, 6, 12, 30, 0, 123000000, time.UTC)) {
		t.Fatalf("valid keyset cursor was rejected: %+v, %v", filter, ok)
	}
}

func TestEventRecordListFilterRejectsInvalidInput(t *testing.T) {
	base := "gameId=11&channelAppId=22&env=test&startTime=2026-12-06T00%3A00%3A00Z&endTime=2026-12-07T00%3A00%3A00Z"
	cases := []string{
		"",
		"channelAppId=22&env=test&startTime=2026-12-06T00%3A00%3A00Z&endTime=2026-12-07T00%3A00%3A00Z",
		"gameId=11&env=test&startTime=2026-12-06T00%3A00%3A00Z&endTime=2026-12-07T00%3A00%3A00Z",
		"gameId=0&channelAppId=22&env=test&startTime=2026-12-06T00%3A00%3A00Z&endTime=2026-12-07T00%3A00%3A00Z",
		"gameId=11&channelAppId=22&env=review&startTime=2026-12-06T00%3A00%3A00Z&endTime=2026-12-07T00%3A00%3A00Z",
		"gameId=11&channelAppId=22&env=test&startTime=invalid&endTime=2026-12-07T00%3A00%3A00Z",
		"gameId=11&channelAppId=22&env=test&startTime=2026-12-07T00%3A00%3A00Z&endTime=2026-12-06T00%3A00%3A00Z",
		base + "&eventType=Bad-Code",
		base + "&cursor=not-a-cursor",
	}
	for _, query := range cases {
		req := httptest.NewRequest(http.MethodGet, "/?"+query, nil)
		if _, ok := eventRecordListFilter(req); ok {
			t.Errorf("invalid query was accepted: %s", query)
		}
	}
}

func TestEventRecordCursorValidation(t *testing.T) {
	createdAt := time.Date(2026, 12, 7, 1, 2, 3, 456000000, time.UTC)
	encoded := encodeEventRecordCursor(createdAt, testEventRecordID)
	gotTime, gotID, ok := parseEventRecordCursor(encoded)
	if !ok || !gotTime.Equal(createdAt) || gotID != testEventRecordID {
		t.Fatalf("cursor round trip failed: %s %s %v", gotTime, gotID, ok)
	}

	malformed := base64.RawURLEncoding.EncodeToString([]byte("not-a-time|short"))
	if _, _, ok := parseEventRecordCursor(malformed); ok {
		t.Fatal("malformed cursor was accepted")
	}
	if validEventRecordID("not-a-record-id") || !validEventRecordID(testEventRecordID) {
		t.Fatal("event record ID validation failed")
	}
}

func TestEventRecordRoutesRejectInvalidScope(t *testing.T) {
	mux := http.NewServeMux()
	registerEventRecordRoutes(mux, nil, nil, "")

	list := httptest.NewRecorder()
	mux.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/sdk/admin/event-records", nil))
	if list.Code != http.StatusBadRequest {
		t.Fatalf("list returned %d, want 400", list.Code)
	}

	detail := httptest.NewRecorder()
	mux.ServeHTTP(detail, httptest.NewRequest(http.MethodGet,
		"/api/sdk/admin/event-records/not-an-id?gameId=11&channelAppId=22&env=test", nil))
	if detail.Code != http.StatusBadRequest {
		t.Fatalf("detail returned %d, want 400", detail.Code)
	}
}
