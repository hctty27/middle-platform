package eventarchive

import (
	"log/slog"
	"sync/atomic"
	"time"
)

// Counts message delivery attempts, not distinct rows. Duplicate inserts are
// successful persistence; ACK, DLQ and retry counters describe separate stages.
type archiveStats struct {
	received, batches, persisted, acked, failed, invalid atomic.Uint64
	retried, deadLetter, deadLetterFailed, deadLetterAckFailed atomic.Uint64
	batchWriteFailed, fetchFailed, ackFailed, nakFailed atomic.Uint64
}

func (s *archiveStats) flush(logger *slog.Logger, interval time.Duration, final bool) {
	logger.Info("事件归档统计",
		"interval_seconds", interval.Seconds(), "final",final,
		"received",s.received.Swap(0),"batches",s.batches.Swap(0),
		"persisted",s.persisted.Swap(0),"acked",s.acked.Swap(0),
		"failed",s.failed.Swap(0),"invalid",s.invalid.Swap(0),
		"retried",s.retried.Swap(0),"dead_letter",s.deadLetter.Swap(0),
		"dead_letter_failed",s.deadLetterFailed.Swap(0),"dead_letter_ack_failed",s.deadLetterAckFailed.Swap(0),
		"batch_write_failed",s.batchWriteFailed.Swap(0),"fetch_failed",s.fetchFailed.Swap(0),
		"ack_failed",s.ackFailed.Swap(0),"nak_failed",s.nakFailed.Swap(0))
}

// Independent ticker keeps reporting even while a slow DB/ACK batch is running.
func startArchiveStats(s *archiveStats, interval time.Duration) func() {
	logger:=slog.Default()
	ticker:=time.NewTicker(interval)
	stop:=make(chan struct{})
	done:=make(chan struct{})
	go func(){
		defer close(done)
		defer ticker.Stop()
		last:=time.Now()
		for {
			select {
			case <-ticker.C:
				now:=time.Now()
				s.flush(logger,now.Sub(last),false)
				last=now
			case <-stop:
				s.flush(logger,time.Since(last),true)
				return
			}
		}
	}()
	return func(){close(stop);<-done}
}
