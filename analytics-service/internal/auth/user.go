package auth

import (
	"slices"
	"strconv"
)

const (
	SuperAdmin = "super_admin"
	Operator   = "operator"
	Viewer     = "viewer"
)

type User struct {
	DataScopes      []DataScope `json:"data_scopes"`
	MaxLookbackDays *int        `json:"max_lookback_days"`
	ID              int64       `json:"id"`
	SSOUserID      int64       `json:"sso_user_id"`
	Username       string      `json:"username"`
	Name           string      `json:"name"`
	Avatar         string      `json:"avatar"`
	Status         string      `json:"status"`
	SSOStatus      string      `json:"sso_status"`
	Role           string      `json:"role"`
	AllGames       bool        `json:"all_games"`
	AllowedGameIDs []int64     `json:"allowed_game_ids"`
	Permissions    []string    `json:"permissions"`
	LastLoginAt    string      `json:"last_login_at"`
	MCPKeyStatus   string      `json:"mcp_key_status"`
}

func subject(id int64) string { return "sso:" + strconv.FormatInt(id, 10) }

func (u User) principal() Principal {
	return Principal{Subject: subject(u.SSOUserID), DisplayName: u.Name, Roles: []string{u.Role}, AllowedGameIDs: u.AllowedGameIDs, User: &u}
}

func (u *User) applyRole() {
	u.Permissions = []string{}
	if u.Status != "active" || u.SSOStatus != "normal" || !validRole(u.Role) {
		return
	}
	// 保留历史角色编码，viewer 和 operator 共用完整查询能力。
	u.Permissions = append(u.Permissions, "dashboard.read", "monitor.read", "report.export", "ai.use")
	if u.Role == Operator || u.Role == SuperAdmin {
		u.Permissions = append(u.Permissions, "monitor.manage", "raw.export")
	}
	if u.Role == SuperAdmin {
		u.Permissions = append(u.Permissions, "users.manage", "mcp.manage", "channels.manage")
	}
}

func validRole(role string) bool { return role == SuperAdmin || role == Operator || role == Viewer }

func (u User) Can(permission string) bool { return slices.Contains(u.Permissions, permission) }

type Grant struct {
	DataScopes         []DataScope `json:"data_scopes"`
	MaxLookbackDays    *int        `json:"max_lookback_days"`
	MaxLookbackDaysSet bool        `json:"-"`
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
