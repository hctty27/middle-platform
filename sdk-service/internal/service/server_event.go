package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
)

type serverEventDelivery struct {
	index  int
	target model.ServerEventTarget
	body   []byte
}

// ReportServerEvent verifies the game-level event request, resolves every channel app
// bound to the server group, and waits for all eligible platform calls to finish.
func (s *OutboundService) ReportServerEvent(r *http.Request, input model.ServerEventRequest, rawBody []byte) (model.ServerEventReport, error) {
	if s.ServerEventRoutes == nil {
		return model.ServerEventReport{}, model.ErrInvalidConfig
	}
	route, err := s.ServerEventRoutes.LookupServerEvent(r.Context(), input.GameCode, input.RegionCode, input.ServerGroupCode)
	if err != nil {
		return model.ServerEventReport{}, err
	}
	if err := auth.VerifyGameBodyRequest(r, route.GameSecret, input.GameCode, rawBody, time.Now()); err != nil {
		return model.ServerEventReport{}, err
	}

	// Decode the event-specific payload only after authenticating the original body.
	// Unsupported events must fail before any platform call, even when no targets exist.
	var body []byte
	var definition *eventDefinition
	var data map[string]any
	if s.EventCatalog == nil {
		body, err = prepareServerEvent(input)
	} else {
		var snapshot *eventSnapshot
		snapshot, err = s.EventCatalog.snapshot(r.Context())
		if err == nil { definition, data, err = snapshot.server(input, rawBody) }
	}
	if err != nil { return model.ServerEventReport{}, err }
	supports := func(channel string) bool {
		if definition == nil { return supportsServerEvent(input.Event, channel) }
		mapping := definition.mappings[channel]
		return mapping != nil && mapping.enabled
	}

	report := model.ServerEventReport{
		Env:     route.Env,
		Total:   len(route.Targets),
		Results: make([]model.ServerEventTargetResult, len(route.Targets)),
	}
	pending := make([]serverEventDelivery, 0, len(route.Targets))
	platformPayloads := make([][]byte, len(route.Targets))
	durations := make([]time.Duration, len(route.Targets))
	for i, target := range route.Targets {
		result := model.ServerEventTargetResult{AppCode: target.AppCode}
		switch {
		case target.AppStatus == 0:
			result.Status, result.Reason = "skipped", "channel_app_disabled"
		case target.AppStatus != 1:
			result.Status, result.Reason = "failed", "invalid_config"
		case (target.GlobalEnabled != 0 && target.GlobalEnabled != 1) ||
			(target.ChannelEnabled != 0 && target.ChannelEnabled != 1):
			result.Status, result.Reason = "failed", "invalid_config"
		case target.GlobalEnabled == 0 || target.ChannelEnabled == 0:
			result.Status, result.Reason = "skipped", "event_report_disabled"
		case !target.ConfigValid || strings.TrimSpace(target.AppCode) == "":
			result.Status, result.Reason = "failed", "invalid_config"
		case target.EventReportChannel == "":
			result.Status, result.Reason = "skipped", "channel_not_configured"
		case !supports(target.EventReportChannel):
			result.Status, result.Reason = "skipped", "event_not_supported"
		case strings.TrimSpace(target.AppSecret) == "":
			result.Status, result.Reason = "failed", "app_secret_missing"
		default:
			payload := body
			if definition != nil {
				payload, err = definition.mappings[target.EventReportChannel].apply(data)
			}
			if err != nil {
				result.Status, result.Reason = "failed", "invalid_config"
				err = nil
			} else {
				platformPayloads[i] = append([]byte(nil), payload...)
				pending = append(pending, serverEventDelivery{index: i, target: target, body: payload})
			}
		}
		report.Results[i] = result
	}

	if len(pending) > 0 {
		if s.Sender == nil {
			for _, item := range pending {
				report.Results[item.index].Status = "failed"
				report.Results[item.index].Reason = "publisher_unavailable"
			}
		} else {
			// Fan out every eligible channel app immediately. There is deliberately
			// no fixed worker-pool limit; the request waits until every delivery ends.
			var wg sync.WaitGroup
			wg.Add(len(pending))
			for _, item := range pending {
				go func(item serverEventDelivery) {
					defer wg.Done()
					started := time.Now()
					err := s.Sender.Send(r.Context(), "event_report", item.target.AppCode, item.target.AppSecret, item.body)
					durations[item.index] = time.Since(started)
					if err != nil {
						report.Results[item.index].Status = "failed"
						report.Results[item.index].Reason = serverEventPublishFailure(err)
					} else {
						report.Results[item.index].Status = "success"
					}
				}(item)
			}
			wg.Wait()
		}
	}

	if s.Archiver != nil {
		if len(route.Targets) == 0 {
			record := buildEventArchiveRecord(r.Context(), "server", route.Env,
				input.GameCode, input.RegionCode, input.ServerGroupCode, "", "",
				rawBody, nil, "no_targets", "", 0)
			s.archiveEvent(r.Context(), record)
		} else {
			var archiveWG sync.WaitGroup
			for i, target := range route.Targets {
				result := report.Results[i]
				record := buildEventArchiveRecord(r.Context(), "server", route.Env,
					input.GameCode, input.RegionCode, input.ServerGroupCode,
					target.AppCode, target.EventReportChannel, rawBody, platformPayloads[i],
					result.Status, result.Reason, durations[i])
				archiveWG.Add(1)
				go func(record EventArchiveRecord) {
					defer archiveWG.Done()
					s.archiveEvent(r.Context(), record)
				}(record)
			}
			archiveWG.Wait()
		}
	}

	for _, result := range report.Results {
		switch result.Status {
		case "success":
			report.Success++
		case "failed":
			report.Failed++
		case "skipped":
			report.Skipped++
		}
	}
	if report.Results == nil {
		report.Results = []model.ServerEventTargetResult{}
	}
	return report, nil
}

func serverEventPublishFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "platform_timeout"
	case errors.Is(err, platform.ErrPublishEndpointMissing):
		return "endpoint_missing"
	case errors.Is(err, platform.ErrPublishRejected):
		return "platform_rejected"
	default:
		return "internal_error"
	}
}

// prepareServerEvent validates a supported event once, independently of its targets.
func prepareServerEvent(input model.ServerEventRequest) ([]byte,error) {
 event,err:=validateServerEvent(input)
 if err!=nil{return nil,err}
 return buildWanxinServerOpenNotice(event)
}

func validateServerEvent(input model.ServerEventRequest) (model.ServerOpenEvent, error) {
	if input.Event != "server_open" {
		return model.ServerOpenEvent{}, model.ErrUnsupportedServerEvent
	}
	if input.EventTimeMS == nil || *input.EventTimeMS <= 0 || !noDuplicateKeys(input.Ext) {
		return model.ServerOpenEvent{}, model.ErrInvalidServerEvent
	}
	fields, ok := exactObject(input.Ext, map[string]bool{"server_id": true, "server_name": true, "server_open_type": true})
	if !ok || (len(fields) != 2 && len(fields) != 3) {
		return model.ServerOpenEvent{}, model.ErrInvalidServerEvent
	}
	var event model.ServerOpenEvent
	if json.Unmarshal(input.Ext, &event) != nil {
		return model.ServerOpenEvent{}, model.ErrInvalidServerEvent
	}
	event.OpenAtMS = *input.EventTimeMS
	if _, provided := fields["server_open_type"]; !provided {
		// Game callers may omit the type; default to manual open for Wanxin.
		event.ServerOpenType = 2
	}
	if !validServerEventString(event.ServerID, 128) ||
		!validServerEventString(event.ServerName, 256) ||
		(event.ServerOpenType != 1 && event.ServerOpenType != 2) {
		return model.ServerOpenEvent{}, model.ErrInvalidServerEvent
	}
	return event, nil
}

func validServerEventString(value string, limit int) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.RuneCountInString(value) <= limit
}

func supportsServerEvent(event, channel string) bool {
	switch event {
	case "server_open":
		return channel == "wanxin"
	default:
		return false
	}
}

// buildWanxinServerOpenNotice follows the supplied platform integration example,
// but deliberately omits user_id and all role/player information.
func buildWanxinServerOpenNotice(input model.ServerOpenEvent) ([]byte, error) {
	ext := map[string]any{
		"timestamp":        input.OpenAtMS / 1000,
		"server_id":        input.ServerID,
		"server_name":      input.ServerName,
		"server_open_type": input.ServerOpenType,
		"event_time":       strconv.FormatInt(input.OpenAtMS, 10),
	}
	return marshalPublisherEvent("open_server_notice", ext)
}
