package auth

import (
	"encoding/json"
	"time"
	_ "time/tzdata"
)

const (
	DefaultMaxLookbackDays = 45
	MaxAllowedLookbackDays = 3650
)

var shanghaiLoc = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

func IntPtr(v int) *int { return &v }

func CloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func ValidLookbackDays(days *int) bool {
	return days == nil || (*days >= 1 && *days <= MaxAllowedLookbackDays)
}

// StricterLookback 返回两个可查天数上限中更严格（更小）的一个；nil 表示不限。
func StricterLookback(a, b *int) *int {
	if a == nil || *a <= 0 {
		if b == nil || *b <= 0 {
			return nil
		}
		return CloneIntPtr(b)
	}
	if b == nil || *b <= 0 {
		return CloneIntPtr(a)
	}
	if *a <= *b {
		return CloneIntPtr(a)
	}
	return CloneIntPtr(b)
}

// MinQueryDateForDays 按 Asia/Shanghai 计算最近 days 天（含今日）的最早可查日期 YYYY-MM-DD。
func MinQueryDateForDays(days *int, now time.Time) (string, int, bool) {
	if days == nil || *days <= 0 {
		return "", 0, false
	}
	n := *days
	today := now.In(shanghaiLoc)
	return today.AddDate(0, 0, -(n - 1)).Format("2006-01-02"), n, true
}

// MaxLookbackDays 返回主体的可查数据天数上限；nil 表示不限（超管、HMAC 及历史全局 Key）。
func (p Principal) MaxLookbackDays() *int {
	if p.User == nil || p.User.Role == SuperAdmin || p.User.MaxLookbackDays == nil || *p.User.MaxLookbackDays <= 0 {
		return nil
	}
	return CloneIntPtr(p.User.MaxLookbackDays)
}

// MinQueryDate 返回主体在当前上海时间下最早可查日期 YYYY-MM-DD、天数上限及是否受限。
func (p Principal) MinQueryDate(now time.Time) (string, int, bool) {
	return MinQueryDateForDays(p.MaxLookbackDays(), now)
}

// UnmarshalJSON 区分调用方是否显式传入了 max_lookback_days / expires_at 字段，避免旧前端静默清空限制。
func (g *Grant) UnmarshalJSON(data []byte) error {
	type alias Grant
	var aux alias
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*g = Grant(aux)
	_, g.MaxLookbackDaysSet = raw["max_lookback_days"]
	_, g.ExpiresAtSet = raw["expires_at"]
	return nil
}

func CloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func StringPtr(v string) *string { return &v }

// ValidExpiresAt 校验账号有效截止日期格式；nil 表示永久有效，非 nil 须为合法的 YYYY-MM-DD。
func ValidExpiresAt(date *string) bool {
	if date == nil {
		return true
	}
	raw := *date
	if len(raw) != 10 {
		return false
	}
	parsed, err := time.Parse("2006-01-02", raw)
	return err == nil && parsed.Format("2006-01-02") == raw
}

// IsDateExpired 按 Asia/Shanghai 自然日判定账号是否已过期；截止日期当天含当天有效。
func IsDateExpired(expiresAt *string, now time.Time) bool {
	if expiresAt == nil || *expiresAt == "" {
		return false
	}
	today := now.In(shanghaiLoc).Format("2006-01-02")
	return *expiresAt < today
}
