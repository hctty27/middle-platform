package query

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

const (
	ProductGranularitySummary = "summary"
	ProductGranularityDaily   = "daily"

	ProductSortRevenue = "revenue"
	ProductSortOrders  = "orders"
	ProductSortPayers  = "payers"

	ProductOrderDesc = "desc"
	ProductOrderAsc  = "asc"

	productUnknownLabel = "未上报商品"
	productTopPieLimit  = 8
	productTopBarLimit  = 10
)

// ParseProductGranularity 解析商品/礼包统计粒度。
func ParseProductGranularity(raw string) (string, error) {
	switch strings.TrimSpace(raw) {
	case "", ProductGranularitySummary:
		return ProductGranularitySummary, nil
	case ProductGranularityDaily:
		return ProductGranularityDaily, nil
	default:
		return "", badReq("granularity 仅支持 summary 或 daily")
	}
}

// ParseProductSort 解析商品/礼包排序字段与方向。
func ParseProductSort(sortByRaw, sortOrderRaw string) (string, string, error) {
	var sortBy string
	switch strings.TrimSpace(sortByRaw) {
	case "", ProductSortRevenue:
		sortBy = ProductSortRevenue
	case ProductSortOrders:
		sortBy = ProductSortOrders
	case ProductSortPayers:
		sortBy = ProductSortPayers
	default:
		return "", "", badReq("sort_by 仅支持 revenue、orders 或 payers")
	}
	var sortOrder string
	switch strings.ToLower(strings.TrimSpace(sortOrderRaw)) {
	case "", ProductOrderDesc:
		sortOrder = ProductOrderDesc
	case ProductOrderAsc:
		sortOrder = ProductOrderAsc
	default:
		return "", "", badReq("sort_order 仅支持 desc 或 asc")
	}
	return sortBy, sortOrder, nil
}

type ProductRevenueRow struct {
	StatDate        string  `json:"stat_date,omitempty"`
	ProductID       string  `json:"product_id"`
	ProductName     string  `json:"product_name"`
	PaidOrders      uint64  `json:"paid_orders"`
	OrderSharePct   float64 `json:"order_share_pct"`
	PayingUsers     uint64  `json:"paying_users"`
	PayerSharePct   float64 `json:"payer_share_pct"`
	OrdersPerPayer  float64 `json:"orders_per_payer"`
	RevenueCent     uint64  `json:"revenue_cent"`
	RevenueSharePct float64 `json:"revenue_share_pct"`
	AvgOrderYuan    float64 `json:"avg_order_yuan"`
}

type ProductChartSlice struct {
	Label           string  `json:"label"`
	ProductID       string  `json:"product_id,omitempty"`
	RevenueCent     uint64  `json:"revenue_cent"`
	RevenueSharePct float64 `json:"revenue_share_pct"`
	PaidOrders      uint64  `json:"paid_orders"`
	OrderSharePct   float64 `json:"order_share_pct"`
	IsOthers        bool    `json:"is_others,omitempty"`
	ItemCount       int     `json:"item_count,omitempty"`
}

type ProductRevenueTopChart struct {
	Bar []ProductChartSlice `json:"bar"`
	Pie []ProductChartSlice `json:"pie"`
}

type ProductRevenueResult struct {
	StartDate   string                 `json:"start_date"`
	EndDate     string                 `json:"end_date"`
	Granularity string                 `json:"granularity"`
	Keyword     string                 `json:"keyword,omitempty"`
	SortBy      string                 `json:"sort_by"`
	SortOrder   string                 `json:"sort_order"`
	Page        int                    `json:"page"`
	PageSize    int                    `json:"page_size"`
	Total       uint64                 `json:"total"`
	Summary     ProductRevenueRow      `json:"summary"`
	Rows        []ProductRevenueRow    `json:"rows"`
	TopChart    ProductRevenueTopChart `json:"top_chart"`
}

func finalizeProductRow(r *ProductRevenueRow, denomOrders, denomPayers, denomRev uint64) {
	r.OrderSharePct = safePct(r.PaidOrders, denomOrders)
	r.PayerSharePct = safePct(r.PayingUsers, denomPayers)
	r.RevenueSharePct = safePct(r.RevenueCent, denomRev)
	if r.PayingUsers > 0 {
		r.OrdersPerPayer = round2(float64(r.PaidOrders) / float64(r.PayingUsers))
	}
	r.AvgOrderYuan = safeYuanRatio(r.RevenueCent, r.PaidOrders)
}

