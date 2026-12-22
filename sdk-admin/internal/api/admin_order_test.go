package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestAdminOrderFilter(t *testing.T) {
	now := time.Date(2026, 11, 17, 1, 0, 0, 0, time.UTC)
	cases := []struct {
		query string
		fragment string
		ok bool
	}{
		{"gameId=1&env=prod", "env=?", true},
		{"gameId=1&env=test", "env IN ('test','review')", true},
		{"gameId=1&env=review", "env IN ('test','review')", true},
		{"gameId=1", "game_id=?", true},
		{"gameId=1&gameOrderId=abc", "game_order_id=?", true},
		{"gameId=1&notifyStatus=2", "payment_status=1", true},
		{"gameId=1&notifyStatus=3", "payment_status=1", true},
		{"gameId=1&notifyStatus=4", "payment_status=1", true},
		{"gameId=1&notifyStatus=5", "", false},
		{"gameId=1&pageSize=101", "", false},
		{"gameId=1&env=bad", "", false},
		{"gameId=1&cursor=bad", "", false},
		{"gameId=1&startTime=2026-01-01T00:00:00Z&endTime=2026-03-01T00:00:00Z", "created_at>=? AND created_at<?", true},
		{"gameId=551&startTime=2026-10-31T16:00:00.000Z&endTime=2026-12-31T16:00:00.000Z", "created_at>=? AND created_at<?", true},
		{"gameId=1&startTime=2020-01-01T00:00:00Z&endTime=2027-01-01T00:00:00Z", "created_at>=? AND created_at<?", true},
		{"gameId=1&gameOrderId=abc&startTime=2020-01-01T00:00:00Z&endTime=2027-01-01T00:00:00Z", "created_at>=? AND created_at<?", true},
		{"gameId=1&startTime=2026-03-01T00:00:00Z&endTime=2026-01-01T00:00:00Z", "", false},
		{"gameId=1&startTime=2026-01-01T00:00:00Z", "", false},
		{"gameId=1&startTime=invalid&endTime=2026-03-01T00:00:00Z", "", false},
		{"env=prod", "", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
		where, args, size, ok := orderListFilter(req)
		if ok != tc.ok || (ok && (!strings.Contains(where, tc.fragment) || len(args)==0 || size!=20)) {
			t.Errorf("%s: where=%q args=%v size=%d ok=%v",tc.query,where,args,size,ok)
		}
		if ok && !strings.Contains(tc.query,"startTime") && strings.Contains(where,"created_at>=?") {
			t.Fatal("no date filter must allow all historical orders")
		}
	}
	start,end:=orderAdminDay(now)
	if start.Format(time.RFC3339)!="2026-11-16T16:00:00Z" || end.Sub(start)!=24*time.Hour {
		t.Fatal("incorrect Beijing day boundary")
	}
	cursor:=base64.RawURLEncoding.EncodeToString([]byte("2026-11-17T00:00:00Z|123"))
	where,_,_,ok:=orderListFilter(httptest.NewRequest(http.MethodGet,"/?gameId=1&cursor="+cursor,nil))
	if !ok || !strings.Contains(where,"id<?") {t.Fatal("missing stable keyset cursor")}
}

func TestAdminOrderRouteRejectsInvalidScope(t *testing.T) {
	mux:=http.NewServeMux()
	registerAdminOrderRoutes(mux,nil)
	for _,p:=range []string{"/api/sdk/admin/orders","/api/sdk/admin/orders/stats","/api/sdk/admin/orders/123"} {
		rec:=httptest.NewRecorder()
		mux.ServeHTTP(rec,httptest.NewRequest(http.MethodGet,p,nil))
		if rec.Code!=400 {t.Fatalf("%s: %d",p,rec.Code)}
	}
}

type orderTestConnector struct {
	identity []driver.Value
	queries []string
}

func (c *orderTestConnector) Connect(context.Context) (driver.Conn, error) { return &orderTestConn{c}, nil }
func (c *orderTestConnector) Driver() driver.Driver { return orderTestDriver{} }
type orderTestDriver struct{}
func (orderTestDriver) Open(string) (driver.Conn, error) { return nil, fmt.Errorf("use connector") }
type orderTestConn struct { connector *orderTestConnector }
func (*orderTestConn) Prepare(string) (driver.Stmt, error) { return nil, fmt.Errorf("unexpected prepare") }
func (*orderTestConn) Close() error { return nil }
func (*orderTestConn) Begin() (driver.Tx, error) { return nil, fmt.Errorf("unexpected transaction") }
func (c *orderTestConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.connector.queries = append(c.connector.queries, query)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	values := []driver.Value{int64(7), int64(1), "app", "test", "order", "", "pkg_001", "月卡礼包", int64(100), nil, int64(0), int64(0), int64(0), now, nil}
	if strings.Contains(query, "attach,role_id,original_server_id,current_server_id,open_id") {
		if len(args) != 2 || args[0].Value != int64(7) || args[1].Value != int64(1) { return nil, fmt.Errorf("incorrect detail scope: %v", args) }
		values = append(values, "", c.connector.identity[0], c.connector.identity[1], c.connector.identity[2], c.connector.identity[3], nil, nil, nil, "")
	}
	return &orderTestRows{values: values}, nil
}
type orderTestRows struct { values []driver.Value; consumed bool }
func (r *orderTestRows) Columns() []string { return make([]string, len(r.values)) }
func (*orderTestRows) Close() error { return nil }
func (r *orderTestRows) Next(dest []driver.Value) error {
	if r.consumed { return io.EOF }
	r.consumed = true
	copy(dest, r.values)
	return nil
}

func TestAdminOrderDetailIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		identity []driver.Value
		want []any
	}{
		{"null", []driver.Value{nil, nil, nil, nil}, []any{nil, nil, nil, nil}},
		{"values", []driver.Value{"role-123", "s1", "s2", "openid"}, []any{"role-123", "s1", "s2", "openid"}},
		{"empty strings", []driver.Value{"", nil, "", ""}, []any{"", nil, "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connector := &orderTestConnector{identity: tc.identity}
			db := sql.OpenDB(connector)
			defer db.Close()
			mux := http.NewServeMux()
			registerAdminOrderRoutes(mux, db)
			for _, path := range []string{"/api/sdk/admin/orders/7?gameId=1", "/api/sdk/admin/orders?gameId=1"} {
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				if rec.Code != http.StatusOK { t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String()) }
				var body struct { Data map[string]any `json:"data"` }
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil { t.Fatal(err) }
				item := body.Data
				list := strings.Contains(path, "orders?")
				if list { item = body.Data["items"].([]any)[0].(map[string]any) }
				if item["amount"] != float64(100) || item["paidAmount"] != nil {
					t.Fatalf("unexpected order amounts: %v", item)
				}
				if item["productId"] != "pkg_001" || item["productName"] != "月卡礼包" {
					t.Fatalf("unexpected product fields: %v", item)
				}
				for i, key := range []string{"roleId", "originalServerId", "currentServerId", "openId"} {
					value, found := item[key]
					if list && found { t.Fatalf("list unexpectedly contains %s", key) }
					if !list && (!found || value != tc.want[i]) { t.Errorf("%s = %v (present %v), want %v", key, value, found, tc.want[i]) }
				}
			}
			for _, col := range []string{"role_id", "original_server_id", "current_server_id", "open_id"} {
				if strings.Contains(connector.queries[1], col) { t.Fatalf("identity selected in list query: %s", connector.queries[1]) }
			}
		})
	}
}

