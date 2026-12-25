// Package opsanalytics 提供与 sdk_event_archive 解耦的 NATS JetStream 运营分析异步发布器。
package opsanalytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"hitall.com/middle-platform/sdk-service/internal/settings"
	contract "hitall.com/middle-platform/shared/opsanalytics"
)

const (
	queueCapacity = 2048
	workerCount   = 4
	maxAttempts   = 3
	maxRawExtSize = 64 * 1024
)

var (
	ErrQueueFull      = errors.New("运营分析内存队列已满")
	ErrQueueClosed    = errors.New("运营分析内存队列已关闭")
	ErrRecordTooLarge = errors.New("运营分析消息超过上限")
	errStreamPolicy   = errors.New("stream storage or retention policy mismatch")
	errStreamSubject  = errors.New("stream subject mismatch")
	errStreamCapacity = errors.New("stream capacity or replica count mismatch")
)

type jetStream interface {
	PublishMsg(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error)
	StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error)
	AddStream(*nats.StreamConfig, ...nats.JSOpt) (*nats.StreamInfo, error)
}

type queuedItem struct {
	subject string
	eventID string
	payload []byte
}

type sink interface {
	publish(context.Context, queuedItem) error
	close()
}

type natsSink struct {
	conn           *nats.Conn
	js             jetStream
	publishTimeout time.Duration
}

func (s *natsSink) publish(ctx context.Context, item queuedItem) error {
	msg := nats.NewMsg(item.subject)
	msg.Data = item.payload
	msg.Header = nats.Header{}
	msg.Header.Set("Nats-Msg-Id", item.eventID)

	publishCtx, cancel := context.WithTimeout(ctx, s.publishTimeout)
	defer cancel()
	_, err := s.js.PublishMsg(msg, nats.Context(publishCtx))
	return safeError("publish", err)
}

func (s *natsSink) close() {
	if s != nil && s.conn != nil {
		s.conn.Close()
	}
}

type safeFailure struct {
	stage  string
	reason string
	cause  error
}

func (e *safeFailure) Error() string { return e.stage + ": " + e.reason }
func (e *safeFailure) Unwrap() error { return e.cause }

func safeError(stage string, err error) error {
	if err == nil {
		return nil
	}
	reason := "operation failed"
	switch {
	case errors.Is(err, nats.ErrAuthorization):
		reason = "NATS authorization violation"
	case errors.Is(err, nats.ErrPermissionViolation):
		reason = "NATS permissions violation"
	case errors.Is(err, nats.ErrNoServers):
		reason = "no available NATS servers (check network and authentication)"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, nats.ErrTimeout):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, nats.ErrNoResponders):
		reason = "no JetStream responders"
	case errors.Is(err, nats.ErrJetStreamNotEnabled), errors.Is(err, nats.ErrJetStreamNotEnabledForAccount):
		reason = "JetStream not enabled"
	case errors.Is(err, errStreamPolicy):
		reason = "stream storage or retention policy mismatch"
	case errors.Is(err, errStreamSubject):
		reason = "stream subject mismatch"
	case errors.Is(err, errStreamCapacity):
		reason = "stream capacity or replica count mismatch"
	case errors.Is(err, contract.ErrInvalidMessage):
		reason = "invalid analytics message"
	case errors.Is(err, ErrRecordTooLarge):
		reason = "analytics message too large"
	default:
		var apiErr *nats.APIError
		if errors.As(err, &apiErr) {
			reason = fmt.Sprintf("JetStream API error (code=%d, error_code=%d)", apiErr.Code, apiErr.ErrorCode)
		}
	}
	return &safeFailure{stage: stage, reason: reason, cause: err}
}

func connectSink(ctx context.Context, cfg settings.Analytics) (*natsSink, error) {
	connectTimeout, _ := time.ParseDuration(cfg.ConnectTimeout)
	publishTimeout, _ := time.ParseDuration(cfg.PublishTimeout)
	conn, err := nats.Connect(cfg.URL,
		nats.Name("middle-platform-sdk-service-ops-analytics"),
		nats.Timeout(connectTimeout),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return nil, safeError("connect", err)
	}
	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, safeError("jetstream", err)
	}
	if err := ensureStream(ctx, js, cfg); err != nil {
		conn.Close()
		return nil, safeError("stream", err)
	}
	return &natsSink{conn: conn, js: js, publishTimeout: publishTimeout}, nil
}

