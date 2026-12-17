package eventarchive

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"hitall.com/middle-platform/shared/bootstrap"
	"hitall.com/middle-platform/shared/charchive"
)

const chBatchBytes = 8 << 20

type chWorker struct {
	db       *sql.DB
	source   *sql.DB
	boundary uint64
	manifest *os.File
}

func openCHWriter(ctx context.Context, dsn, sourceDSN, manifest string, boundary uint64) (*chWorker, error) {
	db, err := charchive.OpenClickHouse(dsn)
	if err != nil {
		return nil, err
	}
	w := &chWorker{db: db, boundary: boundary}
	ok := false
	defer func() {
		if !ok {
			w.close()
		}
	}()
	for _, chat := range []bool{false, true} {
		rows, e := db.QueryContext(ctx, "SELECT "+chColumns(chat)+" FROM "+chTable(chat)+" FINAL LIMIT 0")
		if e != nil {
			return nil, fmt.Errorf("ClickHouse 连接或归档表检查失败: %s", chTable(chat))
		}
		if rows.Close() != nil {
			return nil, errors.New("ClickHouse 表检查未完成")
		}
	}
	if boundary > 0 {
		if sourceDSN == "" {
			return nil, errors.New("切换期必须配置冻结源库")
		}
		w.source, err = bootstrap.OpenMySQL(bootstrap.MySQLConfig{DSN: sourceDSN, MaxOpenConns: 2, MaxIdleConns: 1, ConnMaxLifetime: "5m"})
		if err != nil || w.source.PingContext(ctx) != nil {
			return nil, errors.New("无法连接冻结归档库")
		}
	}
	if manifest != "" {
		w.manifest, err = os.OpenFile(manifest, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
		if err != nil {
			return nil, errors.New("无法打开归档对账清单")
		}
		if err := checkManifestTail(w.manifest); err != nil {
			return nil, err
		}
	}
	ok = true
	return w, nil
}

// Do not append a new entry to a torn line left by a previous process.
func checkManifestTail(f *os.File) error {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("对账清单必须是可读写的普通文件")
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil || last[0] != '\n' {
			return errors.New("归档对账清单末行不完整，需人工核查后再启动")
		}
	}
	return nil
}

func (w *chWorker) close() {
	if w.manifest != nil {
		w.manifest.Close()
	}
	if w.source != nil {
		w.source.Close()
	}
	w.db.Close()
}

type chBuffer struct {
	rows     []chRow
	msgs     []*nats.Msg
	bytes    int
	deadline time.Time
}

func (b *chBuffer) add(msg *nats.Msg, row chRow, now time.Time) {
	if len(b.rows) == 0 {
		wait := 2 * time.Second
		if row.chat {
			wait = time.Second
		}
		b.deadline = now.Add(wait)
	}
	b.rows = append(b.rows, row)
	b.msgs = append(b.msgs, msg)
	b.bytes += len(msg.Data)
}
func (b *chBuffer) due(now time.Time) bool {
	if len(b.rows) == 0 {
		return false
	}
	limit := 5000
	if b.rows[0].chat {
		limit = 1000
	}
	return len(b.rows) >= limit || b.bytes >= chBatchBytes || !now.Before(b.deadline)
}

