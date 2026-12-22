package ingest

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/settings"
)

type OrderWriter interface {
	InsertGameOrders(context.Context, []ch.GameOrderRow) error
	MaxOrderUpdatedAt(context.Context) (time.Time, bool, error)
}

type OrderSyncStats struct {
	Enabled       bool      `json:"enabled"`
	WatermarkAt   time.Time `json:"watermark_at,omitempty"`
	WatermarkID   uint64    `json:"watermark_id"`
	TotalSynced   uint64    `json:"total_synced"`
	SyncErrors    uint64    `json:"sync_errors"`
	LastSyncAt    time.Time `json:"last_sync_at,omitempty"`
	LastReconcile time.Time `json:"last_reconcile_at,omitempty"`
}

// OrderSyncer 定时按 (updated_at, id) 增量同步 MySQL game_order 到 ClickHouse dwd_game_order。
// 无需独立 checkpoint 表，重启时从 ClickHouse max(updated_at) 回退 10 秒断点续传。
type OrderSyncer struct {
	db     *sql.DB
	writer OrderWriter
	meta   *meta.Cache
	cfg    settings.OrderSync

	mu            sync.RWMutex
	watermarkAt   time.Time
	watermarkID   uint64
	lastSyncAt    time.Time
	lastReconcile time.Time
	totalSynced   atomic.Uint64
	syncErrors    atomic.Uint64
}

func NewOrderSyncer(db *sql.DB, writer OrderWriter, metaCache *meta.Cache, cfg settings.OrderSync) *OrderSyncer {
	return &OrderSyncer{
		db:     db,
		writer: writer,
		meta:   metaCache,
		cfg:    cfg,
	}
}

func (s *OrderSyncer) Stats() OrderSyncStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return OrderSyncStats{
		Enabled:       s.cfg.Enabled,
		WatermarkAt:   s.watermarkAt,
		WatermarkID:   s.watermarkID,
		TotalSynced:   s.totalSynced.Load(),
		SyncErrors:    s.syncErrors.Load(),
		LastSyncAt:    s.lastSyncAt,
		LastReconcile: s.lastReconcile,
	}
}

// InitWatermark 从 dwd_game_order 读取当前最大 updated_at 并回退 10 秒作为幂等重叠窗口。
func (s *OrderSyncer) InitWatermark(ctx context.Context) error {
	maxAt, ok, err := s.writer.MaxOrderUpdatedAt(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		s.watermarkAt = maxAt.UTC().Add(-10 * time.Second)
		s.watermarkID = 0
	} else {
		s.watermarkAt = time.Unix(0, 0).UTC()
		s.watermarkID = 0
	}
	slog.Info("订单增量同步水位已初始化", "watermark_at", s.watermarkAt.Format(time.RFC3339), "has_existing", ok)
	return nil
}

// Run 周期执行增量同步及低频窗口对账。
func (s *OrderSyncer) Run(ctx context.Context) {
	if !s.cfg.Enabled {
		return
	}
	interval, _ := time.ParseDuration(s.cfg.Interval)
	reconcileInterval, _ := time.ParseDuration(s.cfg.ReconcileInterval)
	reconcileLookback, _ := time.ParseDuration(s.cfg.ReconcileLookback)

	syncTicker := time.NewTicker(interval)
	reconcileTicker := time.NewTicker(reconcileInterval)
	defer syncTicker.Stop()
	defer reconcileTicker.Stop()

	// 启动后立刻执行一轮同步
	if _, err := s.SyncOnce(ctx); err != nil && ctx.Err() == nil {
		s.syncErrors.Add(1)
		slog.Warn("首次订单增量同步失败", "error", err.Error())
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTicker.C:
			if _, err := s.SyncOnce(ctx); err != nil && ctx.Err() == nil {
				s.syncErrors.Add(1)
				slog.Warn("订单增量同步失败", "error", err.Error())
			}
		case <-reconcileTicker.C:
			since := time.Now().UTC().Add(-reconcileLookback)
			if n, err := s.SyncSince(ctx, since, false); err != nil && ctx.Err() == nil {
				s.syncErrors.Add(1)
				slog.Warn("订单定时回扫对账失败", "error", err.Error())
			} else if ctx.Err() == nil {
				s.mu.Lock()
				s.lastReconcile = time.Now().UTC()
				s.mu.Unlock()
				slog.Info("订单定时回扫对账完成", "since", since.Format(time.RFC3339), "rows", n)
			}
		}
	}
}

// SyncOnce 从当前水位开始拉取全部新增/变更订单并推进水位。
func (s *OrderSyncer) SyncOnce(ctx context.Context) (int, error) {
	s.mu.RLock()
	wmAt, wmID := s.watermarkAt, s.watermarkID
	s.mu.RUnlock()

	total := 0
	for {
		rows, nextAt, nextID, err := s.fetchBatch(ctx, wmAt, wmID, s.cfg.BatchSize)
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			break
		}
		if err := s.writer.InsertGameOrders(ctx, rows); err != nil {
			return total, err
		}
		wmAt, wmID = nextAt, nextID
		total += len(rows)
		s.totalSynced.Add(uint64(len(rows)))
		s.mu.Lock()
		s.watermarkAt = wmAt
		s.watermarkID = wmID
		s.lastSyncAt = time.Now().UTC()
		s.mu.Unlock()
		if len(rows) < s.cfg.BatchSize {
			break
		}
	}
	if total == 0 {
		s.mu.Lock()
		s.lastSyncAt = time.Now().UTC()
		s.mu.Unlock()
	}
	return total, nil
}

