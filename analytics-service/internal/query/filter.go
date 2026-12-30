package query

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/meta"
)

const (
	MaxSliceFilterItems = 200
	MaxDateRangeDays    = 366
	ChannelFilterNote   = "在线人数(CCU/PCU/ACU)按区服维度统计，不受渠道包筛选影响"
)

var (
	ErrBadRequest = errors.New("请求参数不合法")
	ErrForbidden  = errors.New("无权访问所选游戏或数据范围")
	validEnvRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

// BadRequestError 携带安全的中文参数校验错误信息。
type BadRequestError struct {
	Msg string
}

func (e *BadRequestError) Error() string { return e.Msg }
func (e *BadRequestError) Unwrap() error { return ErrBadRequest }

func badReq(msg string) error { return &BadRequestError{Msg: msg} }

// ForbiddenError 携带安全的中文数据范围/期限受限提示，同时保持 errors.Is(err, ErrForbidden)。
type ForbiddenError struct {
	Msg string
}

func (e *ForbiddenError) Error() string { return e.Msg }
func (e *ForbiddenError) Unwrap() error { return ErrForbidden }

func forbiddenErr(msg string) error { return &ForbiddenError{Msg: msg} }

func lookbackDeniedErr(days int, minDate string) error {
	return forbiddenErr(fmt.Sprintf("当前账号仅可查询最近 %d 天（%s 起）的数据，如需查看更早数据请联系管理员调整权限", days, minDate))
}

// Filter 描述运营分析查询的公共筛选条件。
type Filter struct {
	Bindings        []meta.ChannelBinding `json:"-"`
	RegionIDs       []int64
	ServerGroupIDs  []int64
	Scope           auth.DataScope `json:"-"`
	MaxLookbackDays *int           `json:"-"`
	GameID          int64
	Env             string
	ChannelAppIDs   []int64
	ServerIDs       []string
	ServerRanges    []string
}

func (f Filter) MinQueryDate(now time.Time) (string, int, bool) {
	return auth.MinQueryDateForDays(f.MaxLookbackDays, now)
}

// Service 提供基于 ClickHouse 与只读 MySQL 元数据缓存的分析查询能力。
type Service struct {
	ch interface {
		Database() string
		Conn() driver.Conn
	}
	meta  *meta.Cache
	now   func() time.Time
	cache *queryCache
}

// NewService 创建运营分析查询服务。
func NewService(chClient *ch.Client, metaCache *meta.Cache) *Service {
	nowFn := func() time.Time { return time.Now().In(ch.ShanghaiLoc) }
	return &Service{
		ch:    chClient,
		meta:  metaCache,
		now:   nowFn,
		cache: newQueryCache(defaultCacheMaxEntries, nowFn),
	}
}

func (s *Service) nowShanghai() time.Time {
	if s != nil && s.now != nil {
		return s.now().In(ch.ShanghaiLoc)
	}
	return time.Now().In(ch.ShanghaiLoc)
}

// ParseFilter 从 URL 查询参数解析并校验公共筛选条件。
func ParseFilter(q url.Values, requireGame bool) (Filter, error) {
	var f Filter
	rawGame := strings.TrimSpace(q.Get("game_id"))
	if rawGame == "" {
		if requireGame {
			return f, badReq("缺少必填参数 game_id")
		}
	} else {
		id, err := strconv.ParseInt(rawGame, 10, 64)
		if err != nil || id <= 0 {
			return f, badReq("game_id 必须为正整数")
		}
		f.GameID = id
	}

	rawEnv := strings.TrimSpace(q.Get("env"))
	if rawEnv != "" {
		if !validEnvRe.MatchString(rawEnv) {
			return f, badReq("env 参数格式不合法")
		}
		f.Env = rawEnv
	}

	for name, out := range map[string]*[]int64{"channel_app_ids": &f.ChannelAppIDs, "region_ids": &f.RegionIDs, "server_group_ids": &f.ServerGroupIDs} {
		seen := map[int64]bool{}
		for _, raw := range q[name] {
			if raw == "" {
				continue
			}
			for _, part := range strings.Split(raw, ",") {
				id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
				if err != nil || id <= 0 {
					return f, badReq(name + " 必须为逗号分隔的正整数")
				}
				if !seen[id] {
					*out = append(*out, id)
					seen[id] = true
				}
				if len(*out) > MaxSliceFilterItems {
					return f, badReq(fmt.Sprintf("%s 最多支持 %d 项", name, MaxSliceFilterItems))
				}
			}
		}
	}
	if rawSrv := strings.TrimSpace(q.Get("server_ids")); rawSrv != "" {
		seen := map[string]struct{}{}
		for _, part := range strings.Split(rawSrv, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			if _, _, err := ParseServerKey(p); err != nil {
				return f, err
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			f.ServerIDs = append(f.ServerIDs, p)
			if len(f.ServerIDs) > MaxSliceFilterItems {
				return f, badReq(fmt.Sprintf("server_ids 最多支持 %d 项", MaxSliceFilterItems))
			}
		}
	}
	if rawRanges := strings.TrimSpace(q.Get("server_ranges")); rawRanges != "" {
		seen := map[string]struct{}{}
		for _, part := range strings.Split(rawRanges, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			rng, err := ParseServerRange(p)
			if err != nil {
				return f, err
			}
			canon := rng.String()
			if _, ok := seen[canon]; ok {
				continue
			}
			seen[canon] = struct{}{}
			f.ServerRanges = append(f.ServerRanges, canon)
			if len(f.ServerRanges) > MaxSliceFilterItems {
				return f, badReq(fmt.Sprintf("server_ranges 最多支持 %d 项", MaxSliceFilterItems))
			}
		}
	}

	return f, nil
}

// 只有旧 HMAC/MCP 身份以空列表表示全部游戏，SSO 必须显式授权。
func CheckGameAccess(principal auth.Principal, gameID int64) error {
	if principal.User != nil {
		if gameID <= 0 || principal.User.Status != "active" || principal.User.SSOStatus != "normal" {
			return ErrForbidden
		}
		if principal.User.AllGames {
			return nil
		}
	} else if gameID <= 0 || len(principal.AllowedGameIDs) == 0 {
		return nil
	}
	for _, allowed := range principal.AllowedGameIDs {
		if allowed == gameID {
			return nil
		}
	}
	return ErrForbidden
}

// ParseDate 解析严格 YYYY-MM-DD 格式日期（空值返回 fallback 所在上海日期）。
func ParseDate(raw string, fallback time.Time) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback.In(ch.ShanghaiLoc).Format("2006-01-02"), nil
	}
	t, err := time.ParseInLocation("2006-01-02", s, ch.ShanghaiLoc)
	if err != nil || t.Format("2006-01-02") != s {
		return "", badReq("日期格式必须为 YYYY-MM-DD")
	}
	return s, nil
}

