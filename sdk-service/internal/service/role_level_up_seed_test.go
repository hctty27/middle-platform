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
	"hitall.com/middle-platform/shared/signature"
	archivepolicy "hitall.com/middle-platform/shared/eventarchive"
)

func loadRoleLevelUpSeedCatalog(t *testing.T) *EventCatalog {
	t.Helper()
	raw, err := os.ReadFile("../../../db/incremental/V0040__role_level_up_event.sql")
	if err != nil {
		t.Fatal(err)
	}
	schemaMatch := regexp.MustCompile("'role_level_up','角色升级','\\[\\]','schema','([^']+)'").FindSubmatch(raw)
	if len(schemaMatch) != 2 {
		t.Fatal("missing role_level_up SQL seed")
	}
	var schema eventSchema
	if err := strictEventJSON(schemaMatch[1], &schema); err != nil {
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
		current: &eventSnapshot{definitions: map[string]*eventDefinition{"game/role_level_up": def}},
		expires: time.Now().Add(time.Hour),
	}
}

func TestRoleLevelUpSeed(t *testing.T) {
	catalog := loadRoleLevelUpSeedCatalog(t)
	snapshot := catalog.current
	const baseRole = `{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":10}`
	for _, tc := range []struct {
		name string
		body string
		ok   bool
	}{
		{"minimal", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `}}`, true},
		{"with_optionals", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":20,"vip_level":2,"reincarnation_level":1,"current_server_id":"2","current_server_name":"二区"},"previous_level":9}}`, true},
		{"zero_levels", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":0},"previous_level":0}}`, true},
		{"missing_role_level", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区"}}}`, false},
		{"negative_role_level", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":-1}}}`, false},
		{"negative_previous_level", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"previous_level":-1}}`, false},
		{"null_previous_level", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"previous_level":null}}`, false},
		{"reject_family", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"family":{"family_id":"f1","family_name":"家族"}}}`, false},
		{"reject_combat_power", `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":` + baseRole + `,"combat_power":100}}`, false},
		{"invalid_time", `{"event":"role_level_up","event_time_ms":0,"ext":{"role":` + baseRole + `}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, _, err := snapshot.gameData([]byte(tc.body))
			if tc.ok {
				if err != nil || name != "role_level_up" {
					t.Fatalf("expected valid, got name=%q err=%v", name, err)
				}
			} else if err == nil {
				t.Fatalf("expected invalid body to fail: %s", tc.body)
			}
		})
	}
}

func TestRoleLevelUpArchiveOnlyWithoutMapping(t *testing.T) {
	catalog := loadRoleLevelUpSeedCatalog(t)
	raw := `{"event":"role_level_up","event_time_ms":1793700000123,"ext":{"role":{"open_id":"u1","role_id":"r1","role_name":"角色甲","original_server_id":"1","original_server_name":"一区","role_level":12},"previous_level":11}}`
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
		policy:             archivepolicy.Policy{Enabled: true, Mode: "selected", EventTypes: []string{"role_level_up"}},
	}
	sender := &fakePlatformSender{}
	archiver := &fakeEventArchiver{}
	svc := &OutboundService{Routes: routes, Sender: sender, Archiver: archiver, EventCatalog: catalog}
	if err := svc.ReportEvent(signReq(), "test", "110006", body); err != nil {
		t.Fatalf("expected archive-only role_level_up to succeed, got %v", err)
	}
	if len(archiver.records) != 1 || archiver.records[0].EventType != "role_level_up" || string(archiver.records[0].Data) != raw {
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
