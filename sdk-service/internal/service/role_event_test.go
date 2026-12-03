package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/signature"
)

const roleIdentity = `{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区"}`
const roleDetails = `{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"s1","original_server_name":"一区","role_level":1,"vip_level":0,"profession_id":"p1","profession_name":"战士","reincarnation_level":0,"recharge_total_cent":123400,"ip":"192.0.2.1"}`

func roleEventBody(name, role, fields string) []byte {
	return []byte(`{"event":"` + name + `","ext":{"role":` + role + `,` + fields + `}}`)
}

func internalRoleEnvelope(raw []byte) gameEventEnvelope {
	var envelope gameEventEnvelope
	_ = json.Unmarshal(raw, &envelope)
	return envelope
}

func TestFangzhouRoleEvents(t *testing.T) {
	const common = `"openId":"u1","roleId":"r1","roleName":"角色甲","areaId":"s1","areaName":"一区","roleLevel":1,"professionId":"p1","professionName":"战士",`
	for _, tc := range []struct{ event, fields, want string }{
		{"login", `"login_at_ms":1793700000123,"family":{"id":"f1","name":"家族"}`, `"timestamp":1793700000,"loginTime":1793700000123,"offlineTime":0,"vipGrade":0,"roleTurnup":0,"money":123400,"loginIp":"192.0.2.1","familyId":"f1","familyName":"家族"`},
		{"role_create", `"created_at_ms":1793700000123,"os":"ios","device_brand":"phone"`, `"timestamp":1793700000,"createTime":1793700000123,"os":"ios","brand":"phone","ip":"192.0.2.1"`},
		{"offline", `"login_at_ms":1793700000123,"offline_at_ms":1793700003456`, `"timestamp":1793700003,"loginTime":1793700000123,"offlineTime":1793700003456,"vipGrade":0,"roleTurnup":0,"money":123400,"loginIp":"192.0.2.1"`},
	} {
		t.Run(tc.event, func(t *testing.T) {
			out, err := adaptRoleEvent(internalRoleEnvelope(roleEventBody(tc.event, roleDetails, tc.fields)), "fangzhou")
			if err != nil {
				t.Fatal(err)
			}
			want := `{"event":"` + tc.event + `","ext":{` + common + tc.want + `}}`
			var expected, actual any
			if json.Unmarshal([]byte(want), &expected) != nil || json.Unmarshal(out, &actual) != nil || !reflect.DeepEqual(expected, actual) {
				t.Fatalf("got %s, want %s", out, want)
			}
		})
	}
}

func TestRoleEventRejectsInvalidShapes(t *testing.T) {
	const login = `"login_at_ms":1793700000123`
	for _, body := range [][]byte{
		[]byte(`{"event":"login","ext":{"roleId":"r1"}}`),
		roleEventBody("login", roleIdentity, `"login_at_ms":null`),
		roleEventBody("login", roleIdentity, `"login_at_ms":"1793700000123"`),
		roleEventBody("login", roleIdentity, login+`,"Login_at_ms":1793700000123`),
		roleEventBody("login", roleIdentity, login+`,"offline_at_ms":0`),
		roleEventBody("login", roleIdentity, login+`,"family":{"id":"f1"}`),
		roleEventBody("login", strings.Replace(roleIdentity, `"role_id":"r1"`, `"role_id":"r1","role_id":"r2"`, 1), login),
		roleEventBody("login", strings.Replace(roleIdentity, `"role_id":"r1"`, `"role_id":" "`, 1), login),
		roleEventBody("login", strings.Replace(roleIdentity, `"role_id":"r1"`, `"role_id":"r1","recharge_total_cent":-1`, 1), login),
		roleEventBody("role_create", roleIdentity, `"created_at_ms":0`),
		roleEventBody("offline", roleIdentity, `"offline_at_ms":1793700000123`),
		roleEventBody("offline", roleIdentity, login+`,"offline_at_ms":1793700000000`),
	} {
		if _, _, _, err := validateRoleEvent(internalRoleEnvelope(body)); !errors.Is(err, model.ErrInvalidRoleEvent) {
			t.Errorf("accepted invalid role body %s: %v", body, err)
		}
	}
}

