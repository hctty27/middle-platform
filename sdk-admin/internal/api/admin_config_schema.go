package api

import (
	"hitall.com/middle-platform/sdk-admin/internal/configschema"
	"net/http"
)

// getConfigSchema 供 SDK 管理页面和第三方接入方发现配置字段。
func (h *adminStore) getConfigSchema(w http.ResponseWriter, r *http.Request) {
	schema, ok := configschema.Schema(r.PathValue("nodeType"))
	if !ok {
		adminError(w, http.StatusNotFound, "不支持的节点类型")
		return
	}
	if r.PathValue("nodeType") == "channel_app" {
		if h.db == nil { adminError(w, 503, "数据库不可用"); return }
		rows, err := h.db.QueryContext(r.Context(), "SELECT code,name,enabled FROM sdk_event_platform ORDER BY code")
		if err != nil { adminError(w, 500, "读取上报平台失败"); return }
		defer rows.Close()
		choices := []string{""}
		labels := map[string]string{}
		for rows.Next() {
			var code,name string
			var enabled bool
			if err := rows.Scan(&code,&name,&enabled); err != nil { adminError(w,500,"读取上报平台失败"); return }
			choices = append(choices,code)
			labels[code] = name
			if !enabled { labels[code] += "（已停用）" }
		}
		if rows.Err()!=nil { adminError(w,500,"读取上报平台失败"); return }
		field := schema["schema"].(map[string]any)["properties"].(map[string]any)["eventReportChannel"].(map[string]any)
		field["enum"],field["x-enum-labels"]=choices,labels
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, schema)
}
