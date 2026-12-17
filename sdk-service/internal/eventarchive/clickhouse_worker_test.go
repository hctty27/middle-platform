package eventarchive

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

func TestWorkerStorageSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.yaml")
	if err := os.WriteFile(path, []byte("enabled: true\nhealthAddress: 127.0.0.1:0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDK_EVENT_ARCHIVE_URL", "nats://127.0.0.1:14222")
	t.Setenv("SDK_EVENT_WORKER_DSN", "")
	t.Setenv("SDK_EVENT_WORKER_CLICKHOUSE_DSN", "")
	t.Setenv("SDK_EVENT_WORKER_MANIFEST", "")
	t.Setenv("SDK_EVENT_WORKER_STORAGE", "")
	if err := os.Unsetenv("SDK_EVENT_WORKER_STORAGE"); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadWorkerConfig(path)
	if err != nil || cfg.Storage != "mysql" {
		t.Fatal("legacy YAML must select MySQL", err)
	}
	t.Setenv("SDK_EVENT_WORKER_STORAGE", "clickhous")
	if _, err := loadWorkerConfig(path); err == nil {
		t.Fatal("unknown storage must fail closed")
	}
	t.Setenv("SDK_EVENT_WORKER_STORAGE", "clickhouse")
	if _, err := loadWorkerConfig(path); err == nil {
		t.Fatal("missing DSN accepted")
	}
	t.Setenv("SDK_EVENT_WORKER_CLICKHOUSE_DSN", "invalid://user:secret@host/db")
	cfg, err = loadWorkerConfig(path)
	if err != nil || cfg.Storage != "clickhouse" {
		t.Fatal(err)
	}
	err = runWorkerConfig(t.Context(), cfg, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "ClickHouse") || strings.Contains(err.Error(), "secret") {
		t.Fatal("expected sanitized ClickHouse startup error without MySQL fallback")
	}
	if err := os.WriteFile(path, []byte("enabled: true\ncutoverSequence: 10\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWorkerConfig(path); err == nil {
		t.Fatal("missing frozen source accepted")
	}
	t.Setenv("SDK_EVENT_WORKER_DSN", "frozen")
	if c, err := loadWorkerConfig(path); err != nil || c.CutoverSequence != 10 || c.Manifest != "" {
		t.Fatal("cutover without manifest must retain boundary", err)
	}
	t.Setenv("SDK_EVENT_WORKER_MANIFEST", "N.jsonl")
	if c, err := loadWorkerConfig(path); err != nil || c.CutoverSequence != 10 || c.Manifest != "N.jsonl" {
		t.Fatal("incomplete cutover config", err)
	}
}

func TestWorkerStableDeliveryTime(t *testing.T) {
	data, err := json.Marshal(chSample(false))
	if err != nil {
		t.Fatal(err)
	}
	msg := &nats.Msg{Sub: &nats.Subscription{}, Reply: "$JS.ACK.STREAM.CONSUMER.2.7.9.1793700000999123456.0", Data: data}
	w := &chWorker{}
	row, err := w.convert(t.Context(), msg)
	if err != nil || migrationCreated(row).UnixMilli() != 1793700000999 {
		t.Fatal("delivery timestamp", err)
	}
	msg.Header = nats.Header{}
	original := time.UnixMilli(1793700000888).UTC()
	msg.Header.Set("Archive-Original-Time", original.Format(time.RFC3339Nano))
	row, err = w.convert(t.Context(), msg)
	if err != nil || !migrationCreated(row).Equal(original) {
		t.Fatal("DLQ original time lost", err)
	}
	msg.Header.Set("Archive-Original-Time", "invalid")
	if _, err = w.convert(t.Context(), msg); !errors.Is(err, ErrInvalidRecord) {
		t.Fatal("invalid recovery time accepted")
	}
}

func TestManifestRejectsTornLine(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "manifest")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := checkManifestTail(f); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{}\n"); err != nil {
		t.Fatal(err)
	}
	if err := checkManifestTail(f); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{"); err != nil {
		t.Fatal(err)
	}
	if err := checkManifestTail(f); err == nil {
		t.Fatal("torn line accepted")
	}
}

func TestCommitWithoutManifest(t *testing.T) {
	once := func(fn func() error) error { return fn() }
	failure := errors.New("insert failed")
	for _, result := range []error{failure, nil} {
		calls := 0
		err := commitCHBatch([]chRow{{}}, nil, func() error {
			calls++
			return result
		}, once)
		if calls != 1 || err != result {
			t.Fatalf("without manifest: writes=%d, err=%v, want %v", calls, err, result)
		}
	}
}

type partialManifest struct {
	bytes.Buffer
	writes, syncs int
}

func (m *partialManifest) Write(p []byte) (int, error) {
	m.writes++
	if m.writes == 1 {
		n, _ := m.Buffer.Write(p[:10])
		return n, io.ErrShortWrite
	}
	return m.Buffer.Write(p)
}
func (m *partialManifest) Sync() error {
	m.syncs++
	if m.syncs == 1 {
		return io.ErrUnexpectedEOF
	}
	return nil
}
func TestWorkerCommitOrder(t *testing.T) {
	row, err := toCHRow(chSample(true), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rows := []chRow{row}
	var manifest partialManifest
	dbAttempts := 0
	write := func() error {
		dbAttempts++
		if dbAttempts == 1 {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	once := func(op func() error) error { return op() }
	if err := commitCHBatch(rows, &manifest, write, once); err == nil || manifest.writes != 0 {
		t.Fatal("failed insert must block manifest and ACK")
	}
	if err := commitCHBatch(rows, &manifest, write, once); err == nil {
		t.Fatal("failed manifest must block ACK")
	}
	manifest = partialManifest{}
	dbAttempts = 0
	retry := func(op func() error) error {
		for range 4 {
			if op() == nil {
				return nil
			}
		}
		return io.ErrUnexpectedEOF
	}
	if err := commitCHBatch(rows, &manifest, write, retry); err != nil {
		t.Fatal(err)
	}
	expected, _ := manifestLines(rows)
	if dbAttempts != 2 || manifest.writes != 2 || manifest.syncs != 2 || !bytes.Equal(expected, manifest.Bytes()) {
		t.Fatal("manifest retry rewrote committed batch or corrupted JSONL")
	}
}
