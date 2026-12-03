package service

import (
	"encoding/json"
	"strconv"
)

// standardizeLegacyTestBody converts an old fixture into the current wire
// contract. It is test-only; production never accepts the old wire format.
func standardizeLegacyTestBody(raw []byte) []byte {
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil { return raw }
	var name string
	if json.Unmarshal(root["event"], &name) != nil { return raw }
	var ext map[string]json.RawMessage
	if json.Unmarshal(root["ext"], &ext) != nil { return raw }
	canonical, timeKey := name, ""
	switch name {
	case "login": canonical,timeKey="role_login","login_at_ms"
	case "role_create": timeKey="created_at_ms"
	case "offline": canonical,timeKey="role_offline","offline_at_ms"
	case "efficient_create_role": canonical,timeKey="role_create_effective","effective_at_ms"
	case "role_active": timeKey="active_at_ms"
	case "chat": canonical,timeKey="role_chat","sent_at_ms"
	default: return raw
	}
	at:=ext[timeKey]
	if len(at)==0{return raw}
	delete(ext,timeKey)
	if familyRaw:=ext["family"];len(familyRaw)>0{
		var family map[string]json.RawMessage
		if json.Unmarshal(familyRaw,&family)==nil{
			next:=map[string]json.RawMessage{}
			if v:=family["id"];len(v)>0{next["family_id"]=v}
			if v:=family["name"];len(v)>0{next["family_name"]=v}
			if v:=family["family_id"];len(v)>0{next["family_id"]=v}
			if v:=family["family_name"];len(v)>0{next["family_name"]=v}
			ext["family"],_=json.Marshal(next)
		}
	}
	if value:=ext["active_value"];len(value)>0&&value[0]=='"'{
		var text string
		if json.Unmarshal(value,&text)==nil{
			if _,err:=strconv.ParseInt(text,10,64);err==nil{ext["active_value"],_=json.Marshal(json.Number(text))}
		}
	}
	root["event"],_=json.Marshal(canonical)
	root["event_time_ms"]=at
	root["ext"],_=json.Marshal(ext)
	out,err:=json.Marshal(root);if err!=nil{return raw};return out
}
