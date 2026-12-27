package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/entityservice"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	reportpkg "github.com/ivantit66/onebase/internal/report"
	"github.com/ivantit66/onebase/internal/report/compose"
	"github.com/ivantit66/onebase/internal/scheduler"
	"github.com/ivantit66/onebase/internal/storage"
)

type restV2Envelope struct {
	Data any         `json:"data"`
	Meta *restV2Meta `json:"meta,omitempty"`
}

type restV2Meta struct {
	Total      int      `json:"total"`
	Page       int      `json:"page"`
	Limit      int      `json:"limit"`
	TotalPages int      `json:"total_pages"`
	Columns    []string `json:"columns,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`
	Composed   bool     `json:"composed,omitempty"`
	Variant    string   `json:"variant,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	// NextCursor/HasMore — пагинация глобального поиска (план 82): общее число
	// совпадений там не считается, продолжать надо с next_cursor. Курсор
	// непрозрачен намеренно — сырое смещение считается по просмотренным
	// строкам индекса и выдавало бы наличие скрытых совпадений.
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more,omitempty"`
}

type restV2ReportComposition struct {
	Kind   string `json:"kind"`
	Result any    `json:"result"`
}

func (h *handler) mountV2(r chi.Router) {
	r.Route("/api/v2", func(r chi.Router) {
		r.Get("/openapi.json", h.openapiV2())

		r.Get("/catalog/{name}", h.listObjectsV2(metadata.KindCatalog))
		r.Post("/catalog/{name}", h.createObjectV2(metadata.KindCatalog))
		r.Get("/catalog/{name}/{id}", h.getObjectV2(metadata.KindCatalog))
		r.Get("/catalog/{name}/{id}/field/{field}", h.discloseField(metadata.KindCatalog))
		r.Put("/catalog/{name}/{id}", h.updateObjectV2(metadata.KindCatalog))
		r.Delete("/catalog/{name}/{id}", h.deleteObjectV2(metadata.KindCatalog))

		r.Get("/document/{name}", h.listObjectsV2(metadata.KindDocument))
		r.Post("/document/{name}", h.createObjectV2(metadata.KindDocument))
		r.Get("/document/{name}/{id}", h.getObjectV2(metadata.KindDocument))
		r.Get("/document/{name}/{id}/field/{field}", h.discloseField(metadata.KindDocument))
		r.Put("/document/{name}/{id}", h.updateObjectV2(metadata.KindDocument))
		r.Delete("/document/{name}/{id}", h.deleteObjectV2(metadata.KindDocument))
		r.Post("/document/{name}/{id}/post", h.postDocumentV2())
		r.Post("/document/{name}/{id}/unpost", h.unpostDocumentV2())
		r.Get("/document/{name}/{id}/print/{form}", h.printDocumentV2(false))
		r.Get("/document/{name}/{id}/print/{form}/pdf", h.printDocumentV2(true))

		r.Get("/report/{name}", h.runReportV2())

		// Чтение регистра сведений (issue #1423). Только GET: запись,
		// регистры накопления и виртуальные таблицы — отдельные решения.
		r.Get("/inforeg/{name}", h.listInfoRegV2())

		// Глобальный поиск (план 82) — те же права, что в списках объектов.
		r.Get("/search", h.searchV2())

		// Вложения (issue #315) — та же RBAC/RLS-проверка владельца, что и в UI.
		h.mountV2Attachments(r)
	})
}

func (h *handler) listObjectsV2(kind metadata.Kind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, kind)
		if !ok {
			return
		}
		if !requireRESTPerm(w, r, kind, entityName, "read") {
			return
		}
		params, page, err := parseRestListParamsV2(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "", 0)
			return
		}
		params, err = h.applyRowFilter(r.Context(), entity, "read", params)
		if err != nil {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		rows, err := h.store.List(r.Context(), entityName, entity, params)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return
		}
		total, err := h.store.CountList(r.Context(), entityName, entity, params)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return
		}
		h.maskRecords(r.Context(), entity, rows)
		w.Header().Set("X-Total-Count", strconv.Itoa(total))
		w.Header().Set("X-Limit", strconv.Itoa(params.Limit))
		w.Header().Set("X-Offset", strconv.Itoa(params.Offset))
		writeJSONV2(w, http.StatusOK, restV2Envelope{
			Data: rows,
			Meta: &restV2Meta{
				Total:      total,
				Page:       page,
				Limit:      params.Limit,
				TotalPages: totalPages(total, params.Limit),
			},
		})
	}
}

func (h *handler) getObjectV2(kind metadata.Kind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, kind)
		if !ok {
			return
		}
		if !requireRESTPerm(w, r, kind, entityName, "read") {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid id", "", 0)
			return
		}
		result, err := h.store.GetByID(r.Context(), entityName, id, entity)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error(), "", 0)
			return
		}
		if !h.rowAllowed(r.Context(), entity, "read", result) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		h.maskRecord(r.Context(), entity, result)
		writeJSONV2(w, http.StatusOK, restV2Envelope{Data: result})
	}
}

func (h *handler) createObjectV2(kind metadata.Kind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, kind)
		if !ok {
			return
		}
		if !requireRESTPerm(w, r, kind, entityName, "write") {
			return
		}
		limitRESTBody(w, r)
		body, err := decodeBodyForEntity(r, entity)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		if kind == metadata.KindDocument && isPostAction(body.Action) && !requireRESTPerm(w, r, kind, entityName, "post") {
			return
		}
		// Значения по умолчанию и хук ПриСозданииНового (план 153) — той же
		// реализацией, что у формы и DSL. Переданные в теле значения
		// главнее дефолтов и видны хуку.
		newRes, err := h.entitySvc.NewObject(r.Context(), entityservice.NewObjectRequest{
			Entity:        entity,
			Fields:        body.Fields,
			TablePartRows: body.TablePartRows,
		})
		if err != nil {
			writeSaveError(w, err)
			return
		}
		if newRes.DSLError != "" {
			writeError(w, http.StatusUnprocessableEntity, newRes.DSLError, "", 0)
			return
		}
		result, err := h.entitySvc.Save(r.Context(), entityservice.SaveRequest{
			Entity:        entity,
			ID:            newRes.Object.ID,
			IsNew:         true,
			Fields:        newRes.Object.Fields,
			TablePartRows: newRes.Object.TablePartRows,
			Action:        body.Action,
			Preflight:     h.createRowAccessPreflight(entity, body.Action),
		})
		if errors.Is(err, errCreateRowAccessDenied) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		writeSaveResultV2(w, result, err, result.ID, false)
	}
}

