// Package ingest 实现 NATS 运营分析事件消费入库与 MySQL game_order 增量同步。
package ingest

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

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/settings"
	"hitall.com/middle-platform/shared/opsanalytics"
)

type AnalyticsWriter interface {
	InsertRoleEvents(context.Context, []ch.RoleEventRow) error
	InsertServerOnline(context.Context, []ch.ServerOnlineRow) error
	InsertServerOpen(context.Context, []ch.ServerOpenRow) error
	InsertChatMessages(context.Context, []ch.ChatMessageRow) error
}

type NATSStats struct {
	Enabled             bool      `json:"enabled"`
	Healthy             bool      `json:"healthy"`
	Received            uint64    `json:"received"`
	RoleWritten         uint64    `json:"role_written"`
	ServerOnlineWritten uint64    `json:"server_online_written"`
	ServerOpenWritten   uint64    `json:"server_open_written"`
	ChatWritten         uint64    `json:"chat_written"`
	DLQCount            uint64    `json:"dlq_count"`
	WriteErrors         uint64    `json:"write_errors"`
	LastMessageAt       time.Time `json:"last_message_at,omitempty"`
}

// NATSConsumer 从 SDK_OPS_ANALYTICS 拉取消息，批量同步写入 ClickHouse 后显式 ACK。
type NATSConsumer struct {
	cfg           settings.NATS
	writer        AnalyticsWriter
	roleSubject   string
	serverSubject string
	chatSubject   string
	conn          *nats.Conn
	js            nats.JetStreamContext
	sub           *nats.Subscription

	healthy             atomic.Bool
	received            atomic.Uint64
	roleWritten         atomic.Uint64
	serverOnlineWritten atomic.Uint64
	serverOpenWritten   atomic.Uint64
	chatWritten         atomic.Uint64
	dlqCount            atomic.Uint64
	writeErrors         atomic.Uint64
	lastMessageUnixMS   atomic.Int64
}

func NewNATSConsumer(cfg settings.NATS, writer AnalyticsWriter) *NATSConsumer {
	return &NATSConsumer{
		cfg:           cfg,
		writer:        writer,
		roleSubject:   opsanalytics.RoleSubject(cfg.SubjectPrefix),
		serverSubject: opsanalytics.ServerSubject(cfg.SubjectPrefix),
		chatSubject:   opsanalytics.ChatSubject(cfg.SubjectPrefix),
	}
}

func (c *NATSConsumer) Stats() NATSStats {
	st := NATSStats{
		Enabled:             c.cfg.Enabled,
		Healthy:             c.healthy.Load() && (!c.cfg.Enabled || (c.conn != nil && c.conn.IsConnected())),
		Received:            c.received.Load(),
		RoleWritten:         c.roleWritten.Load(),
		ServerOnlineWritten: c.serverOnlineWritten.Load(),
		ServerOpenWritten:   c.serverOpenWritten.Load(),
		ChatWritten:         c.chatWritten.Load(),
		DLQCount:            c.dlqCount.Load(),
		WriteErrors:         c.writeErrors.Load(),
	}
	if ms := c.lastMessageUnixMS.Load(); ms > 0 {
		st.LastMessageAt = time.UnixMilli(ms).UTC()
	}
	return st
}

