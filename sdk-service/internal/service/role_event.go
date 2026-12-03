package service

import (
	"encoding/json"
	"strconv"
	"strings"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

type gameEventEnvelope struct {
	Event string          `json:"event"`
	Ext   json.RawMessage `json:"ext"`
}

type publisherEventEnvelope struct {
	Event string `json:"event"`
	Ext   any    `json:"ext"`
}

func marshalPublisherEvent(event string, ext map[string]any) ([]byte, error) {
	return json.Marshal(publisherEventEnvelope{event, ext})
}

func adaptReportedEvent(body []byte, channel string) ([]byte, error) {
	normalized, err := normalizeGameEvent(body)
	if err != nil {
		return nil, err
	}
	body = normalized
	var envelope gameEventEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, model.ErrInvalidRoleEvent
	}
	switch envelope.Event {
	case "chat":
		return adaptChatEvent(body, channel)
	case "login", "role_create", "offline", "efficient_create_role", "role_active":
		if !noDuplicateKeys(body) {
			return nil, model.ErrInvalidRoleEvent
		}
		return adaptRoleEvent(envelope, channel)
	default:
		return nil, model.ErrUnsupportedGameEvent
	}
}

type reportedRole struct {
	chatParty
	ReincarnationLevel *int64 `json:"reincarnation_level,omitempty"`
}

type roleEvent struct {
	Role            *reportedRole `json:"role"`
	Family          *chatFamily   `json:"family,omitempty"`
	LoginAtMS       int64         `json:"login_at_ms,omitempty"`
	CreatedAtMS     int64         `json:"created_at_ms,omitempty"`
	OfflineAtMS     int64         `json:"offline_at_ms,omitempty"`
	OS              string        `json:"os,omitempty"`
	DeviceBrand     string        `json:"device_brand,omitempty"`
	EffectiveAtMS   int64         `json:"effective_at_ms,omitempty"`
	EffectiveValue  *int64        `json:"effective_value,omitempty"`
	ActiveAtMS      int64         `json:"active_at_ms,omitempty"`
	ActiveValue     json.Number   `json:"active_value,omitempty"`
}

var reportedRoleFields = map[string]bool{
	"open_id": true, "role_id": true, "role_name": true,
	"original_server_id": true, "original_server_name": true,
	"role_level": true, "vip_level": true, "profession_id": true, "profession_name": true,
	"reincarnation_level": true, "recharge_total_cent": true, "ip": true,
}

func isLegacyRoleEvent(name string) bool {
 switch name {case "login","role_create","offline","efficient_create_role","role_active":return true}
 return false
}

func validateRoleEvent(envelope gameEventEnvelope) (roleEvent, int64, int64, error) {
	if !isLegacyRoleEvent(envelope.Event) { return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent }
	allowed := map[string]bool{"role": true}
	switch envelope.Event {
	case "efficient_create_role":
		allowed["effective_at_ms"], allowed["effective_value"] = true, true
	case "role_active":
		allowed["active_at_ms"], allowed["active_value"], allowed["family"] = true, true, true
	case "role_create":
		allowed["created_at_ms"], allowed["os"], allowed["device_brand"] = true, true, true
	case "login", "offline":
		allowed["login_at_ms"], allowed["family"] = true, true
		if envelope.Event == "offline" {
			allowed["offline_at_ms"] = true
		}
	}
	fields, ok := exactObject(envelope.Ext, allowed)
	if !ok {
		return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
	}
	if _, ok := exactObject(fields["role"], reportedRoleFields); !ok {
		return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
	}
	if family, present := fields["family"]; present {
		if _, ok := exactObject(family, map[string]bool{"id": true, "name": true}); !ok {
			return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
		}
	}
	var event roleEvent
	if json.Unmarshal(envelope.Ext, &event) != nil || event.Role == nil || !validParty(&event.Role.chatParty) {
		return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
	}
	role := event.Role
	for _, value := range []*int64{role.RoleLevel, role.VIPLevel, role.RechargeTotalCent, role.ReincarnationLevel} {
		if value != nil && *value < 0 {
			return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
		}
	}
	if event.Family != nil && (strings.TrimSpace(event.Family.ID) == "" || strings.TrimSpace(event.Family.Name) == "") {
		return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
	}
	var at int64
	var activeValue int64
	switch envelope.Event {
	case "efficient_create_role":
		at = event.EffectiveAtMS
		if event.EffectiveValue == nil {
			defaultValue := int64(1)
			event.EffectiveValue = &defaultValue
		}
		if *event.EffectiveValue < 0 {
			return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
		}
	case "role_active":
		at = event.ActiveAtMS
		var err error
		activeValue, err = event.ActiveValue.Int64()
		if err != nil || activeValue < 0 {
			return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
		}
	case "role_create":
		at = event.CreatedAtMS
	case "login":
		at = event.LoginAtMS
	case "offline":
		at = event.OfflineAtMS
		if event.LoginAtMS <= 0 || event.LoginAtMS > at {
			return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
		}
	}
	if at <= 0 {
		return roleEvent{}, 0, 0, model.ErrInvalidRoleEvent
	}
	return event, at, activeValue, nil
}