func (h *handler) updateObjectV2(kind metadata.Kind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, kind)
		if !ok {
			return
		}
		if !requireRESTPerm(w, r, kind, entityName, "write") {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid id", "", 0)
			return
		}
		expectedVersion, err := parseIfMatch(r, true)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errIfMatchRequired) {
				status = http.StatusPreconditionRequired
			}
			writeError(w, status, err.Error(), "", 0)
			return
		}
		limitRESTBody(w, r)
		body, err := decodeBodyForEntity(r, entity)
		if err != nil {
			writeDecodeError(w, err)
			return
		}
		if kind == metadata.KindDocument && isPostAction(body.Action) && !requireRESTPerm(w, r, kind, entityName, "post") {
			return
		}
		if !h.rowAllowedUpdate(r.Context(), entity, "write", id, body.Fields) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		if kind == metadata.KindDocument && isPostAction(body.Action) && !h.rowAllowedUpdate(r.Context(), entity, "post", id, body.Fields) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}

		// План 88: масковый пользователь не перезаписывает реальное значение.
		if err := h.protectMaskedFieldsOnWrite(r.Context(), entity, id, body.Fields); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return
		}

		result, err := h.entitySvc.Save(r.Context(), entityservice.SaveRequest{
			Entity:          entity,
			ID:              id,
			IsNew:           false,
			Fields:          body.Fields,
			TablePartRows:   body.TablePartRows,
			Action:          body.Action,
			ExpectedVersion: expectedVersion,
		})
		writeSaveResultV2(w, result, err, id, false)
	}
}

func (h *handler) deleteObjectV2(kind metadata.Kind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, kind)
		if !ok {
			return
		}
		if !requireRESTPerm(w, r, kind, entityName, "delete") {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid id", "", 0)
			return
		}
		if !h.rowAllowedID(r.Context(), entity, "delete", id) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		// Через entityservice: хуки модуля объекта «ПередУдалением»/
		// «ПослеУдаления» обязаны срабатывать и по REST — иначе запрет,
		// написанный в конфигурации, обходится сменой способа удаления.
		res, err := h.entitySvc.Delete(r.Context(), entity, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return
		}
		if res.DSLError != "" {
			writeError(w, http.StatusConflict, res.DSLError, "", 0)
			return
		}
		h.dispatchHook(r.Context(), string(kind)+".delete", entityName, id)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handler) postDocumentV2() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, metadata.KindDocument)
		if !ok {
			return
		}
		if !entity.Posting {
			writeError(w, http.StatusBadRequest, "entity is not postable: "+entityName, "", 0)
			return
		}
		if !requireRESTPerm(w, r, metadata.KindDocument, entityName, "post") {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid id", "", 0)
			return
		}
		if !h.rowAllowedID(r.Context(), entity, "post", id) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}

		fields, tpRows, ok := h.documentPostPayload(w, r, entity, entityName, id)
		if !ok {
			return
		}

		result, err := h.entitySvc.Save(r.Context(), entityservice.SaveRequest{
			Entity:        entity,
			ID:            id,
			IsNew:         false,
			Fields:        fields,
			TablePartRows: tpRows,
			Action:        "post",
		})
		writeSaveResultV2(w, result, err, id, true)
	}
}

func (h *handler) unpostDocumentV2() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entity, entityName, ok := h.entityFromV2Route(w, r, metadata.KindDocument)
		if !ok {
			return
		}
		if !entity.Posting {
			writeError(w, http.StatusBadRequest, "entity is not postable: "+entityName, "", 0)
			return
		}
		if !requireRESTPerm(w, r, metadata.KindDocument, entityName, "unpost") {
			return
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid id", "", 0)
			return
		}
		if !h.rowAllowedID(r.Context(), entity, "unpost", id) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		result, err := h.entitySvc.Unpost(r.Context(), entity, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return
		}
		if result.DSLError != "" {
			writeError(w, http.StatusUnprocessableEntity, result.DSLError, "", 0)
			return
		}
		h.dispatchHook(r.Context(), "document.unpost", entityName, id)
		writeJSONV2(w, http.StatusOK, restV2Envelope{Data: map[string]any{
			"id":       id.String(),
			"posted":   false,
			"messages": result.DSLMessages,
		}})
	}
}

