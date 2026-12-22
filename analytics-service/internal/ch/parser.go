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

// RoleEventRow 对应 sdk_ops_analytics.dwd_role_event。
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

// ServerOnlineRow 对应 sdk_ops_analytics.dwd_server_online。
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

// ServerOpenRow 对应 sdk_ops_analytics.dwd_server_open。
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

// GameOrderRow 对应 sdk_ops_analytics.dwd_game_order。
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
