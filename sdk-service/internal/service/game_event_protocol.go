package service

import (
	"encoding/json"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

// normalizeGameEvent runs after the original game bytes have been authenticated.
// The new game contract is normalized to the existing adapter input, keeping all
// platform event names, field types, units, defaults and omission rules unchanged.
// Legacy requests remain supported during migration; new requests never pass through.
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
		switch name {
		case "role_login", "role_offline", "role_create_effective", "role_chat":
			return nil, model.ErrInvalidRoleEvent
		}
		return body, nil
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
	var legacy, timeKey string
	allowed := map[string]bool{"role": true}
	switch name {
	case "role_login":
		legacy, timeKey = "login", "login_at_ms"
		allowed["family"] = true
	case "role_create":
		legacy, timeKey = "role_create", "created_at_ms"
		allowed["os"], allowed["device_brand"] = true, true
	case "role_offline":
		legacy, timeKey = "offline", "offline_at_ms"
		allowed["login_at_ms"], allowed["family"] = true, true
	case "role_create_effective":
		legacy, timeKey = "efficient_create_role", "effective_at_ms"
		allowed["effective_value"] = true
	case "role_active":
		legacy, timeKey = "role_active", "active_at_ms"
		allowed["active_value"], allowed["family"] = true, true
	case "role_chat":
		legacy, timeKey = "chat", "sent_at_ms"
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
	return json.Marshal(gameEventEnvelope{Event: legacy, Ext: ext})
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
