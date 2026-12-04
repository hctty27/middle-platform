package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"hitall.com/middle-platform/sdk-service/internal/eventarchive"
)
func main() {
	path:=flag.String("config","configs/event-worker.yaml","Worker YAML")
	flag.Parse()
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM)
	defer stop()
	if err:=eventarchive.RunWorker(ctx,*path);err!=nil {
		slog.Error("事件归档 Worker 退出","error",err)
		os.Exit(1)
	}
}