func TestSharedReportChannelRoutesSignedChatAndRoleEvents(t *testing.T) {
	routes := &fakeOutboundRoutes{enabled: true}
	sender := &fakePlatformSender{}
	svc := &OutboundService{Routes: routes, Sender: sender}
	for _, tc := range []struct {
		body             []byte
		fangzhou, wanxin string
	}{
		{chatBody("private", `"recipient":`+recipient), `"chatType":"4"`, `"chat_type":1`},
		{roleEventBody("login", roleIdentity, `"login_at_ms":1793700000123`), `"loginTime":1793700000123`, ""},
		{roleEventBody("role_create", roleIdentity, `"created_at_ms":1793700000123`), `"createTime":1793700000123`, ""},
		{roleEventBody("offline", roleIdentity, `"login_at_ms":1793700000123,"offline_at_ms":1793700000123`), `"offlineTime":1793700000123`, ""},
		{roleEventBody("efficient_create_role", roleIdentity, `"effective_at_ms":1793700000123,"effective_value":1`), `"event":"role_create_effective"`, ""},
		{roleEventBody("role_active", roleIdentity, `"active_at_ms":1793700000123,"active_value":42`), `"event":"role_login"`, ""},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
		ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), "0011223344556677"
		req.Header.Set("x-app-id", "110006")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)
		req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, tc.body))
		for channel, want := range map[string]string{"fangzhou": tc.fangzhou, "wanxin": tc.wanxin, "": "", "ark": ""} {
			routes.eventReportChannel = channel
			before := sender.calls
			wireBody := standardizeLegacyTestBody(tc.body)
			req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", ts, nonce, wireBody))
			err := svc.ReportEvent(req, "test", "110006", wireBody)
			if want == "" {
				if !errors.Is(err, model.ErrInvalidConfig) || sender.calls != before {
					t.Fatalf("channel %q forwarded unsupported event %s: %v", channel, tc.body, err)
				}
			} else if err != nil || sender.calls != before+1 || !strings.Contains(sender.body, want) || sender.secret != "platform-secret" {
				t.Fatalf("channel %q did not adapt %s: %s, %v", channel, tc.body, sender.body, err)
			}
			before = sender.calls
			if err := svc.ReportEvent(req, "test", "110006", append(append([]byte(nil), wireBody...), ' ')); !errors.Is(err, auth.ErrUnauthorized) || sender.calls != before {
				t.Fatal("did not verify the original game body before adapting")
			}
		}
	}
}

func TestFangzhouEffectiveAndActiveEvents(t *testing.T) {
	const common = `"openId":"u1","roleId":"r1","roleName":"角色甲","areaId":"s1","areaName":"一区","professionId":"p1","professionName":"战士","timestamp":1793700000,`
	for _, tc := range []struct{ event, fields, wantEvent, wantFields string }{
		{"efficient_create_role", `"effective_at_ms":1793700000123,"effective_value":1`, "role_create_effective", `"roleLevel":1,"vipGrade":0,"effectiveValue":1`},
		{"efficient_create_role", `"effective_at_ms":1793700000123`, "role_create_effective", `"roleLevel":1,"vipGrade":0,"effectiveValue":1`},
		{"efficient_create_role", `"effective_at_ms":1793700000123,"effective_value":0`, "role_create_effective", `"roleLevel":1,"vipGrade":0,"effectiveValue":0`},
		{"efficient_create_role", `"effective_at_ms":1793700000123,"effective_value":2`, "role_create_effective", `"roleLevel":1,"vipGrade":0,"effectiveValue":2`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":42,"family":{"id":"f1","name":"家族"}`, "role_login", `"roleLevel":"1","vipGrade":"0","activeValue":"42","familyId":"f1","familyName":"家族"`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":"0"`, "role_login", `"roleLevel":"1","vipGrade":"0","activeValue":"0"`},
	} {
		out, err := adaptRoleEvent(internalRoleEnvelope(roleEventBody(tc.event, roleDetails, tc.fields)), "fangzhou")
		if err != nil {
			t.Fatal(err)
		}
		want := `{"event":"` + tc.wantEvent + `","ext":{` + common + tc.wantFields + `}}`
		var expected, actual any
		if json.Unmarshal([]byte(want), &expected) != nil || json.Unmarshal(out, &actual) != nil || !reflect.DeepEqual(expected, actual) {
			t.Fatalf("got %s, want %s", out, want)
		}
	}
}

func TestEffectiveAndActiveEventRejectInvalidShapes(t *testing.T) {
	for _, tc := range []struct{ event, fields string }{
		{"role_active", `"effective_at_ms":1793700000123,"effective_value":1`},
		{"efficient_create_role", `"active_at_ms":1793700000123,"active_value":42`},
		{"efficient_create_role", `"effective_at_ms":1793700000123,"effective_value":1,"active_value":42`},
		{"efficient_create_role", `"effective_at_ms":1793700000123,"effective_value":null`},
		{"efficient_create_role", `"effective_at_ms":1793700000123,"effective_value":-1`},
		{"efficient_create_role", `"effective_at_ms":0,"effective_value":1`},
		{"role_active", `"active_at_ms":1793700000123`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":42,"effective_value":1`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":-1`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":"invalid"`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":1.5`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":9223372036854775808`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":null`},
		{"role_active", `"active_at_ms":1793700000123,"active_value":0,"active_value":1`},
		{"role_active", `"active_at_ms":0,"active_value":1`},
	} {
		if _, _, _, err := validateRoleEvent(internalRoleEnvelope(roleEventBody(tc.event, roleIdentity, tc.fields))); !errors.Is(err, model.ErrInvalidRoleEvent) {
			t.Errorf("accepted invalid role fields %s: %v", tc.fields, err)
		}
	}
}
