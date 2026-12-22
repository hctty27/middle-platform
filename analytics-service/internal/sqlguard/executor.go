package sqlguard

import (
	"context"
	"fmt"
	"math/big"
	"reflect"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"hitall.com/middle-platform/analytics-service/internal/ch"
)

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
	client         *ch.Client
	useDedicatedRO bool
	maxRows        int
}

func NewExecutor(client *ch.Client, useDedicatedRO bool, maxRows int) *Executor {
	if maxRows <= 0 {
		maxRows = 500
	}
	return &Executor{
		client:         client,
		useDedicatedRO: useDedicatedRO,
		maxRows:        maxRows,
	}
}

// Execute 校验、重写并执行只读 SQL；所有异常均返回可回传模型自愈的明确说明。
func (e *Executor) Execute(ctx context.Context, rawSQL string, scope Scope) (QueryResult, error) {
	if e == nil || e.client == nil {
		return QueryResult{}, fmt.Errorf("ClickHouse 只读查询执行器未初始化")
	}
	if scope.Database == "" {
		scope.Database = e.client.Database()
	}
	executedSQL, displaySQL, err := ValidateAndRewrite(rawSQL, scope, e.maxRows)
	if err != nil {
		return QueryResult{OriginalSQL: rawSQL}, err
	}

	started := time.Now()
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// Gate 5: 独立只读账号不重复设置 readonly（避免 ClickHouse 报 Cannot modify 'readonly' setting）。
	if !e.useDedicatedRO {
		qCtx = clickhouse.Context(qCtx, clickhouse.WithSettings(clickhouse.Settings{
			"readonly":           1,
			"max_execution_time": 15,
			"max_rows_to_read":   5000000,
			"max_memory_usage":   536870912,
		}))
	}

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
