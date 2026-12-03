package service

import (
 "context"
 "errors"
 "sync"
 "sync/atomic"
 "testing"
 "time"
)

func TestEventCatalogConcurrentRefresh(t *testing.T){
 var calls atomic.Int32
 first:=&eventSnapshot{}
 next:=&eventSnapshot{}
 entered:=make(chan struct{})
 release:=make(chan struct{})
 c:=&EventCatalog{ttl:time.Minute,current:first,expires:time.Now().Add(-time.Second)}
 c.load=func(ctx context.Context)(*eventSnapshot,error){
  if calls.Add(1)==1{close(entered)}
  select{case <-release:return next,nil;case <-ctx.Done():return nil,ctx.Err()}
 }
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
 defer cancel()
 var wg sync.WaitGroup
 for i:=0;i<2000;i++{
  wg.Add(1)
  go func(){defer wg.Done();got,err:=c.snapshot(ctx);if err!=nil||got!=next{t.Errorf("refresh result %p %v",got,err)}}()
 }
 <-entered
 short,stop:=context.WithCancel(ctx)
 stop()
 if _,err:=c.snapshot(short);!errors.Is(err,context.Canceled){t.Fatalf("canceled read: %v",err)}
 waiting,stopWaiting:=context.WithTimeout(ctx,20*time.Millisecond)
 defer stopWaiting()
 if _,err:=c.snapshot(waiting);!errors.Is(err,context.DeadlineExceeded){t.Fatalf("waiting read: %v",err)}
 close(release)
 wg.Wait()
 if calls.Load()!=1{t.Fatalf("loaded %d times",calls.Load())}
 if got,err:=c.snapshot(ctx);got!=next||err!=nil{t.Fatalf("cache hit %p %v",got,err)}
 if calls.Load()!=1{t.Fatal("cache hit went to SQL")}
}
func TestEventCatalogRefreshFailureNeverReturnsExpiredSnapshot(t *testing.T){
 old:=&eventSnapshot{}
 unavailable:=errors.New("db unavailable")
 c:=&EventCatalog{ttl:time.Minute,current:old,expires:time.Now().Add(-time.Second),load:func(context.Context)(*eventSnapshot,error){return nil,unavailable}}
 if got,err:=c.snapshot(context.Background());got!=nil||!errors.Is(err,unavailable){t.Fatalf("stale configuration returned %p %v",got,err)}
}
func BenchmarkEventCatalogCacheHitParallel(b *testing.B){
 c:=&EventCatalog{ttl:time.Minute,current:&eventSnapshot{},expires:time.Now().Add(time.Hour)}
 ctx:=context.Background()
 b.ReportAllocs()
 b.RunParallel(func(pb *testing.PB){for pb.Next(){if _,err:=c.snapshot(ctx);err!=nil{b.Fatal(err)}}})
}
