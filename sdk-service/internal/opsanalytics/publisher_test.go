package opsanalytics

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	contract "hitall.com/middle-platform/shared/opsanalytics"
)

type fakeSink struct {
	mu    sync.Mutex
	items []queuedItem
	fails int
}

func (f *fakeSink) publish(_ context.Context, item queuedItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fails > 0 {
		f.fails--
		return errors.New("transient broker error")
	}
	f.items = append(f.items, item)
	return nil
}

func (f *fakeSink) close() {}

func TestAsyncPublisherRoutesRoleAndServer(t *testing.T) {
	s := &fakeSink{}
	pub := newAsyncWithInitial(contract.DefaultSubjectPrefix, 16, 1, time.Millisecond, func(context.Context) (sink, error) {
		return s, nil
	}, s)

	err := pub.PublishRole(context.Background(), contract.RoleMessage{
		GameID:       10,
		ChannelAppID: 20,
		Env:          "prod",
		EventType:    "role_stage_pass",
		EventTimeMS:  1766380800000,
		Ext:          json.RawMessage(`{"stage_id":"105"}`),
	})
	if err != nil {
		t.Fatalf("PublishRole failed: %v", err)
	}
	err = pub.PublishServer(context.Background(), contract.ServerMessage{
		GameID:        10,
		RegionID:      11,
		ServerGroupID: 12,
		Env:           "prod",
		EventType:     "server_online",
		EventTimeMS:   1766380800000,
		Ext:           json.RawMessage(`{"server_id":"1","online_count":9}`),
	})
	if err != nil {
		t.Fatalf("PublishServer failed: %v", err)
	}
	err = pub.PublishChat(context.Background(), contract.ChatMessage{
		GameID:       10,
		ChannelAppID: 20,
		Env:          "prod",
		EventTimeMS:  1766380800000,
		Ext:          json.RawMessage(`{"chat_type":"local","content":"hi"}`),
	})
	if err != nil {
		t.Fatalf("PublishChat failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	pub.Shutdown(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) != 3 {
		t.Fatalf("got %d published items, want 3", len(s.items))
	}
	if s.items[0].subject != contract.SubjectRole {
		t.Fatalf("item[0] subject = %s, want %s", s.items[0].subject, contract.SubjectRole)
	}
	if s.items[1].subject != contract.SubjectServer {
		t.Fatalf("item[1] subject = %s, want %s", s.items[1].subject, contract.SubjectServer)
	}
	if s.items[2].subject != contract.SubjectChat {
		t.Fatalf("item[2] subject = %s, want %s", s.items[2].subject, contract.SubjectChat)
	}
}

func TestAsyncPublisherRetriesPreservingEventID(t *testing.T) {
	s := &fakeSink{fails: 1}
	pub := newAsyncWithInitial(contract.DefaultSubjectPrefix, 8, 1, time.Millisecond, func(context.Context) (sink, error) {
		return s, nil
	}, s)

	id, _ := contract.NewEventID()
	if err := pub.PublishRole(context.Background(), contract.RoleMessage{
		EventID:      id,
		GameID:       1,
		ChannelAppID: 2,
		Env:          "test",
		EventType:    "role_login",
		EventTimeMS:  1766380800000,
		Ext:          json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("PublishRole failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	pub.Shutdown(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) != 1 || s.items[0].eventID != id {
		t.Fatalf("expected retried item with eventID %s, got %+v", id, s.items)
	}
}