func manifestLines(rows []chRow) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range rows {
		sum, err := migrationDigest(r)
		if err != nil {
			return nil, err
		}
		v := r.values
		err = enc.Encode(liveEntry{ID: v[0].(string), Chat: r.chat, Channel: v[1].(int64), Env: v[2].(string), Digest: sum, Created: migrationCreated(r).UnixMilli()})
		if err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

type manifestWriter interface {
	Write([]byte) (int, error)
	Sync() error
}

// A short write can leave a partial JSON line. Resume from the first byte
// not written, without inserting a committed batch again on disk errors.
func commitCHBatch(rows []chRow, manifest manifestWriter, write func() error, retry func(func() error) error) error {
	var lines []byte
	if manifest != nil {
		var err error
		lines, err = manifestLines(rows)
		if err != nil {
			return err
		}
	}
	if err := retry(write); err != nil {
		return err
	}
	if manifest == nil {
		return nil
	}
	return retry(func() error {
		if len(lines) > 0 {
			n, err := manifest.Write(lines)
			lines = lines[n:]
			if err != nil {
				return err
			}
			if len(lines) > 0 {
				return io.ErrShortWrite
			}
		}
		return manifest.Sync()
	})
}

func (w *chWorker) convert(ctx context.Context, msg *nats.Msg) (chRow, error) {
	r, err := decodeRecord(msg.Data)
	if err != nil {
		return chRow{}, ErrInvalidRecord
	}
	meta, err := msg.Metadata()
	if err != nil {
		return chRow{}, err
	}
	if meta.Sequence.Stream <= w.boundary && w.source != nil {
		row, found, e := frozenRow(ctx, w.source, r)
		if e != nil || found {
			return row, e
		}
	}
	created := meta.Timestamp
	if original := msg.Header.Get("Archive-Original-Time"); original != "" {
		created, err = time.Parse(time.RFC3339Nano, original)
		if err != nil || created.UnixMilli() < 1e12 || created.UnixMilli() >= 10413792000000 {
			return chRow{}, ErrInvalidRecord
		}
	}
	return toCHRow(r, created)
}

// A failed write holds the batch and stops fetching. Only deterministic decoding
// errors go to the DLQ, never a delivery count accumulated during an outage.
func (w *chWorker) run(ctx context.Context, sub *nats.Subscription, js nats.JetStreamContext, stats *archiveStats, ready *atomic.Bool, done <-chan error, delay time.Duration, pending int) error {
	var ordinary, chat chBuffer
	retry := func(op func() error) error {
		for {
			err := op()
			if err == nil {
				ready.Store(true)
				return nil
			}
			if errors.Is(err, ErrInvalidRecord) {
				return err
			}
			ready.Store(false)
			stats.failed.Add(1)
			slog.Warn("归档暂不可用，暂停拉取", "error_type", fmt.Sprintf("%T", err))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
				stats.retried.Add(1)
			}
		}
	}
	flush := func(b *chBuffer) error {
		if len(b.rows) == 0 {
			return nil
		}
		var manifest manifestWriter
		if w.manifest != nil {
			manifest = w.manifest
		}
		err := commitCHBatch(b.rows, manifest, func() error {
			write, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			err := writeCH(write, w.db, b.rows)
			if err != nil {
				stats.batchWriteFailed.Add(1)
			}
			return err
		}, retry)
		if err != nil {
			return err
		}
		stats.batches.Add(1)
		stats.persisted.Add(uint64(len(b.rows)))
		for _, msg := range b.msgs {
			if err := msg.Ack(); err != nil {
				stats.ackFailed.Add(1)
			} else {
				stats.acked.Add(1)
			}
		}
		*b = chBuffer{}
		return nil
	}
	for ctx.Err() == nil {
		select {
		case err := <-done:
			return err
		default:
		}
		msgs, err := sub.Fetch(500, nats.MaxWait(200*time.Millisecond), nats.PullMaxBytes(chBatchBytes))
		stats.received.Add(uint64(len(msgs)))
		for _, msg := range msgs {
			if ctx.Err() != nil {
				return nil
			}
			var row chRow
			e := retry(func() error { var convErr error; row, convErr = w.convert(ctx, msg); return convErr })
			if errors.Is(e, ErrInvalidRecord) {
				stats.invalid.Add(1)
				deadLetter(ctx, js, msg, "invalid_archive_data", delay, stats)
				continue
			}
			if e != nil {
				return e
			}
			b := &ordinary
			if row.chat {
				b = &chat
			}
			if b.bytes+len(msg.Data) > chBatchBytes {
				if e := flush(b); e != nil {
					return e
				}
			}
			b.add(msg, row, time.Now())
			if b.due(time.Now()) {
				if e := flush(b); e != nil {
					return e
				}
			}
		}
		full := pending > 0 && len(chat.rows)+len(ordinary.rows) >= pending
		for _, b := range []*chBuffer{&chat, &ordinary} {
			if full || b.due(time.Now()) {
				if e := flush(b); e != nil {
					return e
				}
			}
		}
		if err != nil && !errors.Is(err, nats.ErrTimeout) {
			stats.fetchFailed.Add(1)
			slog.Warn("ClickHouse 归档拉取失败", "error_type", fmt.Sprintf("%T", err))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
	}
	return nil
}