func (h *handler) runReportV2() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rep, ok := h.reportFromV2Route(w, r)
		if !ok {
			return
		}
		if !canREST(r.Context(), "report", rep.Name, "run") {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return
		}
		limit, err := parsePositiveInt(r.URL.Query().Get("limit"), restDefaultLimit)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid limit", "", 0)
			return
		}
		if limit > restMaxLimit {
			limit = restMaxLimit
		}
		page, err := parsePositiveInt(r.URL.Query().Get("page"), 1)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid page", "", 0)
			return
		}
		maxRows, n, status := 0, 0, "error"
		if h.beginReport != nil {
			ctx, capRows, finish, ok := h.beginReport(r, rep.Name)
			if !ok {
				writeError(w, http.StatusTooManyRequests, "report_concurrency exceeded", "", 0)
				return
			}
			defer func() { finish(status, n) }()
			r = r.WithContext(ctx)
			maxRows = capRows
		}
		stopped := func() bool {
			if r.Context().Err() == nil {
				return false
			}
			writeError(w, http.StatusGatewayTimeout, "report timeout or cancellation", "", 0)
			return true
		}
		if stopped() {
			return
		}
		params, err := reportParamsFromQuery(r.URL.Query(), rep, scheduler.NewConstantResolver(r.Context(), h.store, h.reg))
		if stopped() {
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error(), "", 0)
			return
		}
		compiled, err := h.compileQueryWithRowAccess(r.Context(), rep.Query, params)
		if stopped() {
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "query compile error: "+err.Error(), "", 0)
			return
		}
		if denied := h.deniedQuerySource(r.Context(), compiled.Sources); denied != "" {
			writeError(w, http.StatusForbidden, "forbidden source: "+denied, "", 0)
			return
		}
		maskPlan := h.queryMaskPlan(r.Context(), compiled)
		if maskPlan.Denied != "" {
			writeError(w, http.StatusForbidden, "masked field: "+maskPlan.Denied, "", 0)
			return
		}
		if wantsReportComposition(r.URL.Query()) {
			rows, cols, capped, err := query.RunLimit(r.Context(), h.store, &compiled, maxRows)
			if stopped() {
				return
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
				return
			}
			if capped {
				writeError(w, http.StatusUnprocessableEntity, "report_max_rows exceeded", "", 0)
				return
			}
			// Маска ПДн до компоновки (план 88E): в JSON и в группировки уходит уже
			// замаскированное значение.
			if err := maskPlan.Apply(rows); err != nil {
				writeError(w, http.StatusForbidden, "masked field: "+err.Error(), "", 0)
				return
			}
			variant := r.URL.Query().Get("variant")
			if variant == "" {
				variant = r.URL.Query().Get("__variant")
			}
			comp := rep.ActiveComposition(variant)
			if comp == nil {
				writeError(w, http.StatusBadRequest, "report has no composition", "", 0)
				return
			}
			if stopped() {
				return
			}
			kind, data, err := h.composeReportV2(r.Context(), rows, comp, maxRows)
			if stopped() {
				return
			}
			if err != nil {
				writeError(w, http.StatusBadRequest, "report composition error: "+err.Error(), "", 0)
				return
			}
			total := len(rows)
			status, n = "ok", len(rows)
			writeJSONV2(w, http.StatusOK, restV2Envelope{
				Data: data,
				Meta: &restV2Meta{
					Total:      total,
					Page:       1,
					Limit:      total,
					TotalPages: totalPages(total, total),
					Columns:    cols,
					Composed:   true,
					Variant:    variant,
					Kind:       kind,
				},
			})
			return
		}

		offset, ok := reportPageOffset(page, limit)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid page", "", 0)
			return
		}
		// Count and page must see the same rows even if another session
		// commits between the budget check and the page query.
		var total int
		var rows []map[string]any
		var cols []string
		err = h.store.WithReadSnapshot(r.Context(), func(ctx context.Context) error {
			var readErr error
			total, readErr = h.store.CountQuery(ctx, compiled.SQL, compiled.Args)
			if readErr != nil || (maxRows > 0 && total > maxRows) {
				return readErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rows, cols, readErr = query.RunPage(ctx, h.store, &compiled, limit, offset)
			return readErr
		})
		if stopped() {
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return
		}
		if maxRows > 0 && total > maxRows {
			writeError(w, http.StatusUnprocessableEntity, "report_max_rows exceeded", "", 0)
			return
		}
		truncated := offset < total && len(rows) < total-offset
		// Маска ПДн до компоновки (план 88E): в JSON и в группировки уходит уже
		// замаскированное значение.
		if err := maskPlan.Apply(rows); err != nil {
			writeError(w, http.StatusForbidden, "masked field: "+err.Error(), "", 0)
			return
		}
		if stopped() {
			return
		}
		status, n = "ok", len(rows)
		writeJSONV2(w, http.StatusOK, restV2Envelope{
			Data: rows,
			Meta: &restV2Meta{
				Total:      total,
				Page:       page,
				Limit:      limit,
				TotalPages: totalPages(total, limit),
				Columns:    cols,
				Truncated:  truncated,
			},
		})
	}
}

func reportPageOffset(page, limit int) (int, bool) {
	if page <= 0 || limit <= 0 || page-1 > int(^uint(0)>>1)/limit {
		return 0, false
	}
	return (page - 1) * limit, true
}

func (h *handler) composeReportV2(ctx context.Context, rows []map[string]any, spec *reportpkg.Composition, maxRows int) (string, restV2ReportComposition, error) {
	if maxRows <= 0 {
		maxRows = compose.DefaultMaxRows
	}
	ev := newReportEvaluator(h.interp)
	if len(spec.Columns) > 0 {
		cr, err := compose.ComposeCrossContext(ctx, rows, *spec, ev, maxRows)
		return "cross", restV2ReportComposition{Kind: "cross", Result: cr}, err
	}
	res, err := compose.ComposeContext(ctx, rows, *spec, ev, maxRows)
	return "tree", restV2ReportComposition{Kind: "tree", Result: res}, err
}

func (h *handler) documentPostPayload(w http.ResponseWriter, r *http.Request, entity *metadata.Entity, entityName string, id uuid.UUID) (map[string]any, map[string][]map[string]any, bool) {
	limitRESTBody(w, r)
	body, hasBody, err := decodeOptionalBodyForEntity(r, entity)
	if err != nil {
		writeDecodeError(w, err)
		return nil, nil, false
	}
	if hasBody {
		if !requireRESTPerm(w, r, metadata.KindDocument, entityName, "write") {
			return nil, nil, false
		}
		if !h.rowAllowedUpdate(r.Context(), entity, "write", id, body.Fields) ||
			!h.rowAllowedUpdate(r.Context(), entity, "post", id, body.Fields) {
			writeError(w, http.StatusForbidden, "forbidden", "", 0)
			return nil, nil, false
		}
		return body.Fields, body.TablePartRows, true
	}

	fields, err := h.store.GetByID(r.Context(), entityName, id, entity)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "", 0)
		return nil, nil, false
	}
	tpRows := make(map[string][]map[string]any, len(entity.TableParts))
	for _, tp := range entity.TableParts {
		rows, err := h.store.GetTablePartRows(r.Context(), entityName, tp.Name, id, tp)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error(), "", 0)
			return nil, nil, false
		}
		tpRows[tp.Name] = rows
	}
	return fields, tpRows, true
}

