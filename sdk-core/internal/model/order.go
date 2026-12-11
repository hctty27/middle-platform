package model

import (
	"errors"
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
	GameOrderID string  `json:"game_order_id"`
	Amount      int64   `json:"amount"`
	Attach      string  `json:"attach"`
	UserID      *int64  `json:"user_id"`
	AreaID      *int64  `json:"area_id"`
	OpenID      *string `json:"open_id"`
}

// ValidIdentity requires both positive signed-32-bit IDs or neither. OpenID
// can only be supplied together with the pair and must be nonempty.
func (r RegisterOrder) ValidIdentity() bool {
	if (r.UserID == nil) != (r.AreaID == nil) || (r.OpenID != nil && r.UserID == nil) {
		return false
	}
	if r.OpenID != nil && (len(*r.OpenID) == 0 || len(*r.OpenID) > 256 || !utf8.ValidString(*r.OpenID) || strings.TrimSpace(*r.OpenID) != *r.OpenID || strings.IndexFunc(*r.OpenID, unicode.IsControl) >= 0) {
		return false
	}
	return r.UserID == nil || (*r.UserID > 0 && *r.UserID <= 2147483647 && *r.AreaID > 0 && *r.AreaID <= 2147483647)
}

func equalOptional[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// SameIdentity compares both presence and value.
func (o Order) SameIdentity(userID, areaID *int64, openID *string) bool {
	return equalOptional(o.UserID, userID) && equalOptional(o.AreaID, areaID) && equalOptional(o.OpenID, openID)
}

// Order 是 game_order 表的订单快照，支付与通知状态独立保存。
type Order struct {
	ID              int64
	AppID           string
	GameID          int64
	Env             string
	GameOrderID     string
	Amount          int64
	Attach          string
	UserID          *int64
	AreaID          *int64
	OpenID          *string
	GameNotifyURL   string
	PlatformOrderNo string
	PaidAt          time.Time
	PaymentStatus   uint8
	NotifyStatus    uint8
	NotifyAttempts  int
	NextNotifyAt    time.Time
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
