package ingest

import (
	"context"
	"testing"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/settings"
)

type fakeOrderWriter struct {
	hasMax bool
	maxAt  time.Time
	rows   []ch.GameOrderRow
}

func (f *fakeOrderWriter) InsertGameOrders(_ context.Context, rows []ch.GameOrderRow) error {
	f.rows = append(f.rows, rows...)
	return nil
}

func (f *fakeOrderWriter) MaxOrderUpdatedAt(context.Context) (time.Time, bool, error) {
	return f.maxAt, f.hasMax, nil
}

func TestInitWatermarkOverlapAndEmpty(t *testing.T) {
	// Empty table -> starts at unix epoch
	w := &fakeOrderWriter{hasMax: false}
	s := NewOrderSyncer(nil, w, nil, settings.OrderSync{Enabled: true, BatchSize: 500})
	if err := s.InitWatermark(context.Background()); err != nil {
		t.Fatalf("InitWatermark empty failed: %v", err)
	}
	st := s.Stats()
	if !st.WatermarkAt.Equal(time.Unix(0, 0).UTC()) || st.WatermarkID != 0 {
		t.Fatalf("unexpected empty watermark: %+v", st)
	}

	// Non-empty table -> rewinds 10 seconds for idempotent overlap
	maxAt := time.Date(2026, 12, 22, 6, 0, 30, 0, time.UTC)
	w.hasMax = true
	w.maxAt = maxAt
	if err := s.InitWatermark(context.Background()); err != nil {
		t.Fatalf("InitWatermark non-empty failed: %v", err)
	}
	st = s.Stats()
	want := maxAt.Add(-10 * time.Second)
	if !st.WatermarkAt.Equal(want) || st.WatermarkID != 0 {
		t.Fatalf("watermark = (%v, %d), want (%v, 0)", st.WatermarkAt, st.WatermarkID, want)
	}
}
