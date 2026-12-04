package eventarchive

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/sdk-service/internal/settings"
)

type fakeJetStream struct {
	streamInfo *nats.StreamInfo
	streamErr  error
	added      *nats.StreamConfig
	published  *nats.Msg
	publishErr error
}

func (f *fakeJetStream) StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error) {
	return f.streamInfo, f.streamErr
}

func (f *fakeJetStream) AddStream(cfg *nats.StreamConfig, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	f.added = cfg
	return &nats.StreamInfo{Config: *cfg}, nil
}

func (f *fakeJetStream) PublishMsg(msg *nats.Msg, _ ...nats.PubOpt) (*nats.PubAck, error) {
	f.published = msg
	return &nats.PubAck{}, f.publishErr
}

func archiveTestConfig() settings.EventArchive {
	return settings.EventArchive{
		Enabled: true, URL: "nats://localhost:4222",
		Stream: "SDK_EVENT_ARCHIVE", Subject: "sdk.event.archive",
		MaxAge: "168h", MaxBytes: 5 * 1024 * 1024 * 1024,
		MaxMessages: 10_000_000, Replicas: 1,
		ConnectTimeout: "2s", PublishTimeout: "500ms",
	}
}

func TestEnsureStreamCreatesBoundedFileStream(t *testing.T) {
	js := &fakeJetStream{streamErr: nats.ErrStreamNotFound}
	p := &Publisher{js: js}
	if err := p.ensureStream(context.Background(), archiveTestConfig()); err != nil {
		t.Fatal(err)
	}
	if js.added == nil || js.added.Storage != nats.FileStorage ||
		js.added.Retention != nats.LimitsPolicy || js.added.MaxBytes <= 0 ||
		js.added.MaxAge <= 0 || js.added.MaxMsgs <= 0 ||
		js.added.Subjects[0] != "sdk.event.archive" {
		t.Fatalf("unexpected stream config: %+v", js.added)
	}
}

func TestArchivePublishesRecordWithDeduplicationID(t *testing.T) {
	js := &fakeJetStream{}
	p := &Publisher{js: js, subject: "sdk.event.archive", publishTimeout: time.Second}
	record := service.EventArchiveRecord{
		Source: "game", Env: "test", GameCode: "g1", AppID: "a1",
		Platform: "fangzhou", Event: "role_login",
		OriginalPayload: json.RawMessage(`{"event":"role_login","event_time_ms":1793700000123,"ext":{}}`),
		PlatformPayload: json.RawMessage(`{"event":"login","ext":{}}`),
		DeliveryStatus: "success",
	}
	if err := p.Archive(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if js.published == nil || js.published.Subject != "sdk.event.archive" ||
		js.published.Header.Get("Nats-Msg-Id") == "" {
		t.Fatalf("unexpected published message: %+v", js.published)
	}
	var stored service.EventArchiveRecord
	if err := json.Unmarshal(js.published.Data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.RecordID == "" || stored.SchemaVersion != 1 || stored.Source != "game" ||
		stored.Event != "role_login" || stored.DeliveryStatus != "success" {
		t.Fatalf("unexpected stored archive record: %+v", stored)
	}
}

func TestArchiveRejectsInvalidAndOversizedRecords(t *testing.T) {
	p := &Publisher{js: &fakeJetStream{}, subject: "sdk.event.archive", publishTimeout: time.Second}
	if err := p.Archive(context.Background(), service.EventArchiveRecord{}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("invalid record error = %v", err)
	}
	record := service.EventArchiveRecord{
		Source: "game", Event: "role_login", DeliveryStatus: "success",
		OriginalPayload: json.RawMessage(`{"event":"role_login"}`),
		PlatformPayload: json.RawMessage(`{"payload":"` + strings.Repeat("a", maxArchiveMessageBytes) + `"}`),
	}
	if err := p.Archive(context.Background(), record); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("oversized record error = %v", err)
	}
}
