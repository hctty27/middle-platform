package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"hitall.com/middle-platform/sdk-service/internal/model"
	"hitall.com/middle-platform/shared/environment"
	"hitall.com/middle-platform/shared/logging"
)

type AdRewarder interface {
	Execute(*http.Request, string, string, model.AdRewardRequest) error
}

var errInvalidAdReward = errors.New("激励视频奖励参数不合法")

func parseAdRewardBody(w http.ResponseWriter, r *http.Request) (model.AdRewardRequest, error) {
	var input model.AdRewardRequest
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return input, errInvalidAdReward
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return input, errInvalidAdReward
	}
	seen := make(map[string]bool, 5)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return input, errInvalidAdReward
		}
		seen[key] = true
		tok, err = dec.Token()
		if err != nil {
			return input, errInvalidAdReward
		}
		if id, ok := tok.(json.Number); ok && key == "log_id" && !strings.ContainsAny(id.String(), "-.eE") {
			input.LogID = id
			continue
		}
		value, ok := tok.(string)
		if !ok {
			return input, errInvalidAdReward
		}
		switch key {
		case "open_id":
			input.OpenID = value
		case "ad_unit_id":
			input.AdUnitID = value
		case "log_id":
			input.LogID = value
		case "server_id":
			input.ServerID = &value
		case "ext":
			input.Ext = &value
		default:
			return input, errInvalidAdReward
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return input, errInvalidAdReward
	}
	if _, err := dec.Token(); err != io.EOF || strings.TrimSpace(input.OpenID) == "" || strings.TrimSpace(input.AdUnitID) == "" {
		return input, errInvalidAdReward
	}
	return input, nil
}

func adRewardHandler(reward AdRewarder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env, valid := environment.Normalize(r.PathValue("env"))
		appID := r.Header.Get("x-app-id")
		if !valid || !appIDPattern.MatchString(appID) {
			writeJSON(w, http.StatusBadRequest, response{Code: 400, Message: "环境或渠道 AppID 不合法"})
			return
		}
		input, err := parseAdRewardBody(w, r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, response{Code: 400, Message: errInvalidAdReward.Error()})
			return
		}
		if err := reward.Execute(r, env, appID, input); err != nil {
			status, message := mapServiceError(err, "激励视频奖励")
			attrs := appendPlatformErrorReason([]any{"app_id", appID, "env", env, "status", status, "error", err}, err)
			logging.FromContext(r.Context()).WarnContext(r.Context(), "激励视频奖励转发失败", attrs...)
			writeJSON(w, status, response{Code: status, Message: message})
			return
		}
		writeJSON(w, http.StatusOK, response{Code: 0, Message: "ok"})
	}
}
