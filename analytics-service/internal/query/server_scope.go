package query

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"hitall.com/middle-platform/analytics-service/internal/meta"
)

// 同一游戏内，服号仅在指定环境、大区和区服组内唯一。
type ServerIdentity struct {
	Env           string `json:"env"`
	RegionID      int64  `json:"region_id"`
	ServerGroupID int64  `json:"server_group_id"`
	ServerID      string `json:"server_id"`
}

func (s ServerIdentity) Key() string {
	return fmt.Sprintf("@srv:%s:%d:%d:%x", s.Env, s.RegionID, s.ServerGroupID, s.ServerID)
}

// 旧客户端和既有监控规则的裸服号仍在授权范围内匹配所有同号服。
func ParseServerKey(text string) (ServerIdentity, bool, error) {
	invalid := func() (ServerIdentity, bool, error) {
		return ServerIdentity{}, false, badReq("区服标识无效，请重新选择区服")
	}
	if !strings.HasPrefix(text, "@srv:") {
		if len(text) == 0 || len(text) > 128 {
			return invalid()
		}
		return ServerIdentity{ServerID: text}, false, nil
	}
	parts := strings.Split(text, ":")
	if len(parts) != 5 || (parts[1] != "prod" && parts[1] != "test") || len(parts[4]) == 0 || len(parts[4]) > 256 {
		return invalid()
	}
	r, e1 := strconv.ParseInt(parts[2], 10, 64)
	g, e2 := strconv.ParseInt(parts[3], 10, 64)
	id, e3 := hex.DecodeString(parts[4])
	if e1 != nil || e2 != nil || e3 != nil || r <= 0 || g <= 0 {
		return invalid()
	}
	return ServerIdentity{Env: parts[1], RegionID: r, ServerGroupID: g, ServerID: string(id)}, true, nil
}

var digitsOnlyRe = regexp.MustCompile(`^[0-9]{1,18}$`)

// ServerRange 描述限定在单一环境、大区与区服组内的纯数字闭区间（含起止服）。
type ServerRange struct {
	Env           string
	RegionID      int64
	ServerGroupID int64
	From          uint64
	To            uint64
}

func (r ServerRange) String() string {
	return fmt.Sprintf("%s:%d:%d:%d~%d", r.Env, r.RegionID, r.ServerGroupID, r.From, r.To)
}

// ParseServerRange 解析 env:region_id:server_group_id:from~to 格式的区服闭区间。
func ParseServerRange(text string) (ServerRange, error) {
	invalid := func(msg string) (ServerRange, error) {
		return ServerRange{}, badReq(msg)
	}
	parts := strings.Split(strings.TrimSpace(text), ":")
	if len(parts) != 4 || (parts[0] != "prod" && parts[0] != "test") {
		return invalid("区服区间格式无效，应为 env:大区ID:区服组ID:起始服~结束服")
	}
	r, e1 := strconv.ParseInt(parts[1], 10, 64)
	g, e2 := strconv.ParseInt(parts[2], 10, 64)
	if e1 != nil || e2 != nil || r <= 0 || g <= 0 {
		return invalid("区服区间的大区或区服组 ID 无效")
	}
	bounds := strings.Split(parts[3], "~")
	if len(bounds) != 2 || !digitsOnlyRe.MatchString(bounds[0]) || !digitsOnlyRe.MatchString(bounds[1]) {
		return invalid("区服区间起止服必须为非负整数")
	}
	from, e3 := strconv.ParseUint(bounds[0], 10, 64)
	to, e4 := strconv.ParseUint(bounds[1], 10, 64)
	if e3 != nil || e4 != nil {
		return invalid("区服区间起止服超出范围")
	}
	if from > to {
		return invalid("区服区间起始服不能大于结束服")
	}
	return ServerRange{Env: parts[0], RegionID: r, ServerGroupID: g, From: from, To: to}, nil
}

func formatFallbackServerName(serverID string) string {
	if digitsOnlyRe.MatchString(serverID) {
		return serverID + "服"
	}
	return serverID
}

