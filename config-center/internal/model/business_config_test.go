package model

import "testing"

func TestValidateBusinessConfig(t *testing.T) {
	tests := []struct {
		name     string
		nodeType string
		config   string
		wantErr  bool
	}{
		{"game", "game", `{"gameSecret":"中文密钥 !","custom":{"enabled":true}}`, true},
		{"region", "region", `{"payNotifyUrl":"http://127.0.0.1:8080/notify"}`, true},
		{"region fields", "region", `{"loginServerIp":"10.0.0.1","loginDomain":"login.example.com","chatDomain":"chat.example.com","loginUrl":"https://login.example.com","jumpIp":"10.0.0.2","regionAlias":"cn-1","mergeDomain":"merge.example.com"}`, false},
		{"region game config db", "region", `{"gameConfigDb":"game_config_01"}`, false},
		{"region game config db arbitrary string", "region", `{"gameConfigDb":"mysql://user:pass@db.example.com:3306/game_config_01?charset=utf8mb4"}`, false},
		{"region game config db number rejected", "region", `{"gameConfigDb":3306}`, true},
		{"region game config db object rejected", "region", `{"gameConfigDb":{"database":"game_config_01"}}`, true},
		{"region field optional", "region", `{}`, false},
		{"wrong login domain type", "region", `{"loginDomain":1}`, true},
		{"region null", "region", `{"jumpIp":null,"loginDomain":null}`, false},
		{"server group", "server_group", `{"extra":123}`, false},
		{"app", "channel_app", `{"tsKey":"","appSecret":"secret","extra":false}`, false},
		{"chat adapter", "channel_app", `{"appSecret":"secret","eventReportChannel":"fangzhou","extra":false}`, false},
		{"chat wanxin", "channel_app", `{"eventReportChannel":"wanxin"}`, false},
		{"chat empty", "channel_app", `{"eventReportChannel":""}`, false},
		{"chat missing", "channel_app", `{}`, false},
		{"chat null", "channel_app", `{"eventReportChannel":null}`, true},
		{"chat bad adapter", "channel_app", `{"eventReportChannel":"other"}`, true},
		{"chat old name", "channel_app", `{"eventReportChannel":"ark"}`, true},
		{"chat bad type", "channel_app", `{"eventReportChannel":{"prod":"fangzhou"}}`, true},
		{"retired chat key", "channel_app", `{"chatAdapter":"fangzhou"}`, true},
		{"feature switches optional", "channel_app", "{\"features\":{}}", false},
		{"feature switches valid", "channel_app", "{\"features\":{\"checkText\":1,\"pay\":0,\"custom\":{\"enabled\":true}}}", false},
		{"feature switch string rejected", "channel_app", "{\"features\":{\"checkText\":\"1\"}}", true},
		{"feature switch boolean rejected", "channel_app", "{\"features\":{\"pay\":true}}", true},
		{"feature switch invalid number rejected", "channel_app", "{\"features\":{\"pay\":2}}", true},
		{"features root must be object", "channel_app", "{\"features\":[]}", true},
		{"unset", "game", `{}`, false},
		{"wrong game field type", "game", `{"gameSecret":9}`, true},
		{"wrong region field type", "region", `{"payNotifyUrl":true}`, true},
		{"wrong app field type", "channel_app", `{"appSecret":{}}`, true},
		{"null", "game", `{"gameSecret":null}`, true},
		{"array root", "game", `[]`, true},
		{"invalid JSON", "region", `{`, true},
		{"unknown type", "other", `{}`, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateBusinessConfig(test.nodeType, test.config)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateBusinessConfig(%q, %q) = %v, wantErr=%v", test.nodeType, test.config, err, test.wantErr)
			}
		})
	}
}