func ensureStream(ctx context.Context, js jetStream, cfg settings.Analytics) error {
	filter := contract.StreamFilterSubject(cfg.SubjectPrefix)
	info, err := js.StreamInfo(cfg.Stream, nats.Context(ctx))
	if err == nil {
		return validateStream(info, cfg, filter)
	}
	if !errors.Is(err, nats.ErrStreamNotFound) {
		return err
	}
	maxAge, _ := time.ParseDuration(cfg.MaxAge)
	_, addErr := js.AddStream(&nats.StreamConfig{
		Name:        cfg.Stream,
		Description: "Middle Platform SDK ops analytics events",
		Subjects:    []string{filter},
		Retention:   nats.WorkQueuePolicy,
		MaxMsgs:     cfg.MaxMessages,
		MaxBytes:    cfg.MaxBytes,
		MaxAge:      maxAge,
		MaxMsgSize:  contract.MaxMessageBytes,
		Storage:     nats.FileStorage,
		Replicas:    cfg.Replicas,
		Discard:     nats.DiscardNew,
		Duplicates:  2 * time.Minute,
		DenyDelete:  true,
		DenyPurge:   true,
	}, nats.Context(ctx))
	if addErr == nil {
		return nil
	}
	info, readErr := js.StreamInfo(cfg.Stream, nats.Context(ctx))
	if readErr == nil {
		return validateStream(info, cfg, filter)
	}
	return addErr
}

func validateStream(info *nats.StreamInfo, cfg settings.Analytics, filter string) error {
	if info == nil || info.Config.Storage != nats.FileStorage ||
		info.Config.Retention != nats.WorkQueuePolicy || info.Config.Discard != nats.DiscardNew || info.Config.MaxAge != 0 {
		return errStreamPolicy
	}
	matched := false
	for _, s := range info.Config.Subjects {
		if s == filter {
			matched = true
			break
		}
	}
	if !matched {
		return errStreamSubject
	}
	if info.Config.MaxBytes != cfg.MaxBytes || info.Config.MaxMsgs != cfg.MaxMessages || info.Config.Replicas != cfg.Replicas {
		return errStreamCapacity
	}
	return nil
}

// AsyncPublisher 通过持久化或内存队列向 SDK_OPS_ANALYTICS 异步投递结构化分析事件。
type AsyncPublisher struct {
	wal           *journal
	mu            sync.RWMutex
	closed        bool
	roleSubject   string
	serverSubject string
	chatSubject   string
	queue         chan queuedItem
	cancel        context.CancelFunc
	done          chan struct{}
	accepted      atomic.Uint64
	published     atomic.Uint64
	failed        atomic.Uint64
	rejected      atomic.Uint64
}

// NewAsync 在启动期同步验证 NATS 连接与 Stream 配置，运行期仅由后台协程异步发布。
func NewAsync(ctx context.Context, cfg settings.Analytics) (*AsyncPublisher, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	connectTimeout, _ := time.ParseDuration(cfg.ConnectTimeout)
	publishTimeout, _ := time.ParseDuration(cfg.PublishTimeout)
	startupConnect := func(c context.Context) (sink, error) {
		return connectSink(c, cfg)
	}
	reconnect := func(c context.Context) (sink, error) {
		initCtx, cancel := context.WithTimeout(c, connectTimeout+publishTimeout)
		defer cancel()
		return connectSink(initCtx, cfg)
	}
	if cfg.WAL.Enabled {
		initial, err := startupConnect(ctx)
		if err != nil { return nil, err }
		pub, err := startJournal(cfg, initial, reconnect)
		if err != nil { initial.close() }
		return pub, err
	}
	return startAsync(ctx, cfg.SubjectPrefix, queueCapacity, workerCount, time.Second, startupConnect, reconnect)
}

func startAsync(ctx context.Context, prefix string, capacity, workers int, delay time.Duration, startupConnect, reconnect func(context.Context) (sink, error)) (*AsyncPublisher, error) {
	if err := ctx.Err(); err != nil {
		return nil, safeError("connect", err)
	}
	initial, err := startupConnect(ctx)
	if err != nil {
		if initial != nil {
			initial.close()
		}
		return nil, err
	}
	if initial == nil {
		return nil, safeError("connect", ErrQueueClosed)
	}
	return newAsyncWithInitial(prefix, capacity, workers, delay, reconnect, initial), nil
}

func newAsyncWithInitial(prefix string, capacity, workers int, delay time.Duration, reconnect func(context.Context) (sink, error), initial sink) *AsyncPublisher {
	ctx, cancel := context.WithCancel(context.Background())
	a := &AsyncPublisher{
		roleSubject:   contract.RoleSubject(prefix),
		serverSubject: contract.ServerSubject(prefix),
		chatSubject:   contract.ChatSubject(prefix),
		queue:         make(chan queuedItem, capacity),
		cancel:        cancel,
		done:          make(chan struct{}),
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		var s sink
		if i == 0 {
			s = initial
		}
		go func(s sink) {
			defer wg.Done()
			a.run(ctx, delay, reconnect, s)
		}(s)
	}
	go func() {
		wg.Wait()
		close(a.done)
	}()
	return a
}