func (h *handler) entityFromV2Route(w http.ResponseWriter, r *http.Request, kind metadata.Kind) (*metadata.Entity, string, bool) {
	entityName := capitalize(chi.URLParam(r, "name"))
	entity := h.reg.GetEntity(entityName)
	if entity == nil || entity.Kind != kind {
		writeError(w, http.StatusNotFound, "unknown entity: "+entityName, "", 0)
		return nil, entityName, false
	}
	return entity, entity.Name, true
}

func (h *handler) reportFromV2Route(w http.ResponseWriter, r *http.Request) (*reportpkg.Report, bool) {
	name := chi.URLParam(r, "name")
	if dec, err := url.PathUnescape(name); err == nil {
		name = dec
	}
	rep := h.reg.GetReport(name)
	if rep == nil {
		writeError(w, http.StatusNotFound, "unknown report: "+name, "", 0)
		return nil, false
	}
	return rep, true
}

func writeSaveResultV2(w http.ResponseWriter, result entityservice.SaveResult, err error, id uuid.UUID, posted bool) {
	if err != nil {
		writeSaveError(w, err)
		return
	}
	if result.DSLError != "" {
		writeError(w, http.StatusUnprocessableEntity, result.DSLError, "", 0)
		return
	}
	data := map[string]any{
		"id":       id.String(),
		"messages": result.DSLMessages,
	}
	if posted {
		data["posted"] = true
	}
	writeJSONV2(w, http.StatusOK, restV2Envelope{Data: data})
}

func writeJSONV2(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func parseRestListParamsV2(r *http.Request) (storage.ListParams, int, error) {
	q := r.URL.Query()
	limit, err := parsePositiveInt(q.Get("limit"), restDefaultLimit)
	if err != nil {
		return storage.ListParams{}, 0, errors.New("invalid limit")
	}
	if limit > restMaxLimit {
		limit = restMaxLimit
	}
	page, err := parsePositiveInt(q.Get("page"), 1)
	if err != nil {
		return storage.ListParams{}, 0, errors.New("invalid page")
	}
	offset := (page - 1) * limit
	if q.Get("offset") != "" {
		offset, err = parseNonNegativeInt(q.Get("offset"), 0)
		if err != nil {
			return storage.ListParams{}, 0, errors.New("invalid offset")
		}
		page = offset/limit + 1
	}
	params := storage.ListParams{
		Filters: parseRestFiltersV2(r),
		Search:  q.Get("q"),
		Limit:   limit,
		Offset:  offset,
	}
	if s := q.Get("sort"); s != "" {
		params.Sort = s
	}
	if d := q.Get("dir"); d != "" {
		params.Dir = d
	}
	return params, page, nil
}

func parseRestFiltersV2(r *http.Request) map[string]storage.FilterValue {
	filters := parseRestFilters(r)
	for k, vals := range r.URL.Query() {
		if len(vals) == 0 || !strings.HasPrefix(k, "filter[") || !strings.HasSuffix(k, "]") {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(k, "filter["), "]")
		if key == "" {
			continue
		}
		field, attr := splitFilterKey(key)
		fv := filters[field]
		switch attr {
		case "from":
			fv.From = vals[0]
		case "to":
			fv.To = vals[0]
		default:
			fv.Value = vals[0]
		}
		filters[field] = fv
	}
	return filters
}

func splitFilterKey(key string) (string, string) {
	if strings.HasSuffix(key, ".from") {
		return strings.TrimSuffix(key, ".from"), "from"
	}
	if strings.HasSuffix(key, ".to") {
		return strings.TrimSuffix(key, ".to"), "to"
	}
	return key, "value"
}

func totalPages(total, limit int) int {
	if total <= 0 || limit <= 0 {
		return 0
	}
	return 1 + (total-1)/limit
}

func reportParamsFromQuery(q url.Values, rep *reportpkg.Report, res scheduler.ConstantResolver) (map[string]any, error) {
	params := make(map[string]any, len(rep.Params))
	for _, p := range rep.Params {
		raw := q.Get(p.Name)
		if _, ok := q[p.Name]; !ok {
			// Параметра в запросе нет — подставляем умолчание той же грамматикой
			// подстановок, что и на экране. Иначе REST расходится с UI на том
			// самом дефекте, ради которого умолчание и заводилось: отчёт с
			// необязательной датой приходит пустым, потому что «Срок < NULL» не
			// выбирает ничего. Явно переданное пустое значение — выбор клиента,
			// его умолчание не перебивает.
			d, derr := scheduler.ResolveParamTemplateText(p.Default, p.Type, res)
			if derr != nil {
				return nil, derr
			}
			raw = d
		}
		v, err := reportpkg.ParseParamValue(raw, p, reportpkg.ParamParseAPI)
		if err != nil {
			return nil, fmt.Errorf("invalid report parameter %s: %w", p.Name, err)
		}
		params[p.Name] = v
	}
	return params, nil
}

func parseReportBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "y", "on", "да", "истина":
		return true
	default:
		return false
	}
}

func wantsReportComposition(q url.Values) bool {
	raw := q.Get("composition")
	if raw == "" {
		raw = q.Get("composed")
	}
	return parseReportBool(raw)
}

func (h *handler) openapiV2() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSONV2(w, http.StatusOK, buildOpenAPIV2(h.reg.Entities(), h.reg.Reports()))
	}
}

