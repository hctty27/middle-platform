package eventarchive

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/sdk-service/internal/settings"
)

const (
	asyncQueueCapacity = 1024
	asyncPublishers = 4
	asyncAttempts = 3
	asyncRawLimit = 64 * 1024
)

var (
	ErrQueueFull = errors.New("事件归档内存队列已满")
	ErrQueueClosed = errors.New("事件归档内存队列已关闭")
)

type archiveSink interface {
	Archive(context.Context, service.EventArchiveRecord) error
	Close()
}

// AsyncPublisher owns a bounded in-memory queue. Only its fixed background
// workers perform network operations, including initial connection and retries.
type AsyncPublisher struct {
	mu sync.RWMutex
	closed bool
	queue chan service.EventArchiveRecord
	cancel context.CancelFunc
	done chan struct{}
	accepted atomic.Uint64
	published atomic.Uint64
	failed atomic.Uint64
	rejected atomic.Uint64
}

func NewAsync(cfg settings.EventArchive) *AsyncPublisher {
	connectTimeout, _ := time.ParseDuration(cfg.ConnectTimeout)
	publishTimeout, _ := time.ParseDuration(cfg.PublishTimeout)
	return newAsync(asyncQueueCapacity, asyncPublishers, time.Second, func(ctx context.Context) (archiveSink, error) {
		initCtx, cancel := context.WithTimeout(ctx, connectTimeout+publishTimeout)
		defer cancel()
		p, err := New(initCtx, cfg)
		if err != nil { return nil, err }
		if p == nil { return nil, ErrQueueClosed }
		return p, nil
	})
}

func newAsync(capacity, workers int, retryDelay time.Duration, connect func(context.Context) (archiveSink, error)) *AsyncPublisher {
	ctx, cancel := context.WithCancel(context.Background())
	a := &AsyncPublisher{queue: make(chan service.EventArchiveRecord, capacity), cancel: cancel, done: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			a.run(ctx, retryDelay, connect)
		}()
	}
	go func() {
		wg.Wait()
		close(a.done)
	}()
	return a
}

// Archive deliberately does not use the request context: accepted records are
// owned by the background queue even after HTTP completion or cancellation.
func (a *AsyncPublisher) Archive(_ context.Context, record service.EventArchiveRecord) error {
	if len(record.Data) > asyncRawLimit {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed {
		a.rejected.Add(1)
		return ErrQueueClosed
	}
	// Copy only bounded input. The caller can reuse its request buffer.
	record.Data = append([]byte(nil), record.Data...)
	select {
	case a.queue <- record:
		a.accepted.Add(1)
		return nil
	default:
		a.rejected.Add(1)
		return ErrQueueFull
	}
}

func (a *AsyncPublisher) run(ctx context.Context, retryDelay time.Duration, connect func(context.Context) (archiveSink, error)) {
	var sink archiveSink
	defer func() { if sink != nil { sink.Close() } }()
	for {
		if ctx.Err() != nil { return }
		select {
		case <-ctx.Done():
			return
		case record, ok := <-a.queue:
			if !ok { return }
			if a.publish(ctx, record, retryDelay, connect, &sink) {
				a.published.Add(1)
			} else {
				n := a.failed.Add(1)
				if n == 1 || n&(n-1) == 0 {
					slog.Warn("事件归档后台发布失败", "failed_total", n, "queue_depth", len(a.queue))
				}
			}
		}
	}
}

func (a *AsyncPublisher) publish(ctx context.Context, record service.EventArchiveRecord, delay time.Duration, connect func(context.Context) (archiveSink, error), sink *archiveSink) bool {
	if record.ID == "" {
		id, err := newRecordID()
		if err != nil { return false }
		record.ID = id
	}
	for attempt := 0; attempt < asyncAttempts; attempt++ {
		if ctx.Err() != nil { return false }
		var err error
		if *sink == nil {
			*sink, err = connect(ctx)
		}
		if err == nil && *sink == nil {
			err = ErrQueueClosed
		}
		if err == nil {
			err = (*sink).Archive(ctx, record)
			if err == nil { return true }
			if errors.Is(err, ErrInvalidRecord) || errors.Is(err, ErrRecordTooLarge) { return false }
		}
		// A failed connection or publish may indicate a replaced stream or closed
		// connection. Reinitialize on the next attempt and keep the same record ID.
		if *sink != nil {
			(*sink).Close()
			*sink = nil
		}
		if attempt+1 < asyncAttempts {
			timer := time.NewTimer(delay * time.Duration(1<<attempt))
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
			}
		}
	}
	return false
}

// Shutdown closes admission and drains for as long as the supplied deadline
// allows. It never waits indefinitely for an unavailable broker.
func (a *AsyncPublisher) Shutdown(ctx context.Context) {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		close(a.queue)
	}
	a.mu.Unlock()
	select {
	case <-a.done:
	case <-ctx.Done():
	}
	a.cancel()
	accepted, published, failed := a.accepted.Load(), a.published.Load(), a.failed.Load()
	var unconfirmed uint64
	if accepted > published+failed { unconfirmed = accepted-published-failed }
	slog.Info("事件归档队列关闭", "accepted", accepted, "published", published, "failed", failed, "rejected", a.rejected.Load(), "unconfirmed", unconfirmed)
}
