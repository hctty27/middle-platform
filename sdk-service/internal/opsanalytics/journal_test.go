//go:build linux

package opsanalytics

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/settings"
	contract "hitall.com/middle-platform/shared/opsanalytics"
)

func walConfig(t testing.TB) settings.Analytics {
	t.Helper()
	dir := filepath.Join(t.TempDir(),"events")
	return settings.Analytics{
		Enabled:true, Stream:contract.DefaultStream, SubjectPrefix:contract.DefaultSubjectPrefix,
		WAL:settings.WAL{Enabled:true, Directory:dir, MaxBytes:2<<20, SegmentBytes:1<<20, SyncInterval:"1ms", BatchSize:16},
		Publisher:settings.Publisher{Workers:2,RetryInitial:"10ms",RetryMax:"20ms"},
	}
}

func sample(n int) request {
	return request{item:queuedItem{subject:contract.SubjectRole,eventID:fmt.Sprintf("%032x",n),payload:[]byte(`{"event":"test"}`)}}
}

func TestWALRecoveryAfterInterruptedTail(t *testing.T) {
	cfg := walConfig(t)
	j, err := openJournal(cfg)
	if err != nil { t.Fatal(err) }
	if _, err := openJournal(cfg); err == nil { t.Fatal("second writer allowed") }
	if err := j.appendBatch([]request{sample(1),sample(2)}); err != nil { t.Fatal(err) }
	if _, err := j.file.WriteAt([]byte{1,2,3},j.used.Load()); err != nil { t.Fatal(err) }
	j.file.Close()
	j.dir.Close()
	s := &fakeSink{}
	pub, err := startJournal(cfg,s,func(context.Context)(sink,error){return s,nil})
	if err != nil { t.Fatal(err) }
	ctx,cancel := context.WithTimeout(context.Background(),3*time.Second)
	defer cancel()
	pub.Shutdown(ctx)
	if ctx.Err() != nil || pub.wal.recovered.Load() != 2 || pub.published.Load() != 2 { t.Fatal("not recovered") }
	reopened,err := openJournal(cfg)
	if err != nil { t.Fatal(err) }
	defer reopened.dir.Close()
	if reopened.pending.Load() != 0 { t.Fatal("checkpoint not restored") }
}

func TestWALCorruptionAndCapacity(t *testing.T) {
	cfg := walConfig(t)
	j,err := openJournal(cfg)
	if err != nil { t.Fatal(err) }
	if err := j.appendBatch([]request{sample(1)}); err != nil { t.Fatal(err) }
	j.cfg.MaxBytes = j.used.Load()
	if err := j.appendBatch([]request{sample(2)}); !errors.Is(err,ErrQueueFull) { t.Fatal(err) }
	if _,err := j.file.WriteAt([]byte{0},headerSize); err != nil { t.Fatal(err) }
	j.file.Close()
	j.dir.Close()
	if _,err := openJournal(cfg); !errors.Is(err,errCorrupt) { t.Fatalf("corruption silently discarded: %v",err) }
}

func TestWALBrokerOutageAndRestart(t *testing.T) {
	cfg := walConfig(t)
	s := &fakeSink{fails:1000}
	connect := func(context.Context)(sink,error){return s,nil}
	pub,err := startJournal(cfg,s,connect)
	if err != nil { t.Fatal(err) }
	if err = pub.enqueue(sample(4).item); err != nil { t.Fatal(err) }
	ctx,cancel := context.WithTimeout(context.Background(),90*time.Millisecond)
	defer cancel()
	pub.Shutdown(ctx)
	select { case <-pub.done: case <-time.After(2*time.Second): t.Fatal("writer lock leaked") }
	if pub.wal.pending.Load() != 1 || pub.wal.retries.Load() == 0 { t.Fatal("record lost") }
	s = &fakeSink{}
	pub,err = startJournal(cfg,s,connect)
	if err != nil { t.Fatal(err) }
	wait,stop := context.WithTimeout(context.Background(),2*time.Second)
	defer stop()
	pub.Shutdown(wait)
	if wait.Err() != nil || len(s.items) != 1 || s.items[0].eventID != sample(4).item.eventID { t.Fatal("identity changed on replay") }
}

func TestWALRotation(t *testing.T) {
	cfg := walConfig(t)
	cfg.WAL.SegmentBytes = 1
	j,err := openJournal(cfg)
	if err != nil { t.Fatal(err) }
	defer j.dir.Close()
	for i:=0;i<3;i++ {
		if err := j.appendBatch([]request{sample(i)}); err != nil { t.Fatal(err) }
	}
	defer j.file.Close()
	first := j.segments[0].path
	j.offset = j.segments[0].size
	if _,_,err := j.next(); err != nil { t.Fatal(err) }
	if _,err := os.Stat(first); !os.IsNotExist(err) || len(j.segments) != 2 { t.Fatal("bad segment cleanup") }
}

func BenchmarkWAL(b *testing.B) {
	cfg := walConfig(b)
	s := &fakeSink{}
	a,err := startJournal(cfg,s,func(context.Context)(sink,error){return s,nil})
	if err != nil { b.Fatal(err) }
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB){
		for pb.Next(){ if err := a.enqueue(sample(1).item); err != nil { b.Error(err); return } }
	})
	b.StopTimer()
	ctx,cancel := context.WithTimeout(context.Background(),5*time.Second)
	defer cancel()
	a.Shutdown(ctx)
}