func buildOpenAPIV2(entities []*metadata.Entity, reports []*reportpkg.Report) map[string]any {
	components := map[string]any{
		"schemas": map[string]any{
			"ListMeta": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"total":       map[string]any{"type": "integer"},
					"page":        map[string]any{"type": "integer"},
					"limit":       map[string]any{"type": "integer"},
					"total_pages": map[string]any{"type": "integer"},
					// Пагинация глобального поиска (план 82): общего числа
					// совпадений там нет, продолжают с next_cursor.
					"next_cursor": map[string]any{"type": "string"},
					"has_more":    map[string]any{"type": "boolean"},
				},
			},
			"ReportMeta": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"total":       map[string]any{"type": "integer"},
					"page":        map[string]any{"type": "integer"},
					"limit":       map[string]any{"type": "integer"},
					"total_pages": map[string]any{"type": "integer"},
					"columns":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"truncated":   map[string]any{"type": "boolean"},
					"composed":    map[string]any{"type": "boolean"},
					"variant":     map[string]any{"type": "string"},
					"kind":        map[string]any{"type": "string", "enum": []string{"tree", "cross"}},
				},
			},
			"ListEnvelope": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"data": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					"meta": map[string]any{"$ref": "#/components/schemas/ListMeta"},
				},
			},
			"ObjectEnvelope": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"data": map[string]any{"type": "object"},
				},
			},
			"MutationResult": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":       map[string]any{"type": "string", "format": "uuid"},
					"posted":   map[string]any{"type": "boolean"},
					"messages": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
			"MutationEnvelope": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"data": map[string]any{"$ref": "#/components/schemas/MutationResult"},
				},
			},
			"ReportEnvelope": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"data": map[string]any{"oneOf": []any{
						map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
						map[string]any{"type": "object"},
					}},
					"meta": map[string]any{"$ref": "#/components/schemas/ReportMeta"},
				},
			},
			"Error": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"error": map[string]any{"type": "string"},
					"file":  map[string]any{"type": "string"},
					"line":  map[string]any{"type": "integer"},
				},
			},
		},
		"securitySchemes": map[string]any{
			"sessionCookie": map[string]any{"type": "apiKey", "in": "cookie", "name": "onebase_session"},
			"bearerAuth":    map[string]any{"type": "http", "scheme": "bearer"},
		},
	}
	schemas := components["schemas"].(map[string]any)
	var catalogRefs []any
	var documentRefs []any
	for _, e := range entities {
		name := entitySchemaName(e)
		schemas[name] = entityOpenAPISchema(e)
		ref := map[string]any{"$ref": "#/components/schemas/" + name}
		switch e.Kind {
		case metadata.KindCatalog:
			catalogRefs = append(catalogRefs, ref)
		case metadata.KindDocument:
			documentRefs = append(documentRefs, ref)
		}
	}
	schemas["CatalogObject"] = oneOfSchema(catalogRefs)
	schemas["DocumentObject"] = oneOfSchema(documentRefs)
	schemas["CatalogObjectEnvelope"] = dataEnvelopeSchema(map[string]any{"$ref": "#/components/schemas/CatalogObject"}, nil)
	schemas["DocumentObjectEnvelope"] = dataEnvelopeSchema(map[string]any{"$ref": "#/components/schemas/DocumentObject"}, nil)
	schemas["CatalogListEnvelope"] = dataEnvelopeSchema(map[string]any{
		"type":  "array",
		"items": map[string]any{"$ref": "#/components/schemas/CatalogObject"},
	}, map[string]any{"$ref": "#/components/schemas/ListMeta"})
	schemas["DocumentListEnvelope"] = dataEnvelopeSchema(map[string]any{
		"type":  "array",
		"items": map[string]any{"$ref": "#/components/schemas/DocumentObject"},
	}, map[string]any{"$ref": "#/components/schemas/ListMeta"})
	// Регистр сведений (issue #1423): состав колонок зависит от конкретного
	// регистра, поэтому строка описана свободным объектом. Точные измерения и
	// ресурсы клиент берёт из describe, а не из спецификации REST.
	schemas["InfoRegRecord"] = map[string]any{
		"type":                 "object",
		"additionalProperties": true,
	}
	schemas["InfoRegListEnvelope"] = dataEnvelopeSchema(map[string]any{
		"type":  "array",
		"items": map[string]any{"$ref": "#/components/schemas/InfoRegRecord"},
	}, map[string]any{"$ref": "#/components/schemas/ListMeta"})
	schemas["SearchHit"] = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind":          map[string]any{"type": "string", "enum": []string{"catalog", "document"}},
			"entity":        map[string]any{"type": "string"},
			"id":            map[string]any{"type": "string", "format": "uuid"},
			"title":         map[string]any{"type": "string"},
			"deletion_mark": map[string]any{"type": "boolean"},
			"posted":        map[string]any{"type": "boolean"},
		},
	}
	schemas["SearchEnvelope"] = dataEnvelopeSchema(map[string]any{
		"type":  "array",
		"items": map[string]any{"$ref": "#/components/schemas/SearchHit"},
	}, map[string]any{"$ref": "#/components/schemas/ListMeta"})
	schemas["Attachment"] = attachmentOpenAPISchema()
	schemas["AttachmentEnvelope"] = dataEnvelopeSchema(map[string]any{"$ref": "#/components/schemas/Attachment"}, nil)
	schemas["AttachmentListEnvelope"] = dataEnvelopeSchema(map[string]any{
		"type":  "array",
		"items": map[string]any{"$ref": "#/components/schemas/Attachment"},
	}, nil)
	for _, rep := range reports {
		schemas[reportSchemaName(rep)] = reportOpenAPISchema(rep)
	}

	doc := map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": "onebase REST API", "version": "v2"},
		"servers": []any{map[string]any{"url": "/"}},
		"security": []any{
			map[string]any{"sessionCookie": []any{}},
			map[string]any{"bearerAuth": []any{}},
		},
		"paths":      openAPIV2Paths(),
		"components": components,
	}
	return doc
}

