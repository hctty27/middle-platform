package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
	"hitall.com/middle-platform/shared/logging"
)

type PlatformSender interface {
	Send(context.Context, string, string, string, []byte) error
}

type EventArchiver interface {
	Archive(context.Context, EventArchiveRecord) error
}

type EventArchiveRecord struct {
	SchemaVersion    int             `json:"schema_version"`
	RecordID         string          `json:"record_id,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	RequestID        string          `json:"request_id,omitempty"`
	Source           string          `json:"source"`
	Env              string          `json:"env"`
	GameCode         string          `json:"game_code"`
	RegionCode       string          `json:"region_code,omitempty"`
	ServerGroupCode  string          `json:"server_group_code,omitempty"`
	AppID            string          `json:"app_id,omitempty"`
	Platform         string          `json:"platform,omitempty"`
	Event            string          `json:"event"`
	EventTimeMS      *int64          `json:"event_time_ms,omitempty"`
	OriginalPayload  json.RawMessage `json:"original_payload"`
	PlatformPayload  json.RawMessage `json:"platform_payload,omitempty"`
	DeliveryStatus   string          `json:"delivery_status"`
	DeliveryReason   string          `json:"delivery_reason,omitempty"`
	DurationMS       int64           `json:"duration_ms"`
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

func buildEventArchiveRecord(ctx context.Context, source, env, gameCode, regionCode, groupCode,
	appID, platformName string, original, platformPayload []byte, status, reason string,
	duration time.Duration) EventArchiveRecord {
	var envelope struct {
		Event       string `json:"event"`
		EventTimeMS *int64 `json:"event_time_ms"`
	}
	_ = json.Unmarshal(original, &envelope)
	return EventArchiveRecord{
		SchemaVersion: 1, CreatedAt: time.Now().UTC(), RequestID: logging.RequestID(ctx),
		Source: source, Env: env, GameCode: gameCode, RegionCode: regionCode,
		ServerGroupCode: groupCode, AppID: appID, Platform: platformName,
		Event: envelope.Event, EventTimeMS: envelope.EventTimeMS,
		OriginalPayload: append(json.RawMessage(nil), original...),
		PlatformPayload: append(json.RawMessage(nil), platformPayload...),
		DeliveryStatus: status, DeliveryReason: reason, DurationMS: duration.Milliseconds(),
	}
}

func (s *OutboundService) archiveEvent(ctx context.Context, record EventArchiveRecord) {
	if s.Archiver == nil {
		return
	}
	if err := s.Archiver.Archive(ctx, record); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "事件归档写入失败",
			"event", record.Event, "app_id", record.AppID, "platform", record.Platform,
			"failure", "archive_publish_failed", "error", err)
	}
}

func archiveFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "platform_timeout"
	case errors.Is(err, platform.ErrPublishEndpointMissing):
		return "endpoint_missing"
	case errors.Is(err, platform.ErrPublishRejected):
		return "platform_rejected"
	case errors.Is(err, model.ErrInvalidConfig):
		return "invalid_config"
	default:
		return "internal_error"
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
	originalBody := append([]byte(nil), body...)
	if code == "event_report" {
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
	started := time.Now()
	sendErr := s.Sender.Send(r.Context(), code, appID, target.AppSecret, body)
	if code == "event_report" {
		status, reason := "success", ""
		if sendErr != nil {
			status, reason = "failed", archiveFailureReason(sendErr)
		}
		s.archiveEvent(r.Context(), buildEventArchiveRecord(r.Context(), "game", target.Env,
			target.GameCode, "", "", appID, target.EventReportChannel,
			originalBody, body, status, reason, time.Since(started)))
	}
	return sendErr
}

func (s *OutboundService) ReportEvent(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "event_report", body)
}

func (s *OutboundService) SendSubscribe(r *http.Request, env, appID string, body []byte) error {
	return s.forward(r, env, appID, "subscribe_message", body)
}
