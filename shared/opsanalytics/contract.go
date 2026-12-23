// Package opsanalytics 定义运营分析 NATS JetStream 消息契约与通用校验逻辑。
// 该管道与 sdk_event_archive 完全解耦。
package opsanalytics

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

const (
	DefaultStream        = "SDK_OPS_ANALYTICS"
	DefaultDLQStream     = "SDK_OPS_ANALYTICS_DLQ"
	DefaultSubjectPrefix = "sdk.ops.analytics"
	SubjectRole          = "sdk.ops.analytics.role"
	SubjectServer        = "sdk.ops.analytics.server"
	SubjectChat          = "sdk.ops.analytics.chat"
	DLQSubject           = "sdk.ops.analytics_dlq"
	MaxMessageBytes      = 256 * 1024
	MinEventTimeMS       = int64(1_000_000_000_000)
	MaxEventTimeMS       = int64(10_413_792_000_000)
)

var (
	streamPattern  = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
	subjectPattern = regexp.MustCompile("^[A-Za-z0-9_-]+([.][A-Za-z0-9_-]+)*$")

	ErrInvalidMessage = errors.New("运营分析消息不合法")
)

var analyticsRoleEvents = map[string]struct{}{
	"role_create":           {},
	"role_login":            {},
	"role_offline":          {},
	"role_level_up":         {},
	"role_stage_pass":       {},
	"role_active":           {},
	"role_create_effective": {},
}

var analyticsServerEvents = map[string]struct{}{
	"server_online": {},
	"server_open":   {},
}

// IsAnalyticsRoleEvent 判断游戏事件是否进入运营分析管道（不含 role_chat）。
func IsAnalyticsRoleEvent(eventType string) bool {
	_, ok := analyticsRoleEvents[eventType]
	return ok
}

// IsAnalyticsServerEvent 判断区服事件是否进入运营分析管道。
func IsAnalyticsServerEvent(eventType string) bool {
	_, ok := analyticsServerEvents[eventType]
	return ok
}

// IsAnalyticsChatEvent 判断游戏事件是否为进入 ops_analytics 的聊天事件。
func IsAnalyticsChatEvent(eventType string) bool {
	return eventType == "role_chat"
}

// ValidStreamName 校验 JetStream Stream 名称。
func ValidStreamName(name string) bool {
	return streamPattern.MatchString(name)
}

// ValidSubjectPrefix 校验 Subject 前缀（不包含通配符）。
func ValidSubjectPrefix(prefix string) bool {
	return subjectPattern.MatchString(prefix)
}

// RoleSubject 根据前缀返回角色事件 Subject。
func RoleSubject(prefix string) string {
	return prefix + ".role"
}

// ServerSubject 根据前缀返回区服事件 Subject。
func ServerSubject(prefix string) string {
	return prefix + ".server"
}

// ChatSubject 根据前缀返回聊天事件 Subject。
func ChatSubject(prefix string) string {
	return prefix + ".chat"
}

// StreamFilterSubject 返回 Stream 监听的通配符 Subject。
func StreamFilterSubject(prefix string) string {
	return prefix + ".>"
}

// DLQSubjectFor 返回与 prefix.> 不重叠的死信 Subject。
func DLQSubjectFor(prefix string) string {
	return prefix + "_dlq"
}

// ValidateNATSURL 校验单个或逗号分隔的 NATS 集群种子地址。
func ValidateNATSURL(raw string) error {
	for _, seed := range strings.Split(raw, ",") {
		u, err := url.Parse(seed)
		if err != nil || (u.Scheme != "nats" && u.Scheme != "tls") ||
			u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery ||
			u.Fragment != "" || strings.TrimSpace(seed) != seed {
			return errors.New("NATS URL 必须是合法的 nats:// 或 tls:// 地址，多个地址以逗号分隔且不能包含空项")
		}
	}
	return nil
}

// NewEventID 生成 32 位小写十六进制随机事件 ID。
func NewEventID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func validEventID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func validEnv(env string) bool {
	return env == "prod" || env == "test"
}

// RoleMessage 是角色类运营分析事件的标准 NATS 消息体。
type RoleMessage struct {
	EventID      string          `json:"event_id"`
	GameID       int64           `json:"game_id"`
	ChannelAppID int64           `json:"channel_app_id"`
	Env          string          `json:"env"`
	EventType    string          `json:"event_type"`
	EventTimeMS  int64           `json:"event_time_ms"`
	Ext          json.RawMessage `json:"ext"`
}

// Validate 校验角色分析消息必填字段与取值范围。
func (m RoleMessage) Validate() error {
	if m.EventID != "" && !validEventID(m.EventID) {
		return ErrInvalidMessage
	}
	if m.GameID <= 0 || m.ChannelAppID <= 0 || !validEnv(m.Env) ||
		!IsAnalyticsRoleEvent(m.EventType) ||
		m.EventTimeMS < MinEventTimeMS || m.EventTimeMS >= MaxEventTimeMS ||
		len(m.Ext) == 0 || !json.Valid(m.Ext) {
		return ErrInvalidMessage
	}
	return nil
}

// ServerMessage 是区服类运营分析事件的标准 NATS 消息体（在渠道扇出前单份发布）。
type ServerMessage struct {
	EventID       string          `json:"event_id"`
	GameID        int64           `json:"game_id"`
	RegionID      int64           `json:"region_id"`
	ServerGroupID int64           `json:"server_group_id"`
	Env           string          `json:"env"`
	EventType     string          `json:"event_type"`
	EventTimeMS   int64           `json:"event_time_ms"`
	Ext           json.RawMessage `json:"ext"`
}

// ChatMessage 是聊天事件（role_chat）进入运营分析流的标准 NATS 消息体（不含原始 JSON）。
type ChatMessage struct {
	EventID      string          `json:"event_id"`
	GameID       int64           `json:"game_id"`
	ChannelAppID int64           `json:"channel_app_id"`
	Env          string          `json:"env"`
	EventTimeMS  int64           `json:"event_time_ms"`
	Ext          json.RawMessage `json:"ext"`
}

// Validate 校验聊天分析消息必填字段与取值范围。
func (m ChatMessage) Validate() error {
	if m.EventID != "" && !validEventID(m.EventID) {
		return ErrInvalidMessage
	}
	if m.GameID <= 0 || m.ChannelAppID <= 0 || !validEnv(m.Env) ||
		m.EventTimeMS < MinEventTimeMS || m.EventTimeMS >= MaxEventTimeMS ||
		len(m.Ext) == 0 || !json.Valid(m.Ext) {
		return ErrInvalidMessage
	}
	return nil
}

// Validate 校验区服分析消息必填字段与取值范围。
func (m ServerMessage) Validate() error {
	if m.EventID != "" && !validEventID(m.EventID) {
		return ErrInvalidMessage
	}
	if m.GameID <= 0 || m.RegionID <= 0 || m.ServerGroupID <= 0 || !validEnv(m.Env) ||
		!IsAnalyticsServerEvent(m.EventType) ||
		m.EventTimeMS < MinEventTimeMS || m.EventTimeMS >= MaxEventTimeMS ||
		len(m.Ext) == 0 || !json.Valid(m.Ext) {
		return ErrInvalidMessage
	}
	return nil
}