func oneOfSchema(refs []any) map[string]any {
	if len(refs) == 0 {
		return map[string]any{"type": "object"}
	}
	if len(refs) == 1 {
		return refs[0].(map[string]any)
	}
	return map[string]any{"oneOf": refs}
}

func dataEnvelopeSchema(dataSchema, metaSchema map[string]any) map[string]any {
	props := map[string]any{"data": dataSchema}
	if metaSchema != nil {
		props["meta"] = metaSchema
	}
	return map[string]any{"type": "object", "properties": props}
}

func openAPIV2Paths() map[string]any {
	nameParam := map[string]any{"name": "name", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}
	idParam := map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string", "format": "uuid"}}
	aidParam := map[string]any{"name": "aid", "in": "path", "required": true, "schema": map[string]any{"type": "string", "format": "uuid"}}
	ifMatchParam := map[string]any{
		"name":        "If-Match",
		"in":          "header",
		"required":    true,
		"description": "Expected _version for optimistic locking.",
		"schema":      map[string]any{"type": "integer", "minimum": 0},
	}
	listParams := []any{
		nameParam,
		map[string]any{"name": "q", "in": "query", "schema": map[string]any{"type": "string"}},
		map[string]any{"name": "page", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1}},
		map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": restMaxLimit}},
		map[string]any{"name": "sort", "in": "query", "schema": map[string]any{"type": "string"}},
		map[string]any{"name": "dir", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"asc", "desc"}}},
		map[string]any{"name": "filter[Field]", "in": "query", "schema": map[string]any{"type": "string"}},
	}
	jsonBody := func(ref string) map[string]any {
		return map[string]any{
			"required": true,
			"content": map[string]any{
				"application/json": map[string]any{"schema": map[string]any{"$ref": ref}},
			},
		}
	}
	openAPIResponse := map[string]any{
		"description": "OK",
		"content": map[string]any{
			"application/json": map[string]any{"schema": map[string]any{"type": "object"}},
		},
	}
	mutationEnvelope := responseWithSchema("OK", "#/components/schemas/MutationEnvelope")
	reportEnvelope := responseWithSchema("OK", "#/components/schemas/ReportEnvelope")
	errorResponses := map[string]any{
		"400": responseWithSchema("Bad Request", "#/components/schemas/Error"),
		"403": responseWithSchema("Forbidden", "#/components/schemas/Error"),
		"404": responseWithSchema("Not Found", "#/components/schemas/Error"),
		"409": responseWithSchema("Conflict", "#/components/schemas/Error"),
		"413": responseWithSchema("Request Entity Too Large", "#/components/schemas/Error"),
		"422": responseWithSchema("Unprocessable Entity", "#/components/schemas/Error"),
		"428": responseWithSchema("Precondition Required", "#/components/schemas/Error"),
		"500": responseWithSchema("Internal Server Error", "#/components/schemas/Error"),
	}
	noContent := map[string]any{"description": "No Content"}
	crud := func(tag string) map[string]any {
		title := titleAPIName(tag)
		return map[string]any{
			"get": map[string]any{
				"operationId": "list" + title,
				"summary":     "List " + tag,
				"tags":        []string{tag},
				"parameters":  listParams,
				"responses":   mergeResponses(map[string]any{"200": responseWithSchema("OK", "#/components/schemas/"+title+"ListEnvelope")}, errorResponses),
			},
			"post": map[string]any{
				"operationId": "create" + title,
				"summary":     "Create " + tag,
				"tags":        []string{tag},
				"parameters":  []any{nameParam},
				"requestBody": jsonBody("#/components/schemas/" + title + "Object"),
				"responses":   mergeResponses(map[string]any{"200": mutationEnvelope}, errorResponses),
			},
		}
	}
	item := func(tag string) map[string]any {
		title := titleAPIName(tag)
		return map[string]any{
			"get": map[string]any{
				"operationId": "get" + title,
				"summary":     "Get " + tag,
				"tags":        []string{tag},
				"parameters":  []any{nameParam, idParam},
				"responses":   mergeResponses(map[string]any{"200": responseWithSchema("OK", "#/components/schemas/"+title+"ObjectEnvelope")}, errorResponses),
			},
			"put": map[string]any{
				"operationId": "update" + title,
				"summary":     "Update " + tag,
				"tags":        []string{tag},
				"parameters":  []any{nameParam, idParam, ifMatchParam},
				"requestBody": jsonBody("#/components/schemas/" + title + "Object"),
				"responses":   mergeResponses(map[string]any{"200": mutationEnvelope}, errorResponses),
			},
			"delete": map[string]any{
				"operationId": "delete" + title,
				"summary":     "Delete " + tag,
				"tags":        []string{tag},
				"parameters":  []any{nameParam, idParam},
				"responses":   mergeResponses(map[string]any{"204": noContent}, errorResponses),
			},
		}
	}
	attachmentsCollection := func(tag string) map[string]any {
		title := titleAPIName(tag)
		return map[string]any{
			"get": map[string]any{
				"operationId": "list" + title + "Attachments",
				"summary":     "List attachments of a " + tag + " record",
				"tags":        []string{"attachments"},
				"parameters":  []any{nameParam, idParam},
				"responses":   mergeResponses(map[string]any{"200": responseWithSchema("OK", "#/components/schemas/AttachmentListEnvelope")}, errorResponses),
			},
			"post": map[string]any{
				"operationId": "upload" + title + "Attachment",
				"summary":     "Upload an attachment to a " + tag + " record",
				"tags":        []string{"attachments"},
				"parameters":  []any{nameParam, idParam},
				"requestBody": map[string]any{
					"required": true,
					"content": map[string]any{
						"multipart/form-data": map[string]any{
							"schema": map[string]any{
								"type":       "object",
								"required":   []string{"file"},
								"properties": map[string]any{"file": map[string]any{"type": "string", "format": "binary"}},
							},
						},
					},
				},
				"responses": mergeResponses(map[string]any{
					"201": responseWithSchema("Created", "#/components/schemas/AttachmentEnvelope"),
					"415": responseWithSchema("Unsupported Media Type", "#/components/schemas/Error"),
				}, errorResponses),
			},
		}
	}
	attachmentItem := map[string]any{
		"get": map[string]any{
			"operationId": "downloadAttachment",
			"summary":     "Download an attachment",
			"tags":        []string{"attachments"},
			"parameters":  []any{aidParam},
			"responses": mergeResponses(map[string]any{"200": map[string]any{
				"description": "Binary file",
				"content":     map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}},
			}}, errorResponses),
		},
		"delete": map[string]any{
			"operationId": "deleteAttachment",
			"summary":     "Delete an attachment",
			"tags":        []string{"attachments"},
			"parameters":  []any{aidParam},
			"responses":   mergeResponses(map[string]any{"204": noContent}, errorResponses),
		},
	}
	return map[string]any{
		"/api/v2/catalog/{name}":                        crud("catalog"),
		"/api/v2/catalog/{name}/{id}":                   item("catalog"),
		"/api/v2/catalog/{name}/{id}/attachments":       attachmentsCollection("catalog"),
		"/api/v2/document/{name}":                       crud("document"),
		"/api/v2/document/{name}/{id}":                  item("document"),
		"/api/v2/document/{name}/{id}/attachments":      attachmentsCollection("document"),
		"/api/v2/document/{name}/{id}/print/{form}":     printFormPath(false, nameParam, idParam, errorResponses),
		"/api/v2/document/{name}/{id}/print/{form}/pdf": printFormPath(true, nameParam, idParam, errorResponses),
		"/api/v2/attachments/{aid}":                     attachmentItem,
		"/api/v2/document/{name}/{id}/post":             actionPath("postDocument", "Post document", nameParam, idParam, mutationEnvelope, errorResponses),
		"/api/v2/document/{name}/{id}/unpost":           actionPath("unpostDocument", "Unpost document", nameParam, idParam, mutationEnvelope, errorResponses),
		"/api/v2/report/{name}":                         reportPath(nameParam, reportEnvelope, errorResponses),
		"/api/v2/inforeg/{name}":                        infoRegPath(nameParam, errorResponses),
		"/api/v2/search":                                searchPath(errorResponses),
		"/api/v2/openapi.json": map[string]any{
			"get": map[string]any{
				"operationId": "getOpenAPI",
				"summary":     "OpenAPI document",
				"tags":        []string{"openapi"},
				"responses":   mergeResponses(map[string]any{"200": openAPIResponse}, errorResponses),
			},
		},
	}
}

