package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
	"hitall.com/middle-platform/shared/signature"
)

type catalogServerRoutes struct {
	targets []model.ServerEventTarget
}

func (r catalogServerRoutes) LookupServerEvent(_ context.Context, _, _, _ string) (model.ServerEventRoute, error) {
	return model.ServerEventRoute{Env: "test", GameSecret: "game-secret", Targets: r.targets}, nil
}

type catalogDelivery struct {
	app, secret, code string
	body []byte
}

type catalogServerSender struct {
	started chan catalogDelivery
	release chan struct{}
}

func (s *catalogServerSender) Send(ctx context.Context, code, app, secret string, body []byte) error {
	select {
	case s.started <- catalogDelivery{app, secret, code, body}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.release:
		if app == "app-fail" {
			return platform.ErrPublishRejected
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func signedCatalogServer(t *testing.T, raw []byte) (*http.Request, model.ServerEventRequest) {
	t.Helper()
	var input model.ServerEventRequest
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/service/events/server", bytes.NewReader(raw))
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), hex.EncodeToString(random[:])
	req.Header.Set("x-timestamp", ts)
	req.Header.Set("x-nonce", nonce)
	req.Header.Set("x-signature", signature.SignGameBodyRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), ts, nonce, raw))
	return req, input
}

func catalogTarget(app, channel string) model.ServerEventTarget {
	return model.ServerEventTarget{AppCode: app, AppStatus: 1, GlobalEnabled: 1, ChannelEnabled: 1,
		ConfigValid: true, EventReportChannel: channel, AppSecret: app + "-secret"}
}

func TestCatalogServerOpenParity(t *testing.T) {
	// Read the actual migration mapping instead of maintaining a second copy.
	m := seededServerOpenMapping(t)
	d := &eventDefinition{mode: "legacy_server", enabled: true, mappings: map[string]*eventMapping{"wanxin": m}}
	s := &eventSnapshot{definitions: map[string]*eventDefinition{"server/server_open": d}}
 migrated:=standardMigrationDefinition(t,"server","server_open")
 migrated.mappings["wanxin"]=standardMigrationMapping(t,"server","server_open","wanxin","open_server_notice")
 current:=&eventSnapshot{definitions:map[string]*eventDefinition{"server/server_open":migrated}}
	for _, kind := range []string{"", `,"server_open_type":1`, `,"server_open_type":2`} {
		raw := []byte(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_open","event_time_ms":1793700000123,"ext":{"server_id":"s1","server_name":"一区"` + kind + "}}")
		var input model.ServerEventRequest
		if err := json.Unmarshal(raw, &input); err != nil { t.Fatal(err) }
		want, err := prepareServerEvent(input)
		if err != nil { t.Fatal(err) }
		def, data, err := s.server(input, raw)
		if err != nil { t.Fatal(err) }
		got, err := def.mappings["wanxin"].apply(data)
  nd,ndata,nerr:=current.server(input,raw);if nerr!=nil{t.Fatal(nerr)}
  next,nerr:=nd.mappings["wanxin"].apply(ndata);if nerr!=nil||!bytes.Equal(next,got){t.Fatalf("V0030 got %s want %s err %v",next,got,nerr)}
		if err != nil || !bytes.Equal(want, got) { t.Fatalf("raw=%s got=%s want=%s err=%v", raw, got, want, err) }
	}

}