// Init 连接 NATS 并确保主 Stream、DLQ Stream 与 Durable Pull Consumer 已就绪。
func (c *NATSConsumer) Init(ctx context.Context) error {
	if !c.cfg.Enabled {
		c.healthy.Store(true)
		return nil
	}
	connectTimeout, _ := time.ParseDuration(c.cfg.ConnectTimeout)
	ackWait, _ := time.ParseDuration(c.cfg.AckWait)
	conn, err := nats.Connect(c.cfg.URL,
		nats.Name("middle-platform-analytics-consumer"),
		nats.Timeout(connectTimeout),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return errors.New("连接 NATS 失败，请检查 ANALYTICS_NATS_URL 与凭据")
	}
	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return errors.New("初始化 JetStream 失败")
	}
	filter := opsanalytics.StreamFilterSubject(c.cfg.SubjectPrefix)
	if err := ensureStream(ctx, js, &nats.StreamConfig{
		Name:        c.cfg.Stream,
		Description: "Middle Platform SDK ops analytics events",
		Subjects:    []string{filter},
		Retention:   nats.WorkQueuePolicy,
		MaxMsgs:     10_000_000,
		MaxBytes:    5 * 1024 * 1024 * 1024,
		MaxAge:      0,
		MaxMsgSize:  opsanalytics.MaxMessageBytes,
		Storage:     nats.FileStorage,
		Replicas:    c.cfg.Replicas,
		Discard:     nats.DiscardNew,
		Duplicates:  2 * time.Minute,
		DenyDelete:  true,
		DenyPurge:   true,
	}); err != nil {
		conn.Close()
		return fmt.Errorf("检查主 Stream %s 失败: %w", c.cfg.Stream, err)
	}
	if err := ensureStream(ctx, js, &nats.StreamConfig{
		Name:        c.cfg.DLQStream,
		Description: "Middle Platform SDK ops analytics DLQ",
		Subjects:    []string{opsanalytics.DLQSubjectFor(c.cfg.SubjectPrefix)},
		Retention:   nats.LimitsPolicy,
		MaxMsgs:     1_000_000,
		MaxBytes:    1 * 1024 * 1024 * 1024,
		MaxAge:      0,
		MaxMsgSize:  opsanalytics.MaxMessageBytes,
		Storage:     nats.FileStorage,
		Replicas:    c.cfg.Replicas,
		Discard:     nats.DiscardNew,
		DenyDelete:  true,
		DenyPurge:   true,
	}); err != nil {
		conn.Close()
		return fmt.Errorf("检查死信 Stream %s 失败: %w", c.cfg.DLQStream, err)
	}
	// The application moves poison records to DLQ after cfg.MaxDeliver.
	// Leave delivery unlimited at the broker so a failed DLQ publish on the
	// last attempt cannot strand an unacknowledged work-queue message.
	info, err := js.ConsumerInfo(c.cfg.Stream, c.cfg.Durable, nats.Context(ctx))
	if errors.Is(err, nats.ErrConsumerNotFound) {
		info, err = js.AddConsumer(c.cfg.Stream, &nats.ConsumerConfig{
			Durable:       c.cfg.Durable,
			AckPolicy:     nats.AckExplicitPolicy,
			AckWait:       ackWait,
			MaxDeliver:    -1,
			MaxAckPending: 20_000,
			FilterSubject: filter,
			ReplayPolicy:  nats.ReplayInstantPolicy,
		}, nats.Context(ctx))
	}
	if err != nil || info == nil {
		conn.Close()
		return fmt.Errorf("检查运营分析消费者 %s 失败: %w", c.cfg.Durable, err)
	}
	current := info.Config
	if current.FilterSubject != filter || current.AckPolicy != nats.AckExplicitPolicy || current.DeliverSubject != "" {
		conn.Close()
		return errors.New("运营分析消费者的订阅范围或确认模式不匹配")
	}
	if current.MaxDeliver != -1 {
		current.MaxDeliver = -1
		if _, err := js.UpdateConsumer(c.cfg.Stream, &current, nats.Context(ctx)); err != nil {
			conn.Close()
			return fmt.Errorf("更新消费者重投上限失败，请核对 JetStream 管理权限: %w", err)
		}
	}
	sub, err := js.PullSubscribe(filter, c.cfg.Durable, nats.Bind(c.cfg.Stream, c.cfg.Durable))
	if err != nil {
		conn.Close()
		return fmt.Errorf("订阅 Pull Consumer %s 失败: %w", c.cfg.Durable, err)
	}
	c.conn = conn
	c.js = js
	c.sub = sub
	c.healthy.Store(true)
	slog.Info("运营分析 NATS 消费者初始化成功", "stream", c.cfg.Stream, "dlq", c.cfg.DLQStream, "durable", c.cfg.Durable)
	return nil
}

func ensureStream(ctx context.Context, js nats.JetStreamContext, want *nats.StreamConfig) error {
	info, err := js.StreamInfo(want.Name, nats.Context(ctx))
	if err == nil {
		if info.Config.Replicas != want.Replicas {
			return fmt.Errorf("副本数不匹配: got %d want %d", info.Config.Replicas, want.Replicas)
		}
		return nil
	}
	if !errors.Is(err, nats.ErrStreamNotFound) {
		return err
	}
	_, addErr := js.AddStream(want, nats.Context(ctx))
	if addErr == nil {
		return nil
	}
	if info, readErr := js.StreamInfo(want.Name, nats.Context(ctx)); readErr == nil {
		if info.Config.Replicas != want.Replicas {
			return fmt.Errorf("副本数不匹配: got %d want %d", info.Config.Replicas, want.Replicas)
		}
		return nil
	}
	return addErr
}

