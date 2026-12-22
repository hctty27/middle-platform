// Package sqlguard 提供 ClickHouse 语义只读视图的 6 道 SQL 安全闸门与强制租户隔离重写。
package sqlguard

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// ErrSQLRejected 表示 AI 生成的 SQL 未通过只读安全校验。
var ErrSQLRejected = errors.New("SQL 未通过安全校验")

// AllowedViews 限定 AI 仅可查询 4 张干净的语义只读视图。
var AllowedViews = []string{
	"v_roles",
	"v_orders",
	"v_daily_activity",
	"v_server_open",
}

var allowedViewSet = map[string]bool{
	"v_roles":          true,
	"v_orders":         true,
	"v_daily_activity": true,
	"v_server_open":    true,
}

// Scope 定义本次 SQL 执行的数据库与强制租户隔离范围。
type Scope struct {
	Database       string
	GameID         int64
	AllowedGameIDs []int64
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
	return p == strings.ToLower(scopeDB) || p == "sdk_ops_analytics"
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

// extractCTENames 识别顶层及子查询中的 WITH cte AS (...) 名称集合。
func extractCTENames(toks []token) map[string]bool {
	ctes := map[string]bool{}
	n := len(toks)
	for i := 0; i < n; i++ {
		if toks[i].kind != tokWord || toks[i].upper != "WITH" {
			continue
		}
		depth := 0
		j := i + 1
		for j < n {
			// 解析 `name AS (...)`
			if depth == 0 && toks[j].kind == tokWord && j+2 < n &&
				toks[j+1].kind == tokWord && toks[j+1].upper == "AS" &&
				toks[j+2].kind == tokSymbol && toks[j+2].val == "(" {
				ctes[strings.ToLower(unquoteIdent(toks[j].val))] = true
				// 跳过括号内容
				j += 2
				p := 1
				j++
				for j < n && p > 0 {
					if toks[j].kind == tokSymbol {
						if toks[j].val == "(" {
							p++
						} else if toks[j].val == ")" {
							p--
						}
					}
					j++
				}
				if j < n && toks[j].kind == tokSymbol && toks[j].val == "," {
					j++
					continue
				}
				break
			}
			// 兼容 ClickHouse `WITH <expr> AS alias`
			if depth == 0 && toks[j].kind == tokWord && toks[j].upper == "SELECT" {
				break
			}
			if toks[j].kind == tokSymbol {
				if toks[j].val == "(" {
					depth++
				} else if toks[j].val == ")" {
					if depth == 0 {
						break
					}
					depth--
				} else if toks[j].val == "," && depth == 0 {
					j++
					continue
				}
			}
			j++
		}
	}
	return ctes
}

type rewriteSpan struct {
	start       int
	end         int
	replacement string
}

// ValidateAndRewrite 执行 Gate 1~4：词法只读校验、表名白名单、强制 game_id 重写与外层 LIMIT 包裹。
// 返回用于执行（含 limit+1 探测截断）和展示（精确 limit）的 SQL。
func ValidateAndRewrite(rawSQL string, scope Scope, maxRows int) (executedSQL string, displaySQL string, err error) {
	if !isAllowedGameID(scope) {
		return "", "", reject("未授权的游戏 ID")
	}
	db := strings.TrimSpace(scope.Database)
	if db == "" {
		db = "sdk_ops_analytics"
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

	// Gate 2 & Gate 3: 识别 CTE，校验所有 FROM / JOIN 目标，并构造强制 game_id 重写片段
	ctes := extractCTENames(toks)
	var spans []rewriteSpan
	n := len(toks)
	foundViewRef := 0

	for i := 0; i < n; i++ {
		if toks[i].kind != tokWord {
			continue
		}
		if toks[i].upper != "FROM" && toks[i].upper != "JOIN" {
			continue
		}
		targetIdx := i + 1
		if targetIdx >= n {
			return "", "", reject("%s 后缺少表名或子查询", toks[i].upper)
		}
		// 跳过子查询
		if toks[targetIdx].kind == tokSymbol && toks[targetIdx].val == "(" {
			continue
		}
		// 兼容旧式逗号连接（如 FROM v_roles r, v_orders o）
		for targetIdx < n {
			if toks[targetIdx].kind == tokSymbol && toks[targetIdx].val == "(" {
				break
			}
			if toks[targetIdx].kind != tokWord {
				return "", "", reject("非法的 %s 目标: %s", toks[i].upper, toks[targetIdx].val)
			}
			firstName := toks[targetIdx].val
			spanStart := toks[targetIdx].start
			spanEnd := toks[targetIdx].end
			afterIdx := targetIdx + 1
			viewName := strings.ToLower(unquoteIdent(firstName))

			// 处理 db.table 形式
			if afterIdx+1 < n && toks[afterIdx].kind == tokSymbol && toks[afterIdx].val == "." && toks[afterIdx+1].kind == tokWord {
				dbPrefix := firstName
				if !isAllowedDBPrefix(dbPrefix, db) {
					return "", "", reject("禁止访问非授权数据库 %s", dbPrefix)
				}
				viewName = strings.ToLower(unquoteIdent(toks[afterIdx+1].val))
				spanEnd = toks[afterIdx+1].end
				afterIdx += 2
			}

			// 表函数调用兜底拦截（如 FROM unknown_func(...)）
			if afterIdx < n && toks[afterIdx].kind == tokSymbol && toks[afterIdx].val == "(" {
				return "", "", reject("禁止在 %s/%s 中调用表函数 %s()", toks[i].upper, "JOIN", viewName)
			}

			if ctes[viewName] {
				// CTE 引用直接放行
			} else if allowedViewSet[viewName] {
				foundViewRef++
				// 判断是否已有显式别名（AS alias 或 alias）
				alias := viewName
				if afterIdx < n && toks[afterIdx].kind == tokWord {
					if toks[afterIdx].upper == "AS" && afterIdx+1 < n && toks[afterIdx+1].kind == tokWord {
						alias = toks[afterIdx+1].val
						spanEnd = toks[afterIdx+1].end
						afterIdx += 2
					} else if !aliasStopKeywords[toks[afterIdx].upper] {
						alias = toks[afterIdx].val
						spanEnd = toks[afterIdx].end
						afterIdx++
					}
				}
				repl := fmt.Sprintf("(SELECT * FROM %s.%s WHERE game_id = %d) AS %s", db, viewName, scope.GameID, alias)
				spans = append(spans, rewriteSpan{start: spanStart, end: spanEnd, replacement: repl})
			} else {
				return "", "", reject("仅允许查询语义只读视图（%s），拒绝访问 %s", strings.Join(AllowedViews, ", "), viewName)
			}

			// 只有 FROM 后紧跟逗号才继续检查下一张表
			if toks[i].upper == "FROM" && afterIdx < n && toks[afterIdx].kind == tokSymbol && toks[afterIdx].val == "," {
				targetIdx = afterIdx + 1
				continue
			}
			break
		}
	}

	if foundViewRef == 0 && len(ctes) == 0 {
		// 允许无表常量 SELECT 1，但不允许访问未知对象
	}

	// 应用无注释的干净文本：从原始 trimmed 重写（去掉末尾分号）
	cleanEnd := toks[len(toks)-1].end
	var b strings.Builder
	cursor := 0
	for _, sp := range spans {
		if sp.start < cursor {
			continue
		}
		b.WriteString(trimmed[cursor:sp.start])
		b.WriteString(sp.replacement)
		cursor = sp.end
	}
	if cursor < cleanEnd {
		b.WriteString(trimmed[cursor:cleanEnd])
	}
	rewritten := strings.TrimSpace(b.String())

	// Gate 4: 外层强制 LIMIT 包裹（避免内层未限制或恶意超大 LIMIT）
	displaySQL = fmt.Sprintf("SELECT * FROM (\n%s\n) AS _ai_res LIMIT %s", rewritten, strconv.Itoa(maxRows))
	executedSQL = fmt.Sprintf("SELECT * FROM (\n%s\n) AS _ai_res LIMIT %s", rewritten, strconv.Itoa(maxRows+1))
	return executedSQL, displaySQL, nil
}
