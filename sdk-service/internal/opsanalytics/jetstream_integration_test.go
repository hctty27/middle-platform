//go:build linux

package opsanalytics

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	contract "hitall.com/middle-platform/shared/opsanalytics"
)

// This test only touches the disposable containers started by sdk-service.yml.
// It never reads production connection strings or service configuration.
func TestWALJetStreamIntegration(t *testing.T) {
	mode := os.Getenv("SDK_WAL_DOCKER_TEST")
	if os.Getenv("GITHUB_ACTIONS") != "true" || (mode != "single" && mode != "cluster") {
		t.Skip("requires the isolated SDK Service GitHub Actions job")
	}

	cfg := walConfig(t)
	cfg.URL = "nats://127.0.0.1:14222"
	cfg.MaxAge, cfg.MaxBytes, cfg.MaxMessages = "0s", 8<<20, 1000
	cfg.ConnectTimeout, cfg.PublishTimeout = "1s", "2s"
	cfg.Replicas = 1
	cfg.Publisher.Workers = 1
	cfg.Publisher.RetryInitial, cfg.Publisher.RetryMax = "100ms", "1s"
	if mode == "cluster" {
		cfg.Replicas = 3
		cfg.URL = "nats://ci-archive:ci-only@127.0.0.1:14231," +
			"nats://ci-archive:ci-only@127.0.0.1:14232," +
			"nats://ci-archive:ci-only@127.0.0.1:14233"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 140*time.Second)
	defer cancel()
	waitFor := func(label string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(35 * time.Second)
		for !ready() {
			if time.Now().After(deadline) || ctx.Err() != nil {
				t.Fatalf("timed out waiting for %s", label)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	docker := func(action, name string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "docker", action, name).CombinedOutput(); err != nil {
			t.Fatalf("docker %s %s: %v %s", action, name, err, out)
		}
	}

	var pub *AsyncPublisher
	start := func() {
		t.Helper()
		waitFor("JetStream and WAL startup", func() bool {
			var err error
			pub, err = NewAsync(ctx, cfg)
			return err == nil && pub != nil
		})
	}
	stop := func(timeout time.Duration) {
		t.Helper()
		if pub == nil {
			return
		}
		shutdown, finish := context.WithTimeout(context.Background(), timeout)
		defer finish()
		pub.Shutdown(shutdown)
		select {
		case <-pub.done:
			pub = nil
		case <-time.After(5 * time.Second):
			t.Fatal("WAL directory lock not released")
		}
	}
	defer stop(time.Second)
	send := func(id string) {
		t.Helper()
		err := pub.PublishRole(ctx, contract.RoleMessage{
			GameID: 1, ChannelAppID: 2, Env: "test", EventType: "role_login",
			EventID: id, EventTimeMS: time.Now().UnixMilli(), Ext: json.RawMessage("{}"),
		})
		if err != nil {
			t.Fatalf("local commit: %v", err)
		}
	}

	// Read through a separate connection rather than trusting a local counter.
	stream := func(want uint64, id string) (string, bool) {
		nc, err := nats.Connect(cfg.URL, nats.Timeout(time.Second), nats.NoReconnect())
		if err != nil {
			return "", false
		}
		defer nc.Close()
		js, err := nc.JetStream(nats.MaxWait(2 * time.Second))
		if err != nil {
			return "", false
		}
		info, err := js.StreamInfo(cfg.Stream)
		if err != nil || info.State.Msgs != want || info.Config.Replicas != cfg.Replicas {
			return "", false
		}
		msg, err := js.GetMsg(cfg.Stream, info.State.LastSeq)
		if err != nil || msg.Subject != contract.SubjectRole || msg.Header.Get("Nats-Msg-Id") != id {
			return "", false
		}
		var event contract.RoleMessage
		if json.Unmarshal(msg.Data, &event) != nil || event.EventID != id {
			return "", false
		}
		if mode == "single" {
			return "", true
		}
		if info.Cluster == nil || info.Cluster.Leader == "" {
			return "", false
		}
		if want == 1 {
			if len(info.Cluster.Replicas) != 2 {
				return "", false
			}
			for _, peer := range info.Cluster.Replicas {
				if !peer.Current {
					return "", false
				}
			}
		}
		return info.Cluster.Leader, true
	}

	const first = "11111111111111111111111111111111"
	const second = "22222222222222222222222222222222"
	start()
	send(first)
	var leader string
	waitFor("first PubAck and replica sync", func() bool {
		if pub.wal.pending.Load() != 0 {
			return false
		}
		var ok bool
		leader, ok = stream(1, first)
		return ok
	})

	if mode == "single" {
		docker("stop", "sdk-wal-ci-nats")
		send(second)
		waitFor("retry with outstanding WAL record", func() bool {
			return pub.wal.retries.Load() > 0 && pub.wal.pending.Load() == 1
		})
		stop(100 * time.Millisecond)
		docker("start", "sdk-wal-ci-nats")
		start()
		if got := pub.wal.recovered.Load(); got != 1 {
			t.Fatalf("restored %d records, expected exactly one", got)
		}
	} else {
		switch leader {
		case "sdk-wal-r3-nats1", "sdk-wal-r3-nats2", "sdk-wal-r3-nats3":
			docker("stop", leader)
		default:
			t.Fatalf("unexpected test leader %q", leader)
		}
		send(second)
	}
	waitFor(fmt.Sprintf("%s delivery after recovery", mode), func() bool {
		if pub.wal.pending.Load() != 0 {
			return false
		}
		current, ok := stream(2, second)
		return ok && (mode == "single" || current != leader)
	})
}
