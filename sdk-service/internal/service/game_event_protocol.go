package service

import (
	"encoding/json"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

// normalizeGameEvent runs after the original game bytes have been authenticated.
// It accepts only the canonical game wire contract and projects it into the
// internal event shape used by the existing platform mapping definitions.
// This internal projection does not accept legacy request formats.
func normalizeGameEvent(body []byte) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return nil, model.ErrInvalidRoleEvent
	}
	var name string
	if json.Unmarshal(envelope["event"], &name) != nil {
		return nil, model.ErrInvalidRoleEvent
	}
	rawTime, standard := envelope["event_time_ms"]
	if !standard {
		return nil, model.ErrInvalidRoleEvent
	}
	if !noDuplicateKeys(body) {
		return nil, model.ErrInvalidRoleEvent
	}
	if _, ok := exactObject(body, map[string]bool{"event": true, "event_time_ms": true, "ext": true}); !ok {
		return nil, model.ErrInvalidRoleEvent
	}
	var at int64
	if json.Unmarshal(rawTime, &at) != nil || at <= 0 {
		return nil, model.ErrInvalidRoleEvent
	}
	var internalName, timeKey string
	allowed := map[string]bool{"role": true}
	switch name {
	case "role_login":
		internalName, timeKey = "login", "login_at_ms"
		allowed["family"] = true
	case "role_create":
		internalName, timeKey = "role_create", "created_at_ms"
		allowed["os"], allowed["device_brand"] = true, true
	case "role_offline":
		internalName, timeKey = "offline", "offline_at_ms"
		allowed["login_at_ms"], allowed["family"] = true, true
	case "role_create_effective":
		internalName, timeKey = "efficient_create_role", "effective_at_ms"
		allowed["effective_value"] = true
	case "role_active":
		internalName, timeKey = "role_active", "active_at_ms"
		allowed["active_value"], allowed["family"] = true, true
	case "role_chat":
		internalName, timeKey = "chat", "sent_at_ms"
		allowed = map[string]bool{"chat_type": true, "content": true, "sender": true, "recipient": true, "family": true, "message_id": true}
	default:
		return nil, model.ErrInvalidRoleEvent
	}
	fields, ok := exactObject(envelope["ext"], allowed)
	if !ok {
		return nil, model.ErrInvalidRoleEvent
	}
	if name == "role_active" {
		var value int64
		if json.Unmarshal(fields["active_value"], &value) != nil || value < 0 {
			return nil, model.ErrInvalidRoleEvent
		}
	}
	if raw, present := fields["family"]; present {
		family, ok := exactObject(raw, map[string]bool{"family_id": true, "family_name": true})
		if !ok || len(family) != 2 {
			return nil, model.ErrInvalidRoleEvent
		}
		fields["family"], _ = json.Marshal(map[string]json.RawMessage{"id": family["family_id"], "name": family["family_name"]})
	}
	for _, key := range []string{"role", "sender", "recipient"} {
		raw, present := fields[key]
		if !present {
			continue
		}
		party, ok := normalizeEventParty(raw, key)
		if !ok {
			return nil, model.ErrInvalidRoleEvent
		}
		fields[key] = party
	}
	fields[timeKey] = rawTime
	ext, err := json.Marshal(fields)
	if err != nil {
		return nil, model.ErrInvalidRoleEvent
	}
	return json.Marshal(gameEventEnvelope{Event: internalName, Ext: ext})
}

// Validate the shared role contract before projecting it to the existing
// event-specific adapter input. Fields not used by a platform are not forwarded.
func normalizeEventParty(raw json.RawMessage, kind string) (json.RawMessage, bool) {
	allowed := make(map[string]bool, len(reportedRoleFields)+2)
	for key := range reportedRoleFields {
		allowed[key] = true
	}
	allowed["current_server_id"], allowed["current_server_name"] = true, true
	fields, ok := exactObject(raw, allowed)
	var party reportedRole
	if !ok || json.Unmarshal(raw, &party) != nil || !validParty(&party.chatParty) {
		return nil, false
	}
	for _, value := range []*int64{party.RoleLevel, party.VIPLevel, party.ReincarnationLevel, party.RechargeTotalCent} {
		if value != nil && *value < 0 {
			return nil, false
		}
	}
	switch kind {
	case "role":
		delete(fields, "current_server_id")
		delete(fields, "current_server_name")
	case "sender":
		delete(fields, "reincarnation_level")
	case "recipient":
		for _, key := range []string{"role_level", "vip_level", "profession_id", "profession_name", "reincarnation_level", "recharge_total_cent", "ip"} {
			delete(fields, key)
		}
	}
	out, err := json.Marshal(fields)
	return out, err == nil
}
