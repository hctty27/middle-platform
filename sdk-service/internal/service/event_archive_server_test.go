package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"hitall.com/middle-platform/sdk-service/internal/model"
	archivepolicy "hitall.com/middle-platform/shared/eventarchive"
)

type concurrentArchiveRecorder struct {
	mu sync.Mutex
	records []EventArchiveRecord
	err error
}

func (a *concurrentArchiveRecorder) Archive(_ context.Context, r EventArchiveRecord) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.records = append(a.records, r)
	return a.err
}

func TestServerEventArchiveUsesRealChannelAppIDs(t *testing.T) {
	raw := []byte(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_open","event_time_ms":1793700000123,"ext":{"server_id":"s1","server_name":"一区"}}`)
	a, b := catalogTarget("app1", ""), catalogTarget("app2", "")
	c := catalogTarget("app3", "")
	c.ChannelAppID=43
	c.EventArchive=archivepolicy.Policy{Enabled:true,Mode:"selected",EventTypes:[]string{"pay"}}
	a.ChannelAppID, b.ChannelAppID = 41, 42
	a.EventArchive=archivepolicy.Policy{Enabled:true,Mode:"all"}
	a.EventReportChannel = "wanxin"
	a.AppSecret = ""
	b.EventArchive=archivepolicy.Policy{Enabled:true,Mode:"selected",EventTypes:[]string{"server_open"}}
	archiver := &concurrentArchiveRecorder{}
	svc := &OutboundService{ServerEventRoutes: catalogServerRoutes{[]model.ServerEventTarget{a,b,c}}, Archiver: archiver}
	req, input := signedCatalogServer(t, raw)
	report, err := svc.ReportServerEvent(req, input, raw)
	if err != nil { t.Fatal(err) }
	if report.Failed != 0 || report.Results[0].Status != "skipped" || report.Results[0].Reason != "app_secret_missing" {
		t.Fatalf("archive-only server event should not fail without platform secret: %+v", report)
	}
	if len(archiver.records) != 2 { t.Fatalf("expected two package messages: %+v", archiver.records) }
	seen := map[int64]bool{}
	for _, r := range archiver.records {
		if r.EventType != "server_open" || r.Env != "test" || string(r.Data) != string(raw) {
			t.Fatalf("wrong archive record: %+v", r)
		}
		seen[r.ChannelAppID] = true
	}
	if !seen[41] || !seen[42] { t.Fatalf("wrong channel app IDs: %v", seen) }
	svc.ServerEventRoutes = catalogServerRoutes{}
	req, input = signedCatalogServer(t, raw)
	if _, err := svc.ReportServerEvent(req, input, raw); err != nil { t.Fatal(err) }
	if len(archiver.records) != 2 { t.Fatal("no target must not produce an archive record") }
}

func TestServerEventArchiveFailureDoesNotChangePlatformResult(t *testing.T) {
	raw := []byte(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_open","event_time_ms":1793700000123,"ext":{"server_id":"s1","server_name":"一区"}}`)
	target := catalogTarget("app1", "wanxin")
	target.ChannelAppID = 42
	target.EventArchive = archivepolicy.Policy{Enabled: true, Mode: "all"}
	archive := &concurrentArchiveRecorder{err: errors.New("queue full")}
	sender := &fakePlatformSender{}
	svc := &OutboundService{ServerEventRoutes: catalogServerRoutes{[]model.ServerEventTarget{target}}, Archiver: archive, Sender: sender}
	req, input := signedCatalogServer(t, raw)
	report, err := svc.ReportServerEvent(req, input, raw)
	if err != nil || report.Success != 1 || report.Failed != 0 || sender.calls != 1 || len(archive.records) != 1 {
		t.Fatalf("archive failure changed platform result: %+v, %v", report, err)
	}
}
