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

const serverEventFanoutWorkers = 4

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
	build, err := prepareServerEvent(input)
	if err != nil {
		return model.ServerEventReport{}, err
	}

	report := model.ServerEventReport{
		Env:     route.Env,
		Total:   len(route.Targets),
		Results: make([]model.ServerEventTargetResult, len(route.Targets)),
	}
	pending := make([]serverEventDelivery, 0, len(route.Targets))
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
		case !supportsServerEvent(input.Event, target.EventReportChannel):
			result.Status, result.Reason = "skipped", "event_not_supported"
		case strings.TrimSpace(target.AppSecret) == "" || strings.TrimSpace(target.WanxinAppKey) == "":
			result.Status, result.Reason = "failed", "wanxin_config_missing"
		default:
			body, buildErr := build(strings.TrimSpace(target.WanxinAppKey))
			if buildErr != nil {
				result.Status, result.Reason = "failed", "invalid_payload"
			} else {
				pending = append(pending, serverEventDelivery{index: i, target: target, body: body})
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
			workers := min(serverEventFanoutWorkers, len(pending))
			jobs := make(chan serverEventDelivery)
			var wg sync.WaitGroup
			wg.Add(workers)
			for range workers {
				go func() {
					defer wg.Done()
					for item := range jobs {
						err := s.Sender.Send(r.Context(), "event_report", item.target.AppCode, item.target.AppSecret, item.body)
						if err != nil {
							report.Results[item.index].Status = "failed"
							report.Results[item.index].Reason = serverEventPublishFailure(err)
						} else {
							report.Results[item.index].Status = "success"
						}
					}
				}()
			}
			for _, item := range pending {
				jobs <- item
			}
			close(jobs)
			wg.Wait()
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
func prepareServerEvent(input model.ServerEventRequest) (func(string) ([]byte, error), error) {
	switch input.Event {
	case "server_open":
		if !noDuplicateKeys(input.Ext) {
			return nil, model.ErrInvalidServerEvent
		}
		fields, ok := exactObject(input.Ext, map[string]bool{"server_id": true, "server_name": true, "open_at_ms": true})
		var event model.ServerOpenEvent
		if !ok || len(fields) != 3 || json.Unmarshal(input.Ext, &event) != nil ||
			!validServerEventString(event.ServerID, 128) ||
			!validServerEventString(event.ServerName, 256) || event.OpenAtMS <= 0 {
			return nil, model.ErrInvalidServerEvent
		}
		return func(appKey string) ([]byte, error) {
			return buildWanxinServerOpenNotice(event, appKey)
		}, nil
	default:
		return nil, model.ErrUnsupportedServerEvent
	}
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
func buildWanxinServerOpenNotice(input model.ServerOpenEvent, appKey string) ([]byte, error) {
	extInfo, err := json.Marshal(map[string]string{"app_key": appKey})
	if err != nil {
		return nil, err
	}
	ext := map[string]any{
		"timestamp":   input.OpenAtMS / 1000,
		"server_id":   input.ServerID,
		"server_name": input.ServerName,
		"event_time":  strconv.FormatInt(input.OpenAtMS, 10),
		"ext_info":    string(extInfo),
	}
	return marshalPublisherEvent("open_server_notice", ext)
}
