package eventarchive

import (
	"encoding/json"
	"errors"
	"regexp"
)

type Policy struct {
	Enabled bool `json:"enabled"`
	Mode string `json:"mode"`
	EventTypes []string `json:"eventTypes"`
}
var eventCode = regexp.MustCompile("^[a-z][a-z0-9_]{0,127}$")

// Parse treats a missing field as disabled; explicitly supplied invalid fields are errors.
func Parse(raw json.RawMessage) (Policy, error) {
	if len(raw)==0 { return Policy{},nil }
	var fields map[string]json.RawMessage
	var p Policy
	if len(raw)>32768 || json.Unmarshal(raw,&fields)!=nil || len(fields)!=3 ||
		(fields["enabled"]==nil || string(fields["enabled"])=="null") ||
		(fields["mode"]==nil || fields["eventTypes"]==nil) ||
		json.Unmarshal(raw,&p)!=nil || p.EventTypes==nil ||
		(p.Mode!="all" && p.Mode!="selected") || len(p.EventTypes)>512 {
		return Policy{},errors.New("eventArchive 必须包含 enabled、mode(all/selected)、eventTypes")
	}
	seen:=map[string]bool{}
	for _,code:=range p.EventTypes {
		if !eventCode.MatchString(code)||seen[code] { return Policy{},errors.New("eventArchive.eventTypes 包含无效或重复编码") }
		seen[code]=true
	}
	return p,nil
}

func (p Policy) Saves(code string) bool {
	if !p.Enabled {return false}
	if p.Mode=="all" {return true}
	if p.Mode=="selected" {for _,v:=range p.EventTypes {if v==code{return true}}}
	return false
}
