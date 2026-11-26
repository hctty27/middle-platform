package service

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"hitall.com/middle-platform/sdk-service/internal/model"
)

// Chat is the game-facing contract; channel fields are produced only after
// verifying the original signed bytes and consulting the trusted route.
type chatParty struct {
	OpenID             string `json:"open_id"`
	RoleID             string `json:"role_id"`
	RoleName           string `json:"role_name"`
	RoleLevel          *int64 `json:"role_level,omitempty"`
	VIPLevel           *int64 `json:"vip_level,omitempty"`
	OriginalServerID   string `json:"original_server_id"`
	OriginalServerName string `json:"original_server_name"`
	CurrentServerID    string `json:"current_server_id,omitempty"`
	CurrentServerName  string `json:"current_server_name,omitempty"`
	ProfessionID       string `json:"profession_id,omitempty"`
	ProfessionName     string `json:"profession_name,omitempty"`
	RechargeTotalCent  *int64 `json:"recharge_total_cent,omitempty"`
	IP                 string `json:"ip,omitempty"`
}
type chatFamily struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type unifiedChat struct {
	Type      string      `json:"chat_type"`
	Content   string      `json:"content"`
	SentAtMS  int64       `json:"sent_at_ms"`
	Sender    *chatParty  `json:"sender"`
	Family    *chatFamily `json:"family,omitempty"`
	Recipient *chatParty  `json:"recipient,omitempty"`
	MessageID string      `json:"message_id,omitempty"`
}

