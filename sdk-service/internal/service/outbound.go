package service

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/logging"
	"hitall.com/middle-platform/shared/opsanalytics"
)

type PlatformSender interface {
	Send(context.Context, string, string, string, []byte) error
}

// AnalyticsPublisher 向运营分析与聊天统一流异步投递结构化事件。
type AnalyticsPublisher interface {
	PublishRole(context.Context, opsanalytics.RoleMessage) error
	PublishServer(context.Context, opsanalytics.ServerMessage) error
	PublishChat(context.Context, opsanalytics.ChatMessage) error
}

type ServerEventRouteReader interface {
	LookupServerEvent(context.Context, string, string, string) (model.ServerEventRoute, error)
}

type OutboundService struct {
	Routes                   ServiceRouteReader
	ServerEventRoutes        ServerEventRouteReader
	Sender                   PlatformSender
	EventCatalog             *EventCatalog
	Analytics                AnalyticsPublisher
	analyticsEnqueueFailures atomic.Uint64
}

func (s *OutboundService) publishRoleAnalytics(ctx context.Context, target model.Target, eventType string, original []byte) {
	if s.Analytics == nil || !opsanalytics.IsAnalyticsRoleEvent(eventType) {
		return
	}
	var raw struct {
		EventTimeMS int64           `json:"event_time_ms"`
		Ext         json.RawMessage `json:"ext"`
	}
	if json.Unmarshal(original, &raw) != nil {
		return
	}
	if raw.EventTimeMS <= 0 {
		raw.EventTimeMS = time.Now().UnixMilli()
	}
	err := s.Analytics.PublishRole(ctx, opsanalytics.RoleMessage{
		GameID:       target.GameID,
		ChannelAppID: target.ChannelAppID,
		Env:          target.Env,
		EventType:    eventType,
		EventTimeMS:  raw.EventTimeMS,
		Ext:          append(json.RawMessage(nil), raw.Ext...),
	})
	if err == nil {
		return
	}
	n := s.analyticsEnqueueFailures.Add(1)
	if n == 1 || n&(n-1) == 0 {
		logging.FromContext(ctx).WarnContext(ctx, "运营分析角色事件未入队", "dropped_total", n)
	}
}

func (s *OutboundService) publishChatAnalytics(ctx context.Context, target model.Target, original []byte) {
	if s.Analytics == nil {
		return
	}
	var raw struct {
		EventTimeMS int64           `json:"event_time_ms"`
		Ext         json.RawMessage `json:"ext"`
	}
	if json.Unmarshal(original, &raw) != nil {
		return
	}
	if raw.EventTimeMS <= 0 {
		raw.EventTimeMS = time.Now().UnixMilli()
	}
	err := s.Analytics.PublishChat(ctx, opsanalytics.ChatMessage{
		GameID:       target.GameID,
		ChannelAppID: target.ChannelAppID,
		Env:          target.Env,
		EventTimeMS:  raw.EventTimeMS,
		Ext:          append(json.RawMessage(nil), raw.Ext...),
	})
	if err == nil {
		return
	}
	n := s.analyticsEnqueueFailures.Add(1)
	if n == 1 || n&(n-1) == 0 {
		logging.FromContext(ctx).WarnContext(ctx, "运营分析聊天事件未入队", "dropped_total", n)
	}
}

func (s *OutboundService) publishServerAnalytics(ctx context.Context, route model.ServerEventRoute, input model.ServerEventRequest) {
	if s.Analytics == nil || !opsanalytics.IsAnalyticsServerEvent(input.Event) {
		return
	}
	var eventTimeMS int64
	if input.EventTimeMS != nil && *input.EventTimeMS > 0 {
		eventTimeMS = *input.EventTimeMS
	} else {
		eventTimeMS = time.Now().UnixMilli()
	}
	err := s.Analytics.PublishServer(ctx, opsanalytics.ServerMessage{
		GameID:        route.GameID,
		RegionID:      route.RegionID,
		ServerGroupID: route.ServerGroupID,
		Env:           route.Env,
		EventType:     input.Event,
		EventTimeMS:   eventTimeMS,
		Ext:           append(json.RawMessage(nil), input.Ext...),
	})
	if err == nil {
		return
	}
	n := s.analyticsEnqueueFailures.Add(1)
	if n == 1 || n&(n-1) == 0 {
		logging.FromContext(ctx).WarnContext(ctx, "运营分析区服事件未入队", "dropped_total", n)
	}
}

func (s *OutboundService) forward(r *http.Request, env, appID, code string, body []byte) error {
	target, err := s.Routes.LookupService(r.Context(), appID, env, code)
	if err != nil {
		return err
	}
	if target.AppID != appID || target.Env != env {
		return model.ErrInvalidConfig
	}
	if err := auth.VerifyGameRequest(r, appID, target.GameSecret, body, time.Now()); err != nil {
		return err
	}
	if code != "event_report" {
		return s.Sender.Send(r.Context(), code, appID, target.AppSecret, body)
	}
	originalBody := append([]byte(nil), body...)
	var envelope struct {
		Event string `json:"event"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return model.ErrInvalidRoleEvent
	}
	eventType := envelope.Event
	if s.EventCatalog == nil {
		isChat := opsanalytics.IsAnalyticsChatEvent(eventType)
		isRole := opsanalytics.IsAnalyticsRoleEvent(eventType)
		collected := isRole || isChat
		if isChat {
			s.publishChatAnalytics(r.Context(), target, originalBody)
		} else if isRole {
			s.publishRoleAnalytics(r.Context(), target, eventType, originalBody)
		}
		if target.PlatformDisabled {
			if collected {
				return nil
			}
			return model.ErrDisabled
		}
		if target.AppSecretMissing {
			if collected {
				return nil
			}
			return model.ErrInvalidConfig
		}
		body, err = adaptReportedEvent(body, target.EventReportChannel)
		if err != nil {
			return err
		}
		return s.Sender.Send(r.Context(), code, appID, target.AppSecret, body)
	}

	snapshot, loadErr := s.EventCatalog.snapshot(r.Context())
	if loadErr != nil {
		return loadErr
	}
	var data map[string]any
	eventType, data, err = snapshot.gameData(body)
	if err != nil {
		return err
	}
	isChat := opsanalytics.IsAnalyticsChatEvent(eventType)
	isRole := opsanalytics.IsAnalyticsRoleEvent(eventType)
	collected := isRole || isChat
	if isChat {
		s.publishChatAnalytics(r.Context(), target, originalBody)
	} else if isRole {
		s.publishRoleAnalytics(r.Context(), target, eventType, originalBody)
	}
	if target.PlatformDisabled {
		if collected {
			return nil
		}
		return model.ErrDisabled
	}
	if target.AppSecretMissing {
		if collected {
			return nil
		}
		return model.ErrInvalidConfig
	}
	if !snapshot.hasGameMapping(eventType, target.EventReportChannel) {
		if collected {
			return nil
		}
		return model.ErrInvalidConfig
	}
	body, err = snapshot.mapGame(eventType, data, target.EventReportChannel)
	if err != nil {
		return err
	}
	return s.Sender.Send(r.Context(), code, appID, target.AppSecret, body)
}

func (s *OutboundService) ReportEvent(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "event_report", body)
}

func (s *OutboundService) SendSubscribe(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "subscribe_message", body)
}