func buildProductTopChart(sortedRows []ProductRevenueRow, totalOrders, totalRev uint64) ProductRevenueTopChart {
	barLimit := productTopBarLimit
	if len(sortedRows) < barLimit {
		barLimit = len(sortedRows)
	}
	bar := make([]ProductChartSlice, 0, barLimit)
	for i := 0; i < barLimit; i++ {
		r := sortedRows[i]
		bar = append(bar, ProductChartSlice{
			Label:           r.ProductName,
			ProductID:       r.ProductID,
			RevenueCent:     r.RevenueCent,
			RevenueSharePct: safePct(r.RevenueCent, totalRev),
			PaidOrders:      r.PaidOrders,
			OrderSharePct:   safePct(r.PaidOrders, totalOrders),
		})
	}

	pie := make([]ProductChartSlice, 0, productTopPieLimit+1)
	if len(sortedRows) <= productTopPieLimit {
		for _, r := range sortedRows {
			pie = append(pie, ProductChartSlice{
				Label:           r.ProductName,
				ProductID:       r.ProductID,
				RevenueCent:     r.RevenueCent,
				RevenueSharePct: safePct(r.RevenueCent, totalRev),
				PaidOrders:      r.PaidOrders,
				OrderSharePct:   safePct(r.PaidOrders, totalOrders),
			})
		}
		return ProductRevenueTopChart{Bar: bar, Pie: pie}
	}

	var usedRev, usedOrders uint64
	for i := 0; i < productTopPieLimit; i++ {
		r := sortedRows[i]
		usedRev += r.RevenueCent
		usedOrders += r.PaidOrders
		pie = append(pie, ProductChartSlice{
			Label:           r.ProductName,
			ProductID:       r.ProductID,
			RevenueCent:     r.RevenueCent,
			RevenueSharePct: safePct(r.RevenueCent, totalRev),
			PaidOrders:      r.PaidOrders,
			OrderSharePct:   safePct(r.PaidOrders, totalOrders),
		})
	}
	otherCount := len(sortedRows) - productTopPieLimit
	otherRev := uint64(0)
	if totalRev > usedRev {
		otherRev = totalRev - usedRev
	}
	otherOrders := uint64(0)
	if totalOrders > usedOrders {
		otherOrders = totalOrders - usedOrders
	}
	pie = append(pie, ProductChartSlice{
		Label:           fmt.Sprintf("其他（%d项）", otherCount),
		RevenueCent:     otherRev,
		RevenueSharePct: safePct(otherRev, totalRev),
		PaidOrders:      otherOrders,
		OrderSharePct:   safePct(otherOrders, totalOrders),
		IsOthers:        true,
		ItemCount:       otherCount,
	})
	return ProductRevenueTopChart{Bar: bar, Pie: pie}
}

func productOrderClause(granularity, sortBy, sortOrder string) string {
	dir := "DESC"
	if sortOrder == ProductOrderAsc {
		dir = "ASC"
	}
	col := "revenue_cent"
	switch sortBy {
	case ProductSortOrders:
		col = "paid_orders"
	case ProductSortPayers:
		col = "paying_users"
	}
	if granularity == ProductGranularityDaily {
		return fmt.Sprintf("stat_date DESC, %s %s, revenue_cent DESC, pid ASC, display_name ASC", col, dir)
	}
	return fmt.Sprintf("%s %s, revenue_cent DESC, pid ASC, display_name ASC", col, dir)
}

func (s *Service) productBaseClauses(f Filter, startDate, endDate string) ([]string, []any) {
	clauses := []string{
		"game_id = @game_id",
		"payment_status = 1",
		"paid_at IS NOT NULL",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
		"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
	}
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = appendStringSliceFilter(clauses, args, "original_server_id", "srv", f.ServerIDs)
	return clauses, args
}

