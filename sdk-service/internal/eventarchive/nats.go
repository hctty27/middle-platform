package eventarchive

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"

	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/sdk-service/internal/settings"
)

const maxArchiveMessageBytes = 256 * 1024

var (
	ErrInvalidRecord = errors.New("事件归档记录不合法")
	ErrRecordTooLarge = errors.New("事件归档记录超过 256 KiB")
	errStreamPolicy = errors.New("stream storage or retention policy mismatch")
	errStreamSubject = errors.New("stream subject mismatch")
	errStreamCapacity = errors.New("stream capacity or replica count mismatch")
)

type jetStream interface {
	PublishMsg(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error)
	StreamInfo(string, ...nats.JSOpt) (*nats.StreamInfo, error)
	AddStream(*nats.StreamConfig, ...nats.JSOpt) (*nats.StreamInfo, error)
}

type Publisher struct {
	conn           *nats.Conn
	js             jetStream
	subject        string
	publishTimeout time.Duration
}

// archiveFailure never prints the raw broker error: it may contain credentials,
// a full URL or server-controlled text. Unwrap preserves error matching.
type archiveFailure struct {
	stage string
	reason string
	cause error
}
func (e *archiveFailure) Error() string { return e.stage + ": " + e.reason }
func (e *archiveFailure) Unwrap() error { return e.cause }

func safeArchiveError(stage string, err error) error {
	if err == nil { return nil }
	reason := "operation failed"
	switch {
	case errors.Is(err, nats.ErrAuthorization): reason = "NATS authorization violation"
	case errors.Is(err, nats.ErrPermissionViolation): reason = "NATS permissions violation"
	case errors.Is(err, nats.ErrNoServers): reason = "no available NATS servers (check network and authentication)"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, nats.ErrTimeout): reason = "timeout"
	case errors.Is(err, context.Canceled): reason = "canceled"
	case errors.Is(err, nats.ErrNoResponders): reason = "no JetStream responders"
	case errors.Is(err, nats.ErrJetStreamNotEnabled), errors.Is(err, nats.ErrJetStreamNotEnabledForAccount): reason = "JetStream not enabled"
	case errors.Is(err, errStreamPolicy): reason = "stream storage or retention policy mismatch"
	case errors.Is(err, errStreamSubject): reason = "stream subject mismatch"
	case errors.Is(err, errStreamCapacity): reason = "stream capacity or replica count mismatch"
	case errors.Is(err, ErrRecordTooLarge): reason = "archive record too large"
	case errors.Is(err, ErrInvalidRecord): reason = "invalid archive record"
	default:
		var apiErr *nats.APIError
		if errors.As(err, &apiErr) { reason = fmt.Sprintf("JetStream API error (code=%d, error_code=%d)", apiErr.Code, apiErr.ErrorCode) }
	}
	return &archiveFailure{stage:stage, reason:reason, cause:err}
}

func safeFailureDescription(err error) string {
	var failure *archiveFailure
	if errors.As(err, &failure) { return failure.Error() }
	return safeArchiveError("archive", err).Error()
}

func New(ctx context.Context, cfg settings.EventArchive) (*Publisher, error) {
	return newPublisher(ctx,cfg,"middle-platform-sdk-service-event-archive")
}

func newPublisher(ctx context.Context,cfg settings.EventArchive,name string, extra ...nats.Option) (*Publisher,error) {
	if !cfg.Enabled {
		return nil, nil
	}
	connectTimeout, _ := time.ParseDuration(cfg.ConnectTimeout)
	publishTimeout, _ := time.ParseDuration(cfg.PublishTimeout)
	opts := []nats.Option{
		nats.Name(name),
		nats.Timeout(connectTimeout),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	}
	conn, err := nats.Connect(cfg.URL,append(opts,extra...)...)
	if err != nil {
		return nil, safeArchiveError("connect", err)
	}
	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, safeArchiveError("jetstream", err)
	}
	publisher := &Publisher{conn: conn, js: js, subject: cfg.Subject, publishTimeout: publishTimeout}
	if err := publisher.ensureStream(ctx, cfg); err != nil {
		conn.Close()
		return nil, safeArchiveError("stream", err)
	}
	return publisher, nil
}

func (p *Publisher) ensureStream(ctx context.Context, cfg settings.EventArchive) error {
	info, err := p.js.StreamInfo(cfg.Stream, nats.Context(ctx))
	if err == nil {
		return validateStream(info, cfg)
	}
	if !errors.Is(err, nats.ErrStreamNotFound) {
		return fmt.Errorf("读取 JetStream 归档 Stream 失败: %w", err)
	}
	maxAge, _ := time.ParseDuration(cfg.MaxAge)
	stream := &nats.StreamConfig{
		Name: cfg.Stream,
		Description: "Middle Platform SDK event archive",
		Subjects: []string{cfg.Subject},
		Retention: nats.WorkQueuePolicy,
		MaxMsgs: cfg.MaxMessages,
		MaxBytes: cfg.MaxBytes,
		MaxAge: maxAge,
		MaxMsgSize: maxArchiveMessageBytes,
		Storage: nats.FileStorage,
		Replicas: cfg.Replicas,
		Discard: nats.DiscardNew,
		Duplicates: 2 * time.Minute,
		DenyDelete: true,
		DenyPurge: true,
	}
	_, addErr := p.js.AddStream(stream, nats.Context(ctx))
	if addErr == nil {
		return nil
	}
	info, readErr := p.js.StreamInfo(cfg.Stream, nats.Context(ctx))
	if readErr == nil {
		return validateStream(info, cfg)
	}
	return fmt.Errorf("创建 JetStream 归档 Stream 失败: %w (再次读取 Stream 失败: %v)", addErr, readErr)
}

func validateStream(info *nats.StreamInfo, cfg settings.EventArchive) error {
	if info == nil || info.Config.Storage != nats.FileStorage ||
		info.Config.Retention != nats.WorkQueuePolicy || info.Config.Discard != nats.DiscardNew || info.Config.MaxAge != 0 {
		return errStreamPolicy
	}
	matched := false
	for _, subject := range info.Config.Subjects {
		if subject == cfg.Subject {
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

func (p *Publisher) Archive(ctx context.Context, record service.EventArchiveRecord) error {
	if p == nil || p.js == nil || p.subject == "" {
		return errors.New("NATS 事件归档未初始化")
	}
	if record.ChannelAppID <= 0 || record.EventType == "" || len(record.EventType)>128 ||
		(record.Env != "test" && record.Env != "prod") ||
		len(record.Data) == 0 || !json.Valid(record.Data) {
		return ErrInvalidRecord
	}
	if record.ID == "" {
		id, err := newRecordID()
		if err != nil {
			return fmt.Errorf("生成事件归档 ID 失败: %w", err)
		}
		record.ID = id
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("编码事件归档记录失败: %w", err)
	}
	if len(payload) > maxArchiveMessageBytes {
		return ErrRecordTooLarge
	}
	msg := nats.NewMsg(p.subject)
	msg.Data = payload
	msg.Header = nats.Header{}
	msg.Header.Set("Nats-Msg-Id", record.ID)

	if ctx == nil {
		ctx = context.Background()
	}
	publishCtx, cancel := context.WithTimeout(ctx, p.publishTimeout)
	defer cancel()
	if _, err := p.js.PublishMsg(msg, nats.Context(publishCtx)); err != nil {
		return safeArchiveError("publish", err)
	}
	return nil
}

func newRecordID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func (p *Publisher) Close() {
	if p != nil && p.conn != nil {
		p.conn.Close()
	}
}
