package model

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrOrderNotFound = errors.New("订单不存在")
	ErrOrderConflict = errors.New("订单冲突")
	ErrOrderNotPaid  = errors.New("订单尚未支付")
	// ErrNotifyResultNotApplied 表示通知结果未写入：租约已被接管或订单已进入终态。
	ErrNotifyResultNotApplied = errors.New("发货通知结果未写入，租约可能失效或订单已完成")
	// ErrNotifyDeferred 表示本地目标配额饱和，不是游戏服发货失败。
	ErrNotifyDeferred = errors.New("发货通知目标繁忙，本地延期")
)

// RegisterOrder 是游戏服提交的订单登记内容，金额单位为分。
type RegisterOrder struct {
	GameOrderID      string  `json:"game_order_id"`
	Amount           int64   `json:"amount"`
	Attach           string  `json:"attach"`
	RoleID           *string `json:"role_id"`
	OriginalServerID *string `json:"original_server_id"`
	CurrentServerID  *string `json:"current_server_id"`
	OpenID           *string `json:"open_id"`
	ProductID        *string `json:"product_id"`
	ProductName      *string `json:"product_name"`
	// 过渡期兼容旧游戏服：映射为 role_id 与 current_server_id，禁止与新字段混传。
	UserID *int64 `json:"user_id"`
	AreaID *int64 `json:"area_id"`
}

func validIdentityString(value *string, maxBytes int) bool {
	if value == nil {
		return false
	}
	s := *value
	return len(s) > 0 && len(s) <= maxBytes && utf8.ValidString(s) &&
		strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

// ValidIdentity validates three mutually exclusive forms:
//  1. Absent: all six identity fields are nil (legacy 4-arg caller).
//  2. Canonical: open_id, role_id, original_server_id are valid non-empty strings,
//     optional current_server_id if present is a valid non-empty string, and user_id/area_id are nil.
//  3. Legacy: user_id and area_id are both positive signed-32-bit integers,
//     optional open_id if present is a valid non-empty string, and role_id/original_server_id/current_server_id are nil.
func (r RegisterOrder) ValidIdentity() bool {
	hasCanonical := r.RoleID != nil || r.OriginalServerID != nil || r.CurrentServerID != nil
	hasLegacy := r.UserID != nil || r.AreaID != nil
	if hasCanonical && hasLegacy {
		return false
	}
	if !hasCanonical && !hasLegacy {
		return r.OpenID == nil
	}
	if hasCanonical {
		if !validIdentityString(r.OpenID, 256) ||
			!validIdentityString(r.RoleID, 128) ||
			!validIdentityString(r.OriginalServerID, 128) {
			return false
		}
		if r.CurrentServerID != nil && !validIdentityString(r.CurrentServerID, 128) {
			return false
		}
		return true
	}
	// Legacy form.
	if (r.UserID == nil) != (r.AreaID == nil) {
		return false
	}
	if r.OpenID != nil && !validIdentityString(r.OpenID, 256) {
		return false
	}
	return *r.UserID > 0 && *r.UserID <= 2147483647 && *r.AreaID > 0 && *r.AreaID <= 2147483647
}

// NormalizedIdentity returns the canonical string identity tuple to persist.
// Legacy user_id/area_id are converted to role_id/current_server_id with nil original_server_id.
func (r RegisterOrder) NormalizedIdentity() (roleID, originalServerID, currentServerID, openID *string) {
	if r.UserID != nil && r.AreaID != nil {
		role := strconv.FormatInt(*r.UserID, 10)
		server := strconv.FormatInt(*r.AreaID, 10)
		return &role, nil, &server, r.OpenID
	}
	return r.RoleID, r.OriginalServerID, r.CurrentServerID, r.OpenID
}

func equalOptional[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func normalizeProductField(value *string, maxRunes int) *string {
	if value == nil || maxRunes <= 0 {
		return nil
	}
	var b strings.Builder
	b.Grow(len(*value))
	for _, r := range *value {
		switch {
		case r == '\r' || r == '\n' || r == '\t':
			b.WriteByte(' ')
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	s := strings.TrimSpace(b.String())
	if s == "" {
		return nil
	}
	if utf8.RuneCountInString(s) > maxRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxRunes]))
		if s == "" {
			return nil
		}
	}
	return &s
}

// NormalizedProduct cleans optional product_id and product_name fields for analytics storage
// without rejecting orders: trims whitespace, replaces CR/LF/TAB with spaces, drops other
// control characters, treats empty strings as nil, and truncates to match MySQL VARCHAR limits.
func (r RegisterOrder) NormalizedProduct() (productID, productName *string) {
	return normalizeProductField(r.ProductID, 128), normalizeProductField(r.ProductName, 256)
}

// SameProduct compares both presence and value for optional product fields.
func (o Order) SameProduct(productID, productName *string) bool {
	return equalOptional(o.ProductID, productID) &&
		equalOptional(o.ProductName, productName)
}

// SameIdentity compares both presence and value for all canonical identity fields.
func (o Order) SameIdentity(roleID, originalServerID, currentServerID, openID *string) bool {
	return equalOptional(o.RoleID, roleID) &&
		equalOptional(o.OriginalServerID, originalServerID) &&
		equalOptional(o.CurrentServerID, currentServerID) &&
		equalOptional(o.OpenID, openID)
}

// Order 是 game_order 表的订单快照，支付与通知状态独立保存。
type Order struct {
	ID               int64
	AppID            string
	GameID           int64
	Env              string
	GameOrderID      string
	Amount           int64
	Attach           string
	RoleID           *string
	OriginalServerID *string
	CurrentServerID  *string
	OpenID           *string
	ProductID        *string
	ProductName      *string
	GameNotifyURL    string
	PlatformOrderNo  string
	PaidAt           time.Time
	PaymentStatus    uint8
	NotifyStatus     uint8
	NotifyAttempts   int
	NextNotifyAt     time.Time
}

// NotifyCandidate 仅用于调度预览，不表示已取得订单租约。
type NotifyCandidate struct {
	ID            int64
	GameNotifyURL string
	NextNotifyAt  time.Time
	// DueBefore 固定本轮扫描的数据库时间，持续新订单不能阻止游标回到忙目标。
	DueBefore time.Time
}

// PaymentCallback 表示平台发来的 v1 支付回调。发给游戏的通知不使用此结构。
type PaymentCallback struct {
	OrderNo     string `json:"order_no"`
	GameOrderID string `json:"game_order_id"`
	Amount      int64  `json:"amount"`
	Attach      string `json:"attach"`
	PaidAt      string `json:"paid_at"`
}

// RequiresManualFulfillment evaluates the initial notification policy. Overpayments
// always require human review, regardless of the discount switch.
func RequiresManualFulfillment(orderAmount, paidAmount int64, amountCheck bool) bool {
	return paidAmount > orderAmount || (amountCheck && paidAmount != orderAmount)
}