func TestCatalogServerFanoutUsesEachMappingAndWaitsForAll(t *testing.T) {
	var schema eventSchema
	if err := strictEventJSON([]byte(`{"type":"object","additionalProperties":false,"required":["online"],"properties":{"online":{"type":"integer","minimum":0}}}`), &schema); err != nil {
		t.Fatal(err)
	}
	if err := schema.compile(0); err != nil {
		t.Fatal(err)
	}
	mapping := func(name, field string) *eventMapping {
		t.Helper()
		m, err := compileEventMapping(name, []byte(`[{"from":"/ext/online","to":"/ext/`+field+`","required":true}]`))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	disabled := mapping("disabled", "count")
	disabled.enabled = false
	d := &eventDefinition{mode: "schema", enabled: true, schema: &schema, mappings: map[string]*eventMapping{
		"wanxin": mapping("wanxin_online", "count"), "fangzhou": mapping("fangzhou_online", "onlineCount"), "disabled": disabled,
	}}
	snapshot := &eventSnapshot{definitions: map[string]*eventDefinition{"server/server_online": d}}
	catalog := &EventCatalog{current: snapshot, expires: time.Now().Add(time.Hour)}
	targets := []model.ServerEventTarget{catalogTarget("app-fail", "wanxin"), catalogTarget("app-fz", "fangzhou"),
		catalogTarget("app-skip", "disabled"), catalogTarget("app-unmapped", "unknown")}
	for i := 0; i < 10; i++ {
		targets = append(targets, catalogTarget(fmt.Sprintf("app-wx-%d", i), "wanxin"))
	}
	const eligible = 12
	sender := &catalogServerSender{started: make(chan catalogDelivery, len(targets)), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func(){ releaseOnce.Do(func(){close(sender.release)}) }
	defer release()
	svc := &OutboundService{ServerEventRoutes: catalogServerRoutes{targets}, Sender: sender, EventCatalog: catalog}
	raw := []byte(`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_online","event_time_ms":1793700000123,"ext":{"online":0}}`)
	req, input := signedCatalogServer(t, raw)
	ctx,cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	req = req.WithContext(ctx)
	type result struct { report model.ServerEventReport; err error }
	done := make(chan result, 1)
	go func(){ report,err := svc.ReportServerEvent(req,input,raw); done <- result{report,err} }()
	seen := map[string]bool{}
	for i := 0; i < eligible; i++ {
		select {
		case got := <-sender.started:
			if seen[got.app] || got.code != "event_report" || got.secret != got.app+"-secret" { t.Fatalf("wrong delivery: %+v",got) }
			seen[got.app]=true
			want := `{"event":"wanxin_online","ext":{"count":0}}`
			if got.app=="app-fz"{want=`{"event":"fangzhou_online","ext":{"onlineCount":0}}`}
			if got.app=="app-skip" || got.app=="app-unmapped" || string(got.body)!=want { t.Fatalf("unexpected delivery %s: %s",got.app,got.body) }
		case <-ctx.Done():
			t.Fatalf("only %d targets started", i)
		}
	}
	select { case <-done: t.Fatal("returned before platform responses"); default: }
	release()
	select {
	case got := <-done:
		r := got.report
		if got.err!=nil || r.Total!=14 || r.Success!=11 || r.Failed!=1 || r.Skipped!=2 || len(r.Results)!=14 {t.Fatalf("unexpected report %+v: %v",r,got.err)}
		if r.Results[0].Reason!="platform_rejected" || r.Results[2].Reason!="event_not_supported" || r.Results[3].Reason!="event_not_supported" {t.Fatalf("unexpected reasons %+v",r.Results)}
	case <-ctx.Done(): t.Fatal("did not return after all deliveries")
	}
	select {case extra:=<-sender.started:t.Fatalf("unexpected extra delivery %+v",extra);default:}

	// Invalid registered and unknown events must fail before any platform call.
	for _, tc := range []struct{body string; want error}{
		{`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"server_online","event_time_ms":1,"ext":{"online":-1}}`,model.ErrInvalidServerEvent},
		{`{"game_code":"g","region_code":"r","server_group_code":"sg","event":"unknown","event_time_ms":1,"ext":{}}`,model.ErrUnsupportedServerEvent},
	}{
		raw:=[]byte(tc.body)
		req,input:=signedCatalogServer(t,raw)
		if _,err:=svc.ReportServerEvent(req,input,raw);!errors.Is(err,tc.want){t.Fatalf("got %v want %v",err,tc.want)}
		select{case extra:=<-sender.started:t.Fatalf("invalid event delivered %+v",extra);default:}
	}
}

// Read the seeded open-event rule from the real SQL migration.
func seededServerOpenMapping(t *testing.T) *eventMapping {
	t.Helper()
	raw,err:=os.ReadFile("../../../db/config_center/archive/V0028__event_mapping_engine.sql")
	if err!=nil{t.Fatal(err)}
	re:=regexp.MustCompile(`SELECT p\.id,d\.id,'open_server_notice','([^']+)'`)
	match:=re.FindSubmatch(raw)
	if len(match)!=2{t.Fatal("missing seeded server_open rule")}
	m,err:=compileEventMapping("open_server_notice",match[1])
	if err!=nil{t.Fatal(err)}
	return m
}
