package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/logging"
)

type PlatformSender interface {
	Send(context.Context, string, string, string, []byte) error
}

type EventArchiver interface {
	Archive(context.Context, EventArchiveRecord) error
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
}

func buildEventArchiveRecord(channelAppID int64, env, eventType string, original []byte) EventArchiveRecord {
	return EventArchiveRecord{
		ChannelAppID: channelAppID, EventType: eventType, Env: env,
		Data: append(json.RawMessage(nil), original...),
	}
}

func (s *OutboundService) archiveEvent(ctx context.Context, record EventArchiveRecord) error {
	if s.Archiver == nil {return model.ErrArchiveUnavailable}
	if err := s.Archiver.Archive(ctx, record); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "事件归档写入失败", "event_type", record.EventType, "channel_app_id", record.ChannelAppID)
		return fmt.Errorf("%w: %v",model.ErrArchiveUnavailable,err)
	}
	return nil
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
	} else {
		snapshot,loadErr:=s.EventCatalog.snapshot(r.Context())
		if loadErr!=nil{return loadErr}
		eventType,data,validateErr:=snapshot.gameData(body)
		if validateErr!=nil{return validateErr}
		archived := false
		if save {
			if err:=s.archiveEvent(r.Context(),buildEventArchiveRecord(target.ChannelAppID,target.Env,eventType,originalBody));err!=nil{return err}
			archived = true
			save = false
		}
		if !target.PlatformDisabled {
			// Archiving is an independent destination. If this event has no enabled
			// mapping for the selected platform, keep the archived event and skip
			// platform delivery instead of turning a successful archive into HTTP 422.
			if archived && !snapshot.hasGameMapping(eventType,target.EventReportChannel) {
				return nil
			}
			body,err=snapshot.mapGame(eventType,data,target.EventReportChannel)
			if err!=nil{return err}
		}
	}
	if save {
		if err:=s.archiveEvent(r.Context(),buildEventArchiveRecord(target.ChannelAppID,target.Env,envelope.Event,originalBody));err!=nil{return err}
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
