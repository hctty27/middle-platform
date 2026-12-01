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

	"hitall.com/middle-platform/sdk-service/internal/auth"
	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/sdk-service/internal/platform"
)

const serverOpenFanoutWorkers = 4

type serverOpenDelivery struct {
	index  int
	target model.ServerOpenTarget
	body   []byte
}

// ReportServerOpen verifies the game-level request, resolves every channel app
// bound to the server group, and waits for all eligible platform calls to finish.
func (s *OutboundService) ReportServerOpen(r *http.Request, input model.ServerOpenRequest, rawBody []byte) (model.ServerOpenReport, error) {
	if s.ServerOpenRoutes == nil {
		return model.ServerOpenReport{}, model.ErrInvalidConfig
	}
	route, err := s.ServerOpenRoutes.LookupServerOpen(r.Context(), input.GameCode, input.RegionCode, input.ServerGroupCode)
	if err != nil {
		return model.ServerOpenReport{}, err
	}
	if err := auth.VerifyGameBodyRequest(r, route.GameSecret, input.GameCode, rawBody, time.Now()); err != nil {
		return model.ServerOpenReport{}, err
	}

	report := model.ServerOpenReport{
		Env:     route.Env,
		Total:   len(route.Targets),
		Results: make([]model.ServerOpenTargetResult, len(route.Targets)),
	}
	pending := make([]serverOpenDelivery, 0, len(route.Targets))
	for i, target := range route.Targets {
		result := model.ServerOpenTargetResult{AppCode: target.AppCode}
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
		case target.EventReportChannel != "wanxin":
			result.Status, result.Reason = "skipped", "event_not_supported"
		case strings.TrimSpace(target.AppSecret) == "" || strings.TrimSpace(target.WanxinAppKey) == "":
			result.Status, result.Reason = "failed", "wanxin_config_missing"
		default:
			body, buildErr := buildWanxinServerOpenNotice(input, strings.TrimSpace(target.WanxinAppKey))
			if buildErr != nil {
				result.Status, result.Reason = "failed", "invalid_payload"
			} else {
				pending = append(pending, serverOpenDelivery{index: i, target: target, body: body})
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
			workers := min(serverOpenFanoutWorkers, len(pending))
			jobs := make(chan serverOpenDelivery)
			var wg sync.WaitGroup
			wg.Add(workers)
			for range workers {
				go func() {
					defer wg.Done()
					for item := range jobs {
						err := s.Sender.Send(r.Context(), "event_report", item.target.AppCode, item.target.AppSecret, item.body)
						if err != nil {
							report.Results[item.index].Status = "failed"
							report.Results[item.index].Reason = serverOpenPublishFailure(err)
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
		report.Results = []model.ServerOpenTargetResult{}
	}
	return report, nil
}

func serverOpenPublishFailure(err error) string {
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

// buildWanxinServerOpenNotice follows the supplied platform integration example,
// but deliberately omits user_id and all role/player information.
func buildWanxinServerOpenNotice(input model.ServerOpenRequest, appKey string) ([]byte, error) {
	extInfo, err := json.Marshal(map[string]string{"app_key": appKey})
	if err != nil {
		return nil, err
	}
	ext := map[string]any{
		"timestamp":   input.OpenTime,
		"server_id":   input.ServerID,
		"server_name": input.ServerName,
		"event_time":  strconv.FormatInt(input.OpenTime*1000, 10),
		"ext_info":    string(extInfo),
	}
	return marshalPublisherEvent("open_server_notice", ext)
}