func compareServerIDNatural(a, b string) int {
	aOK := digitsOnlyRe.MatchString(a)
	bOK := digitsOnlyRe.MatchString(b)
	if aOK && bOK {
		aNum, _ := strconv.ParseUint(a, 10, 64)
		bNum, _ := strconv.ParseUint(b, 10, 64)
		if aNum != bNum {
			if aNum < bNum {
				return -1
			}
			return 1
		}
	} else if aOK != bOK {
		if aOK {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func (f Filter) ValidateServers(cache *meta.Cache) error {
	if len(f.ServerIDs) > MaxSliceFilterItems || len(f.ServerRanges) > MaxSliceFilterItems {
		return badReq("区服筛选条件过多")
	}
	for _, raw := range f.ServerIDs {
		key, exact, err := ParseServerKey(raw)
		if err != nil {
			return err
		}
		if exact && (!f.includesEnv(key.Env) || !f.Scope.Allows(key.RegionID, key.ServerGroupID) || !cache.ValidServerGroup(f.GameID, key.RegionID, key.ServerGroupID, key.Env)) {
			return ErrForbidden
		}
	}
	for _, raw := range f.ServerRanges {
		rng, err := ParseServerRange(raw)
		if err != nil {
			return err
		}
		if !f.includesEnv(rng.Env) || !f.Scope.Allows(rng.RegionID, rng.ServerGroupID) || !cache.ValidServerGroup(f.GameID, rng.RegionID, rng.ServerGroupID, rng.Env) {
			return ErrForbidden
		}
	}
	return nil
}

func (f Filter) includesEnv(env string) bool {
	return f.Env == "" || f.Env == "all" || f.Env == env
}

// 同一个包的 prod 和 test 可以属于不同组，不能把环境和渠道分别取并集。
func (f Filter) appIDs(env string, key *ServerIdentity) []string {
	var ids []string
	for _, b := range f.Bindings {
		if b.GameID != f.GameID || b.Env != env || b.AppID <= 0 || !f.Scope.Allows(b.RegionID, b.GroupID) {
			continue
		}
		if key != nil && (b.RegionID != key.RegionID || b.GroupID != key.ServerGroupID) {
			continue
		}
		ids = append(ids, strconv.FormatInt(b.AppID, 10))
	}
	return ids
}

// 所有表达式均来自服务端固定的事实表、聚合状态和查询别名。
func scopeColumns(serverCol string) (env, app string) {
	switch serverCol {
	case "original_server_id":
		return "env", "channel_app_id"
	case "a.original_server_id", "o.original_server_id":
		return serverCol[:2] + "env", serverCol[:2] + "channel_app_id"
	case "r_orig_srv":
		return "env", "r_ch_id"
	case "first_srv":
		return "env", "first_ch"
	case "argMinMerge(first_server_id)":
		return "env", "argMinMerge(first_channel_app_id)"
	case "argMinMerge(first_pay_server_id)":
		return "env", "argMinMerge(first_pay_channel_app_id)"
	case "argMaxMerge(original_server_id)":
		return "env", "argMaxMerge(channel_app_id)"
	default:
		return "", ""
	}
}

func (f Filter) ScopeClause(serverCol string) string {
	if !f.Scope.Restricted() {
		return "1"
	}
	if f.GameID <= 0 || f.Scope.GameID != f.GameID {
		return "0"
	}
	if serverCol == "" || serverCol == "server_id" {
		return f.Scope.ServerPredicate()
	}
	env, app := scopeColumns(serverCol)
	if app == "" {
		return "0"
	}
	var clauses []string
	for _, e := range []string{"prod", "test"} {
		if !f.includesEnv(e) {
			continue
		}
		if ids := f.appIDs(e, nil); len(ids) > 0 {
			clauses = append(clauses, fmt.Sprintf("(%s = '%s' AND %s IN (%s))", env, e, app, strings.Join(ids, ",")))
		}
	}
	if len(clauses) == 0 {
		return "0"
	}
	return "(" + strings.Join(clauses, " OR ") + ")"
}

// ServerClause 只收窄查询，不能替代独立的 ScopeClause。服号经十六进制编码或整数校验后才进入 SQL。
func (f Filter) ServerClause(serverCol string) string {
	if len(f.ServerIDs) == 0 && len(f.ServerRanges) == 0 {
		return "1"
	}
	var clauses []string
	for _, raw := range f.ServerIDs {
		s, exact, err := ParseServerKey(raw)
		if err != nil {
			return "0"
		}
		id := fmt.Sprintf("unhex('%x')", s.ServerID)
		if !exact {
			clauses = append(clauses, serverCol+" = "+id)
			continue
		}
		if !f.includesEnv(s.Env) || !f.Scope.Allows(s.RegionID, s.ServerGroupID) {
			continue
		}
		if serverCol == "server_id" {
			clauses = append(clauses, fmt.Sprintf("(env = '%s' AND region_id = %d AND server_group_id = %d AND server_id = %s)", s.Env, s.RegionID, s.ServerGroupID, id))
		} else if ids := f.appIDs(s.Env, &s); len(ids) > 0 {
			env, app := scopeColumns(serverCol)
			if app == "" {
				return "0"
			}
			clauses = append(clauses, fmt.Sprintf("(%s = '%s' AND %s IN (%s) AND %s = %s)", env, s.Env, app, strings.Join(ids, ","), serverCol, id))
		}
	}
	for _, raw := range f.ServerRanges {
		r, err := ParseServerRange(raw)
		if err != nil {
			return "0"
		}
		if !f.includesEnv(r.Env) || !f.Scope.Allows(r.RegionID, r.ServerGroupID) {
			continue
		}
		rangePred := fmt.Sprintf("match(%s, '^[0-9]+$') AND toUInt64OrZero(%s) >= %d AND toUInt64OrZero(%s) <= %d", serverCol, serverCol, r.From, serverCol, r.To)
		if serverCol == "server_id" {
			clauses = append(clauses, fmt.Sprintf("(env = '%s' AND region_id = %d AND server_group_id = %d AND %s)", r.Env, r.RegionID, r.ServerGroupID, rangePred))
		} else if ids := f.appIDs(r.Env, &ServerIdentity{Env: r.Env, RegionID: r.RegionID, ServerGroupID: r.ServerGroupID}); len(ids) > 0 {
			env, app := scopeColumns(serverCol)
			if app == "" {
				return "0"
			}
			clauses = append(clauses, fmt.Sprintf("(%s = '%s' AND %s IN (%s) AND %s)", env, r.Env, app, strings.Join(ids, ","), rangePred))
		}
	}
	if len(clauses) == 0 {
		return "0"
	}
	return "(" + strings.Join(clauses, " OR ") + ")"
}

func (f Filter) appendServerFilter(clauses []string, args []any, col string) ([]string, []any) {
	if len(f.ServerRanges) > 0 {
		return append(clauses, f.ServerClause(col)), args
	}
	for _, id := range f.ServerIDs {
		if strings.HasPrefix(id, "@srv:") {
			return append(clauses, f.ServerClause(col)), args
		}
	}
	return appendStringSliceFilter(clauses, args, col, "srv", f.ServerIDs)
}

// 区服组节点 ID 全局唯一。先归组再聚合，避免先按渠道包截断榜单或把同组多个包重复计服。
func (f Filter) groupExpr(envCol, appCol string) string {
	expr := "toInt64(0)"
	for _, env := range []string{"prod", "test"} {
		if !f.includesEnv(env) {
			continue
		}
		var apps, groups []string
		for _, b := range f.Bindings {
			if b.GameID != f.GameID || b.Env != env || !f.Scope.Allows(b.RegionID, b.GroupID) {
				continue
			}
			apps = append(apps, strconv.FormatInt(b.AppID, 10))
			groups = append(groups, strconv.FormatInt(b.GroupID, 10))
		}
		if len(apps) > 0 {
			expr = fmt.Sprintf("if(%s = '%s', transform(%s, CAST([%s], 'Array(Int64)'), CAST([%s], 'Array(Int64)'), toInt64(0)), %s)", envCol, env, appCol, strings.Join(apps, ","), strings.Join(groups, ","), expr)
		}
	}
	return expr
}

func (f Filter) withRegion(id ServerIdentity) ServerIdentity {
	for _, b := range f.Bindings {
		if b.GameID == f.GameID && b.GroupID == id.ServerGroupID && b.Env == id.Env {
			id.RegionID = b.RegionID
			break
		}
	}
	return id
}

// 滚服既可能换服号，也可能从一个组的 1 服转到另一个组的 1 服。
func (f Filter) changedServer(serverCol, envCol, appCol string) string {
	return fmt.Sprintf("(%s != fs.first_srv OR %s != %s)", serverCol, f.groupExpr(envCol, appCol), f.groupExpr("fs.env", "fs.first_ch"))
}
