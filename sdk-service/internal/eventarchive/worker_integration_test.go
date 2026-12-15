package eventarchive

import (
	"context"
	"encoding/json"
	"errors"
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
		time.Sleep(50*time.Millisecond)
	}
	t.Fatalf("timed out: %s",what)
}

// Test only uses disposable GitHub Actions containers; ordinary go test skips it.
func TestArchiveJetStreamMySQLIntegration(t *testing.T) {
	if os.Getenv("SDK_ARCHIVE_E2E")!="1"{t.Skip("requires disposable CI NATS/MySQL containers")}
	ctx,cancel:=context.WithCancel(context.Background())
	defer cancel()
	const dsn="root:archive-ci-only@tcp(127.0.0.1:13306)/config_center"
	const url="nats://127.0.0.1:14222"
	db,err:=bootstrap.OpenMySQL(bootstrap.MySQLConfig{DSN:dsn,MaxOpenConns:2,MaxIdleConns:1,ConnMaxLifetime:"2m"})
	if err!=nil{t.Fatal(err)}
	defer db.Close()
	awaitArchive(t,90*time.Second,"MySQL startup",func()bool{
		c,cancel:=context.WithTimeout(ctx,time.Second);defer cancel();return db.PingContext(c)==nil
	})
	ddl,err:=os.ReadFile("../../../db/incremental/V0031__create_sdk_event_archive.sql")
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
	go func(){done<-runWorker(ctx,path,25*time.Millisecond)}()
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

	// The real SDK-side asynchronous publisher must survive HTTP cancellation
	// and deliver the original event through JetStream into config_center.
	async, err := NewAsync(ctx, cfg)
	if err != nil { t.Fatal(err) }
	asyncRecord := service.EventArchiveRecord{
		ID: "55555555555555555555555555555555", ChannelAppID: 42,
		EventType: "role_login", Env: "prod", Data: json.RawMessage(`{"event":"role_login","ext":{"role_id":"async-ci"}}`),
	}
	requestCtx, cancelRequest := context.WithCancel(ctx)
	err = async.Archive(requestCtx, asyncRecord)
	cancelRequest()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	async.Shutdown(shutdownCtx)
	cancelShutdown()
	if err != nil { t.Fatal(err) }
	if async.published.Load() != 1 { t.Fatal("async publisher did not receive PubAck") }
	awaitArchive(t,15*time.Second,"async event committed",func()bool{
		var env, role string
		err := db.QueryRowContext(ctx,"SELECT env,JSON_UNQUOTE(JSON_EXTRACT(data,'$.ext.role_id')) FROM sdk_event_archive WHERE id=?",asyncRecord.ID).Scan(&env,&role)
		return err==nil && env=="prod" && role=="async-ci"
	})
	awaitArchive(t,15*time.Second,"async message acknowledged",drained)

	// A transient MySQL write failure must be retried ten times before DLQ transfer.
	retryRecord:=service.EventArchiveRecord{ID:"abcdef0123456789abcdef0123456789",ChannelAppID:42,EventType:"role_login",Env:"test",Data:json.RawMessage(`{"event":"role_login","ext":{"role_id":"r2"}}`)}
	if _,err=db.ExecContext(ctx,"RENAME TABLE sdk_event_archive TO sdk_event_archive_unavailable");err!=nil{t.Fatal(err)}
	tableRenamed:=true
	defer func(){if tableRenamed{_,_ = db.ExecContext(context.Background(),"RENAME TABLE sdk_event_archive_unavailable TO sdk_event_archive")}}()
	if err=p.Archive(ctx,retryRecord);err!=nil{t.Fatal(err)}
	awaitArchive(t,15*time.Second,"database failure reaches DLQ after retry limit",func()bool{
		dlqInfo,dlqErr:=js.StreamInfo(deadLetterStream)
		sourceInfo,sourceErr:=js.StreamInfo(cfg.Stream)
		return dlqErr==nil&&sourceErr==nil&&dlqInfo.State.Msgs==1&&sourceInfo.State.Msgs==0
	})
	if _,err=db.ExecContext(ctx,"RENAME TABLE sdk_event_archive_unavailable TO sdk_event_archive");err!=nil{t.Fatal(err)}
	tableRenamed=false
	if err=db.QueryRowContext(ctx,"SELECT COUNT(*) FROM sdk_event_archive WHERE id=?",retryRecord.ID).Scan(&count);err!=nil||count!=0{t.Fatalf("failed database write unexpectedly committed: %d %v",count,err)}
	dlqRecord,err:=js.GetMsg(deadLetterStream,1,nats.Context(ctx))
	if err!=nil||dlqRecord.Header.Get("Archive-Failure")!="database_write_failed"{t.Fatalf("database failure DLQ record: %+v %v",dlqRecord,err)}

	// If the DLQ is unavailable, the source message must remain unacked and be retried.
	consumerBefore,err:=js.ConsumerInfo(cfg.Stream,durable)
	if err!=nil{t.Fatal(err)}
	if err=js.DeleteStream(deadLetterStream);err!=nil{t.Fatal(err)}
	if _,err=js.Publish(cfg.Subject,[]byte(`{"bad":true}`));err!=nil{t.Fatal(err)}
	awaitArchive(t,15*time.Second,"failed DLQ publish causes source redelivery",func()bool{
		consumer,consumerErr:=js.ConsumerInfo(cfg.Stream,durable)
		source,sourceErr:=js.StreamInfo(cfg.Stream)
		return consumerErr==nil&&sourceErr==nil&&consumer.NumRedelivered>consumerBefore.NumRedelivered&&source.State.Msgs==1
	})
	dlqConfig:=&nats.StreamConfig{Name:deadLetterStream,Subjects:[]string{deadLetterSubject},Storage:nats.FileStorage,
		Retention:nats.LimitsPolicy,Discard:nats.DiscardNew,MaxBytes:cfg.MaxBytes,MaxMsgs:cfg.MaxMessages,
		MaxMsgSize:maxArchiveMessageBytes,Replicas:cfg.Replicas,Duplicates:2*time.Minute}
	if _,err=js.AddStream(dlqConfig);err!=nil{t.Fatal(err)}
	awaitArchive(t,15*time.Second,"original message reaches DLQ after it recovers",func()bool{
		dlqInfo,dlqErr:=js.StreamInfo(deadLetterStream)
		sourceInfo,sourceErr:=js.StreamInfo(cfg.Stream)
		return dlqErr==nil&&sourceErr==nil&&dlqInfo.State.Msgs==1&&sourceInfo.State.Msgs==0
	})
	dlqRecord,err=js.GetMsg(deadLetterStream,1,nats.Context(ctx))
	if err!=nil||dlqRecord.Header.Get("Archive-Failure")!="invalid_message"{t.Fatalf("invalid message DLQ record: %+v %v",dlqRecord,err)}

	// A malformed JSON value can pass Go's decoder but fail MySQL's JSON column.
	// The valid sibling must still commit and must not be sent to the DLQ.
	const batchStream = "SDK_EVENT_ARCHIVE_BATCH_TEST"
	const batchSubject = "sdk.event.archive.batch-test"
	const batchDurable = "sdk-event-archive-batch-test"
	_, err = js.AddStream(&nats.StreamConfig{
		Name: batchStream, Subjects: []string{batchSubject}, Storage: nats.FileStorage,
		Retention: nats.WorkQueuePolicy, Discard: nats.DiscardNew,
		MaxBytes: cfg.MaxBytes, MaxMsgs: cfg.MaxMessages, MaxMsgSize: maxArchiveMessageBytes,
		Replicas: cfg.Replicas,
	})
	if err != nil { t.Fatal(err) }
	defer func() { _ = js.DeleteStream(batchStream) }()
	_, err = js.AddConsumer(batchStream, &nats.ConsumerConfig{
		Durable: batchDurable, AckPolicy: nats.AckExplicitPolicy, DeliverPolicy: nats.DeliverAllPolicy,
		FilterSubject: batchSubject, MaxDeliver: -1, MaxAckPending: 10,
	})
	if err != nil { t.Fatal(err) }
	batchSub, err := js.PullSubscribe(batchSubject, batchDurable, nats.Bind(batchStream, batchDurable))
	if err != nil { t.Fatal(err) }
	defer batchSub.Unsubscribe()

	validRecord := service.EventArchiveRecord{
		ID: "33333333333333333333333333333333", ChannelAppID: 42,
		EventType: "role_login", Env: "test",
		Data: json.RawMessage(`{"event":"role_login","ext":{"role_id":"valid-sibling"}}`),
	}
	validRaw, err := json.Marshal(validRecord)
	if err != nil { t.Fatal(err) }
	const invalidRecordID = "44444444444444444444444444444444"
	invalidRaw := []byte(`{"id":"44444444444444444444444444444444","channel_app_id":42,"event_type":"role_login","env":"test","data":{"text":"\ud800"}}`)
	if _, err := decodeRecord(invalidRaw); err != nil {
		t.Fatalf("expected Go JSON decoder to accept the MySQL-invalid original payload: %v", err)
	}
	dlqBefore, err := js.StreamInfo(deadLetterStream)
	if err != nil { t.Fatal(err) }
	if _, err = js.Publish(batchSubject, validRaw); err != nil { t.Fatal(err) }
	if _, err = js.Publish(batchSubject, invalidRaw); err != nil { t.Fatal(err) }
	firstBatch, fetchErr := batchSub.Fetch(2, nats.MaxWait(2*time.Second))
	if len(firstBatch) != 2 {
		t.Fatalf("expected both sibling records in one batch, got %d messages: %v", len(firstBatch), fetchErr)
	}
	stats:=&archiveStats{}
	processBatch(ctx, db, js, firstBatch, 25*time.Millisecond,stats)
	if stats.received.Load()!=2 || stats.persisted.Load()!=1 || stats.acked.Load()!=1 || stats.failed.Load()!=1 || stats.batchWriteFailed.Load()!=1 {t.Fatalf("unexpected mixed batch stats: received=%d persisted=%d acked=%d failed=%d batch failures=%d",stats.received.Load(),stats.persisted.Load(),stats.acked.Load(),stats.failed.Load(),stats.batchWriteFailed.Load())}

	batchDone := false
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var next []*nats.Msg
		next, fetchErr = batchSub.Fetch(1, nats.MaxWait(100*time.Millisecond))
		if len(next) > 0 {
			processBatch(ctx, db, js, next, 25*time.Millisecond,stats)
		} else if fetchErr != nil && !errors.Is(fetchErr, nats.ErrTimeout) {
			t.Fatalf("batch isolation fetch: %v", fetchErr)
		}
		var validCount, invalidCount int
		validErr := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sdk_event_archive WHERE id=?", validRecord.ID).Scan(&validCount)
		invalidErr := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sdk_event_archive WHERE id=?", invalidRecordID).Scan(&invalidCount)
		dlqInfo, dlqErr := js.StreamInfo(deadLetterStream)
		sourceInfo, sourceErr := js.StreamInfo(batchStream)
		if validErr == nil && invalidErr == nil && dlqErr == nil && sourceErr == nil &&
			validCount == 1 && invalidCount == 0 &&
			dlqInfo.State.Msgs == dlqBefore.State.Msgs+1 && sourceInfo.State.Msgs == 0 {
			batchDone = true
			break
		}
	}
	if !batchDone {
		t.Fatal("one invalid record blocked its valid batch sibling or failed to reach DLQ")
	}

}