// ParseDateForPrincipal 在 ParseDate 基础上按主体可查天数校验最早日期。
func ParseDateForPrincipal(p auth.Principal, raw string, now time.Time) (string, error) {
	dateStr, err := ParseDate(raw, now)
	if err != nil {
		return "", err
	}
	if minDate, days, limited := p.MinQueryDate(now); limited && dateStr < minDate {
		return "", lookbackDeniedErr(days, minDate)
	}
	return dateStr, nil
}

// ParseDateRange 解析起止日期，默认近 defaultDays 天（含今日），最大跨度 366 天。
func ParseDateRange(startRaw, endRaw string, defaultDays int, now time.Time) (string, string, error) {
	if defaultDays <= 0 {
		defaultDays = 14
	}
	today := now.In(ch.ShanghaiLoc)
	endStr, err := ParseDate(endRaw, today)
	if err != nil {
		return "", "", err
	}
	endTime, _ := time.ParseInLocation("2006-01-02", endStr, ch.ShanghaiLoc)

	var startFallback time.Time
	if strings.TrimSpace(startRaw) == "" {
		startFallback = endTime.AddDate(0, 0, -(defaultDays - 1))
	}
	startStr, err := ParseDate(startRaw, startFallback)
	if err != nil {
		return "", "", err
	}
	startTime, _ := time.ParseInLocation("2006-01-02", startStr, ch.ShanghaiLoc)

	if startTime.After(endTime) {
		return "", "", badReq("开始日期不能晚于结束日期")
	}
	days := int(endTime.Sub(startTime)/(24*time.Hour)) + 1
	if days > MaxDateRangeDays {
		return "", "", badReq(fmt.Sprintf("查询日期跨度不能超过 %d 天", MaxDateRangeDays))
	}
	return startStr, endStr, nil
}

// ParseDateRangeForPrincipal 解析起止日期并按主体可查天数校验；省略 startRaw 时默认起点自动钳位到最早可查日。
func ParseDateRangeForPrincipal(p auth.Principal, startRaw, endRaw string, defaultDays int, now time.Time) (string, string, error) {
	minDate, maxDays, limited := p.MinQueryDate(now)
	if limited && strings.TrimSpace(startRaw) == "" {
		if defaultDays <= 0 {
			defaultDays = 14
		}
		if defaultDays > maxDays {
			defaultDays = maxDays
		}
		endStr, err := ParseDate(endRaw, now)
		if err != nil {
			return "", "", err
		}
		if endStr < minDate {
			return "", "", lookbackDeniedErr(maxDays, minDate)
		}
		endTime, _ := time.ParseInLocation("2006-01-02", endStr, ch.ShanghaiLoc)
		candStart := endTime.AddDate(0, 0, -(defaultDays - 1)).Format("2006-01-02")
		if candStart < minDate {
			candStart = minDate
		}
		return ParseDateRange(candStart, endStr, defaultDays, now)
	}
	startStr, endStr, err := ParseDateRange(startRaw, endRaw, defaultDays, now)
	if err != nil {
		return "", "", err
	}
	if limited && startStr < minDate {
		return "", "", lookbackDeniedErr(maxDays, minDate)
	}
	return startStr, endStr, nil
}

