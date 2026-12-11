package eventarchive

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveStatsFlush(t *testing.T) {
	var b bytes.Buffer
	logger:=slog.New(slog.NewJSONHandler(&b,nil))
	s:=&archiveStats{}
	s.received.Add(3)
	s.batches.Add(1)
	s.persisted.Add(2)
	s.acked.Add(1)
	s.invalid.Add(1)
	s.ackFailed.Add(1)
	s.deadLetter.Add(1)
	s.flush(logger,time.Minute,false)
	var got map[string]any
	if err:=json.Unmarshal(b.Bytes(),&got);err!=nil {t.Fatal(err)}
	for k,v:=range map[string]float64{"received":3,"batches":1,"persisted":2,"acked":1,"invalid":1,"ack_failed":1,"dead_letter":1,"interval_seconds":60} {
		if got[k]!=v {t.Fatalf("%s=%v want %v",k,got[k],v)}
	}
	b.Reset()
	s.received.Add(1)
	s.flush(logger,time.Second,true)
	got=nil
	if err:=json.Unmarshal(b.Bytes(),&got);err!=nil {t.Fatal(err)}
	if got["received"]!=float64(1)||got["persisted"]!=float64(0)||got["final"]!=true {t.Fatalf("second interval: %v",got)}
}

func TestWorkerLogConfig(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"worker.yaml")
	t.Setenv("LOG_LEVEL","info")
	if err:=os.WriteFile(path,[]byte("enabled: false\n"),0600);err!=nil {t.Fatal(err)}
	cfg,err:=loadWorkerConfig(path)
	if err!=nil || cfg.Log.Level!="info" || cfg.Log.Format!="json" || cfg.Log.Output!="stdout" {t.Fatalf("defaults: %+v %v",cfg.Log,err)}
	t.Setenv("LOG_LEVEL","debug")
	cfg,err=loadWorkerConfig(path)
	if err!=nil || cfg.Log.Level!="debug" {t.Fatalf("override: %+v %v",cfg.Log,err)}
	t.Setenv("LOG_LEVEL","invalid")
	if _,err=loadWorkerConfig(path);err==nil {t.Fatal("invalid log level accepted")}
}
