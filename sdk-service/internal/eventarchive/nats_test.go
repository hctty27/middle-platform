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
		MaxAge: "0s", MaxBytes: 5 * 1024 * 1024 * 1024,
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
		js.added.Retention != nats.WorkQueuePolicy || js.added.MaxBytes <= 0 ||
		js.added.MaxAge != 0 || js.added.Discard != nats.DiscardNew || js.added.MaxMsgs <= 0 ||
		js.added.Subjects[0] != "sdk.event.archive" {
		t.Fatalf("unexpected stream config: %+v", js.added)
	}
}

func TestArchivePublishesRecordWithDeduplicationID(t *testing.T) {
	js := &fakeJetStream{}
	p := &Publisher{js: js, subject: "sdk.event.archive", publishTimeout: time.Second}
	record := service.EventArchiveRecord{
		ChannelAppID: 42, Env: "test", EventType: "role_login",
		Data: json.RawMessage(`{"event":"role_login","event_time_ms":1793700000123,"ext":{}}`),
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
	if stored.ID == "" || stored.ID != js.published.Header.Get("Nats-Msg-Id") ||
		stored.ChannelAppID != 42 || stored.EventType != "role_login" ||
		stored.Env != "test" || string(stored.Data) != string(record.Data) {
		t.Fatalf("unexpected stored archive record: %+v", stored)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(js.published.Data, &fields); err != nil || len(fields) != 5 {
		t.Fatalf("expected exactly five fields: %s, %v", js.published.Data, err)
	}
	for _, key := range []string{"id", "channel_app_id", "event_type", "env", "data"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing field %s", key)
		}
	}
}

func TestArchiveRejectsInvalidAndOversizedRecords(t *testing.T) {
	p := &Publisher{js: &fakeJetStream{}, subject: "sdk.event.archive", publishTimeout: time.Second}
	if err := p.Archive(context.Background(), service.EventArchiveRecord{}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("invalid record error = %v", err)
	}
	record := service.EventArchiveRecord{
		ChannelAppID: 42, Env: "test", EventType: "role_login",
		Data: json.RawMessage(`{"payload":"` + strings.Repeat("a", maxArchiveMessageBytes) + `"}`),
	}
	if err := p.Archive(context.Background(), record); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("oversized record error = %v", err)
	}
}

func TestEnsureStreamUsesConfiguredReplicas(t *testing.T) {
	cfg := archiveTestConfig()
	cfg.Replicas = 3
	js := &fakeJetStream{streamErr: nats.ErrStreamNotFound}
	p := &Publisher{js: js}
	if err := p.ensureStream(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if js.added == nil || js.added.Replicas != 3 {
		t.Fatalf("expected R3 stream: %+v", js.added)
	}
	// Existing streams must never be silently changed to a different replica count.
	js.streamErr = nil
	js.streamInfo = &nats.StreamInfo{Config: *js.added}
	if err := p.ensureStream(context.Background(), cfg); err != nil {
		t.Fatalf("existing R3 stream rejected: %v", err)
	}
	cfg.Replicas = 1
	if err := p.ensureStream(context.Background(), cfg); err == nil {
		t.Fatal("R3 stream accepted with R1 configuration")
	}
	if js.streamInfo.Config.Replicas != 3 {
		t.Fatal("existing R3 stream was modified")
	}
}

func TestValidateArchiveConsumerReplicaCompatibility(t *testing.T) {
	cfg := archiveTestConfig()
	cfg.Replicas = 3
	for _, replicas := range []int{0, 1, 3, 5} {
		ci := &nats.ConsumerInfo{Config: nats.ConsumerConfig{
			AckPolicy: nats.AckExplicitPolicy, MaxDeliver: -1,
			FilterSubject: cfg.Subject, AckWait: time.Minute, Replicas: replicas,
		}}
		err := validateArchiveConsumer(ci, cfg)
		if (err == nil) != (replicas == 0 || replicas == 3) {
			t.Fatalf("consumer replicas %d: %v", replicas, err)
		}
	}
}