// Only use the disposable CI DSN. A session-local temporary table shadows game_order
// without touching the persistent table used by the store package's tests.
func TestAdminOrderRetryMySQL(t *testing.T) {
	dsn:=os.Getenv("TEST_SDK_ADMIN_DB_DSN")
	if dsn=="" {t.Skip("TEST_SDK_ADMIN_DB_DSN not configured")}
	db,err:=sql.Open("mysql",dsn)
	if err!=nil {t.Fatal(err)}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	schema,err:=os.ReadFile(filepath.Join("..","..","..","db","incremental","V0001__add_game_order.sql"))
	if err!=nil {t.Fatal(err)}
	ddl:=strings.Replace(string(schema),"CREATE TABLE game_order","CREATE TEMPORARY TABLE game_order",1)
	if ddl==string(schema) {t.Fatal("cannot construct temporary order schema")}
	if _,err=db.Exec(ddl);err!=nil {t.Fatal(err)}
	if _,err=db.Exec("ALTER TABLE game_order ADD COLUMN paid_amount BIGINT UNSIGNED DEFAULT NULL, DROP CHECK chk_order_notify, ADD CONSTRAINT chk_order_notify CHECK (notify_status IN (0,1,2,3,4))");err!=nil {t.Fatal(err)}
	insert:=`INSERT INTO game_order(id,appid,game_id,env,game_order_id,amount,attach,game_notify_url,payment_status,notify_status,notify_attempts,last_notify_at,next_notify_at)
	VALUES (1,'app',1,'test','retry',100,'','https://game.example/notify',1,2,3,DATE_SUB(UTC_TIMESTAMP(),INTERVAL 90 SECOND),DATE_ADD(UTC_TIMESTAMP(),INTERVAL 120 SECOND)),
	(2,'app',1,'test','leased',100,'','https://game.example/notify',1,2,3,UTC_TIMESTAMP(),DATE_ADD(UTC_TIMESTAMP(),INTERVAL 60 SECOND)),
	(3,'app',1,'test','unpaid',100,'','https://game.example/notify',0,2,0,NULL,DATE_ADD(UTC_TIMESTAMP(),INTERVAL 120 SECOND)),
	(4,'app',1,'test','success',100,'','https://game.example/notify',1,1,1,NULL,NULL)`
	if _,err=db.Exec(insert);err!=nil {t.Fatal(err)}
	if _,err=db.Exec(`INSERT INTO game_order(id,appid,game_id,env,game_order_id,amount,paid_amount,attach,game_notify_url,payment_status,notify_status) VALUES (5,'app',1,'test','held',100,30,'','https://game.example/notify',1,3),(6,'app',1,'test','reject',100,30,'','https://game.example/notify',1,3)`);err!=nil {t.Fatal(err)}
	mux:=http.NewServeMux()
	registerAdminOrderRoutes(mux,db)
	cases:=[]struct{path string;want int}{
		{"1/retry?gameId=2",409},{"2/retry?gameId=1",409},{"3/retry?gameId=1",409},
		{"4/retry?gameId=1",409},{"1/retry?gameId=1",200},{"1/retry?gameId=1",409},
		{"5/retry?gameId=1",409},{"5/manual-fulfillment?gameId=2",409},{"3/manual-fulfillment?gameId=1",409},{"5/manual-fulfillment?gameId=1",200},{"5/manual-fulfillment?gameId=1",409},
	}
	for _,tc:=range cases {
		rec:=httptest.NewRecorder()
		mux.ServeHTTP(rec,httptest.NewRequest(http.MethodPost,"/api/sdk/admin/orders/"+tc.path,nil))
		if rec.Code!=tc.want {t.Fatalf("%s got %d: %s",tc.path,rec.Code,rec.Body.String())}
	}
	for _,tc:=range []struct{path,body string;want int}{
		{"6/reject-fulfillment?gameId=1",`{"reason":"  "}`,400},
		{"6/reject-fulfillment?gameId=1",`{"reason":"`+strings.Repeat("a",201)+`"}`,400},
		{"6/reject-fulfillment?gameId=1",`{"reason":"a\nb"}`,400},
		{"6/reject-fulfillment?gameId=2",`{"reason":"verified abnormal"}`,409},
		{"5/reject-fulfillment?gameId=1",`{"reason":"verified abnormal"}`,409},
		{"6/reject-fulfillment?gameId=1",`{"reason":" verified abnormal "}`,200},
		{"6/reject-fulfillment?gameId=1",`{"reason":"changed"}`,409},
		{"6/manual-fulfillment?gameId=1","",409},
		{"6/retry?gameId=1","",409},
	} {
		rec:=httptest.NewRecorder()
		mux.ServeHTTP(rec,httptest.NewRequest(http.MethodPost,"/api/sdk/admin/orders/"+tc.path,strings.NewReader(tc.body)))
		if rec.Code!=tc.want {t.Fatalf("%s got %d: %s",tc.path,rec.Code,rec.Body.String())}
	}
	var rejectedStatus, paymentStatus, paidAmount int
	var reason string
	var next *time.Time
	err=db.QueryRow("SELECT notify_status,payment_status,paid_amount,last_notify_error,next_notify_at FROM game_order WHERE id=6").Scan(&rejectedStatus,&paymentStatus,&paidAmount,&reason,&next)
	if err!=nil || rejectedStatus!=4 || paymentStatus!=1 || paidAmount!=30 || reason!="verified abnormal" || next!=nil {t.Fatalf("reject state: %v %d %d %d %q %v",err,rejectedStatus,paymentStatus,paidAmount,reason,next)}
	var attempts int
	var status int
	var due bool
	err=db.QueryRow("SELECT notify_attempts,notify_status,next_notify_at<=UTC_TIMESTAMP() FROM game_order WHERE id=1").Scan(&attempts,&status,&due)
	if err!=nil || attempts!=3 || status!=2 || !due {t.Fatalf("retry changed order state: %v %d %d %v",err,attempts,status,due)}
	err=db.QueryRow("SELECT notify_attempts,notify_status,next_notify_at<=UTC_TIMESTAMP() FROM game_order WHERE id=5").Scan(&attempts,&status,&due)
	if err!=nil || attempts!=0 || status!=0 || !due {t.Fatalf("manual release: %v %d %d %v",err,attempts,status,due)}
}
