package service

import (
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

func TestServerEventSkipsMissingSecretWhenAnalyticsCollected(t *testing.T) {
	raw := []byte(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_open","event_time_ms":1793700000123,"ext":{"server_id":"s1","server_name":"一区"}}`)
	a := catalogTarget("app1", "wanxin")
	a.ChannelAppID = 41
	a.AppSecret = ""
	b := catalogTarget("app2", "")
	b.ChannelAppID = 42
	analytics := &fakeAnalyticsPublisher{}
	svc := &OutboundService{
		ServerEventRoutes: catalogServerRoutes{[]model.ServerEventTarget{a, b}},
		Analytics:         analytics,
		Sender:            &fakePlatformSender{},
	}
	req, input := signedCatalogServer(t, raw)
	report, err := svc.ReportServerEvent(req, input, raw)
	if err != nil {
		t.Fatal(err)
	}
	if report.Failed != 0 || report.Results[0].Status != "skipped" || report.Results[0].Reason != "app_secret_missing" {
		t.Fatalf("analytics server event should not fail without platform secret: %+v", report)
	}
	if len(analytics.servers) != 1 || analytics.servers[0].EventType != "server_open" {
		t.Fatalf("expected 1 pre-fanout server analytics event, got %+v", analytics.servers)
	}
}