// GetProductRevenue 查询商品/礼包（SKU）维度营收分析（汇总或按日）。
func (s *Service) GetProductRevenue(ctx context.Context, f Filter, startDate, endDate, granularity, keyword, sortBy, sortOrder string, page, pageSize int) (ProductRevenueResult, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	keyword = strings.TrimSpace(keyword)

	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// 1. 查询全盘周期总计（用于精确跨商品付费人数去重 & 汇总模式占比分母）
	baseClauses, baseArgs := s.productBaseClauses(f, startDate, endDate)
	sumSQL := fmt.Sprintf(`
		SELECT
			toUInt64(count()) AS paid_orders,
			toUInt64(uniqExactIf(tuple(env, open_id), open_id != '')) AS paying_users,
			toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS revenue_cent
		FROM %s.dwd_game_order FINAL
		WHERE %s`, s.ch.Database(), strings.Join(baseClauses, " AND "))

	var summary ProductRevenueRow
	summary.ProductName = "全盘汇总(精确去重)"
	if err := s.ch.Conn().QueryRow(qCtx, sumSQL, baseArgs...).Scan(&summary.PaidOrders, &summary.PayingUsers, &summary.RevenueCent); err != nil {
		return ProductRevenueResult{}, fmt.Errorf("查询商品营收汇总失败: %w", err)
	}
	finalizeProductRow(&summary, summary.PaidOrders, summary.PayingUsers, summary.RevenueCent)

	// 2. 按日模式先取每日全盘分母（确保每日占比以当日全盘总额为准）
	type dayTotals struct {
		orders uint64
		payers uint64
		rev    uint64
	}
	dailyDenom := map[string]dayTotals{}
	if granularity == ProductGranularityDaily {
		dSQL := fmt.Sprintf(`
			SELECT
				toString(toDate(assumeNotNull(paid_at))) AS d,
				toUInt64(count()) AS paid_orders,
				toUInt64(uniqExactIf(tuple(env, open_id), open_id != '')) AS paying_users,
				toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS revenue_cent
			FROM %s.dwd_game_order FINAL
			WHERE %s
			GROUP BY d`, s.ch.Database(), strings.Join(baseClauses, " AND "))
		dRows, err := s.ch.Conn().Query(qCtx, dSQL, baseArgs...)
		if err != nil {
			return ProductRevenueResult{}, fmt.Errorf("查询按日商品分母失败: %w", err)
		}
		for dRows.Next() {
			var d string
			var dt dayTotals
			if err := dRows.Scan(&d, &dt.orders, &dt.payers, &dt.rev); err != nil {
				dRows.Close()
				return ProductRevenueResult{}, err
			}
			dailyDenom[d] = dt
		}
		if err := dRows.Err(); err != nil {
			dRows.Close()
			return ProductRevenueResult{}, err
		}
		dRows.Close()
	}

	// 3. 查询商品分组聚合；优先按 product_id，其次 product_name，均空归为“未上报商品”
	productKeyExpr := "multiIf(product_id != '', concat('id:', product_id), product_name != '', concat('name:', product_name), 'unknown')"
	productIDExpr := "if(product_id != '', product_id, '')"
	productNameExpr := fmt.Sprintf(
		"multiIf(max(product_id) != '', if(argMaxIf(product_name, assumeNotNull(paid_at), product_name != '') != '', argMaxIf(product_name, assumeNotNull(paid_at), product_name != ''), max(product_id)), argMaxIf(product_name, assumeNotNull(paid_at), product_name != '') != '', argMaxIf(product_name, assumeNotNull(paid_at), product_name != ''), '%s')",
		productUnknownLabel,
	)

	args := append([]any(nil), baseArgs...)
	havingClause := ""
	if keyword != "" {
		havingClause = "HAVING positionCaseInsensitiveUTF8(display_name, @kw) > 0 OR positionCaseInsensitiveUTF8(pid, @kw) > 0"
		args = append(args, clickhouse.Named("kw", keyword))
	}

	orderBy := productOrderClause(granularity, sortBy, sortOrder)
	var rowsSQL string
	if granularity == ProductGranularityDaily {
		rowsSQL = fmt.Sprintf(`
			SELECT
				stat_date,
				pid,
				display_name,
				paid_orders,
				paying_users,
				revenue_cent
			FROM (
				SELECT
					toString(toDate(assumeNotNull(paid_at))) AS stat_date,
					%s AS product_key,
					max(%s) AS pid,
					%s AS display_name,
					toUInt64(count()) AS paid_orders,
					toUInt64(uniqExactIf(tuple(env, open_id), open_id != '')) AS paying_users,
					toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS revenue_cent
				FROM %s.dwd_game_order FINAL
				WHERE %s
				GROUP BY stat_date, product_key
			)
			%s
			ORDER BY %s`, productKeyExpr, productIDExpr, productNameExpr, s.ch.Database(), strings.Join(baseClauses, " AND "),
			strings.ReplaceAll(havingClause, "HAVING ", "WHERE "), orderBy)
	} else {
		rowsSQL = fmt.Sprintf(`
			SELECT
				'' AS stat_date,
				pid,
				display_name,
				paid_orders,
				paying_users,
				revenue_cent
			FROM (
				SELECT
					%s AS product_key,
					max(%s) AS pid,
					%s AS display_name,
					toUInt64(count()) AS paid_orders,
					toUInt64(uniqExactIf(tuple(env, open_id), open_id != '')) AS paying_users,
					toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS revenue_cent
				FROM %s.dwd_game_order FINAL
				WHERE %s
				GROUP BY product_key
			)
			%s
			ORDER BY %s`, productKeyExpr, productIDExpr, productNameExpr, s.ch.Database(), strings.Join(baseClauses, " AND "),
			strings.ReplaceAll(havingClause, "HAVING ", "WHERE "), orderBy)
	}

	rRows, err := s.ch.Conn().Query(qCtx, rowsSQL, args...)
	if err != nil {
		return ProductRevenueResult{}, fmt.Errorf("查询商品/礼包营收明细失败: %w", err)
	}
	defer rRows.Close()

	allRows := make([]ProductRevenueRow, 0, 64)
	for rRows.Next() {
		var row ProductRevenueRow
		if err := rRows.Scan(&row.StatDate, &row.ProductID, &row.ProductName, &row.PaidOrders, &row.PayingUsers, &row.RevenueCent); err != nil {
			return ProductRevenueResult{}, err
		}
		if granularity == ProductGranularityDaily {
			dt := dailyDenom[row.StatDate]
			finalizeProductRow(&row, dt.orders, dt.payers, dt.rev)
		} else {
			finalizeProductRow(&row, summary.PaidOrders, summary.PayingUsers, summary.RevenueCent)
		}
		allRows = append(allRows, row)
	}
	if err := rRows.Err(); err != nil {
		return ProductRevenueResult{}, err
	}

	// 4. 构建图表数据（汇总模式直接用全量；按日模式另外按商品聚合 Top 8/10）
	var topChart ProductRevenueTopChart
	if granularity == ProductGranularitySummary {
		chartRows := allRows
		if sortBy != ProductSortRevenue || sortOrder != ProductOrderDesc {
			chartRows = make([]ProductRevenueRow, len(allRows))
			copy(chartRows, allRows)
			sortProductRowsByRevenueDesc(chartRows)
		}
		topChart = buildProductTopChart(chartRows, summary.PaidOrders, summary.RevenueCent)
	} else {
		aggMap := map[string]ProductRevenueRow{}
		for _, r := range allRows {
			k := r.ProductID + "|" + r.ProductName
			cur := aggMap[k]
			cur.ProductID = r.ProductID
			cur.ProductName = r.ProductName
			cur.PaidOrders += r.PaidOrders
			cur.RevenueCent += r.RevenueCent
			aggMap[k] = cur
		}
		chartRows := make([]ProductRevenueRow, 0, len(aggMap))
		for _, v := range aggMap {
			chartRows = append(chartRows, v)
		}
		sortProductRowsByRevenueDesc(chartRows)
		topChart = buildProductTopChart(chartRows, summary.PaidOrders, summary.RevenueCent)
	}

	// 5. 分页切片
	total := uint64(len(allRows))
	offset := (page - 1) * pageSize
	paged := []ProductRevenueRow{}
	if offset < len(allRows) {
		end := offset + pageSize
		if end > len(allRows) {
			end = len(allRows)
		}
		paged = allRows[offset:end]
	}

	return ProductRevenueResult{
		StartDate:   startDate,
		EndDate:     endDate,
		Granularity: granularity,
		Keyword:     keyword,
		SortBy:      sortBy,
		SortOrder:   sortOrder,
		Page:        page,
		PageSize:    pageSize,
		Total:       total,
		Summary:     summary,
		Rows:        paged,
		TopChart:    topChart,
	}, nil
}

// GetAllProductRevenue 返回不分页全量商品/礼包营收行（供服务端 CSV 导出）。
func (s *Service) GetAllProductRevenue(ctx context.Context, f Filter, startDate, endDate, granularity, keyword string) (ProductRevenueResult, error) {
	return s.GetProductRevenue(ctx, f, startDate, endDate, granularity, keyword, ProductSortRevenue, ProductOrderDesc, 1, math.MaxInt32/2)
}

func sortProductRowsByRevenueDesc(rows []ProductRevenueRow) {
	for i := 1; i < len(rows); i++ {
		cur := rows[i]
		j := i - 1
		for j >= 0 && (rows[j].RevenueCent < cur.RevenueCent || (rows[j].RevenueCent == cur.RevenueCent && rows[j].PaidOrders < cur.PaidOrders)) {
			rows[j+1] = rows[j]
			j--
		}
		rows[j+1] = cur
	}
}