// SyncSince 从指定 updated_at 起点回扫订单（用于定时对账）。
func (s *OrderSyncer) SyncSince(ctx context.Context, sinceUTC time.Time, advanceWatermark bool) (int, error) {
	wmAt := sinceUTC.UTC()
	var wmID uint64
	total := 0
	for {
		rows, nextAt, nextID, err := s.fetchBatch(ctx, wmAt, wmID, s.cfg.BatchSize)
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			break
		}
		if err := s.writer.InsertGameOrders(ctx, rows); err != nil {
			return total, err
		}
		wmAt, wmID = nextAt, nextID
		total += len(rows)
		if advanceWatermark {
			s.mu.Lock()
			s.watermarkAt = wmAt
			s.watermarkID = wmID
			s.mu.Unlock()
		}
		if len(rows) < s.cfg.BatchSize {
			break
		}
	}
	return total, nil
}

// BackfillOrders 按 created_at 范围（可为空表示全量）按 id 分页幂等回灌历史订单。
func (s *OrderSyncer) BackfillOrders(ctx context.Context, fromUTC, toUTC *time.Time, batchSize int) (int, error) {
	if batchSize <= 0 {
		batchSize = 1000
	}
	var lastID uint64
	total := 0
	for {
		query := `SELECT id, appid, game_id, env, game_order_id, COALESCE(platform_order_no, ''),
			amount, COALESCE(paid_amount, 0),
			COALESCE(role_id, ''), COALESCE(original_server_id, ''), COALESCE(current_server_id, ''), COALESCE(open_id, ''),
			COALESCE(product_id, ''), COALESCE(product_name, ''),
			payment_status, notify_status, created_at, paid_at, updated_at
			FROM game_order WHERE id > ?`
		args := []any{lastID}
		if fromUTC != nil {
			query += " AND created_at >= ?"
			args = append(args, fromUTC.UTC())
		}
		if toUTC != nil {
			query += " AND created_at < ?"
			args = append(args, toUTC.UTC())
		}
		query += " ORDER BY id ASC LIMIT ?"
		args = append(args, batchSize)

		rows, err := s.queryOrderRows(ctx, query, args...)
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			break
		}
		if err := s.writer.InsertGameOrders(ctx, rows); err != nil {
			return total, err
		}
		lastID = rows[len(rows)-1].OrderID
		total += len(rows)
		if len(rows) < batchSize {
			break
		}
	}
	return total, nil
}

func (s *OrderSyncer) fetchBatch(ctx context.Context, wmAt time.Time, wmID uint64, limit int) ([]ch.GameOrderRow, time.Time, uint64, error) {
	const query = `SELECT id, appid, game_id, env, game_order_id, COALESCE(platform_order_no, ''),
		amount, COALESCE(paid_amount, 0),
		COALESCE(role_id, ''), COALESCE(original_server_id, ''), COALESCE(current_server_id, ''), COALESCE(open_id, ''),
		COALESCE(product_id, ''), COALESCE(product_name, ''),
		payment_status, notify_status, created_at, paid_at, updated_at
		FROM game_order
		WHERE (updated_at > ?) OR (updated_at = ? AND id > ?)
		ORDER BY updated_at ASC, id ASC
		LIMIT ?`
	rows, err := s.queryOrderRows(ctx, query, wmAt.UTC(), wmAt.UTC(), wmID, limit)
	if err != nil || len(rows) == 0 {
		return rows, wmAt, wmID, err
	}
	last := rows[len(rows)-1]
	return rows, last.UpdatedAt.UTC(), last.OrderID, nil
}

func (s *OrderSyncer) queryOrderRows(ctx context.Context, query string, args ...any) ([]ch.GameOrderRow, error) {
	dbRows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer dbRows.Close()

	var result []ch.GameOrderRow
	for dbRows.Next() {
		var r ch.GameOrderRow
		var paidAt sql.NullTime
		var createdAt, updatedAt time.Time
		if err := dbRows.Scan(
			&r.OrderID, &r.AppID, &r.GameID, &r.Env, &r.GameOrderID, &r.PlatformOrderNo,
			&r.AmountCent, &r.PaidAmountCent,
			&r.RoleID, &r.OriginalServerID, &r.CurrentServerID, &r.OpenID,
			&r.ProductID, &r.ProductName,
			&r.PaymentStatus, &r.NotifyStatus, &createdAt, &paidAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		r.ChannelAppID = s.meta.ChannelAppIDByCode(r.AppID)
		r.Currency = "CNY"
		r.CreatedAt = createdAt.In(ch.ShanghaiLoc)
		r.UpdatedAt = updatedAt.In(ch.ShanghaiLoc)
		if paidAt.Valid {
			t := paidAt.Time.In(ch.ShanghaiLoc)
			r.PaidAt = &t
		}
		result = append(result, r)
	}
	if err := dbRows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