// prevDateRange 计算与 [startStr, endStr] 等长的上一个相邻周期。
func prevDateRange(startStr, endStr string) (string, string) {
	startTime, _ := time.ParseInLocation("2006-01-02", startStr, ch.ShanghaiLoc)
	endTime, _ := time.ParseInLocation("2006-01-02", endStr, ch.ShanghaiLoc)
	days := int(endTime.Sub(startTime)/(24*time.Hour)) + 1
	prevEnd := startTime.AddDate(0, 0, -1)
	prevStart := prevEnd.AddDate(0, 0, -(days - 1))
	return prevStart.Format("2006-01-02"), prevEnd.Format("2006-01-02")
}

// listDates 返回闭区间 [startStr, endStr] 内全部 YYYY-MM-DD 字符串。
func listDates(startStr, endStr string) []string {
	startTime, _ := time.ParseInLocation("2006-01-02", startStr, ch.ShanghaiLoc)
	endTime, _ := time.ParseInLocation("2006-01-02", endStr, ch.ShanghaiLoc)
	days := int(endTime.Sub(startTime)/(24*time.Hour)) + 1
	out := make([]string, 0, days)
	for cur := startTime; !cur.After(endTime); cur = cur.AddDate(0, 0, 1) {
		out = append(out, cur.Format("2006-01-02"))
	}
	return out
}

func appendEnvFilter(clauses []string, args []any, col, env string) ([]string, []any) {
	if env == "all" {
		return append(clauses, col+" IN ('prod','test')"), args
	}
	if env == "" {
		return clauses, args
	}
	clauses = append(clauses, col+" = @env")
	args = append(args, clickhouse.Named("env", env))
	return clauses, args
}

func appendInt64SliceFilter(clauses []string, args []any, col, name string, vals []int64) ([]string, []any) {
	if len(vals) == 0 {
		return clauses, args
	}
	placeholders := make([]string, len(vals))
	for i, v := range vals {
		p := fmt.Sprintf("%s_%d", name, i)
		placeholders[i] = "@" + p
		args = append(args, clickhouse.Named(p, v))
	}
	clauses = append(clauses, fmt.Sprintf("%s IN (%s)", col, strings.Join(placeholders, ", ")))
	return clauses, args
}

func appendStringSliceFilter(clauses []string, args []any, col, name string, vals []string) ([]string, []any) {
	if len(vals) == 0 {
		return clauses, args
	}
	placeholders := make([]string, len(vals))
	for i, v := range vals {
		p := fmt.Sprintf("%s_%d", name, i)
		placeholders[i] = "@" + p
		args = append(args, clickhouse.Named(p, v))
	}
	clauses = append(clauses, fmt.Sprintf("%s IN (%s)", col, strings.Join(placeholders, ", ")))
	return clauses, args
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func safePct(num, den uint64) float64 {
	if den == 0 {
		return 0
	}
	return round2(float64(num) * 100.0 / float64(den))
}

func safeYuanRatio(cent, den uint64) float64 {
	if den == 0 {
		return 0
	}
	return round2(float64(cent) / 100.0 / float64(den))
}

func safeMinutes(sec, den uint64) float64 {
	if den == 0 {
		return 0
	}
	return round2(float64(sec) / 60.0 / float64(den))
}

// calcDeltaPct 计算环比百分比；基期为 0 且当期 > 0 时返回 nil 表示无基期可比。
func calcDeltaPct(curr, prev float64) *float64 {
	if math.IsNaN(curr) || math.IsInf(curr, 0) || math.IsNaN(prev) || math.IsInf(prev, 0) {
		return nil
	}
	if prev == 0 {
		if curr == 0 {
			z := 0.0
			return &z
		}
		return nil
	}
	v := round2((curr - prev) * 100.0 / prev)
	return &v
}

func channelNote(f Filter) string {
	if len(f.ChannelAppIDs) > 0 {
		return ChannelFilterNote
	}
	return ""
}

func displayServerName(serverID, openName, onlineName string) string {
	if s := strings.TrimSpace(openName); s != "" {
		return s
	}
	if s := strings.TrimSpace(onlineName); s != "" {
		return s
	}
	return formatFallbackServerName(serverID)
}
