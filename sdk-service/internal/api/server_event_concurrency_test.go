package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/service"
)

type barrierServerEventSender struct {
	started chan struct{}
	release chan struct{}
}

func (s *barrierServerEventSender) Send(ctx context.Context, _, _, _ string, _ []byte) error {
	s.started <- struct{}{}
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestServerEventFansOutAllEligibleTargetsWithoutWorkerLimit(t *testing.T) {
	const packageCount = 12

	targets := make([]model.ServerEventTarget, packageCount)
	for i := range targets {
		targets[i] = model.ServerEventTarget{
			AppCode:            "app-" + strconv.Itoa(i),
			AppStatus:          1,
			GlobalEnabled:      1,
			ChannelEnabled:     1,
			ConfigValid:        true,
			EventReportChannel: "wanxin",
			AppSecret:          "secret",
		}
	}

	sender := &barrierServerEventSender{
		started: make(chan struct{}, packageCount),
		release: make(chan struct{}),
	}
	outbound := &service.OutboundService{
		ServerEventRoutes: &openRoutes{targets: targets},
		Sender:            sender,
	}
	handler := RouterWithPublishers(&fakeChecker{}, fakeDB{}, nil, nil, nil, outbound, nil)
	rec := httptest.NewRecorder()
	req := signedOpen(t, serverOpenBody)
	done := make(chan struct{})

	go func() {
		handler.ServeHTTP(rec, req)
		close(done)
	}()

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for i := 0; i < packageCount; i++ {
		select {
		case <-sender.started:
		case <-timer.C:
			close(sender.release)
			<-done
			t.Fatalf("only %d of %d channel packages started concurrently", i, packageCount)
		}
	}

	close(sender.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("server event request did not finish after all platform calls were released")
	}

	var result struct {
		Code int                     `json:"code"`
		Data model.ServerEventReport `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || result.Code != 0 || result.Data.Total != packageCount ||
		result.Data.Success != packageCount || result.Data.Failed != 0 {
		t.Fatalf("unexpected response: status=%d body=%s", rec.Code, rec.Body)
	}
}
