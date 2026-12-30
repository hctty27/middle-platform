// Package sqlguard 提供 ClickHouse 语义只读视图的 6 道 SQL 安全闸门与强制租户隔离重写。
package sqlguard

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"hitall.com/middle-platform/analytics-service/internal/auth"
	"hitall.com/middle-platform/analytics-service/internal/meta"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

// ErrSQLRejected 表示 AI 生成的 SQL 未通过只读安全校验。
var ErrSQLRejected = errors.New("SQL 未通过安全校验")

// AllowedViews 限定 AI 默认仅可查询 4 张核心语义只读视图。
var AllowedViews = []string{
	"v_roles",
	"v_orders",
	"v_daily_activity",
	"v_server_open",
}

// OptionalViews 列出可选扩展语义视图，存在且可读时自动加入执行器白名单。
var OptionalViews = []string{
	"v_server_online",
}

func makeAllowedViewSet(views []string) map[string]bool {
	m := make(map[string]bool, len(views))
	for _, v := range views {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" {
			m[v] = true
		}
	}
	return m
}

// Scope 定义本次 SQL 执行的数据库与强制租户隔离范围。
type Scope struct {
	Bindings       []meta.ChannelBinding `json:"-"`
	ChannelAppIDs  []int64
	ServerIDs      []string
	ServerRanges   []string
	DataScope      auth.DataScope
	MinDate        string
	Env            string
	Database       string
	GameID         int64
	AllowedGameIDs []int64
}

func validMinDate(raw string) bool {
	if raw == "" {
		return true
	}
	t, err := time.Parse("2006-01-02", raw)
	return err == nil && t.Format("2006-01-02") == raw
}

// 只拼接已验证的视图名、整数、日期和编码后的服务器标识。每个 JOIN 和 CTE 源单独过滤。
func (scope Scope) viewSQL(db, view string) (string, error) {
	body := fmt.Sprintf("SELECT * FROM %s.%s WHERE game_id = %d", db, view, scope.GameID)
	switch scope.Env {
	case "prod", "test":
		body += " AND env = '" + scope.Env + "'"
	case "all":
		body += " AND env IN ('prod','test')"
	case "":
	default:
		return "", reject("无效的环境")
	}
	if scope.MinDate != "" {
		if !validMinDate(scope.MinDate) {
			return "", reject("无效的最小查询日期")
		}
		switch view {
		case "v_daily_activity", "v_server_online":
			body += " AND stat_date >= toDate('" + scope.MinDate + "')"
		case "v_orders":
			body += " AND paid_date >= toDate('" + scope.MinDate + "')"
		case "v_roles":
			body += " AND created_date >= toDate('" + scope.MinDate + "')"
		}
	}
	column := "original_server_id"
	if view == "v_server_open" || view == "v_server_online" {
		column = ""
	}
	f := query.Filter{GameID: scope.GameID, Env: scope.Env, Scope: scope.DataScope, Bindings: scope.Bindings, ServerIDs: scope.ServerIDs, ServerRanges: scope.ServerRanges}
	if scope.DataScope.Restricted() {
		body += " AND " + f.ScopeClause(column)
	}
	if column != "" && len(scope.ChannelAppIDs) > 0 {
		values := make([]string, len(scope.ChannelAppIDs))
		for i, id := range scope.ChannelAppIDs {
			if id <= 0 {
				return "", reject("渠道包 ID 无效")
			}
			values[i] = strconv.FormatInt(id, 10)
		}
		body += " AND channel_app_id IN (" + strings.Join(values, ",") + ")"
	}
	if len(scope.ServerIDs) > 0 || len(scope.ServerRanges) > 0 {
		if column == "" {
			column = "server_id"
		}
		for _, id := range scope.ServerIDs {
			if _, _, err := query.ParseServerKey(id); err != nil {
				return "", reject("区服 ID 无效")
			}
		}
		for _, rng := range scope.ServerRanges {
			if _, err := query.ParseServerRange(rng); err != nil {
				return "", reject("区服区间无效")
			}
		}
		body += " AND " + f.ServerClause(column)
	}
	return body, nil
}

var forbiddenKeywords = map[string]bool{
	"INSERT":   true,
	"ALTER":    true,
	"DROP":     true,
	"TRUNCATE": true,
	"CREATE":   true,
	"ATTACH":   true,
	"DETACH":   true,
	"RENAME":   true,
	"OPTIMIZE": true,
	"SYSTEM":   true,
	"GRANT":    true,
	"REVOKE":   true,
	"KILL":     true,
	"SET":      true,
	"USE":      true,
	"SHOW":     true,
	"DESCRIBE": true,
	"DESC":     false, // 允许 ORDER BY ... DESC；单独在首词禁止
	"EXPLAIN":  true,
	"OUTFILE":  true,
	"INTO":     true,
	"FORMAT":   true,
	"SETTINGS": true,
	"REPLACE":  false, // 允许字符串/函数名 REPLACE，不盲目禁词；结合表函数与首词拦截
}

