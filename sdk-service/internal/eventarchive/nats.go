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
		return nil, fmt.Errorf("连接 NATS 失败: %w", err)
	}
	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("初始化 JetStream 客户端失败: %w", err)
	}
	publisher := &Publisher{conn: conn, js: js, subject: cfg.Subject, publishTimeout: publishTimeout}
	if err := publisher.ensureStream(ctx, cfg); err != nil {
		conn.Close()
		return nil, err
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
		return errors.New("现有 JetStream 归档 Stream 必须使用 file storage、workqueue retention、discard new 且不自动过期")
	}
	matched := false
	for _, subject := range info.Config.Subjects {
		if subject == cfg.Subject {
			matched = true
			break
		}
	}
	if !matched {
		return fmt.Errorf("现有 JetStream Stream %s 未绑定 subject %s", cfg.Stream, cfg.Subject)
	}
	if info.Config.MaxBytes != cfg.MaxBytes || info.Config.MaxMsgs != cfg.MaxMessages || info.Config.Replicas != cfg.Replicas {
		return errors.New("现有 JetStream 归档 Stream 的容量或副本数与配置不一致")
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
		return fmt.Errorf("JetStream 归档发布失败: %w", err)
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
