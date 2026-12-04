package eventarchive

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"hitall.com/middle-platform/sdk-service/internal/service"
	"hitall.com/middle-platform/sdk-service/internal/settings"
	"hitall.com/middle-platform/shared/bootstrap"
)

func awaitArchive(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline:=time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition(){return}
		time.Sleep(150*time.Millisecond)
	}
	t.Fatalf("timed out: %s",what)
}

// Test only uses disposable GitHub Actions containers; ordinary go test skips it.
func TestArchiveJetStreamMySQLIntegration(t *testing.T) {
	if os.Getenv("SDK_ARCHIVE_E2E")!="1"{t.Skip("requires disposable CI NATS/MySQL containers")}
	ctx,cancel:=context.WithCancel(context.Background())
	defer cancel()
	const dsn="root:archive-ci-only@tcp(127.0.0.1:13306)/sdk_archive_ci"
	const url="nats://127.0.0.1:14222"
	db,err:=bootstrap.OpenMySQL(bootstrap.MySQLConfig{DSN:dsn,MaxOpenConns:2,MaxIdleConns:1,ConnMaxLifetime:"2m"})
	if err!=nil{t.Fatal(err)}
	defer db.Close()
	awaitArchive(t,90*time.Second,"MySQL startup",func()bool{
		c,cancel:=context.WithTimeout(ctx,time.Second);defer cancel();return db.PingContext(c)==nil
	})
	ddl,err:=os.ReadFile("../../../db/archive/V0001__create_sdk_event_archive.sql")
	if err!=nil{t.Fatal(err)}
	if _,err=db.ExecContext(ctx,string(ddl));err!=nil{t.Fatal(err)}
	cfg:=settings.EventArchive{Enabled:true,URL:url,Stream:"SDK_EVENT_ARCHIVE",Subject:"sdk.event.archive",
		MaxAge:"0s",MaxBytes:5*1024*1024*1024,MaxMessages:10_000_000,Replicas:1,ConnectTimeout:"2s",PublishTimeout:"500ms"}
	var p *Publisher
	awaitArchive(t,20*time.Second,"JetStream startup",func()bool{
		c,cancel:=context.WithTimeout(ctx,2*time.Second);defer cancel()
		p,err=New(c,cfg);return err==nil
	})
	defer p.Close()
	js,err:=p.conn.JetStream()
	if err!=nil{t.Fatal(err)}
	// Publish before the consumer exists. The original message must remain available.
	record:=service.EventArchiveRecord{ID:"0123456789abcdef0123456789abcdef",ChannelAppID:42,EventType:"role_login",Env:"test",Data:json.RawMessage(`{"event":"role_login","ext":{"role_id":"r1"}}`)}
	if err=p.Archive(ctx,record);err!=nil{t.Fatal(err)}
	ln,err:=net.Listen("tcp","127.0.0.1:0")
	if err!=nil{t.Fatal(err)}
	addr:=ln.Addr().String()
	ln.Close()
	path:=filepath.Join(t.TempDir(),"worker.yaml")
	config:=fmt.Sprintf("enabled: true\nhealthAddress: %q\ndatabaseDSN: %q\neventArchive:\n  enabled: true\n  url: %q\n",addr,dsn,url)
	if err=os.WriteFile(path,[]byte(config),0600);err!=nil{t.Fatal(err)}
	t.Setenv("SDK_EVENT_ARCHIVE_URL",url)
	t.Setenv("SDK_EVENT_WORKER_DSN",dsn)
	done:=make(chan error,1)
	go func(){done<-RunWorker(ctx,path)}()
	defer func(){
		cancel()
		select{case err:=<-done:if err!=nil{t.Errorf("worker: %v",err)}
		case <-time.After(15*time.Second):t.Error("worker did not shut down")}
	}()
	client:=http.Client{Timeout:time.Second}
	awaitArchive(t,15*time.Second,"worker readiness",func()bool{
		r,err:=client.Get("http://"+addr+"/health/ready")
		if err!=nil{return false}
		r.Body.Close()
		return r.StatusCode==200
	})
	waitRow:=func()bool{
		var app int64
		var event,env,data string
		err:=db.QueryRowContext(ctx,"SELECT channel_app_id,event_type,env,JSON_UNQUOTE(JSON_EXTRACT(data,'$.ext.role_id')) FROM sdk_event_archive WHERE id=?",record.ID).Scan(&app,&event,&env,&data)
		return err==nil&&app==42&&event=="role_login"&&env=="test"&&data=="r1"
	}
	awaitArchive(t,15*time.Second,"original row committed",waitRow)
	drained:=func()bool{
		info,err:=js.StreamInfo(cfg.Stream)
		return err==nil&&info.State.Msgs==0
	}
	awaitArchive(t,15*time.Second,"committed message ACK",drained)
	// Force a broker-distinct delivery with the same database ID to verify DB idempotency.
	raw,err:=json.Marshal(record)
	if err!=nil{t.Fatal(err)}
	msg:=nats.NewMsg(cfg.Subject)
	msg.Header=nats.Header{}
	msg.Header.Set("Nats-Msg-Id","ci-duplicate-delivery")
	msg.Data=raw
	if _,err=js.PublishMsg(msg);err!=nil{t.Fatal(err)}
	awaitArchive(t,15*time.Second,"duplicate acknowledged",drained)
	var count int
	if err=db.QueryRowContext(ctx,"SELECT COUNT(*) FROM sdk_event_archive WHERE id=?",record.ID).Scan(&count);err!=nil||count!=1{t.Fatalf("duplicate row: %d %v",count,err)}
	if _,err=js.Publish(cfg.Subject,[]byte(`{"bad":true}`));err!=nil{t.Fatal(err)}
	awaitArchive(t,15*time.Second,"invalid message durably dead-lettered",func()bool{
		info,err:=js.StreamInfo(deadLetterStream)
		return err==nil&&info.State.Msgs==1&&drained()
	})
}