var forbiddenTableFunctions = map[string]bool{
	"url":                true,
	"remote":             true,
	"remotesecure":       true,
	"file":               true,
	"hdfs":               true,
	"s3":                 true,
	"s3cluster":          true,
	"mysql":              true,
	"postgresql":         true,
	"odbc":               true,
	"jdbc":               true,
	"sqlite":             true,
	"mongodb":            true,
	"redis":              true,
	"input":              true,
	"generaterandom":     true,
	"cluster":            true,
	"clusterallreplicas": true,
	"dictionary":         true,
	"dictget":            true,
	"numbers":            true,
	"zeros":              true,
	"view":               true,
	"merge":              true,
	"executable":         true,
}

var aliasStopKeywords = map[string]bool{
	"WHERE":     true,
	"JOIN":      true,
	"INNER":     true,
	"LEFT":      true,
	"RIGHT":     true,
	"FULL":      true,
	"CROSS":     true,
	"ANY":       true,
	"ALL":       true,
	"GLOBAL":    true,
	"ON":        true,
	"USING":     true,
	"PREWHERE":  true,
	"GROUP":     true,
	"ORDER":     true,
	"HAVING":    true,
	"LIMIT":     true,
	"OFFSET":    true,
	"UNION":     true,
	"EXCEPT":    true,
	"INTERSECT": true,
	"WINDOW":    true,
	"QUALIFY":   true,
	"ARRAY":     true,
	"FINAL":     true,
}

type tokKind int

const (
	tokWord tokKind = iota
	tokString
	tokSymbol
)

type token struct {
	kind  tokKind
	val   string // 原始文本（去除注释）
	upper string // 仅对 tokWord 有意义
	start int
	end   int
}

func reject(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrSQLRejected}, args...)...)
}

