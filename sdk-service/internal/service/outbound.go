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

// EventArchiver enqueues a best-effort archive task without network I/O or waiting for capacity.
type EventArchiver interface {
	Archive(context.Context, EventArchiveRecord) error
}

// AnalyticsPublisher 独立于 eventArchive，向运营分析流异步投递结构化事件。
type AnalyticsPublisher interface {
	PublishRole(context.Context, opsanalytics.RoleMessage) error
	PublishServer(context.Context, opsanalytics.ServerMessage) error
}

// EventArchiveRecord contains only the original game event and its channel package identity.
type EventArchiveRecord struct {
	ID           string          `json:"id"`
	ChannelAppID int64           `json:"channel_app_id"`
	EventType    string          `json:"event_type"`
	Env          string          `json:"env"`
	Data         json.RawMessage `json:"data"`
}

type ServerEventRouteReader interface {
	LookupServerEvent(context.Context, string, string, string) (model.ServerEventRoute, error)
}

type OutboundService struct {
	Routes            ServiceRouteReader
	ServerEventRoutes ServerEventRouteReader
	Sender            PlatformSender
	EventCatalog      *EventCatalog
	Archiver          EventArchiver
	Analytics         AnalyticsPublisher
	archiveEnqueueFailures   atomic.Uint64
	analyticsEnqueueFailures atomic.Uint64
}

func buildEventArchiveRecord(channelAppID int64, env, eventType string, original []byte) EventArchiveRecord {
	return EventArchiveRecord{
		ChannelAppID: channelAppID, EventType: eventType, Env: env,
		Data: append(json.RawMessage(nil), original...),
	}
}

func (s *OutboundService) archiveEvent(ctx context.Context, record EventArchiveRecord) {
	if s.Archiver != nil && s.Archiver.Archive(ctx, record) == nil {
		return
	}
	// Count every rejected enqueue but sample logs to avoid flooding the request
	// path during a prolonged outage. Do not include payloads or connection secrets.
	n := s.archiveEnqueueFailures.Add(1)
	if n == 1 || n&(n-1) == 0 {
		logging.FromContext(ctx).WarnContext(ctx, "事件归档未入队", "dropped_total", n)
	}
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
	if code!="event_report" {return s.Sender.Send(r.Context(),code,appID,target.AppSecret,body)}
	originalBody:=append([]byte(nil),body...)
	var envelope struct { Event string `json:"event"` }
	if json.Unmarshal(body,&envelope)!=nil {return model.ErrInvalidRoleEvent}
	save:=target.EventArchive.Saves(envelope.Event)
	if target.PlatformDisabled && !save {return model.ErrDisabled}
	if s.EventCatalog==nil {
		// Legacy fallback is used in tests; the production catalog validates independently.
		body,err=adaptReportedEvent(body,target.EventReportChannel)
		if err!=nil{return err}
		s.publishRoleAnalytics(r.Context(),target,envelope.Event,originalBody)
	} else {
		snapshot,loadErr:=s.EventCatalog.snapshot(r.Context())
		if loadErr!=nil{return loadErr}
		eventType,data,validateErr:=snapshot.gameData(body)
		if validateErr!=nil{return validateErr}
		// 运营分析与 eventArchive 完全解耦，不受渠道包归档开关影响。
		s.publishRoleAnalytics(r.Context(),target,eventType,originalBody)
		archiveSelected := save
		if save {
			s.archiveEvent(r.Context(),buildEventArchiveRecord(target.ChannelAppID,target.Env,eventType,originalBody))
			save = false
		}
		if !target.PlatformDisabled {
			// Archiving is an independent destination. If this event has no enabled
			// mapping for the selected platform, keep the archived event and skip
			// platform delivery. Archive success/failure is not a business result.
			if archiveSelected && !snapshot.hasGameMapping(eventType,target.EventReportChannel) {
				return nil
			}
			body,err=snapshot.mapGame(eventType,data,target.EventReportChannel)
			if err!=nil{return err}
		}
	}
	if save {
		s.archiveEvent(r.Context(),buildEventArchiveRecord(target.ChannelAppID,target.Env,envelope.Event,originalBody))
	}
	if target.PlatformDisabled{return nil}
	return s.Sender.Send(r.Context(),code,appID,target.AppSecret,body)
}

func (s *OutboundService) ReportEvent(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "event_report", body)
}

func (s *OutboundService) SendSubscribe(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "subscribe_message", body)
}