// Run 持续批量拉取并写入 ClickHouse，直到 ctx 取消。
func (c *NATSConsumer) Run(ctx context.Context) {
	if !c.cfg.Enabled || c.sub == nil {
		return
	}
	defer func() {
		c.healthy.Store(false)
		if c.conn != nil {
			c.conn.Close()
		}
	}()
	flushInterval, _ := time.ParseDuration(c.cfg.FlushInterval)
	type pending struct {
		msg         *nats.Msg
		kind        string
		roleRow     ch.RoleEventRow
		onlineRow   ch.ServerOnlineRow
		openRow     ch.ServerOpenRow
		chatRow     ch.ChatMessageRow
		numDelivery uint64
	}
	var buf []pending
	flush := func() {
		if len(buf) == 0 {
			return
		}
		var roles []ch.RoleEventRow
		var roleMsgs []*nats.Msg
		var onlines []ch.ServerOnlineRow
		var onlineMsgs []*nats.Msg
		var opens []ch.ServerOpenRow
		var openMsgs []*nats.Msg
		var chats []ch.ChatMessageRow
		var chatMsgs []*nats.Msg
		for _, p := range buf {
			switch p.kind {
			case "role":
				roles = append(roles, p.roleRow)
				roleMsgs = append(roleMsgs, p.msg)
			case "server_online":
				onlines = append(onlines, p.onlineRow)
				onlineMsgs = append(onlineMsgs, p.msg)
			case "server_open":
				opens = append(opens, p.openRow)
				openMsgs = append(openMsgs, p.msg)
			case "chat":
				chats = append(chats, p.chatRow)
				chatMsgs = append(chatMsgs, p.msg)
			}
		}
		buf = buf[:0]
		var flushWG sync.WaitGroup
		dispatch := func(kind string, count int, writeFn func(context.Context) error, msgs []*nats.Msg, counter *atomic.Uint64) {
			if count == 0 {
				return
			}
			flushWG.Add(1)
			go func() {
				defer flushWG.Done()
				c.flushGroup(ctx, kind, count, writeFn, msgs, counter)
			}()
		}
		dispatch("role", len(roles), func(wCtx context.Context) error {
			return c.writer.InsertRoleEvents(wCtx, roles)
		}, roleMsgs, &c.roleWritten)
		dispatch("server_online", len(onlines), func(wCtx context.Context) error {
			return c.writer.InsertServerOnline(wCtx, onlines)
		}, onlineMsgs, &c.serverOnlineWritten)
		dispatch("server_open", len(opens), func(wCtx context.Context) error {
			return c.writer.InsertServerOpen(wCtx, opens)
		}, openMsgs, &c.serverOpenWritten)
		dispatch("chat", len(chats), func(wCtx context.Context) error {
			return c.writer.InsertChatMessages(wCtx, chats)
		}, chatMsgs, &c.chatWritten)
		flushWG.Wait()
		if c.conn != nil {
			_ = c.conn.FlushTimeout(2 * time.Second)
		}
	}

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			flush()
			return
		}
		msgs, err := c.sub.Fetch(c.cfg.BatchSize, nats.MaxWait(flushInterval))
		if err != nil {
			if errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
				flush()
				continue
			}
			if ctx.Err() != nil {
				flush()
				return
			}
			slog.Warn("拉取运营分析 NATS 消息失败", "error", err.Error())
			select {
			case <-ctx.Done():
				flush()
				return
			case <-time.After(time.Second):
			}
			continue
		}
		now := time.Now()
		for _, m := range msgs {
			c.received.Add(1)
			c.lastMessageUnixMS.Store(now.UnixMilli())
			meta, _ := m.Metadata()
			var delivered uint64
			if meta != nil {
				delivered = meta.NumDelivered
			}
			item, parseErr := c.parseRaw(m, now)
			if parseErr != nil {
				c.sendToDLQAndAck(ctx, m, "invalid_payload", parseErr.Error())
				continue
			}
			if delivered >= uint64(c.cfg.MaxDeliver) {
				c.sendToDLQAndAck(ctx, m, "max_deliver_exceeded", "超过最大重试次数")
				continue
			}
			buf = append(buf, pending{
				msg:         m,
				kind:        item.kind,
				roleRow:     item.roleRow,
				onlineRow:   item.onlineRow,
				openRow:     item.openRow,
				chatRow:     item.chatRow,
				numDelivery: delivered,
			})
			if len(buf) >= c.cfg.BatchSize {
				flush()
			}
		}
		select {
		case <-ticker.C:
			flush()
		default:
		}
	}
}

