package eventarchive

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/sdk-service/internal/settings"
)

// Only runs against disposable, explicitly named CI containers.
func TestArchiveR3FailoverIntegration(t *testing.T) {
	if os.Getenv("SDK_ARCHIVE_R3_E2E") != "1" {
		t.Skip("requires disposable CI NATS cluster")
	}
	cfg := archiveTestConfig()
	cfg.URL = "nats://ci-archive:ci-only@127.0.0.1:14231,nats://ci-archive:ci-only@127.0.0.1:14232,nats://ci-archive:ci-only@127.0.0.1:14233"
	cfg.Replicas = 3
	cfg.MaxBytes = 1 << 20
	cfg.MaxMessages = 1000
	cfg.PublishTimeout = "2s"
	if err := settings.ValidateArchiveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var p *Publisher
	awaitArchive(t, 35*time.Second, "R3 cluster startup", func() bool {
		attempt, finish := context.WithTimeout(ctx, 3*time.Second)
		defer finish()
		var err error
		p, err = newPublisher(attempt, cfg, "archive-r3-ci", nats.DontRandomize())
		return err == nil
	})
	defer p.Close()
	initialURL := p.conn.ConnectedUrl()
	nodeIndex := 0
	for i := 1; i <= 3; i++ {
		if strings.HasSuffix(initialURL, ":"+strconv.Itoa(14230+i)) {
			nodeIndex = i
			break
		}
	}
	if nodeIndex == 0 {
		t.Fatal("expected initial connection to one of the three CI seeds")
	}
	js, err := p.conn.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	allCurrent := func() bool {
		attempt, finish := context.WithTimeout(ctx, time.Second)
		defer finish()
		info, err := js.StreamInfo(cfg.Stream, nats.Context(attempt))
		if err != nil || info.Cluster == nil || info.Cluster.Leader == "" ||
			info.Config.Replicas != 3 || len(info.Cluster.Replicas) != 2 {
			return false
		}
		for _, peer := range info.Cluster.Replicas {
			if !peer.Current || peer.Offline {
				return false
			}
		}
		return true
	}
	awaitArchive(t, 15*time.Second, "three current replicas", allCurrent)

	// The SDK initializer must fail before accepting events if auth or the
	// existing stream configuration is wrong. It must not mutate the stream.
	bad := cfg
	bad.URL = strings.ReplaceAll(cfg.URL, "ci-only", "wrong-ci-password")
	check, finish := context.WithTimeout(ctx, 10*time.Second)
	a, startupErr := NewAsync(check, bad)
	finish()
	if a != nil { stopAsync(t, a) }
	if startupErr == nil || a != nil { t.Fatal("invalid credentials permitted startup") }
	bad = cfg
	bad.Replicas = 1
	check, finish = context.WithTimeout(ctx, 10*time.Second)
	a, startupErr = NewAsync(check, bad)
	finish()
	if a != nil { stopAsync(t, a) }
	if startupErr == nil || a != nil { t.Fatal("replica mismatch permitted startup") }
	check, finish = context.WithTimeout(ctx, 10*time.Second)
	a, startupErr = NewAsync(check, cfg)
	finish()
	if startupErr != nil { t.Fatal(startupErr) }
	stopAsync(t, a)

	ci, err := js.AddConsumer(cfg.Stream, &nats.ConsumerConfig{
		Durable: durable, AckPolicy: nats.AckExplicitPolicy,
		DeliverPolicy: nats.DeliverAllPolicy, FilterSubject: cfg.Subject,
		AckWait: 60 * time.Second, MaxDeliver: -1, MaxAckPending: 200,
	}, nats.Context(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if err := validateArchiveConsumer(ci, cfg); err != nil {
		t.Fatal(err)
	}
	record := service.EventArchiveRecord{
		ID: "11111111111111111111111111111111", ChannelAppID: 42,
		EventType: "role_login", Env: "test", Data: json.RawMessage(`{"event":"role_login"}`),
	}
	if err := p.Archive(ctx, record); err != nil {
		t.Fatal(err)
	}

	// Stop the node to which the publisher is connected, forcing a real reconnect.
	node := "sdk-archive-r3-nats" + strconv.Itoa(nodeIndex)
	if out, err := exec.CommandContext(ctx, "docker", "stop", "-t", "2", node).CombinedOutput(); err != nil {
		t.Fatalf("stop CI node: %v: %s", err, out)
	}
	record.ID = "22222222222222222222222222222222"
	awaitArchive(t, 20*time.Second, "publish after one node stops", func() bool {
		return p.conn.IsConnected() &&
			p.conn.ConnectedUrl() != initialURL &&
			p.Archive(ctx, record) == nil
	})
	// A healthy majority is sufficient to start a new SDK with one seed down.
	check, finish = context.WithTimeout(ctx, 10*time.Second)
	a, startupErr = NewAsync(check, cfg)
	finish()
	if startupErr != nil { t.Fatalf("startup with healthy majority: %v", startupErr) }
	stopAsync(t, a)
	sub, err := js.PullSubscribe(cfg.Subject, durable, nats.Bind(cfg.Stream, durable))
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	seen := map[string]bool{}
	for len(seen) < 2 && ctx.Err() == nil {
		msgs, err := sub.Fetch(2-len(seen), nats.MaxWait(time.Second))
		if err != nil && len(msgs) == 0 {
			continue
		}
		for _, msg := range msgs {
			got, err := decodeRecord(msg.Data)
			if err != nil {
				t.Fatal(err)
			}
			seen[got.ID] = true
			if err := msg.AckSync(nats.AckWait(2*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !seen["11111111111111111111111111111111"] || !seen[record.ID] {
		t.Fatal("expected both pre- and post-failover records")
	}
	if out, err := exec.CommandContext(ctx, "docker", "start", node).CombinedOutput(); err != nil {
		t.Fatalf("restart CI node: %v: %s", err, out)
	}
	awaitArchive(t, 25*time.Second, "restored third replica", allCurrent)
	awaitArchive(t, 10*time.Second, "drained stream after ACK", func() bool {
		attempt, finish := context.WithTimeout(ctx, time.Second)
		defer finish()
		info, err := js.StreamInfo(cfg.Stream, nats.Context(attempt))
		return err == nil && info.State.Msgs == 0
	})
}
