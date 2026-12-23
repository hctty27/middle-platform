package ch

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/opsanalytics"
)

const maxOnlineDurationSec = 7 * 86400

// RoleEventRow 对应 ops_analytics.dwd_role_event。
type RoleEventRow struct {
	EventID            string
	GameID             int64
	ChannelAppID       int64
	Env                string
	EventType          string
	EventTime          time.Time
	OpenID             string
	RoleID             string
	RoleName           string
	OriginalServerID   string
	OriginalServerName string
	CurrentServerID    string
	CurrentServerName  string
	RoleLevel          int32
	PreviousLevel      int32
	VIPLevel           int32
	ReincarnationLevel int32
	RechargeTotalCent  int64
	ProfessionID       string
	ProfessionName     string
	StageID            string
	PreviousStageID    string
	StageNum           int64
	OnlineDurationSec  uint32
	ActiveValue        int64
	EffectiveValue     int64
	OS                 string
	DeviceBrand        string
	IP                 string
	IngestedAt         time.Time
}

// ServerOnlineRow 对应 ops_analytics.dwd_server_online。
type ServerOnlineRow struct {
	GameID             int64
	RegionID           int64
	ServerGroupID      int64
	Env                string
	ServerID           string
	ServerName         string
	StatTime5m         time.Time
	EventTime          time.Time
	OnlineCount        uint32
	IOSOnlineCount     uint32
	AndroidOnlineCount uint32
	PCOnlineCount      uint32
	H5OnlineCount      uint32
	OtherOnlineCount   uint32
	IngestedAt         time.Time
}

// ServerOpenRow 对应 ops_analytics.dwd_server_open。
type ServerOpenRow struct {
	GameID         int64
	RegionID       int64
	ServerGroupID  int64
	Env            string
	ServerID       string
	ServerName     string
	ServerOpenType uint8
	OpenTime       time.Time
	IngestedAt     time.Time
}

// GameOrderRow 对应 ops_analytics.dwd_game_order。
type GameOrderRow struct {
	OrderID          uint64
	GameID           int64
	ChannelAppID     int64
	AppID            string
	Env              string
	GameOrderID      string
	PlatformOrderNo  string
	OpenID           string
	RoleID           string
	OriginalServerID string
	CurrentServerID  string
	ProductID        string
	ProductName      string
	AmountCent       uint64
	PaidAmountCent   uint64
	Currency         string
	PaymentStatus    uint8
	NotifyStatus     uint8
	CreatedAt        time.Time
	PaidAt           *time.Time
	UpdatedAt        time.Time
}