type parsedItem struct {
	kind      string
	roleRow   ch.RoleEventRow
	onlineRow ch.ServerOnlineRow
	openRow   ch.ServerOpenRow
	chatRow   ch.ChatMessageRow
}

func (c *NATSConsumer) parseRaw(m *nats.Msg, ingestedAt time.Time) (parsedItem, error) {
	switch m.Subject {
	case c.roleSubject:
		var raw opsanalytics.RoleMessage
		if err := json.Unmarshal(m.Data, &raw); err != nil {
			return parsedItem{}, err
		}
		row, err := ch.ParseRoleMessage(raw, ingestedAt)
		if err != nil {
			return parsedItem{}, err
		}
		return parsedItem{kind: "role", roleRow: row}, nil
	case c.serverSubject:
		var raw opsanalytics.ServerMessage
		if err := json.Unmarshal(m.Data, &raw); err != nil {
			return parsedItem{}, err
		}
		switch raw.EventType {
		case "server_online":
			row, err := ch.ParseServerOnlineMessage(raw, ingestedAt)
			if err != nil {
				return parsedItem{}, err
			}
			return parsedItem{kind: "server_online", onlineRow: row}, nil
		case "server_open":
			row, err := ch.ParseServerOpenMessage(raw, ingestedAt)
			if err != nil {
				return parsedItem{}, err
			}
			return parsedItem{kind: "server_open", openRow: row}, nil
		default:
			return parsedItem{}, opsanalytics.ErrInvalidMessage
		}
	case c.chatSubject:
		var raw opsanalytics.ChatMessage
		if err := json.Unmarshal(m.Data, &raw); err != nil {
			return parsedItem{}, err
		}
		row, err := ch.ParseChatMessage(raw, ingestedAt)
		if err != nil {
			return parsedItem{}, err
		}
		return parsedItem{kind: "chat", chatRow: row}, nil
	default:
		return parsedItem{}, fmt.Errorf("unknown subject %s", m.Subject)
	}
}

func (c *NATSConsumer) flushGroup(ctx context.Context, kind string, count int, writeFn func(context.Context) error, msgs []*nats.Msg, counter *atomic.Uint64) {
	if count == 0 {
		return
	}
	wCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	err := writeFn(wCtx)
	cancel()
	if err != nil {
		c.writeErrors.Add(1)
		slog.Warn("批量写入 ClickHouse 失败，延迟重投", "kind", kind, "count", count, "error", err.Error())
		for _, m := range msgs {
			_ = m.NakWithDelay(5 * time.Second)
		}
		return
	}
	counter.Add(uint64(count))
	// 批量异步 ACK + 统一 Flush，避免每条消息串行等待 RTT 卡死消费吞吐；
	// 极端断网重投由 ClickHouse ReplacingMergeTree 按主键幂等去重兜底。
	for _, m := range msgs {
		_ = m.Ack()
	}
}

func (c *NATSConsumer) sendToDLQAndAck(ctx context.Context, m *nats.Msg, reason, detail string) {
	dlqMsg := nats.NewMsg(opsanalytics.DLQSubjectFor(c.cfg.SubjectPrefix))
	dlqMsg.Data = m.Data
	dlqMsg.Header = nats.Header{}
	dlqMsg.Header.Set("Analytics-Original-Subject", m.Subject)
	dlqMsg.Header.Set("Analytics-DLQ-Reason", reason)
	dlqMsg.Header.Set("Analytics-DLQ-Detail", detail)
	if id := m.Header.Get("Nats-Msg-Id"); id != "" {
		dlqMsg.Header.Set("Nats-Msg-Id", id)
	}
	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, err := c.js.PublishMsg(dlqMsg, nats.Context(pCtx))
	cancel()
	if err != nil {
		slog.Warn("写入运营分析死信队列失败，保留原消息重试", "reason", reason, "error", err.Error())
		_ = m.NakWithDelay(5 * time.Second)
		return
	}
	c.dlqCount.Add(1)
	_ = m.AckSync()
}
