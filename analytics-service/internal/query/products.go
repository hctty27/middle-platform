package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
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
	bar := make([]ProductChartSlice, 0, productTopBarLimit)
	pie := make([]ProductChartSlice, 0, productTopPieLimit+1)
	var usedRev, usedOrders, matchedOrders uint64
	for i, r := range sortedRows {
		matchedOrders += r.PaidOrders
		if i >= productTopBarLimit && i >= productTopPieLimit {
			continue
		}
		item := ProductChartSlice{
			Label:           r.ProductName,
			ProductID:       r.ProductID,
			RevenueCent:     r.RevenueCent,
			RevenueSharePct: safePct(r.RevenueCent, totalRev),
			PaidOrders:      r.PaidOrders,
			OrderSharePct:   safePct(r.PaidOrders, totalOrders),
		}
		if i < productTopBarLimit {
			bar = append(bar, item)
		}
		if i < productTopPieLimit {
			pie = append(pie, item)
			usedRev += r.RevenueCent
			usedOrders += r.PaidOrders
		}
	}

	// 关键词只筛选明细，环图仍以全盘为分母。未匹配项数量未知时不标项数。
	otherRev := totalRev - min(usedRev, totalRev)
	otherOrders := totalOrders - min(usedOrders, totalOrders)
	if otherRev == 0 && otherOrders == 0 {
		return ProductRevenueTopChart{Bar: bar, Pie: pie}
	}
	label, otherCount := "其他", 0
	if matchedOrders == totalOrders && len(sortedRows) > len(pie) {
		otherCount = len(sortedRows) - len(pie)
		label = fmt.Sprintf("其他（%d项）", otherCount)
	}
	pie = append(pie, ProductChartSlice{
		Label:           label,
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
	clauses := append([]string{
		"game_id = @game_id",
		f.ScopeClause("original_server_id"),
		"payment_status = 1",
		"paid_at IS NOT NULL",
		"toDate(assumeNotNull(paid_at)) >= toDate(@start_date)",
		"toDate(assumeNotNull(paid_at)) <= toDate(@end_date)",
	}, orderCreatedAtClauses("created_at", "start_date", "end_date")...)
	args := []any{
		clickhouse.Named("game_id", f.GameID),
		clickhouse.Named("start_date", startDate),
		clickhouse.Named("end_date", endDate),
	}
	clauses, args = appendEnvFilter(clauses, args, "env", f.Env)
	clauses, args = appendInt64SliceFilter(clauses, args, "channel_app_id", "ch", f.ChannelAppIDs)
	clauses, args = f.appendServerFilter(clauses, args, "original_server_id")
	return clauses, args
}

// 汇总、每日分母及商品明细统一按非空 open_id 去重，与大盘保持一致。
const productTotalsExpr = `toUInt64(count()) AS paid_orders,
			toUInt64(uniqExactIf(open_id, open_id != '')) AS paying_users,
			toUInt64(sum(if(paid_amount_cent > 0, paid_amount_cent, amount_cent))) AS revenue_cent`

func buildProductRowsSQL(database, where, granularity, keyword, sortBy, sortOrder string) string {
	dateExpr := "''"
	if granularity == ProductGranularityDaily {
		dateExpr = "toString(toDate(assumeNotNull(paid_at)))"
	}
	search := ""
	if keyword != "" {
		search = "WHERE positionCaseInsensitiveUTF8(display_name, @kw) > 0 OR positionCaseInsensitiveUTF8(pid, @kw) > 0"
	}
	return fmt.Sprintf(`
		SELECT stat_date, product_key, pid,
			multiIf(latest_name != '', latest_name, pid != '', pid, '%s') AS display_name,
			latest_name != '' AS has_name,
			paid_orders, paying_users, revenue_cent
		FROM (
			SELECT
				%s AS stat_date,
				multiIf(product_id != '', concat('id:', product_id), product_name != '', concat('name:', product_name), 'unknown') AS product_key,
				max(product_id) AS pid,
				argMaxIf(product_name, tuple(assumeNotNull(paid_at), order_id), product_name != '') AS latest_name,
				%s
			FROM %s.dwd_game_order FINAL
			WHERE %s
			GROUP BY stat_date, product_key
		)
		%s
		ORDER BY %s`, productUnknownLabel, dateExpr, productTotalsExpr, database, where, search, productOrderClause(granularity, sortBy, sortOrder))
}

// dailyProductTotals 使用与查询一致的商品键；StatDate 记录最近一次非空名称的日期。
type dailyProductTotals map[string]ProductRevenueRow

func (totals dailyProductTotals) add(key string, row ProductRevenueRow, hasName bool) {
	cur, ok := totals[key]
	if !ok {
		cur.ProductID, cur.ProductName = row.ProductID, row.ProductName
	}
	if hasName && row.StatDate > cur.StatDate {
		cur.ProductName, cur.StatDate = row.ProductName, row.StatDate
	}
	cur.PaidOrders += row.PaidOrders
	cur.RevenueCent += row.RevenueCent
	totals[key] = cur
}

// GetProductRevenue 查询商品/礼包（SKU）维度营收分析（汇总或按日）。
func (s *Service) GetProductRevenue(ctx context.Context, f Filter, startDate, endDate, granularity, keyword, sortBy, sortOrder string, page, pageSize int) (ProductRevenueResult, error) {
	result, err := s.queryProductRevenue(ctx, f, startDate, endDate, granularity, keyword, sortBy, sortOrder)
	if err != nil {
		return ProductRevenueResult{}, err
	}
	return result.paginated(page, pageSize), nil
}

func (r ProductRevenueResult) paginated(page, pageSize int) ProductRevenueResult {
	if pageSize < 1 {
		pageSize = 20
	}
	r.Page, r.PageSize = max(1, page), min(200, pageSize)
	// 先校验页码再乘，避免超大页码导致偏移量溢出。
	if r.Page-1 > len(r.Rows)/r.PageSize {
		r.Rows = []ProductRevenueRow{}
		return r
	}
	offset := (r.Page - 1) * r.PageSize
	r.Rows = r.Rows[offset:min(offset+r.PageSize, len(r.Rows))]
	return r
}

// GetAllProductRevenue 返回不分页全量商品/礼包营收行（供服务端 CSV 导出）。
func (s *Service) GetAllProductRevenue(ctx context.Context, f Filter, startDate, endDate, granularity, keyword string) (ProductRevenueResult, error) {
	return s.queryProductRevenue(ctx, f, startDate, endDate, granularity, keyword, ProductSortRevenue, ProductOrderDesc)
}

func (s *Service) queryProductRevenue(ctx context.Context, f Filter, startDate, endDate, granularity, keyword, sortBy, sortOrder string) (ProductRevenueResult, error) {
	keyword = strings.TrimSpace(keyword)
	key := s.buildCacheKey("product_revenue", f, startDate, endDate, granularity, keyword, sortBy, sortOrder)
	return cachedDo(ctx, s, key, s.rangeCacheTTL(endDate), func(cCtx context.Context) (ProductRevenueResult, error) {
		return s.queryProductRevenueUncached(cCtx, f, startDate, endDate, granularity, keyword, sortBy, sortOrder)
	})
}

func (s *Service) queryProductRevenueUncached(ctx context.Context, f Filter, startDate, endDate, granularity, keyword, sortBy, sortOrder string) (ProductRevenueResult, error) {
	qCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	baseClauses, baseArgs := s.productBaseClauses(f, startDate, endDate)
	where := strings.Join(baseClauses, " AND ")
	sumSQL := fmt.Sprintf(`
		SELECT %s
		FROM %s.dwd_game_order FINAL
		WHERE %s`, productTotalsExpr, s.ch.Database(), where)
	rowsSQL := buildProductRowsSQL(s.ch.Database(), where, granularity, keyword, sortBy, sortOrder)
	rowArgs := baseArgs
	if keyword != "" {
		rowArgs = append(append([]any(nil), baseArgs...), clickhouse.Named("kw", keyword))
	}

	type dayTotals struct {
		orders uint64
		payers uint64
		rev    uint64
	}
	type rawProdRow struct {
		row     ProductRevenueRow
		key     string
		hasName bool
	}
	var (
		summary    = ProductRevenueRow{ProductName: "全盘汇总(精确去重)"}
		dailyDenom = map[string]dayTotals{}
		rawRows    = make([]rawProdRow, 0, 64)
		firstErr   error
		errOnce    sync.Once
		wg         sync.WaitGroup
	)
	recordErr := func(err error) {
		errOnce.Do(func() { firstErr = err; cancel() })
	}

	// 并发执行全盘汇总、按日分母（如需要）及商品分组查询，避免 2~3 次串行扫描 dwd_game_order。
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := s.ch.Conn().QueryRow(qCtx, sumSQL, baseArgs...).Scan(&summary.PaidOrders, &summary.PayingUsers, &summary.RevenueCent); err != nil {
			recordErr(fmt.Errorf("查询商品营收汇总失败: %w", err))
			return
		}
		finalizeProductRow(&summary, summary.PaidOrders, summary.PayingUsers, summary.RevenueCent)
	}()
	if granularity == ProductGranularityDaily {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dSQL := fmt.Sprintf(`
				SELECT
					toString(toDate(assumeNotNull(paid_at))) AS d,
					%s
				FROM %s.dwd_game_order FINAL
				WHERE %s
				GROUP BY d`, productTotalsExpr, s.ch.Database(), where)
			dRows, err := s.ch.Conn().Query(qCtx, dSQL, baseArgs...)
			if err != nil {
				recordErr(fmt.Errorf("查询按日商品分母失败: %w", err))
				return
			}
			defer dRows.Close()
			for dRows.Next() {
				var d string
				var dt dayTotals
				if err := dRows.Scan(&d, &dt.orders, &dt.payers, &dt.rev); err != nil {
					recordErr(err)
					return
				}
				dailyDenom[d] = dt
			}
			if err := dRows.Err(); err != nil {
				recordErr(err)
			}
		}()
	}
	go func() {
		defer wg.Done()
		rRows, err := s.ch.Conn().Query(qCtx, rowsSQL, rowArgs...)
		if err != nil {
			recordErr(fmt.Errorf("查询商品/礼包营收明细失败: %w", err))
			return
		}
		defer rRows.Close()
		for rRows.Next() {
			var it rawProdRow
			var hasName uint8
			if err := rRows.Scan(&it.row.StatDate, &it.key, &it.row.ProductID, &it.row.ProductName, &hasName,
				&it.row.PaidOrders, &it.row.PayingUsers, &it.row.RevenueCent); err != nil {
				recordErr(err)
				return
			}
			it.hasName = hasName != 0
			rawRows = append(rawRows, it)
		}
		if err := rRows.Err(); err != nil {
			recordErr(err)
		}
	}()
	wg.Wait()
	if firstErr != nil {
		return ProductRevenueResult{}, firstErr
	}

	allRows := make([]ProductRevenueRow, 0, len(rawRows))
	dailyTotals := dailyProductTotals{}
	for _, it := range rawRows {
		row := it.row
		if granularity == ProductGranularityDaily {
			dailyTotals.add(it.key, row, it.hasName)
			dt := dailyDenom[row.StatDate]
			finalizeProductRow(&row, dt.orders, dt.payers, dt.rev)
		} else {
			finalizeProductRow(&row, summary.PaidOrders, summary.PayingUsers, summary.RevenueCent)
		}
		allRows = append(allRows, row)
	}

	// 4. 构建图表数据（汇总模式直接用全量；按日模式另外按商品聚合 Top 8/10）
	chartRows := allRows
	if granularity == ProductGranularityDaily {
		chartRows = make([]ProductRevenueRow, 0, len(dailyTotals))
		for _, v := range dailyTotals {
			chartRows = append(chartRows, v)
		}
		sortProductRowsByRevenueDesc(chartRows)
	} else if sortBy != ProductSortRevenue || sortOrder != ProductOrderDesc {
		chartRows = append([]ProductRevenueRow(nil), allRows...)
		sortProductRowsByRevenueDesc(chartRows)
	}
	topChart := buildProductTopChart(chartRows, summary.PaidOrders, summary.RevenueCent)

	return ProductRevenueResult{
		StartDate:   startDate,
		EndDate:     endDate,
		Granularity: granularity,
		Keyword:     keyword,
		SortBy:      sortBy,
		SortOrder:   sortOrder,
		Page:        1,
		PageSize:    len(allRows),
		Total:       uint64(len(allRows)),
		Summary:     summary,
		Rows:        allRows,
		TopChart:    topChart,
	}, nil
}

func sortProductRowsByRevenueDesc(rows []ProductRevenueRow) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.RevenueCent != b.RevenueCent {
			return a.RevenueCent > b.RevenueCent
		}
		if a.ProductID != b.ProductID {
			return a.ProductID < b.ProductID
		}
		return a.ProductName < b.ProductName
	})
}