// tokenize 对 SQL 做安全词法切分，跳过 -- 和 /* */ 注释，保留字符串/反引号/双引号边界。
func tokenize(sql string) ([]token, error) {
	var toks []token
	n := len(sql)
	i := 0
	for i < n {
		ch := sql[i]
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		// 单行注释 --
		if ch == '-' && i+1 < n && sql[i+1] == '-' {
			i += 2
			for i < n && sql[i] != '\n' {
				i++
			}
			continue
		}
		// 井号注释 #
		if ch == '#' {
			i++
			for i < n && sql[i] != '\n' {
				i++
			}
			continue
		}
		// 块注释 /* ... */
		if ch == '/' && i+1 < n && sql[i+1] == '*' {
			i += 2
			closed := false
			for i+1 < n {
				if sql[i] == '*' && sql[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, reject("存在未闭合的块注释")
			}
			continue
		}
		// 单引号字符串 '...'（支持 '' 和 \' 转义）
		if ch == '\'' {
			start := i
			i++
			closed := false
			for i < n {
				if sql[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if sql[i] == '\'' {
					if i+1 < n && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, reject("存在未闭合的字符串字面量")
			}
			toks = append(toks, token{kind: tokString, val: sql[start:i], start: start, end: i})
			continue
		}
		// 反引号 / 双引号标识符
		if ch == '`' || ch == '"' {
			quote := ch
			start := i
			i++
			closed := false
			for i < n {
				if sql[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if sql[i] == quote {
					if i+1 < n && sql[i+1] == quote {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, reject("存在未闭合的引号标识符")
			}
			raw := sql[start:i]
			inner := raw[1 : len(raw)-1]
			toks = append(toks, token{kind: tokWord, val: raw, upper: strings.ToUpper(inner), start: start, end: i})
			continue
		}
		// 单词 / 标识符 / 数字
		if isWordStart(ch) {
			start := i
			i++
			for i < n && isWordPart(sql[i]) {
				i++
			}
			raw := sql[start:i]
			toks = append(toks, token{kind: tokWord, val: raw, upper: strings.ToUpper(raw), start: start, end: i})
			continue
		}
		toks = append(toks, token{kind: tokSymbol, val: string(ch), start: i, end: i + 1})
		i++
	}
	return toks, nil
}

func isWordStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_' || (ch >= '0' && ch <= '9')
}

func isWordPart(ch byte) bool {
	return isWordStart(ch)
}

func unquoteIdent(val string) string {
	if len(val) >= 2 && ((val[0] == '`' && val[len(val)-1] == '`') || (val[0] == '"' && val[len(val)-1] == '"')) {
		return val[1 : len(val)-1]
	}
	return val
}

func isAllowedDBPrefix(prefix, scopeDB string) bool {
	p := strings.ToLower(unquoteIdent(prefix))
	return p == strings.ToLower(scopeDB)
}

func isAllowedGameID(scope Scope) bool {
	if scope.GameID <= 0 {
		return false
	}
	if len(scope.AllowedGameIDs) == 0 {
		return true
	}
	for _, id := range scope.AllowedGameIDs {
		if id == scope.GameID {
			return true
		}
	}
	return false
}

// 只接受顶层、顺序定义的非递归 CTE。把已校验的定义展开为子查询，
// 不依赖数据库对同名物理表、嵌套 WITH 或 UNION 分支的名称解析规则。
func rewriteQuery(sql string, toks []token, db string, scope Scope, views []string, viewSet map[string]bool) (string, error) {
	ctes := make(map[string]string)
	if toks[0].upper == "WITH" {
		toks = toks[1:]
		for {
			if len(toks) < 5 || toks[0].kind != tokWord || toks[1].upper != "AS" || toks[2].val != "(" || toks[3].upper != "SELECT" {
				return "", reject("WITH 仅支持 name AS (SELECT ...) 形式")
			}
			name := toks[0].val
			if name != unquoteIdent(name) || viewSet[strings.ToLower(name)] || ctes[name] != "" {
				return "", reject("CTE 名称重复、带引号或与语义视图冲突")
			}
			i, depth := 3, 1
			for ; i < len(toks); i++ {
				switch toks[i].val {
				case "(":
					depth++
				case ")":
					depth--
				}
				if depth == 0 {
					break
				}
			}
			if i+1 >= len(toks) {
				return "", reject("CTE 缺少结束括号或主查询")
			}
			body, err := rewriteSelect(sql, toks[3:i], db, scope, ctes, views, viewSet)
			if err != nil {
				return "", err
			}
			ctes[name] = body
			toks = toks[i+1:]
			if toks[0].val != "," {
				break
			}
			toks = toks[1:]
		}
	}
	return rewriteSelect(sql, toks, db, scope, ctes, views, viewSet)
}

func rewriteSelect(sql string, toks []token, db string, scope Scope, ctes map[string]string, views []string, viewSet map[string]bool) (string, error) {
	if len(toks) == 0 || toks[0].upper != "SELECT" {
		return "", reject("缺少 SELECT 查询")
	}
	var b strings.Builder
	cursor := toks[0].start
	inFrom := []bool{false}
	for i, tk := range toks {
		depth := len(inFrom) - 1
		switch tk.val {
		case "(":
			inFrom = append(inFrom, false)
			continue
		case ")":
			if depth == 0 {
				return "", reject("括号不匹配")
			}
			inFrom = inFrom[:depth]
			continue
		case ",":
			if inFrom[depth] {
				return "", reject("多表查询请使用显式 JOIN")
			}
		}
		if tk.kind == tokWord && tk.val != unquoteIdent(tk.val) {
			continue
		}
		switch tk.upper {
		case "WITH":
			return "", reject("不支持嵌套 WITH")
		case "IN":
			if i+1 >= len(toks) || toks[i+1].val != "(" {
				return "", reject("IN 仅支持括号列表或子查询")
			}
		case "WHERE", "PREWHERE", "GROUP", "ORDER", "LIMIT", "HAVING", "UNION", "EXCEPT", "INTERSECT", "QUALIFY", "WINDOW":
			inFrom[depth] = false
		case "FROM", "JOIN":
			inFrom[depth] = true
			j := i + 1
			if j >= len(toks) {
				return "", reject("缺少表名")
			}
			if toks[j].val == "(" {
				if j+1 >= len(toks) || toks[j+1].upper != "SELECT" {
					return "", reject("表子查询必须以 SELECT 开头")
				}
				continue
			}
			start := toks[j].start
			qualified := j+1 < len(toks) && toks[j+1].val == "."
			if qualified {
				if !isAllowedDBPrefix(toks[j].val, db) {
					return "", reject("禁止访问非授权数据库")
				}
				j += 2
			}
			if j >= len(toks) || toks[j].kind != tokWord || start < cursor {
				return "", reject("无法识别表引用")
			}
			name := toks[j].val
			view := strings.ToLower(unquoteIdent(name))
			var body string
			if viewSet[view] {
				var err error
				body, err = scope.viewSQL(db, view)
				if err != nil {
					return "", err
				}
			} else if !qualified && ctes[name] != "" {
				body = ctes[name]
			} else {
				return "", reject("仅允许查询语义只读视图（%s）", strings.Join(views, ", "))
			}
			if j+1 < len(toks) && (toks[j+1].val == "(" || toks[j+1].val == ".") {
				return "", reject("不支持表函数或多级表名")
			}
			alias := name
			if j+1 < len(toks) && toks[j+1].kind == tokWord && !aliasStopKeywords[toks[j+1].upper] {
				j++
				if toks[j].upper == "AS" {
					j++
				}
				if j >= len(toks) || toks[j].kind != tokWord {
					return "", reject("缺少表别名")
				}
				alias = toks[j].val
			}
			b.WriteString(sql[cursor:start])
			fmt.Fprintf(&b, "(%s) AS %s", body, alias)
			if b.Len() > 65536 {
				return "", reject("CTE 展开后过长")
			}
			cursor = toks[j].end
		}
	}
	if len(inFrom) != 1 {
		return "", reject("括号不匹配")
	}
	b.WriteString(sql[cursor:toks[len(toks)-1].end])
	return b.String(), nil
}

// ValidateAndRewrite 执行 Gate 1~4：词法只读校验、默认 4 视图白名单、强制 game_id 重写与外层 LIMIT 包裹。
func ValidateAndRewrite(rawSQL string, scope Scope, maxRows int) (executedSQL string, displaySQL string, err error) {
	return ValidateAndRewriteWithViews(rawSQL, scope, maxRows, AllowedViews)
}

// ValidateAndRewriteWithViews 允许按显式视图白名单执行 Gate 1~4 校验与重写。
func ValidateAndRewriteWithViews(rawSQL string, scope Scope, maxRows int, views []string) (executedSQL string, displaySQL string, err error) {
	if len(views) == 0 {
		views = AllowedViews
	}
	viewSet := makeAllowedViewSet(views)
	if !isAllowedGameID(scope) || scope.DataScope.Restricted() && scope.DataScope.GameID != scope.GameID {
		return "", "", reject("未授权的游戏 ID")
	}
	if !validMinDate(scope.MinDate) {
		return "", "", reject("无效的最小查询日期")
	}
	db := strings.TrimSpace(scope.Database)
	if db == "" {
		db = "ops_analytics"
	}
	if maxRows <= 0 {
		maxRows = 500
	}
	trimmed := strings.TrimSpace(rawSQL)
	if trimmed == "" {
		return "", "", reject("SQL 不能为空")
	}
	if len(trimmed) > 8192 {
		return "", "", reject("SQL 长度超出限制（最大 8192 字符）")
	}

	toks, err := tokenize(trimmed)
	if err != nil {
		return "", "", err
	}
	if len(toks) == 0 {
		return "", "", reject("SQL 不能为空")
	}

	// Gate 1: 剥离至多一个末尾分号，禁止多语句
	if toks[len(toks)-1].kind == tokSymbol && toks[len(toks)-1].val == ";" {
		toks = toks[:len(toks)-1]
	}
	if len(toks) == 0 {
		return "", "", reject("SQL 不能为空")
	}
	for _, tk := range toks {
		if tk.kind == tokSymbol && tk.val == ";" {
			return "", "", reject("禁止执行多条 SQL 语句")
		}
	}
	if toks[0].kind != tokWord || (toks[0].upper != "SELECT" && toks[0].upper != "WITH") {
		return "", "", reject("仅允许执行 SELECT 或 WITH ... SELECT 只读查询")
	}

	// 禁止写/控制关键字与危险表函数
	for idx, tk := range toks {
		if tk.kind != tokWord {
			continue
		}
		if forbiddenKeywords[tk.upper] {
			return "", "", reject("禁止使用关键字 %s", tk.upper)
		}
		lower := strings.ToLower(unquoteIdent(tk.val))
		if lower == "system" || lower == "information_schema" {
			if idx+1 < len(toks) && toks[idx+1].kind == tokSymbol && toks[idx+1].val == "." {
				return "", "", reject("禁止访问系统库 %s", lower)
			}
		}
		if forbiddenTableFunctions[lower] && idx+1 < len(toks) && toks[idx+1].kind == tokSymbol && toks[idx+1].val == "(" {
			return "", "", reject("禁止调用危险或外部表函数 %s()", lower)
		}
	}

	// 仅保留词法解析实际检查过的内容，避免数据库重新解释注释。
	clean := []byte(trimmed)
	cursor := 0
	for _, tk := range toks {
		for i := cursor; i < tk.start; i++ {
			clean[i] = ' '
		}
		cursor = tk.end
	}
	rewritten, err := rewriteQuery(string(clean), toks, db, scope, views, viewSet)
	if err != nil {
		return "", "", err
	}

	// Gate 4: 外层强制 LIMIT 包裹（避免内层未限制或恶意超大 LIMIT）
	displaySQL = fmt.Sprintf("SELECT * FROM (\n%s\n) AS _ai_res LIMIT %s", rewritten, strconv.Itoa(maxRows))
	executedSQL = fmt.Sprintf("SELECT * FROM (\n%s\n) AS _ai_res LIMIT %s", rewritten, strconv.Itoa(maxRows+1))
	return executedSQL, displaySQL, nil
}
