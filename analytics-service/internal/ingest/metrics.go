package ingest

import (
	"context"
	"time"

	"github.com/nats-io/nats.go"
)

// Metrics keeps broker queries off the ingest path. Omit unknown values on timeout.
func (c *NATSConsumer) Metrics() map[string]float64 {
	s := c.Stats()
	m := map[string]float64{
		"ingest_enabled":0, "ingest_received_total":float64(s.Received),
		"ingest_written_total":float64(s.RoleWritten+s.ServerOnlineWritten+s.ServerOpenWritten+s.ChatWritten),
		"ingest_write_errors_total":float64(s.WriteErrors),
		"ingest_dlq_total":float64(s.DLQCount),
		"ingest_ack_errors_total":float64(c.ackErrors.Load()),
		"ingest_dlq_errors_total":float64(c.dlqErrors.Load()),
		"ingest_confirmed_total":float64(c.confirmed.Load()),
	}
	if !s.Enabled { return m }
	m["ingest_enabled"] = 1
	m["nats_connected"] = 0
	m["nats_consumer_info_ok"] = 0
	if c.conn == nil || !c.conn.IsConnected() { return m }
	m["nats_connected"] = 1
	ctx, cancel := context.WithTimeout(context.Background(),time.Second)
	defer cancel()
	info, err := c.js.ConsumerInfo(c.cfg.Stream,c.cfg.Durable,nats.Context(ctx))
	if err == nil {
		m["nats_consumer_info_ok"] = 1
		m["nats_pending"] = float64(info.NumPending)
		m["nats_ack_pending"] = float64(info.NumAckPending)
		m["nats_redelivered"] = float64(info.NumRedelivered)
	}
	if stream, err := c.js.StreamInfo(c.cfg.Stream,nats.Context(ctx)); err == nil {
		m["nats_stream_bytes"] = float64(stream.State.Bytes)
		m["nats_stream_messages"] = float64(stream.State.Msgs)
		m["nats_oldest_seconds"] = 0
		if stream.State.Msgs > 0 { m["nats_oldest_seconds"] = max(0,time.Since(stream.State.FirstTime).Seconds()) }
	}
	if dlq, err := c.js.StreamInfo(c.cfg.DLQStream,nats.Context(ctx)); err == nil {
		m["nats_dlq_messages"] = float64(dlq.State.Msgs)
	}
	return m
}
