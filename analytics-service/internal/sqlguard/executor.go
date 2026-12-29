package sqlguard

import (
	"context"
	"fmt"
	"log/slog"
	"math/big"
	"reflect"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
)

// SQLExecutor 抽象只读语义视图 SQL 的受控执行能力，供 MCP 工具与监控评估复用。
type SQLExecutor interface {
	Execute(ctx context.Context, rawSQL string, scope Scope) (QueryResult, error)
}

// QueryResult 保存一次受控只读 SQL 的执行结果与可验证依据。
type QueryResult struct {
	OriginalSQL string           `json:"original_sql"`
	ExecutedSQL string           `json:"executed_sql"`
	Columns     []string         `json:"columns"`
	Rows        []map[string]any `json:"rows"`
	RowCount    int              `json:"row_count"`
	Truncated   bool             `json:"truncated"`
	DurationMs  int64            `json:"duration_ms"`
}

// Executor 在 ClickHouse 只读语义视图上执行经过 6 道安全闸门校验的查询。
type Executor struct {
	client       *ch.Client
	maxRows      int
	allowedViews []string
}

func NewExecutor(ctx context.Context, client *ch.Client, maxRows int) (*Executor, error) {
	var readonly uint8
	if err := client.Conn().QueryRow(ctx, "SELECT toUInt8(getSetting('readonly'))").Scan(&readonly); err != nil {
		return nil, err
	}
	if readonly != 1 {
		return nil, fmt.Errorf("语义查询账号必须配置 readonly=1")
	}
	for _, table := range ch.RequiredTables {
		var granted uint8
		if err := client.Conn().QueryRow(ctx, "CHECK GRANT SELECT ON "+table).Scan(&granted); err != nil {
			return nil, err
		}
		if granted != 0 {
			return nil, fmt.Errorf("只读账号不得直接读取底表 %s", table)
		}
	}
	views := make([]string, 0, len(AllowedViews)+len(OptionalViews))
	for _, view := range AllowedViews {
		rows, err := client.Conn().Query(ctx, "SELECT * FROM "+view+" LIMIT 0")
		if err != nil {
			return nil, fmt.Errorf("请检查 %s 的 SELECT 权限及 SQL SECURITY DEFINER: %w", view, err)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	for _, view := range OptionalViews {
		rows, err := client.Conn().Query(ctx, "SELECT * FROM "+view+" LIMIT 0")
		if err != nil {
			slog.Warn("可选语义视图暂不可用，已跳过", "view", view, "error", err)
			continue
		}
		if err := rows.Close(); err != nil {
			slog.Warn("关闭可选语义视图探测失败", "view", view, "error", err)
			continue
		}
		views = append(views, view)
	}
	if maxRows <= 0 {
		maxRows = 500
	}
	return &Executor{client: client, maxRows: maxRows, allowedViews: views}, nil
}

// AllowedViews 返回当前只读账号实际可用的语义视图列表副本。
func (e *Executor) AllowedViews() []string {
	if e == nil {
		return append([]string(nil), AllowedViews...)
	}
	if len(e.allowedViews) == 0 {
		return append([]string(nil), AllowedViews...)
	}
	return append([]string(nil), e.allowedViews...)
}

// Execute 校验、重写并执行只读 SQL；所有异常均返回可回传模型自愈的明确说明。
func (e *Executor) Execute(ctx context.Context, rawSQL string, scope Scope) (QueryResult, error) {
	if e == nil || e.client == nil {
		return QueryResult{}, fmt.Errorf("ClickHouse 只读查询执行器未初始化")
	}
	scope.Database = e.client.Database()
	executedSQL, displaySQL, err := ValidateAndRewriteWithViews(rawSQL, scope, e.maxRows, e.AllowedViews())
	if err != nil {
		return QueryResult{OriginalSQL: rawSQL}, err
	}

	started := time.Now()
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	rows, err := e.client.Conn().Query(qCtx, executedSQL)
	if err != nil {
		return QueryResult{OriginalSQL: rawSQL, ExecutedSQL: displaySQL}, fmt.Errorf("ClickHouse 查询执行失败: %w", err)
	}
	defer rows.Close()

	// Gate 6: 动态列扫描与 JSON 归一化
	colTypes := rows.ColumnTypes()
	cols := make([]string, len(colTypes))
	for i, ct := range colTypes {
		cols[i] = ct.Name()
	}

	outRows := make([]map[string]any, 0, 64)
	truncated := false
	for rows.Next() {
		if len(outRows) >= e.maxRows {
			truncated = true
			break
		}
		scanTargets := make([]any, len(colTypes))
		for i, ct := range colTypes {
			st := ct.ScanType()
			if st == nil {
				var v any
				scanTargets[i] = &v
			} else {
				scanTargets[i] = reflect.New(st).Interface()
			}
		}
		if err := rows.Scan(scanTargets...); err != nil {
			return QueryResult{OriginalSQL: rawSQL, ExecutedSQL: displaySQL}, fmt.Errorf("扫描查询结果失败: %w", err)
		}
		rowMap := make(map[string]any, len(cols))
		for i, col := range cols {
			rowMap[col] = normalizeValue(scanTargets[i])
		}
		outRows = append(outRows, rowMap)
	}
	if err := rows.Err(); err != nil {
		return QueryResult{OriginalSQL: rawSQL, ExecutedSQL: displaySQL}, fmt.Errorf("读取查询结果失败: %w", err)
	}

	return QueryResult{
		OriginalSQL: rawSQL,
		ExecutedSQL: displaySQL,
		Columns:     cols,
		Rows:        outRows,
		RowCount:    len(outRows),
		Truncated:   truncated,
		DurationMs:  time.Since(started).Milliseconds(),
	}, nil
}

func normalizeValue(ptr any) any {
	if ptr == nil {
		return nil
	}
	rv := reflect.ValueOf(ptr)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	val := rv.Interface()
	switch v := val.(type) {
	case time.Time:
		locTime := v.In(ch.ShanghaiLoc)
		if locTime.Hour() == 0 && locTime.Minute() == 0 && locTime.Second() == 0 && locTime.Nanosecond() == 0 {
			return locTime.Format("2006-01-02")
		}
		return locTime.Format("2006-01-02 15:04:05")
	case interface{ Float64() (float64, bool) }:
		f, _ := v.Float64()
		return f
	case *big.Int:
		if v == nil {
			return nil
		}
		return v.String()
	case []byte:
		return string(v)
	default:
		return v
	}
}