// infoRegPath — чтение регистра сведений (issue #1423). Отбор по измерениям
// записан общим `filter[Измерение]`, как у списков объектов: конкретные имена
// зависят от регистра, и перечислить их в статической спецификации нельзя.
func infoRegPath(nameParam any, errors map[string]any) map[string]any {
	return map[string]any{
		"get": map[string]any{
			"operationId": "listInfoRegister",
			"summary":     "Read information-register records",
			"tags":        []string{"inforeg"},
			"parameters": []any{
				nameParam,
				map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": restMaxLimit}},
				map[string]any{"name": "page", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1}},
				map[string]any{"name": "offset", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 0}},
				map[string]any{
					"name": "filter[Dimension]", "in": "query",
					"description": "Exact match on a register dimension. The value is compared verbatim: " +
						"surrounding spaces are significant and an empty value selects records whose " +
						"dimension is the empty string. An unknown name is rejected with 400 rather " +
						"than ignored.",
					"schema": map[string]any{"type": "string"},
				},
				map[string]any{
					"name": "filter[period.from]", "in": "query",
					"description": "Periodic registers only. ISO date or RFC3339 instant.",
					"schema":      map[string]any{"type": "string"},
				},
				map[string]any{
					"name": "filter[period.to]", "in": "query",
					"description": "Periodic registers only; the whole day is included.",
					"schema":      map[string]any{"type": "string"},
				},
			},
			"responses": mergeResponses(map[string]any{
				"200": responseWithSchema("OK", "#/components/schemas/InfoRegListEnvelope"),
			}, errors),
		},
	}
}

// searchPath — глобальный полнотекстовый поиск (план 82). Выдача ограничена
// правами пользователя, поэтому общее число совпадений не считается: пагинация
// идёт по meta.next_cursor.
func searchPath(errors map[string]any) map[string]any {
	return map[string]any{
		"get": map[string]any{
			"operationId": "globalSearch",
			"summary":     "Full-text search across catalogs and documents",
			"tags":        []string{"search"},
			"parameters": []any{
				map[string]any{"name": "q", "in": "query", "required": true, "schema": map[string]any{"type": "string"}},
				map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": searchMaxLimit}},
				// Листание — только курсором из meta.next_cursor предыдущего
				// ответа. Здесь был описан offset, которого обработчик не
				// принимает вовсе (и не примет: сырое смещение считается по
				// просмотренным строкам индекса и выдавало бы совпадения,
				// скрытые правами). Клиент по такой спецификации листать не
				// мог: рабочего параметра в ней не было, а нерабочий был.
				map[string]any{
					"name": "cursor", "in": "query",
					"description": "Opaque position from meta.next_cursor of the previous response. " +
						"Valid only for the same q and limit; anything else restarts from the beginning.",
					"schema": map[string]any{"type": "string"},
				},
			},
			"responses": mergeResponses(map[string]any{
				"200": responseWithSchema("OK", "#/components/schemas/SearchEnvelope"),
			}, errors),
		},
	}
}

