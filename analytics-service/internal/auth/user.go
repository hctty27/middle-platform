package auth

import (
	"slices"
	"strconv"
	"time"
)

const (
	SuperAdmin = "super_admin"
	Operator   = "operator"
	Viewer     = "viewer"

	FeatureQuery   = "query"
	FeatureMonitor = "monitor"
	FeatureChat    = "chat"
)

var allFeaturesOrder = []string{FeatureQuery, FeatureMonitor, FeatureChat}

func AllFeatures() []string { return append([]string(nil), allFeaturesOrder...) }

func validFeature(f string) bool {
	return f == FeatureQuery || f == FeatureMonitor || f == FeatureChat
}

// NormalizeFeatures 校验并按固定顺序去重功能模块权限（query/monitor/chat）。
func NormalizeFeatures(raw []string) ([]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	seen := make(map[string]bool, len(raw))
	for _, f := range raw {
		if !validFeature(f) {
			return nil, false
		}
		seen[f] = true
	}
	out := make([]string, 0, len(seen))
	for _, f := range allFeaturesOrder {
		if seen[f] {
			out = append(out, f)
		}
	}
	return out, true
}

// LegacyFeaturesForRole 在存量账号 feature_permissions_json 为 NULL 时按旧 role 兼容映射。
// 历史账号默认不自动开启 chat，避免敏感聊天记录无意放权。
func LegacyFeaturesForRole(role string) []string {
	switch role {
	case SuperAdmin:
		return AllFeatures()
	case Operator:
		return []string{FeatureQuery, FeatureMonitor}
	case Viewer:
		return []string{FeatureQuery}
	default:
		return []string{}
	}
}

// DeriveRoleFromFeatures 为兼容旧 role 列与索引，按监控能力推导非超管 role。
func DeriveRoleFromFeatures(features []string) string {
	if slices.Contains(features, FeatureMonitor) {
		return Operator
	}
	return Viewer
}

type User struct {
	DataScopes      []DataScope `json:"data_scopes"`
	MaxLookbackDays *int        `json:"max_lookback_days"`
	ExpiresAt       *string     `json:"expires_at"`
	Expired         bool        `json:"expired"`
	Features        []string    `json:"features"`
	ID              int64       `json:"id"`
	SSOUserID       int64       `json:"sso_user_id"`
	Username        string      `json:"username"`
	Name            string      `json:"name"`
	Avatar          string      `json:"avatar"`
	Status          string      `json:"status"`
	SSOStatus       string      `json:"sso_status"`
	Role            string      `json:"role"`
	AllGames        bool        `json:"all_games"`
	AllowedGameIDs  []int64     `json:"allowed_game_ids"`
	Permissions     []string    `json:"permissions"`
	LastLoginAt     string      `json:"last_login_at"`
	MCPKeyStatus    string      `json:"mcp_key_status"`
}

func subject(id int64) string { return "sso:" + strconv.FormatInt(id, 10) }

func (u User) principal() Principal {
	return Principal{Subject: subject(u.SSOUserID), DisplayName: u.Name, Roles: []string{u.Role}, AllowedGameIDs: u.AllowedGameIDs, User: &u}
}

func (u *User) applyRole() {
	u.applyRoleAt(time.Now())
}

func (u *User) applyRoleAt(now time.Time) {
	u.Permissions = []string{}
	if u.Role == SuperAdmin {
		u.ExpiresAt = nil
		u.Expired = false
	} else {
		u.Expired = IsDateExpired(u.ExpiresAt, now)
	}
	if u.Status != "active" || u.SSOStatus != "normal" || u.Expired || !validRole(u.Role) {
		u.Features = []string{}
		return
	}
	if u.Role == SuperAdmin {
		u.Features = AllFeatures()
		u.Permissions = []string{
			"dashboard.read", "report.export", "ai.use",
			"monitor.read", "monitor.manage", "raw.export",
			"chat.read",
			"users.manage", "mcp.manage",
		}
		return
	}
	if len(u.Features) == 0 {
		u.Features = LegacyFeaturesForRole(u.Role)
	} else if norm, ok := NormalizeFeatures(u.Features); ok {
		u.Features = norm
	} else {
		u.Features = []string{}
		return
	}
	for _, f := range u.Features {
		switch f {
		case FeatureQuery:
			u.Permissions = append(u.Permissions, "dashboard.read", "report.export", "ai.use")
		case FeatureMonitor:
			u.Permissions = append(u.Permissions, "monitor.read", "monitor.manage", "raw.export")
		case FeatureChat:
			u.Permissions = append(u.Permissions, "chat.read")
		}
	}
}

func validRole(role string) bool { return role == SuperAdmin || role == Operator || role == Viewer }

func (u User) Can(permission string) bool { return slices.Contains(u.Permissions, permission) }

type Grant struct {
	DataScopes         []DataScope `json:"data_scopes"`
	MaxLookbackDays    *int        `json:"max_lookback_days"`
	MaxLookbackDaysSet bool        `json:"-"`
	ExpiresAt          *string     `json:"expires_at"`
	ExpiresAtSet       bool        `json:"-"`
	Features           []string    `json:"features,omitempty"`
	Role               string      `json:"role"`
	AllGames           bool        `json:"all_games"`
	AllowedGameIDs     []int64     `json:"allowed_game_ids"`
}

type Preauth struct {
	SSOUserID   int64
	DisplayName string
	Grant       Grant
}

type Audit struct {
	ID          int64  `json:"id"`
	Actor       string `json:"actor"`
	Action      string `json:"action"`
	TargetSSOID int64  `json:"target_sso_id"`
	Detail      string `json:"detail"`
	CreatedAt   string `json:"created_at"`
}