// adaptRoleEvent remains a compatibility oracle for the original adapter.
// The configured runtime calls validateRoleEvent, then applies the DB mapping.
func adaptRoleEvent(envelope gameEventEnvelope, channel string) ([]byte,error) {
 event, at, activeValue, err := validateRoleEvent(envelope)
 if err != nil {return nil,err}
 role:=event.Role
	if channel != "fangzhou" {
		return nil, model.ErrInvalidConfig
	}
	ext := map[string]any{
		"areaId": role.OriginalServerID, "areaName": role.OriginalServerName,
		"openId": role.OpenID, "roleId": role.RoleID, "roleName": role.RoleName,
		"timestamp": at / 1000,
	}
	for key, value := range map[string]string{"professionId": role.ProfessionID, "professionName": role.ProfessionName} {
		if value != "" {
			ext[key] = value
		}
	}
	if role.RoleLevel != nil {
		ext["roleLevel"] = *role.RoleLevel
	}
	switch envelope.Event {
	case "efficient_create_role":
		if role.VIPLevel != nil {
			ext["vipGrade"] = *role.VIPLevel
		}
		ext["effectiveValue"] = *event.EffectiveValue
		return marshalPublisherEvent("role_create_effective", ext)
	case "role_active":
		if role.RoleLevel != nil {
			ext["roleLevel"] = strconv.FormatInt(*role.RoleLevel, 10)
		}
		if role.VIPLevel != nil {
			ext["vipGrade"] = strconv.FormatInt(*role.VIPLevel, 10)
		}
		ext["activeValue"] = strconv.FormatInt(activeValue, 10)
		if event.Family != nil {
			ext["familyId"], ext["familyName"] = event.Family.ID, event.Family.Name
		}
		return marshalPublisherEvent("role_login", ext)
	case "role_create":
		ext["createTime"] = at
		for key, value := range map[string]string{"os": event.OS, "brand": event.DeviceBrand, "ip": role.IP} {
			if value != "" {
				ext[key] = value
			}
		}
	default:
		ext["loginTime"], ext["offlineTime"] = event.LoginAtMS, event.OfflineAtMS
		for key, value := range map[string]*int64{"vipGrade": role.VIPLevel, "roleTurnup": role.ReincarnationLevel, "money": role.RechargeTotalCent} {
			if value != nil {
				ext[key] = *value
			}
		}
		if role.IP != "" {
			ext["loginIp"] = role.IP
		}
		if event.Family != nil {
			ext["familyId"], ext["familyName"] = event.Family.ID, event.Family.Name
		}
	}
	return marshalPublisherEvent(envelope.Event, ext)
}