func actionPath(operationID, summary string, nameParam, idParam, okEnvelope map[string]any, errors map[string]any) map[string]any {
	return map[string]any{
		"post": map[string]any{
			"operationId": operationID,
			"summary":     summary,
			"tags":        []string{"document"},
			"parameters":  []any{nameParam, idParam},
			"responses":   mergeResponses(map[string]any{"200": okEnvelope}, errors),
		},
	}
}

func reportPath(nameParam, okEnvelope map[string]any, errors map[string]any) map[string]any {
	limitParam := map[string]any{
		"name":        "limit",
		"in":          "query",
		"description": "Maximum rows in a flat response page. Ignored when composition=true; report parameters are also passed as query parameters by name.",
		"schema":      map[string]any{"type": "integer", "minimum": 1, "maximum": restMaxLimit},
	}
	pageParam := map[string]any{
		"name":        "page",
		"in":          "query",
		"description": "1-based flat-response page number. Ignored when composition=true.",
		"schema":      map[string]any{"type": "integer", "minimum": 1},
	}
	compositionParam := map[string]any{
		"name":        "composition",
		"in":          "query",
		"description": "Set to 1/true to return the complete, unpaginated YAML report composition instead of a flat row array.",
		"schema":      map[string]any{"type": "boolean"},
	}
	variantParam := map[string]any{
		"name":        "variant",
		"in":          "query",
		"description": "Report composition variant name. Empty or unknown falls back to the base composition.",
		"schema":      map[string]any{"type": "string"},
	}
	return map[string]any{
		"get": map[string]any{
			"operationId": "runReport",
			"summary":     "Run report",
			"tags":        []string{"report"},
			"parameters":  []any{nameParam, limitParam, pageParam, compositionParam, variantParam},
			"responses":   mergeResponses(map[string]any{"200": okEnvelope}, errors),
		},
	}
}

func responseWithSchema(description, ref string) map[string]any {
	return map[string]any{
		"description": description,
		"content": map[string]any{
			"application/json": map[string]any{"schema": map[string]any{"$ref": ref}},
		},
	}
}

func mergeResponses(base map[string]any, extras map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extras))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extras {
		out[k] = v
	}
	return out
}

func titleAPIName(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func entityOpenAPISchema(e *metadata.Entity) map[string]any {
	props := map[string]any{
		"id":            map[string]any{"type": "string", "format": "uuid", "readOnly": true},
		"deletion_mark": map[string]any{"type": "boolean", "readOnly": true},
		"_version":      map[string]any{"type": "integer", "readOnly": true},
	}
	if e.Kind == metadata.KindDocument {
		props["posted"] = map[string]any{"type": "boolean", "readOnly": true}
		props["__action"] = map[string]any{"type": "string", "enum": []string{"post", "post_and_close"}}
	}
	for _, f := range e.Fields {
		props[f.Name] = fieldOpenAPISchema(f)
	}
	if e.Hierarchical {
		props["parent_id"] = map[string]any{"type": "string", "format": "uuid", "nullable": true}
		props["is_folder"] = map[string]any{"type": "boolean"}
	}
	if len(e.TableParts) > 0 {
		tpProps := map[string]any{}
		for _, tp := range e.TableParts {
			rowProps := map[string]any{}
			for _, f := range tp.Fields {
				rowProps[f.Name] = fieldOpenAPISchema(f)
			}
			tpProps[tp.Name] = map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "object", "properties": rowProps, "additionalProperties": false},
			}
		}
		props["__tableparts"] = map[string]any{"type": "object", "properties": tpProps, "additionalProperties": false}
	}
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

func fieldOpenAPISchema(f metadata.Field) map[string]any {
	if f.RefEntity != "" || metadata.IsReference(f.Type) {
		return map[string]any{"type": "string", "format": "uuid"}
	}
	if f.EnumName != "" || metadata.IsEnum(f.Type) {
		return map[string]any{"type": "string"}
	}
	switch f.Type {
	case metadata.FieldTypeDate:
		return map[string]any{"type": "string", "format": "date-time"}
	case metadata.FieldTypeNumber:
		return map[string]any{"type": "number"}
	case metadata.FieldTypeBool:
		return map[string]any{"type": "boolean"}
	case metadata.FieldTypeImage:
		return map[string]any{"type": "string", "format": "uuid"}
	default:
		return map[string]any{"type": "string"}
	}
}

func entitySchemaName(e *metadata.Entity) string {
	return string(e.Kind) + "_" + e.Name
}

func reportOpenAPISchema(rep *reportpkg.Report) map[string]any {
	props := map[string]any{}
	for _, p := range rep.Params {
		props[p.Name] = reportParamOpenAPISchema(p)
	}
	return map[string]any{"type": "object", "properties": props}
}

func reportParamOpenAPISchema(p reportpkg.Param) map[string]any {
	switch strings.ToLower(p.Type) {
	case "date":
		return map[string]any{"type": "string", "format": "date"}
	case "datetime":
		return map[string]any{
			"type": "string",
			"description": "Local date and time in the server's local time zone, without a time zone suffix: " +
				"YYYY-MM-DDTHH:MM[:SS] (for example, 2026-09-28T12:30 or 2026-09-28T12:30:41). " +
				"A date alone, YYYY-MM-DD (for example, 2026-09-28), is also accepted and interpreted as midnight.",
			"example": "2026-09-28T12:30:41",
		}
	case "number":
		return map[string]any{"type": "number"}
	case "bool", "boolean":
		return map[string]any{"type": "boolean"}
	case "select":
		return map[string]any{"type": "string", "enum": p.Options}
	default:
		if strings.HasPrefix(strings.ToLower(p.Type), "reference:") {
			return map[string]any{"type": "string", "format": "uuid"}
		}
		return map[string]any{"type": "string"}
	}
}

func reportSchemaName(rep *reportpkg.Report) string {
	return "report_" + rep.Name
}