func parsePositiveInt64(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func nonNegInt32(v *int32) int32 {
	if v == nil || *v < 0 {
		return 0
	}
	return *v
}

func nonNegInt64(v *int64) int64 {
	if v == nil || *v < 0 {
		return 0
	}
	return *v
}

func nonNegUint32(v *uint32) uint32 {
	if v == nil {
		return 0
	}
	return *v
}

// ParseRoleMessage 将 NATS 角色消息解析为强类型 dwd_role_event 行。
func ParseRoleMessage(msg opsanalytics.RoleMessage, ingestedAt time.Time) (RoleEventRow, error) {
	if err := msg.Validate(); err != nil {
		return RoleEventRow{}, err
	}
	if msg.EventID == "" {
		return RoleEventRow{}, opsanalytics.ErrInvalidMessage
	}
	var ext struct {
		Role struct {
			OpenID             string `json:"open_id"`
			RoleID             string `json:"role_id"`
			RoleName           string `json:"role_name"`
			OriginalServerID   string `json:"original_server_id"`
			OriginalServerName string `json:"original_server_name"`
			CurrentServerID    string `json:"current_server_id"`
			CurrentServerName  string `json:"current_server_name"`
			RoleLevel          *int32 `json:"role_level"`
			VIPLevel           *int32 `json:"vip_level"`
			ReincarnationLevel *int32 `json:"reincarnation_level"`
			RechargeTotalCent  *int64 `json:"recharge_total_cent"`
			ProfessionID       string `json:"profession_id"`
			ProfessionName     string `json:"profession_name"`
			IP                 string `json:"ip"`
		} `json:"role"`
		PreviousLevel   *int32 `json:"previous_level"`
		StageID         string `json:"stage_id"`
		PreviousStageID string `json:"previous_stage_id"`
		LoginAtMS       *int64 `json:"login_at_ms"`
		ActiveValue     *int64 `json:"active_value"`
		EffectiveValue  *int64 `json:"effective_value"`
		OS              string `json:"os"`
		DeviceBrand     string `json:"device_brand"`
	}
	if err := json.Unmarshal(msg.Ext, &ext); err != nil {
		return RoleEventRow{}, fmt.Errorf("解析角色事件 ext 失败: %w", err)
	}
	eventTime := time.UnixMilli(msg.EventTimeMS).In(ShanghaiLoc)
	currentServerID := strings.TrimSpace(ext.Role.CurrentServerID)
	if currentServerID == "" {
		currentServerID = strings.TrimSpace(ext.Role.OriginalServerID)
	}
	currentServerName := ext.Role.CurrentServerName
	if strings.TrimSpace(currentServerName) == "" {
		currentServerName = ext.Role.OriginalServerName
	}
	var onlineSec uint32
	if msg.EventType == "role_offline" && ext.LoginAtMS != nil && *ext.LoginAtMS > 0 && msg.EventTimeMS >= *ext.LoginAtMS {
		sec := (msg.EventTimeMS - *ext.LoginAtMS) / 1000
		if sec > maxOnlineDurationSec {
			sec = maxOnlineDurationSec
		}
		onlineSec = uint32(sec)
	}
	stageID := strings.TrimSpace(ext.StageID)
	return RoleEventRow{
		EventID:            msg.EventID,
		GameID:             msg.GameID,
		ChannelAppID:       msg.ChannelAppID,
		Env:                msg.Env,
		EventType:          msg.EventType,
		EventTime:          eventTime,
		OpenID:             strings.TrimSpace(ext.Role.OpenID),
		RoleID:             strings.TrimSpace(ext.Role.RoleID),
		RoleName:           ext.Role.RoleName,
		OriginalServerID:   strings.TrimSpace(ext.Role.OriginalServerID),
		OriginalServerName: ext.Role.OriginalServerName,
		CurrentServerID:    currentServerID,
		CurrentServerName:  currentServerName,
		RoleLevel:          nonNegInt32(ext.Role.RoleLevel),
		PreviousLevel:      nonNegInt32(ext.PreviousLevel),
		VIPLevel:           nonNegInt32(ext.Role.VIPLevel),
		ReincarnationLevel: nonNegInt32(ext.Role.ReincarnationLevel),
		RechargeTotalCent:  nonNegInt64(ext.Role.RechargeTotalCent),
		ProfessionID:       strings.TrimSpace(ext.Role.ProfessionID),
		ProfessionName:     ext.Role.ProfessionName,
		StageID:            stageID,
		PreviousStageID:    strings.TrimSpace(ext.PreviousStageID),
		StageNum:           parsePositiveInt64(stageID),
		OnlineDurationSec:  onlineSec,
		ActiveValue:        nonNegInt64(ext.ActiveValue),
		EffectiveValue:     nonNegInt64(ext.EffectiveValue),
		OS:                 strings.TrimSpace(ext.OS),
		DeviceBrand:        strings.TrimSpace(ext.DeviceBrand),
		IP:                 strings.TrimSpace(ext.Role.IP),
		IngestedAt:         ingestedAt.In(ShanghaiLoc).Truncate(time.Millisecond),
	}, nil
}

// ParseServerOnlineMessage 将 server_online 消息解析为 5 分钟对齐的 dwd_server_online 行。
func ParseServerOnlineMessage(msg opsanalytics.ServerMessage, ingestedAt time.Time) (ServerOnlineRow, error) {
	if err := msg.Validate(); err != nil {
		return ServerOnlineRow{}, err
	}
	if msg.EventType != "server_online" {
		return ServerOnlineRow{}, opsanalytics.ErrInvalidMessage
	}
	var ext struct {
		ServerID           string  `json:"server_id"`
		ServerName         string  `json:"server_name"`
		OnlineCount        *uint32 `json:"online_count"`
		IOSOnlineCount     *uint32 `json:"ios_online_count"`
		AndroidOnlineCount *uint32 `json:"android_online_count"`
		PCOnlineCount      *uint32 `json:"pc_online_count"`
		H5OnlineCount      *uint32 `json:"h5_online_count"`
		OtherOnlineCount   *uint32 `json:"other_online_count"`
	}
	if err := json.Unmarshal(msg.Ext, &ext); err != nil {
		return ServerOnlineRow{}, fmt.Errorf("解析 server_online ext 失败: %w", err)
	}
	serverID := strings.TrimSpace(ext.ServerID)
	if serverID == "" {
		return ServerOnlineRow{}, opsanalytics.ErrInvalidMessage
	}
	eventTime := time.UnixMilli(msg.EventTimeMS).In(ShanghaiLoc)
	statTime5m := eventTime.Truncate(5 * time.Minute)
	return ServerOnlineRow{
		GameID:             msg.GameID,
		RegionID:           msg.RegionID,
		ServerGroupID:      msg.ServerGroupID,
		Env:                msg.Env,
		ServerID:           serverID,
		ServerName:         strings.TrimSpace(ext.ServerName),
		StatTime5m:         statTime5m,
		EventTime:          eventTime,
		OnlineCount:        nonNegUint32(ext.OnlineCount),
		IOSOnlineCount:     nonNegUint32(ext.IOSOnlineCount),
		AndroidOnlineCount: nonNegUint32(ext.AndroidOnlineCount),
		PCOnlineCount:      nonNegUint32(ext.PCOnlineCount),
		H5OnlineCount:      nonNegUint32(ext.H5OnlineCount),
		OtherOnlineCount:   nonNegUint32(ext.OtherOnlineCount),
		IngestedAt:         ingestedAt.In(ShanghaiLoc).Truncate(time.Millisecond),
	}, nil
}

// ParseServerOpenMessage 将 server_open 消息解析为 dwd_server_open 行。
func ParseServerOpenMessage(msg opsanalytics.ServerMessage, ingestedAt time.Time) (ServerOpenRow, error) {
	if err := msg.Validate(); err != nil {
		return ServerOpenRow{}, err
	}
	if msg.EventType != "server_open" {
		return ServerOpenRow{}, opsanalytics.ErrInvalidMessage
	}
	var ext struct {
		ServerID       string `json:"server_id"`
		ServerName     string `json:"server_name"`
		ServerOpenType uint8  `json:"server_open_type"`
		OpenAtMS       *int64 `json:"open_at_ms"`
	}
	if err := json.Unmarshal(msg.Ext, &ext); err != nil {
		return ServerOpenRow{}, fmt.Errorf("解析 server_open ext 失败: %w", err)
	}
	serverID := strings.TrimSpace(ext.ServerID)
	if serverID == "" {
		return ServerOpenRow{}, opsanalytics.ErrInvalidMessage
	}
	openMS := msg.EventTimeMS
	if ext.OpenAtMS != nil && *ext.OpenAtMS >= opsanalytics.MinEventTimeMS && *ext.OpenAtMS < opsanalytics.MaxEventTimeMS {
		openMS = *ext.OpenAtMS
	}
	return ServerOpenRow{
		GameID:         msg.GameID,
		RegionID:       msg.RegionID,
		ServerGroupID:  msg.ServerGroupID,
		Env:            msg.Env,
		ServerID:       serverID,
		ServerName:     strings.TrimSpace(ext.ServerName),
		ServerOpenType: ext.ServerOpenType,
		OpenTime:       time.UnixMilli(openMS).In(ShanghaiLoc),
		IngestedAt:     ingestedAt.In(ShanghaiLoc).Truncate(time.Millisecond),
	}, nil
}

// ChatMessageRow 对应 ops_analytics.dwd_chat_message（不含 raw_data）。
type ChatMessageRow struct {
	ID                  string
	GameID              int64
	ChannelAppID        int64
	Env                 string
	EventTime           time.Time
	ChatType            string
	Content             string
	MessageID           *string
	SenderOpenID        string
	SenderRoleID        string
	SenderRoleName      string
	SenderServerID      string
	SenderServerNum     *int64
	SenderServerName    string
	SenderRoleLevel     int64
	SenderVipLevel      int64
	SenderRechargeCent  *int64
	SenderIP            *string
	RecipientOpenID     *string
	RecipientRoleID     *string
	RecipientRoleName   *string
	RecipientServerID   *string
	RecipientServerName *string
	FamilyID            *string
	FamilyName          *string
	IngestedAt          time.Time
}

type chatActorPayload struct {
	OpenID             string `json:"open_id"`
	RoleID             string `json:"role_id"`
	RoleName           string `json:"role_name"`
	OriginalServerID   string `json:"original_server_id"`
	OriginalServerName string `json:"original_server_name"`
	RoleLevel          int64  `json:"role_level"`
	VipLevel           int64  `json:"vip_level"`
	RechargeTotalCent  *int64 `json:"recharge_total_cent"`
	IP                 string `json:"ip"`
}

type chatFamilyPayload struct {
	FamilyID   string `json:"family_id"`
	FamilyName string `json:"family_name"`
}

func truncateRunes(value string, maxRunes int) string {
	if maxRunes <= 0 || len(value) <= maxRunes {
		return value
	}
	count := 0
	for idx := range value {
		if count == maxRunes {
			return value[:idx]
		}
		count++
	}
	return value
}

func nullableStringPtr(value string, maxRunes int) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	s := truncateRunes(trimmed, maxRunes)
	return &s
}

