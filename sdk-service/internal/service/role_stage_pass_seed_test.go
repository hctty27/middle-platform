package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/model"
	archivepolicy "hitall.com/middle-platform/shared/eventarchive"
	"hitall.com/middle-platform/shared/signature"
)

func loadRoleStagePassSeedCatalog(t *testing.T) *EventCatalog {
	t.Helper()
	incRaw, err := os.ReadFile("../../../db/incremental/V0042__role_stage_pass_event.sql")
	if err != nil {
		t.Fatal(err)
	}
	fullRaw, err := os.ReadFile("../../../db/full/config_center.sql")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`'role_stage_pass','角色关卡通过','\[\]','schema','([^']+)'`)
	incMatch := re.FindSubmatch(incRaw)
	fullMatch := re.FindSubmatch(fullRaw)
	if len(incMatch) != 2 || len(fullMatch) != 2 {
		t.Fatal("missing role_stage_pass SQL seed")
	}
	if string(incMatch[1]) != string(fullMatch[1]) {
		t.Fatal("role_stage_pass ext_schema differs between V0042 and full config_center.sql")
	}
	var schema eventSchema
	if err := strictEventJSON(incMatch[1], &schema); err != nil {
		t.Fatal(err)
	}
	if err := schema.compile(0); err != nil {
		t.Fatal(err)
	}
	def := &eventDefinition{
		mode:     "schema",
		enabled:  true,
		schema:   &schema,
		mappings: map[string]*eventMapping{},
	}
	return &EventCatalog{
		current: &eventSnapshot{definitions: map[string]*eventDefinition{"game/role_stage_pass": def}},
		expires: time.Now().Add(time.Hour),
	}
}

func TestRoleStagePassSeed(t *testing.T) {
	catalog := loadRoleStagePassSeedCatalog(t)
	snapshot := catalog.current
	const baseRole = `{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区"}`
	for _, tc := range []struct {
		name string
		body string
		ok   bool
	}{
		{"minimal", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":"100105"}}`, true},
		{"with_optionals", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":20,"vip_level":2,"current_server_id":"2","current_server_name":"二区"},"stage_id":"100105","stage_name":"第一章-第5关","previous_stage_id":"100104"}}`, true},
		{"missing_stage_id", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `}}`, false},
		{"empty_stage_id", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":""}}`, false},
		{"blank_stage_id", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":"   "}}`, false},
		{"numeric_stage_id", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":100105}}`, false},
		{"blank_stage_name", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":"100105","stage_name":" "}}`, false},
		{"blank_previous_stage_id", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":"100105","previous_stage_id":""}}`, false},
		{"null_stage_name", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":"100105","stage_name":null}}`, false},
		{"unknown_field", `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"stage_id":"100105","stars":3}}`, false},
		{"invalid_time", `{"event":"role_stage_pass","event_time_ms":0,"ext":{"role":` + baseRole + `,"stage_id":"100105"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, _, err := snapshot.gameData([]byte(tc.body))
			if tc.ok {
				if err != nil || name != "role_stage_pass" {
					t.Fatalf("expected valid, got name=%q err=%v", name, err)
				}
			} else if err == nil {
				t.Fatalf("expected invalid body to fail: %s", tc.body)
			}
		})
	}
}

func TestRoleStagePassArchiveOnlyWithoutMapping(t *testing.T) {
	catalog := loadRoleStagePassSeedCatalog(t)
	raw := `{"event":"role_stage_pass","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":12},"stage_id":"100105","stage_name":"第一章-第5关","previous_stage_id":"100104"}}`
	body := []byte(raw)
	signReq := func() *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/service/events/test", nil)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "0011223344556677"
		req.Header.Set("x-app-id", "110006")
		req.Header.Set("x-timestamp", ts)
		req.Header.Set("x-nonce", nonce)
		req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), http.MethodPost, req.URL.EscapedPath(), "110006", ts, nonce, body))
		return req
	}

	routes := &fakeOutboundRoutes{
		enabled:            true,
		eventReportChannel: "fangzhou",
		policy:             archivepolicy.Policy{Enabled: true, Mode: "selected", EventTypes: []string{"role_stage_pass"}},
	}
	sender := &fakePlatformSender{}
	archiver := &fakeEventArchiver{}
	svc := &OutboundService{Routes: routes, Sender: sender, Archiver: archiver, EventCatalog: catalog}
	if err := svc.ReportEvent(signReq(), "test", "110006", body); err != nil {
		t.Fatalf("expected archive-only role_stage_pass to succeed, got %v", err)
	}
	if len(archiver.records) != 1 || archiver.records[0].EventType != "role_stage_pass" || string(archiver.records[0].Data) != raw {
		t.Fatalf("unexpected archived records: %+v", archiver.records)
	}
	if sender.calls != 0 {
		t.Fatalf("expected 0 platform sends without mapping, got %d", sender.calls)
	}

	routes.policy = archivepolicy.Policy{Enabled: true, Mode: "selected", EventTypes: []string{"role_login"}}
	if err := svc.ReportEvent(signReq(), "test", "110006", body); !errors.Is(err, model.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig when neither archived nor mapped, got %v", err)
	}
}
