package eventarchive

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/service"
)

type testArchiveSink struct {
	send func(context.Context, service.EventArchiveRecord) error
}
func (s *testArchiveSink) Archive(ctx context.Context, r service.EventArchiveRecord) error { return s.send(ctx,r) }
func (s *testArchiveSink) Close() {}

func testRecord() service.EventArchiveRecord {
	return service.EventArchiveRecord{ChannelAppID: 42, EventType: "role_login", Env: "test", Data: []byte(`{"event":"role_login"}`)}
}
func stopAsync(t *testing.T, a *AsyncPublisher) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a.Shutdown(ctx)
	select {
	case <-a.done:
	case <-ctx.Done(): t.Fatal("workers did not stop")
	}
}
func TestAsyncQueueFullDoesNotWaitForBroker(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	a := newAsync(1,1,time.Millisecond,func(context.Context)(archiveSink,error){
		return &testArchiveSink{send:func(ctx context.Context,_ service.EventArchiveRecord)error{
			once.Do(func(){close(started)})
			select{case <-release:return nil;case <-ctx.Done():return ctx.Err()}
		}},nil
	})
	defer func(){close(release);stopAsync(t,a)}()
	if err:=a.Archive(context.Background(),testRecord());err!=nil{t.Fatal(err)}
	select{case <-started:case <-time.After(time.Second):t.Fatal("publish not started")}
	ctx,cancel:=context.WithCancel(context.Background())
	cancel()
	if err:=a.Archive(ctx,testRecord());err!=nil{t.Fatal(err)}
	if err:=a.Archive(ctx,testRecord());!errors.Is(err,ErrQueueFull){t.Fatalf("expected queue full: %v",err)}
}
func TestAsyncRetryKeepsIDAndOwnsRequestBuffer(t *testing.T) {
	ids:=make(chan string,3)
	ready:=make(chan struct{})
	var calls int
	a:=newAsync(2,1,time.Millisecond,func(context.Context)(archiveSink,error){
		return &testArchiveSink{send:func(_ context.Context,r service.EventArchiveRecord)error{
			<-ready
			ids<-r.ID
			if string(r.Data)!=string(testRecord().Data){t.Error("request buffer changed")}
			calls++
			if calls<3{return errors.New("broker unavailable")}
			return nil
		}},nil
	})
	rec:=testRecord()
	if err:=a.Archive(context.Background(),rec);err!=nil{t.Fatal(err)}
	rec.Data[0]='x'
	close(ready)
	stopAsync(t,a)
	if len(ids)!=3{t.Fatalf("attempts: %d",len(ids))}
	id:=<-ids
	if id==""||<-ids!=id||<-ids!=id{t.Fatal("retry ID changed")}
	if a.published.Load()!=1||a.failed.Load()!=0{t.Fatal("record not confirmed")}
	if err:=a.Archive(context.Background(),testRecord());!errors.Is(err,ErrQueueClosed){t.Fatalf("closed queue: %v",err)}
}
func TestAsyncConnectionFailureRetriesWithoutStartupDependency(t *testing.T) {
	var calls int
	a:=newAsync(1,1,time.Millisecond,func(context.Context)(archiveSink,error){
		calls++
		return nil,errors.New("offline")
	})
	if err:=a.Archive(context.Background(),testRecord());err!=nil{t.Fatal(err)}
	stopAsync(t,a)
	if calls!=asyncAttempts||a.failed.Load()!=1{t.Fatalf("attempts=%d failed=%d",calls,a.failed.Load())}
}
func TestAsyncShutdownDeadlineCancelsBlockedPublisher(t *testing.T) {
	started:=make(chan struct{})
	a:=newAsync(1,1,time.Millisecond,func(context.Context)(archiveSink,error){
		return &testArchiveSink{send:func(ctx context.Context,_ service.EventArchiveRecord)error{
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}},nil
	})
	if err:=a.Archive(context.Background(),testRecord());err!=nil{t.Fatal(err)}
	select{case <-started:case <-time.After(time.Second):t.Fatal("publish not started")}
	ctx,cancel:=context.WithTimeout(context.Background(),20*time.Millisecond)
	defer cancel()
	a.Shutdown(ctx)
	select{case <-a.done:case <-time.After(time.Second):t.Fatal("shutdown did not cancel publisher")}
}
