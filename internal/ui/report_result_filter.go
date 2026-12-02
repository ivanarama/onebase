package ui

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/ivantit66/onebase/internal/access"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/resultfilter"
)

func (s *Server) reportFilterFields(ctx context.Context, res query.Result) []resultfilter.Field {
	user := auth.UserFromContext(ctx)
	allowed := func(src query.SourceRef, meta *metadata.Entity, field string, isReference bool) bool {
		if user != nil && !user.Has(src.Kind, src.Name, "read") {
			return false
		}
		for name, decision := range access.FieldDecisions(user, src.Kind, src.Name, meta) {
			same := strings.EqualFold(name, field)
			self := isReference && (strings.EqualFold(field, "Ссылка") || strings.EqualFold(field, "id") || strings.EqualFold(field, "Ref"))
			if self && (strings.EqualFold(name, "Ссылка") || strings.EqualFold(name, "id")) {
				same = true
			}
			if same && decision.Masked() {
				return false
			}
		}
		return true
	}
	fields := resultfilter.Schema(res, s.sourceMeta, allowed)
	for i := range fields {
		field := &fields[i]
		if field.RefEntity != "" {
			if ent := s.reg.GetEntity(field.RefEntity); ent != nil {
				field.Hierarchical = ent.Hierarchical && ent.Kind == metadata.KindCatalog
			}
		}
		field.Values = s.reportFilterEnum(field.EnumName)
	}
	return fields
}

func (s *Server) reportFilterEnum(name string) []string {
	if name != "" {
		if e := s.reg.GetEnum(name); e != nil {
			return e.Values
		}
	}
	return nil
}

func (s *Server) compileReportFilterQuery(ctx context.Context, rep *reportpkg.Report, values map[string]any, settings *reportpkg.UserReportSettings) (query.Result, error) {
	base, err := s.compileQueryWithRowAccess(ctx, rep.Query, values)
	if err != nil || settings == nil || len(settings.Filters) == 0 {
		return base, err
	}
	paths := resultfilter.KeyPaths(s.reportFilterFields(ctx, base), settings.Filters)
	if len(paths) == 0 {
		return base, nil
	}
	return s.compileQueryWithRowAccess(ctx, rep.Query, values, paths)
}

func (s *Server) runReportFilterRows(ctx context.Context, res *query.Result, settings *reportpkg.UserReportSettings, maxRows int) ([]map[string]any, []string, bool, error) {
	if settings == nil || (len(settings.Filters) == 0 && len(settings.Sort) == 0) {
		return query.RunLimit(ctx, s.store, res, maxRows)
	}
	fields := s.reportFilterFields(ctx, *res)
	ordered, err := resultfilter.OrderSource(*res, fields, settings.Sort, s.store.IsSQLite())
	if err != nil {
		return nil, nil, false, err
	}
	if len(settings.Filters) == 0 {
		return query.RunLimit(ctx, s.store, &ordered, maxRows)
	}
	plan, err := resultfilter.New(fields, settings.Filters, s.reportFilterEnum, s.reportReferenceSelection(ctx))
	if err != nil {
		return nil, nil, false, err
	}
	result, err := resultfilter.Run(ctx, s.store, &ordered, plan, resultfilter.Options{MaxRows: maxRows})
	return result.Rows, result.Columns, result.Truncated, err
}

func (s *Server) addReportResultFilterData(r *http.Request, data map[string]any) {
	rep, ok := data["Report"].(*reportpkg.Report)
	if !ok || rep == nil || strings.TrimSpace(rep.Query) == "" || s.store == nil {
		return
	}
	values, _ := data["ParamValues"].(map[string]any)
	res, err := s.compileQueryWithRowAccess(r.Context(), rep.Query, values)
	if err != nil || s.deniedQuerySource(r.Context(), res.Sources) != "" {
		return
	}
	fields := s.reportFilterFields(r.Context(), res)
	settings, _ := data["UserSettings"].(*reportpkg.UserReportSettings)
	if settings == nil {
		variant, _ := data["ActiveVariant"].(string)
		settings = &reportpkg.UserReportSettings{Variant: variant}
	}
	data["ReportFilterFields"] = fields
	comp := effectiveComposition(rep, settings)
	options := s.reportSortFields(fields, rep, comp, s.resolveLang(r))
	data["ReportSortFields"] = options
	if data["ReportCols"] == nil {
		columns := make([]string, len(fields))
		for i, field := range fields {
			columns[i] = field.Name
		}
		data["ReportCols"] = columns
	}
	if comp != nil {
		labels := make(map[string]string, len(options))
		for _, option := range options {
			labels[strings.ToLower(option.Name)] = option.Label
		}
		mask := s.queryMaskPlan(r.Context(), res)
		if mask.Denied == "" {
			columns, _ := data["ReportCols"].([]string)
			data["ReportGroupingOptions"] = reportGroupingOptions(columns, labels, mask)
			data["ReportMeasureOptions"] = reportMeasureOptions(rep.ActiveComposition(settings.Variant), comp, fields, labels, mask)
		}
	}
	if data["ReportSettingsJSON"] == nil {
		data["ReportSettingsJSON"] = reportSettingsPanelJSON(rep, settings)
	}
}

func (s *Server) validateReportFilterSettings(r *http.Request, rep *reportpkg.Report, settings *reportpkg.UserReportSettings) error {
	if settings == nil || (len(settings.Filters) == 0 && len(settings.Sort) == 0) {
		return nil
	}
	values, err := reportParamValuesFromRequest(r, rep, s.constantResolver(r.Context()))
	if err != nil {
		return err
	}
	compiled, err := s.compileReportFilterQuery(r.Context(), rep, values, settings)
	if err != nil {
		return err
	}
	if s.deniedQuerySource(r.Context(), compiled.Sources) != "" {
		return fmt.Errorf("нет доступа к источнику отчёта")
	}
	fields := s.reportFilterFields(r.Context(), compiled)
	if _, err := resultfilter.OrderSource(compiled, fields, settings.Sort, s.store.IsSQLite()); err != nil {
		return err
	}
	_, err = resultfilter.New(fields, settings.Filters, s.reportFilterEnum, s.reportReferenceSelection(r.Context()))
	return err
}