func parseServerNumPtr(serverID string) *int64 {
	if len(serverID) == 0 || len(serverID) > 18 {
		return nil
	}
	for i := 0; i < len(serverID); i++ {
		if serverID[i] < '0' || serverID[i] > '9' {
			return nil
		}
	}
	n, err := strconv.ParseInt(serverID, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func validChatType(chatType string) bool {
	switch chatType {
	case "private", "family", "local", "cross_server":
		return true
	default:
		return false
	}
}

func validChatActor(actor *chatActorPayload) bool {
	if actor == nil {
		return false
	}
	return strings.TrimSpace(actor.OpenID) != "" &&
		strings.TrimSpace(actor.RoleID) != "" &&
		strings.TrimSpace(actor.RoleName) != "" &&
		strings.TrimSpace(actor.OriginalServerID) != "" &&
		strings.TrimSpace(actor.OriginalServerName) != ""
}

// ParseChatMessage 将 role_chat 运营分析消息解析为结构化 dwd_chat_message 行。
func ParseChatMessage(msg opsanalytics.ChatMessage, ingestedAt time.Time) (ChatMessageRow, error) {
	if err := msg.Validate(); err != nil {
		return ChatMessageRow{}, err
	}
	eventID := msg.EventID
	if eventID == "" {
		var err error
		eventID, err = opsanalytics.NewEventID()
		if err != nil {
			return ChatMessageRow{}, err
		}
	}
	var ext struct {
		ChatType  string             `json:"chat_type"`
		Content   string             `json:"content"`
		MessageID string             `json:"message_id"`
		Sender    *chatActorPayload  `json:"sender"`
		Recipient *chatActorPayload  `json:"recipient"`
		Family    *chatFamilyPayload `json:"family"`
	}
	if err := json.Unmarshal(msg.Ext, &ext); err != nil {
		return ChatMessageRow{}, fmt.Errorf("解析 role_chat ext 失败: %w", err)
	}
	if !validChatType(ext.ChatType) || strings.TrimSpace(ext.Content) == "" || !validChatActor(ext.Sender) {
		return ChatMessageRow{}, opsanalytics.ErrInvalidMessage
	}
	sender := ext.Sender
	if sender.RoleLevel < 0 || sender.VipLevel < 0 {
		return ChatMessageRow{}, opsanalytics.ErrInvalidMessage
	}
	row := ChatMessageRow{
		ID:               eventID,
		GameID:           msg.GameID,
		ChannelAppID:     msg.ChannelAppID,
		Env:              msg.Env,
		EventTime:        time.UnixMilli(msg.EventTimeMS).In(ShanghaiLoc),
		ChatType:         ext.ChatType,
		Content:          ext.Content,
		MessageID:        nullableStringPtr(ext.MessageID, 128),
		SenderOpenID:     truncateRunes(strings.TrimSpace(sender.OpenID), 128),
		SenderRoleID:     truncateRunes(strings.TrimSpace(sender.RoleID), 128),
		SenderRoleName:   truncateRunes(strings.TrimSpace(sender.RoleName), 128),
		SenderServerID:   truncateRunes(strings.TrimSpace(sender.OriginalServerID), 128),
		SenderServerNum:  parseServerNumPtr(strings.TrimSpace(sender.OriginalServerID)),
		SenderServerName: truncateRunes(strings.TrimSpace(sender.OriginalServerName), 128),
		SenderRoleLevel:  sender.RoleLevel,
		SenderVipLevel:   sender.VipLevel,
		SenderIP:         nullableStringPtr(sender.IP, 64),
		IngestedAt:       ingestedAt.In(ShanghaiLoc).Truncate(time.Millisecond),
	}
	if sender.RechargeTotalCent != nil && *sender.RechargeTotalCent >= 0 {
		v := *sender.RechargeTotalCent
		row.SenderRechargeCent = &v
	}
	switch ext.ChatType {
	case "private":
		if !validChatActor(ext.Recipient) {
			return ChatMessageRow{}, opsanalytics.ErrInvalidMessage
		}
		rec := ext.Recipient
		row.RecipientOpenID = nullableStringPtr(rec.OpenID, 128)
		row.RecipientRoleID = nullableStringPtr(rec.RoleID, 128)
		row.RecipientRoleName = nullableStringPtr(rec.RoleName, 128)
		row.RecipientServerID = nullableStringPtr(rec.OriginalServerID, 128)
		row.RecipientServerName = nullableStringPtr(rec.OriginalServerName, 128)
	case "family":
		fam := ext.Family
		if fam == nil || strings.TrimSpace(fam.FamilyID) == "" || strings.TrimSpace(fam.FamilyName) == "" {
			return ChatMessageRow{}, opsanalytics.ErrInvalidMessage
		}
		row.FamilyID = nullableStringPtr(fam.FamilyID, 128)
		row.FamilyName = nullableStringPtr(fam.FamilyName, 128)
	}
	return row, nil
}