// PublishRole 校验并异步入队一条角色分析事件，WAL 模式等待本地批量刷盘。
func (a *AsyncPublisher) PublishRole(_ context.Context, msg contract.RoleMessage) error {
	if len(msg.Ext) > maxRawExtSize {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	if msg.EventID == "" {
		id, err := contract.NewEventID()
		if err != nil {
			a.rejected.Add(1)
			return safeError("record", err)
		}
		msg.EventID = id
	}
	if err := msg.Validate(); err != nil {
		a.rejected.Add(1)
		return safeError("record", err)
	}
	payload, err := json.Marshal(msg)
	if err != nil || len(payload) > contract.MaxMessageBytes {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	return a.enqueue(queuedItem{subject: a.roleSubject, eventID: msg.EventID, payload: payload})
}

// PublishServer 校验并异步入队一条区服分析事件（渠道扇出前单份调用）。
func (a *AsyncPublisher) PublishServer(_ context.Context, msg contract.ServerMessage) error {
	if len(msg.Ext) > maxRawExtSize {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	if msg.EventID == "" {
		id, err := contract.NewEventID()
		if err != nil {
			a.rejected.Add(1)
			return safeError("record", err)
		}
		msg.EventID = id
	}
	if err := msg.Validate(); err != nil {
		a.rejected.Add(1)
		return safeError("record", err)
	}
	payload, err := json.Marshal(msg)
	if err != nil || len(payload) > contract.MaxMessageBytes {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	return a.enqueue(queuedItem{subject: a.serverSubject, eventID: msg.EventID, payload: payload})
}

// PublishChat 校验并异步入队一条聊天事件（role_chat）。
func (a *AsyncPublisher) PublishChat(_ context.Context, msg contract.ChatMessage) error {
	if len(msg.Ext) > maxRawExtSize {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	if msg.EventID == "" {
		id, err := contract.NewEventID()
		if err != nil {
			a.rejected.Add(1)
			return safeError("record", err)
		}
		msg.EventID = id
	}
	if err := msg.Validate(); err != nil {
		a.rejected.Add(1)
		return safeError("record", err)
	}
	payload, err := json.Marshal(msg)
	if err != nil || len(payload) > contract.MaxMessageBytes {
		a.rejected.Add(1)
		return ErrRecordTooLarge
	}
	return a.enqueue(queuedItem{subject: a.chatSubject, eventID: msg.EventID, payload: payload})
}

func (a *AsyncPublisher) enqueue(item queuedItem) error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed {
		a.rejected.Add(1)
		return ErrQueueClosed
	}
	if a.wal != nil {
		err := a.wal.submit(item)
		if err == nil { a.accepted.Add(1) } else { a.rejected.Add(1) }
		return err
	}
	select {
	case a.queue <- item:
		a.accepted.Add(1)
		return nil
	default:
		a.rejected.Add(1)
		return ErrQueueFull
	}
}

func (a *AsyncPublisher) run(ctx context.Context, delay time.Duration, reconnect func(context.Context) (sink, error), s sink) {
	defer func() {
		if s != nil {
			s.close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-a.queue:
			if !ok {
				return
			}
			if err := a.publishWithRetry(ctx, item, delay, reconnect, &s); err == nil {
				a.published.Add(1)
			} else {
				n := a.failed.Add(1)
				if n == 1 || n&(n-1) == 0 {
					slog.Warn("运营分析事件后台发布失败", "failed_total", n, "queue_depth", len(a.queue), "error", err.Error())
				}
			}
		}
	}
}

func (a *AsyncPublisher) publishWithRetry(ctx context.Context, item queuedItem, delay time.Duration, reconnect func(context.Context) (sink, error), s *sink) error {
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return safeError("publish", err)
		}
		var err error
		if *s == nil {
			*s, err = reconnect(ctx)
		}
		if err == nil && *s == nil {
			err = ErrQueueClosed
		}
		if err == nil {
			err = (*s).publish(ctx, item)
			if err == nil {
				return nil
			}
		}
		lastErr = err
		if *s != nil {
			(*s).close()
			*s = nil
		}
		if attempt+1 < maxAttempts {
			timer := time.NewTimer(delay * time.Duration(1<<attempt))
			select {
			case <-ctx.Done():
				timer.Stop()
				return safeError("publish", ctx.Err())
			case <-timer.C:
			}
		}
	}
	return lastErr
}

// Shutdown 停止接收入队并在超时窗口内排空队列。
func (a *AsyncPublisher) Shutdown(ctx context.Context) {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		if a.wal != nil { close(a.wal.input) } else { close(a.queue) }
	}
	a.mu.Unlock()
	select {
	case <-a.done:
	case <-ctx.Done():
	}
	a.cancel()
	if a.wal != nil {
		slog.Info("运营分析 WAL 停止", "pending",a.wal.pending.Load(),"recovered",a.wal.recovered.Load(),"rejected",a.rejected.Load())
		return
	}
	accepted, published, failed := a.accepted.Load(), a.published.Load(), a.failed.Load()
	var unconfirmed uint64
	if accepted > published+failed {
		unconfirmed = accepted - published - failed
	}
	slog.Info("运营分析队列关闭", "accepted", accepted, "published", published, "failed", failed, "rejected", a.rejected.Load(), "unconfirmed", unconfirmed)
}
