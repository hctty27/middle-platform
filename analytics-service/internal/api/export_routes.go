package api

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"hitall.com/middle-platform/analytics-service/internal/ch"
	"hitall.com/middle-platform/analytics-service/internal/query"
)

// CSV 和 ZIP 可能在写出多行后才收到查询错误，附件头必须等生成结束再发送。
func serveExport(w http.ResponseWriter, r *http.Request, filename, mime string, generate func(io.Writer) error) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	file, err := os.CreateTemp("", "analytics-export-*")
	if err != nil {
		writeErr(w, r, err)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := generate(file); err != nil {
		writeErr(w, r, err)
		return
	}
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeErr(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	if _, err := io.CopyN(w, file, size); err != nil {
		slog.Warn("导出传输中断", "error", err)
		panic(http.ErrAbortHandler)
	}
}

func registerExportRoutes(mux *http.ServeMux, status StatusProvider, requireQuery func(http.ResponseWriter) bool) {
	// 服务端全量报表 CSV 导出（UTF-8 BOM，复用单一查询口径）
	mux.HandleFunc("GET /api/analytics/v1/export/csv", func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		report, err := query.ParseExportReport(q.Get("report"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		p := principalFrom(r)
		if err := f.Authorize(p, status.MetaCache); err != nil {
			writeErr(w, r, err)
			return
		}
		now := time.Now().In(ch.ShanghaiLoc)
		ep := query.ExportParams{
			Report: report,
			Search: q.Get("search"),
		}
		switch report {
		case query.ReportMonthlyRevenue:
			sm, em, sd, ed, ml, err := query.ParseMonthRangeForPrincipal(p, q.Get("start_month"), q.Get("end_month"), q.Get("months"), now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartMonth, ep.EndMonth, ep.StartDate, ep.EndDate, ep.MonthList = sm, em, sd, ed, ml
		case query.ReportOverviewDaily:
			sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			et, err := query.ParseEntityType(q.Get("entity_type"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate, ep.EntityType = sd, ed, et
		case query.ReportRetentionCohort, query.ReportRetentionPayBuckets, query.ReportLTVCohort, query.ReportLTVPayBuckets:
			sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ct, err := query.ParseCohortType(q.Get("cohort_type"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			et, err := query.ParseEntityType(q.Get("entity_type"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			rt, err := query.ParseRetentionType(q.Get("retention_type"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate, ep.CohortType, ep.EntityType, ep.RetentionType = sd, ed, ct, et, rt
		case query.ReportRevenueProducts:
			sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			gran, err := query.ParseProductGranularity(q.Get("granularity"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate, ep.Granularity = sd, ed, gran
		case query.ReportBehaviorLevels, query.ReportBehaviorStages, query.ReportBehaviorProfessions:
			sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 30, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			scope, err := query.ParseBehaviorScope(q.Get("scope"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			churnDays, err := query.ParseChurnDays(q.Get("churn_days"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			bucketSize, err := query.ParseLevelBucketSize(q.Get("bucket_size"))
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate, ep.Scope, ep.ChurnDays, ep.BucketSize = sd, ed, scope, churnDays, bucketSize
		default:
			sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
			if err != nil {
				writeErr(w, r, err)
				return
			}
			ep.StartDate, ep.EndDate = sd, ed
		}
		spec, err := status.Query.BuildExportCSV(r.Context(), f, ep)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+spec.Filename+`"`)
		w.Header().Set("X-Export-Row-Count", strconv.Itoa(len(spec.Rows)))
		w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition, X-Export-Row-Count")
		w.WriteHeader(http.StatusOK)
		if err := query.WriteCSV(w, spec); err != nil {
			slog.Error("写出导出 CSV 失败", "report", report, "error", err)
		}
	})

	rawExport := func(w http.ResponseWriter, r *http.Request) {
		if !requireQuery(w) {
			return
		}
		q := r.URL.Query()
		f, err := query.ParseFilter(q, true)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		p := principalFrom(r)
		if err := f.Authorize(p, status.MetaCache); err != nil {
			writeErr(w, r, err)
			return
		}
		now := time.Now().In(ch.ShanghaiLoc)
		sd, ed, err := query.ParseDateRangeForPrincipal(p, q.Get("start_date"), q.Get("end_date"), 14, now)
		if err != nil {
			writeErr(w, r, err)
			return
		}
		if err := query.ValidateRawDateSpan(sd, ed); err != nil {
			writeErr(w, r, err)
			return
		}
		suffix := fmt.Sprintf("g%d_%s_%s_%s", f.GameID, sd, ed, now.Format("20060102_150405"))
		if r.URL.Path == "/api/analytics/v1/export/ai-bundle" {
			serveExport(w, r, "ai_bundle_"+suffix+".zip", "application/zip", func(out io.Writer) error {
				return status.Query.WriteAIBundleZip(r.Context(), out, f, sd, ed)
			})
			return
		}
		table, err := query.ParseRawTable(q.Get("table"))
		if err != nil {
			writeErr(w, r, err)
			return
		}
		serveExport(w, r, "raw_"+table+"_"+suffix+".csv", "text/csv; charset=utf-8", func(out io.Writer) error {
			_, _, err := status.Query.StreamRawTableCSV(r.Context(), out, f, table, sd, ed, query.DefaultRawExportMaxRows)
			return err
		})
	}
	mux.HandleFunc("GET /api/analytics/v1/export/raw", rawExport)
	mux.HandleFunc("GET /api/analytics/v1/export/ai-bundle", rawExport)
}