// noDuplicateKeys checks every nested object, including those ignored by a
// struct decoder, so duplicate keys cannot change interpretation downstream.
func noDuplicateKeys(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func() bool
	value = func() bool {
		t, err := d.Token()
		if err != nil {
			return false
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return true
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				k, err := d.Token()
				if err != nil {
					return false
				}
				key, ok := k.(string)
				if !ok || seen[key] {
					return false
				}
				seen[key] = true
				if !value() {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim('}')
		case '[':
			for d.More() {
				if !value() {
					return false
				}
			}
			end, err := d.Token()
			return err == nil && end == json.Delim(']')
		default:
			return false
		}
	}
	if !value() {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

// Go's JSON decoder matches struct fields case-insensitively and accepts null
// for scalar fields. Enforce the exact public contract before decoding.
func exactObject(raw json.RawMessage, allowed map[string]bool) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	for key, value := range fields {
		if !allowed[key] || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, false
		}
	}
	return fields, true
}

func validChatShape(raw json.RawMessage) bool {
	fields, ok := exactObject(raw, map[string]bool{"chat_type": true, "content": true, "sent_at_ms": true, "sender": true, "family": true, "recipient": true, "message_id": true})
	if !ok {
		return false
	}
	partyFields := map[string]bool{"open_id": true, "role_id": true, "role_name": true, "original_server_id": true, "original_server_name": true, "current_server_id": true, "current_server_name": true}
	senderFields := make(map[string]bool, len(partyFields)+6)
	for k, v := range partyFields {
		senderFields[k] = v
	}
	for _, k := range []string{"role_level", "vip_level", "profession_id", "profession_name", "recharge_total_cent", "ip"} {
		senderFields[k] = true
	}
	if _, ok := exactObject(fields["sender"], senderFields); !ok {
		return false
	}
	if rawRecipient, present := fields["recipient"]; present {
		if _, ok := exactObject(rawRecipient, partyFields); !ok {
			return false
		}
	}
	if rawFamily, present := fields["family"]; present {
		if _, ok := exactObject(rawFamily, map[string]bool{"id": true, "name": true}); !ok {
			return false
		}
	}
	return true
}

func validParty(p *chatParty) bool {
	return p != nil && strings.TrimSpace(p.OpenID) != "" && strings.TrimSpace(p.RoleID) != "" && strings.TrimSpace(p.RoleName) != "" && strings.TrimSpace(p.OriginalServerID) != "" && strings.TrimSpace(p.OriginalServerName) != ""
}
func adaptChatEvent(body []byte, channel string) ([]byte, error) {
	var envelope struct {
		Event string          `json:"event"`
		Ext   json.RawMessage `json:"ext"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return nil, model.ErrInvalidChat
	}
	if envelope.Event != "chat" {
		return body, nil
	}
	if !noDuplicateKeys(body) || !validChatShape(envelope.Ext) {
		return nil, model.ErrInvalidChat
	}
	var chat unifiedChat
	dec := json.NewDecoder(bytes.NewReader(envelope.Ext))
	dec.DisallowUnknownFields()
	if dec.Decode(&chat) != nil || !validParty(chat.Sender) || chat.Sender.RoleLevel == nil || chat.Sender.VIPLevel == nil || *chat.Sender.RoleLevel < 0 || *chat.Sender.VIPLevel < 0 || (chat.Sender.RechargeTotalCent != nil && *chat.Sender.RechargeTotalCent < 0) || strings.TrimSpace(chat.Content) == "" || chat.SentAtMS <= 0 {
		return nil, model.ErrInvalidChat
	}
	switch chat.Type {
	case "family":
		if chat.Family == nil || strings.TrimSpace(chat.Family.ID) == "" || strings.TrimSpace(chat.Family.Name) == "" || chat.Recipient != nil {
			return nil, model.ErrInvalidChat
		}
	case "private":
		if !validParty(chat.Recipient) || chat.Family != nil {
			return nil, model.ErrInvalidChat
		}
	default:
		return nil, model.ErrInvalidChat
	}
	s := chat.Sender
	var ext map[string]any
	switch channel {
	case "fangzhou":
		ext = map[string]any{"areaId": s.OriginalServerID, "areaName": s.OriginalServerName, "openId": s.OpenID, "roleId": s.RoleID, "roleName": s.RoleName, "roleLevel": *s.RoleLevel, "vipGrade": *s.VIPLevel, "chatContent": chat.Content, "chatTime": chat.SentAtMS, "timestamp": chat.SentAtMS / 1000}
		if s.ProfessionID != "" {
			ext["professionId"] = s.ProfessionID
		}
		if s.ProfessionName != "" {
			ext["professionName"] = s.ProfessionName
		}
		if s.IP != "" {
			ext["sendIp"] = s.IP
		}
		if s.RechargeTotalCent != nil {
			ext["totalAmount"] = *s.RechargeTotalCent
		}
		if chat.Type == "family" {
			ext["chatType"] = "3"
			ext["familyID"] = chat.Family.ID
			ext["familyName"] = chat.Family.Name
		} else {
			p := chat.Recipient
			ext["chatType"] = "4"
			ext["recOpenId"] = p.OpenID
			ext["recAreaId"] = p.OriginalServerID
			ext["recAreaName"] = p.OriginalServerName
			ext["recRoleId"] = p.RoleID
			ext["recRoleName"] = p.RoleName
		}
	case "wanxin":
		// The existing Wanxin adapter explicitly maps private to 1. Family is
		// withheld until its complete downstream payload is verified.
		if chat.Type != "private" {
			return nil, model.ErrInvalidConfig
		}
		p := chat.Recipient
		ext = map[string]any{"server_id": s.OriginalServerID, "server_name": s.OriginalServerName, "channel_user_id": s.OpenID, "role_id": s.RoleID, "role_name": s.RoleName, "role_level": *s.RoleLevel, "vip_level": *s.VIPLevel, "chat_type": 1, "contents": chat.Content, "chat_at": chat.SentAtMS / 1000, "timestamp": chat.SentAtMS / 1000, "chat": map[string]any{"server_id": p.OriginalServerID, "channel_user_id": p.OpenID, "role_id": p.RoleID, "role_name": p.RoleName}}
		if s.IP != "" {
			ext["user_ip"] = s.IP
		}
		// The sample encodes money as a string, while the legacy adapter emits
		// an integer in cents. Omit it until the wire contract is confirmed.
	default:
		return nil, model.ErrInvalidConfig
	}
	// The publisher's HTTP example wraps the channel event inside its outer
	// event envelope; the channel examples describe the inner event.
	type eventEnvelope struct {
		Event string `json:"event"`
		Ext   any    `json:"ext"`
	}
	out, err := json.Marshal(eventEnvelope{"chat", eventEnvelope{"chat", ext}})
	if err != nil {
		return nil, model.ErrInvalidChat
	}
	return out, nil
}
