package service

import (
	"context"
	"encoding/json"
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

func (s *OutboundService) archiveEvent(ctx context.Context, record EventArchiveRecord) {
	if s.Archiver == nil {
		return
	}
	if err := s.Archiver.Archive(ctx, record); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "事件归档写入失败",
			"event_type", record.EventType, "channel_app_id", record.ChannelAppID,
			"failure", "archive_publish_failed", "error", err)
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
	var originalBody []byte
	if code == "event_report" {
		if s.Archiver != nil {
			originalBody = append([]byte(nil), body...)
		}
		if s.EventCatalog == nil {
			body, err = adaptReportedEvent(body, target.EventReportChannel)
		} else {
			snapshot, loadErr := s.EventCatalog.snapshot(r.Context())
			if loadErr != nil {
				return loadErr
			}
			body, err = snapshot.game(body, target.EventReportChannel)
		}
		if err != nil {
			return err
		}
	}
	sendErr := s.Sender.Send(r.Context(), code, appID, target.AppSecret, body)
	if code == "event_report" && s.Archiver != nil {
		var envelope struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(originalBody, &envelope); err == nil {
			s.archiveEvent(r.Context(), buildEventArchiveRecord(target.ChannelAppID, target.Env, envelope.Event, originalBody))
		}
	}
	return sendErr
}

func (s *OutboundService) ReportEvent(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "event_report", body)
}

func (s *OutboundService) SendSubscribe(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "subscribe_message", body)
}
