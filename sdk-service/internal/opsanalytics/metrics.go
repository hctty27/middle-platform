package opsanalytics

import "time"

// Metrics contains only bounded process-level values. Never export message bodies or IDs.
func (a *AsyncPublisher) Metrics() map[string]float64 {
	m := map[string]float64{
		"events_accepted_total":float64(a.accepted.Load()),
		"events_acked_total":float64(a.published.Load()),
		"events_rejected_total":float64(a.rejected.Load()),
		"events_failed_total":float64(a.failed.Load()),
		"wal_enabled":0,
	}
	if j := a.wal; j != nil {
		m["wal_enabled"] = 1
		m["wal_bytes"] = float64(j.used.Load())
		m["wal_capacity_bytes"] = float64(j.cfg.MaxBytes)
		m["wal_pending"] = float64(j.pending.Load())
		m["wal_recovered_total"] = float64(j.recovered.Load())
		m["wal_errors_total"] = float64(j.errors.Load())
		m["wal_retries_total"] = float64(j.retries.Load())
		m["wal_last_ack_timestamp_seconds"] = float64(j.lastAck.Load())
		m["wal_oldest_seconds"] = 0
		if at := j.oldest.Load(); at > 0 && m["wal_pending"] > 0 {
			m["wal_oldest_seconds"] = max(0,time.Since(time.UnixMilli(at)).Seconds())
		}
	} else {
		m["memory_queue_depth"] = float64(len(a.queue))
	}
	return m
}
