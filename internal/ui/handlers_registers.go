package ui

// HTTP-обработчики регистров (накопления/сведений) и констант.
// Выделено из handlers.go (план 55, этап 1) — перенос as-is.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/exchange"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/richtext"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/shopspring/decimal"
)

var (
	errInfoRegDeleteNotFound     = errors.New("information register row not found")
	errInfoRegDeletePolicyDenied = errors.New("information register delete policy denied")
)

func (s *Server) registerMovements(w http.ResponseWriter, r *http.Request) {
	if data, ok := s.registerMovementsData(w, r); ok {
		s.render(w, r, "page-register-movements", data)
	}
}

// registerMovementsData is the shared HTML/XLSX read boundary.
func (s *Server) registerMovementsData(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	name := capitalize(chi.URLParam(r, "name"))
	reg := s.reg.GetRegister(name)
	if reg == nil {
		http.Error(w, "unknown register: "+name, 404)
		return nil, false
	}
	if !s.requirePerm(w, r, "register", reg.Name, "read") {
		return nil, false
	}
	decisions := s.registerFieldDecisions(r.Context(), reg)
	if protectedRegisterFilterRequested(r, reg, decisions) {
		s.renderForbidden(w, r)
		return nil, false
	}
	filterFields := unprotectedRegisterDimensions(decisions, reg.Dimensions)
	showPeriodFilter := !registerFieldProtected(decisions, "period")
	flt := parseRegFilter(r, filterFields, showPeriodFilter)
	var ok bool
	flt, ok = s.applyRegRowFilter(w, r, "register", reg.Name, "read", storage.RegisterPredicateEntity(reg), flt)
	if !ok {
		return nil, false
	}
	rows, err := s.store.GetMovements(r.Context(), name, reg, flt)
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	// Маска полей — ДО разрешения ссылок в представления: иначе защищённое
	// значение уже превратилось бы в человекочитаемую подпись (#859).
	s.maskRegisterRecords(r.Context(), reg, rows)
	s.resolveRegisterRows(r.Context(), rows, reg)
	filterValues := filterFormValues(r, filterFields)
	columns := registerMovementColumnsFor(decisions)
	return map[string]any{
		"ExcelURL":          registerExcelURL(r, "/ui/register/"+strings.ToLower(reg.Name)+"/excel"),
		"Register":          reg,
		"Rows":              rows,
		"CanViewBalances":   !registerBalancesProtected(decisions, reg),
		"VisibleDimensions": visibleRegisterFields(decisions, reg.Dimensions),
		"VisibleResources":  visibleRegisterFields(decisions, reg.Resources),
		"VisibleAttributes": visibleRegisterFields(decisions, reg.Attributes),
		"ShowMovementKind":  columns.ShowKind,
		"ShowRecorder":      columns.ShowRecorder,
		"FilterFields":      filterFields,
		"ShowPeriodFilter":  showPeriodFilter,
		"Filter":            filterValues,
		"RefOpts":           s.loadRefOpts(r.Context(), filterFields, filterValues),
		"HasFilters":        !flt.IsEmpty(),
	}, true
}

func (s *Server) registerBalances(w http.ResponseWriter, r *http.Request) {
	if data, ok := s.registerBalancesData(w, r); ok {
		s.render(w, r, "page-register-balances", data)
	}
}

// registerBalancesData is the shared HTML/XLSX read boundary.
func (s *Server) registerBalancesData(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	name := capitalize(chi.URLParam(r, "name"))
	reg := s.reg.GetRegister(name)
	if reg == nil {
		http.Error(w, "unknown register: "+name, 404)
		return nil, false
	}
	if !s.requirePerm(w, r, "register", reg.Name, "read") {
		return nil, false
	}
	decisions := s.registerFieldDecisions(r.Context(), reg)
	// Balances GROUP BY every dimension and use movement kind as the resource
	// sign. Masking the output cannot hide either protected input.
	if registerBalancesProtected(decisions, reg) {
		s.renderForbidden(w, r)
		return nil, false
	}
	if protectedRegisterFilterRequested(r, reg, decisions) {
		s.renderForbidden(w, r)
		return nil, false
	}
	filterFields := unprotectedRegisterDimensions(decisions, reg.Dimensions)
	showPeriodFilter := !registerFieldProtected(decisions, "period")
	// Остатки: только «на дату» (to) + измерения; from игнорируется в storage.
	flt := parseRegFilter(r, filterFields, showPeriodFilter)
	var ok bool
	flt, ok = s.applyRegRowFilter(w, r, "register", reg.Name, "read", storage.RegisterPredicateEntity(reg), flt)
	if !ok {
		return nil, false
	}
	rows, err := s.store.GetBalances(r.Context(), name, reg, flt)
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	s.maskRegisterRecords(r.Context(), reg, rows)
	s.resolveRegisterRows(r.Context(), rows, reg)
	filterValues := filterFormValues(r, filterFields)
	return map[string]any{
		"ExcelURL":          registerExcelURL(r, "/ui/register/"+strings.ToLower(reg.Name)+"/balances/excel"),
		"Register":          reg,
		"Rows":              rows,
		"VisibleDimensions": visibleRegisterFields(decisions, reg.Dimensions),
		"VisibleResources":  visibleRegisterFields(decisions, reg.Resources),
		"FilterFields":      filterFields,
		"ShowPeriodFilter":  showPeriodFilter,
		"Filter":            filterValues,
		"RefOpts":           s.loadRefOpts(r.Context(), filterFields, filterValues),
		"HasFilters":        !flt.IsEmpty(),
	}, true
}

type documentMovementRead struct {
	Rows    map[string][]map[string]any
	Columns map[string]registerMovementColumns
}

// loadDocumentMovementsForRead is the document-form read boundary for
// accumulation registers. A posted document may have movements in registers
// the viewer cannot read, and each readable register can have its own RLS and
// field policy. Apply every gate before resolving references or rendering.
func (s *Server) loadDocumentMovementsForRead(ctx context.Context, recorderType string, recorderID uuid.UUID) documentMovementRead {
	defer serverTimingSpan(ctx, "movements")()
	result := documentMovementRead{
		Rows:    make(map[string][]map[string]any),
		Columns: make(map[string]registerMovementColumns),
	}
	for _, reg := range s.reg.Registers() {
		decision, err := s.rowDecisionFor(ctx, "register", reg.Name, "read", storage.RegisterPredicateEntity(reg))
		if err != nil || !decision.Allowed {
			continue
		}
		fieldDecisions := s.registerFieldDecisions(ctx, reg)
		// The document card is itself a selection by registrar. If either
		// registrar component is protected, even the existence/count of the
		// matching movement set would be a guessing oracle.
		if registerFieldProtected(fieldDecisions, "recorder") || registerFieldProtected(fieldDecisions, "recorder_type") {
			continue
		}

		filter := storage.RegFilter{}
		if !decision.Unrestricted {
			filter.RowFilter = decision.Predicate
		}
		filter = registerRecorderFilter(filter, recorderID, recorderType)
		rows, err := s.store.GetMovements(ctx, reg.Name, reg, filter)
		if err != nil {
			continue
		}
		for _, row := range rows {
			// GetDocumentMovements historically omitted these columns. Preserve
			// that form payload and avoid redundant registrar disclosure.
			delete(row, "recorder")
			delete(row, "recorder_type")
		}
		s.maskRegisterRecords(ctx, reg, rows)
		s.resolveRegisterRows(ctx, rows, reg)
		if len(rows) > 0 {
			result.Rows[reg.Name] = rows
			result.Columns[reg.Name] = registerMovementColumnsFor(fieldDecisions)
		}
	}
	return result
}

func registerRecorderFilter(filter storage.RegFilter, recorderID uuid.UUID, recorderType string) storage.RegFilter {
	predicates := []storage.Predicate{{Field: "recorder", Op: "eq", Value: recorderID}}
	recorderType = strings.TrimSpace(recorderType)
	if recorderType != "" {
		predicates = append(predicates, storage.Predicate{Field: "recorder_type", Op: "eq", Value: recorderType})
	}
	if filter.RowFilter == nil {
		if len(predicates) == 1 {
			filter.RowFilter = &predicates[0]
		} else {
			combined := storage.Predicate{All: predicates}
			filter.RowFilter = &combined
		}
		return filter
	}
	combined := storage.Predicate{All: append([]storage.Predicate{*filter.RowFilter}, predicates...)}
	filter.RowFilter = &combined
	return filter
}

// parseRegFilter собирает storage.RegFilter из query-параметров формы отбора:
// flt_<ИмяИзмерения> для измерений (для ссылочных — UUID из select), from/to —
// границы периода (формат 2006-01-02 из <input type="date">). Период читается
// только если periodic. Имена измерений берутся из fields — это же страхует
// storage от инъекции (там имена ещё раз сверяются с метаданными). #45.
func parseRegFilter(r *http.Request, fields []metadata.Field, periodic bool) storage.RegFilter {
	q := r.URL.Query()
	f := storage.RegFilter{Dims: map[string]string{}}
	for _, fld := range fields {
		v := strings.TrimSpace(q.Get("flt_" + fld.Name))
		if v != "" {
			f.Dims[fld.Name] = v
		}
	}
	if periodic {
		if t := parseFilterDate(q.Get("from")); t != nil {
			f.From = t
		}
		if t := parseFilterDate(q.Get("to")); t != nil {
			// Конец выбранного дня (последняя наносекунда), чтобы отбор «по дату»
			// включал весь день: period <= to сравнивается с TIMESTAMP (#45).
			// Считаем как полночь следующего календарного дня минус наносекунду —
			// в зонах с переходом часов (DST) это корректнее, чем Add(24h).
			y, mo, da := t.Date()
			endOfDay := time.Date(y, mo, da+1, 0, 0, 0, 0, t.Location()).Add(-time.Nanosecond)
			f.To = &endOfDay
		}
	}
	return f
}

func parseFilterDate(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return &t
	}
	return nil
}

// filterFormValues возвращает текущие значения формы отбора (для сохранения
// выбора): flt_<Имя> по измерениям + from/to.
func filterFormValues(r *http.Request, fields []metadata.Field) map[string]string {
	q := r.URL.Query()
	vals := map[string]string{
		"from": strings.TrimSpace(q.Get("from")),
		"to":   strings.TrimSpace(q.Get("to")),
	}
	for _, fld := range fields {
		vals[fld.Name] = strings.TrimSpace(q.Get("flt_" + fld.Name))
	}
	return vals
}

// loadRefOpts загружает опции [{id,_label}] для ссылочных измерений (обобщение
// loadInfoRegRefOpts на произвольный набор полей; используется и для регистров
// накопления, и для регистров сведений). #45.
func (s *Server) loadRefOpts(ctx context.Context, fields []metadata.Field, values map[string]string) map[string][]map[string]any {
	opts := make(map[string][]map[string]any)
	for _, f := range fields {
		if f.RefEntity == "" {
			continue
		}
		opts[f.Name] = []map[string]any{}
		refEntity := s.reg.GetEntity(f.RefEntity)
		if refEntity == nil {
			continue
		}
		rows, err := s.initialReferenceOptions(ctx, refEntity, refOptionsFilter, []string{values[f.Name]})
		if err != nil {
			continue
		}
		opts[f.Name] = rows
	}
	return opts
}

func (s *Server) resolveRegisterRows(ctx context.Context, rows []map[string]any, reg *metadata.Register) {
	// Резолвим UUID и в измерениях, и в атрибутах: reference-атрибут
	// (например Организация) тоже хранит UUID и должен показываться именем.
	refFields := append(append([]metadata.Field{}, reg.Dimensions...), reg.Attributes...)
	cols := make([]refCol, len(refFields))
	for i, f := range refFields {
		cols[i] = refCol{Key: f.Name, RefEntity: f.RefEntity}
	}
	s.resolveRefColumns(ctx, rows, cols, "")

	// recorder label
	for _, row := range rows {
		recType, _ := row["recorder_type"].(string)
		recIDStr := asString(row["recorder"])
		if recType != "" && recIDStr != "" {
			if recID, err := uuid.Parse(recIDStr); err == nil {
				if entity := s.reg.GetEntityBySlug(recType); entity != nil {
					fields := make([]metadata.Field, 0, 2)
					for _, name := range []string{"Номер", "Дата"} {
						if field, ok := entityFieldByName(entity, name); ok {
							fields = append(fields, field)
						}
					}
					readable, err2 := s.readableFieldsByIDs(ctx, entity, []uuid.UUID{recID}, fields)
					if docRow := readable[recID.String()]; err2 == nil && docRow != nil {
						// Представление регистратора едет в список движений, то
						// есть номер и дата документа обязаны подчиняться той же
						// объектной, строковой и полевой политике, что и список
						// самого документа.
						s.maskRecord(ctx, entity, docRow)
						num := fmt.Sprintf("%v", docRow["Номер"])
						date := regFmtDate(docRow["Дата"])
						row["recorder_label"] = fmt.Sprintf("%s №%s от %s", entity.Name, num, date)
					}
				}
			}
		}
	}
}

// Metadata identifiers cannot contain NUL. Labels remain separate from raw
// primary keys and user fields such as Product_label.
const infoRegLabelSuffix = "\x00label"

func infoRegDisplayValue(field metadata.Field, row map[string]any) any {
	value := row[field.Name]
	if field.RefEntity != "" {
		if _, _, ok := uuidFromValue(value); ok {
			if label, ok := row[field.Name+infoRegLabelSuffix].(string); ok && label != "" {
				return label
			}
		}
	}
	return value
}

// resolveInfoRegRows подменяет UUID ссылочных измерений и ресурсов регистра
// сведений на наименования (issue #44 — в списке регистра сведений показывались
// id вместо представлений). Зеркало resolveRegisterRows.
func (s *Server) resolveInfoRegRows(ctx context.Context, rows []map[string]any, ir *metadata.InfoRegister) {
	refFields := append(append([]metadata.Field{}, ir.Dimensions...), ir.Resources...)
	var cols []refCol
	for _, f := range refFields {
		if f.RefEntity == "" {
			continue
		}
		cols = append(cols, refCol{Key: f.Name, RefEntity: f.RefEntity})
	}
	if len(cols) == 0 {
		return
	}
	s.resolveRefColumns(ctx, rows, cols, infoRegLabelSuffix)
}

// resolveAccountRows резолвит reference-субконто (хранятся под ключами субконто<N>)
// в наименования. String/enum-субконто оставляет как есть.
func (s *Server) resolveAccountRows(ctx context.Context, rows []map[string]any, ar *metadata.AccountRegister) {
	var cols []refCol
	for i, f := range ar.Subconto {
		if f.RefEntity == "" {
			continue
		}
		cols = append(cols, refCol{Key: metadata.SubcontoColumn(i + 1), RefEntity: f.RefEntity})
	}
	if len(cols) == 0 {
		return
	}
	s.resolveRefColumns(ctx, rows, cols, "")
}

func (s *Server) getInfoReg(w http.ResponseWriter, r *http.Request) *metadata.InfoRegister {
	name := capitalize(chi.URLParam(r, "name"))
	ir := s.reg.GetInfoRegister(name)
	if ir == nil {
		http.Error(w, "unknown info register: "+name, 404)
	}
	return ir
}

func (s *Server) infoRegList(w http.ResponseWriter, r *http.Request) {
	if data, ok := s.infoRegListData(w, r); ok {
		s.render(w, r, "page-inforeg-list", data)
	}
}

// infoRegListData is the shared HTML/XLSX read boundary.
func (s *Server) infoRegListData(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	ir := s.getInfoReg(w, r)
	if ir == nil {
		return nil, false
	}
	if !s.requirePerm(w, r, "inforeg", ir.Name, "read") {
		return nil, false
	}
	decisions := s.fieldDecisionsFor(r.Context(), "inforeg", ir.Name, storage.InfoRegisterPredicateEntity(ir))
	// Reject probes before storage: masking rows cannot hide whether a protected
	// dimension matched. Inspect every value, including repeated parameters.
	rawQuery := r.URL.Query()
	for _, field := range ir.Dimensions {
		if !registerFieldProtected(decisions, field.Name) {
			continue
		}
		for _, value := range rawQuery["flt_"+field.Name] {
			if strings.TrimSpace(value) != "" {
				s.renderForbidden(w, r)
				return nil, false
			}
		}
	}
	filterFields := unprotectedRegisterDimensions(decisions, ir.Dimensions)
	flt := parseRegFilter(r, filterFields, ir.Periodic)
	var ok bool
	flt, ok = s.applyRegRowFilter(w, r, "inforeg", ir.Name, "read", storage.InfoRegisterPredicateEntity(ir), flt)
	if !ok {
		return nil, false
	}
	total, err := s.store.InfoRegCount(r.Context(), ir, flt)
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	limit := s.store.GetListPageSize(r.Context())
	query := cloneQuery(r.URL.Query())
	// Register filters use flt_* and from/to, unlike the f.* entity filters.
	// Copy only declared controls; arbitrary names can shadow form methods.
	for _, dim := range filterFields {
		key := "flt_" + dim.Name
		if values, exists := r.URL.Query()[key]; exists {
			query[key] = append([]string(nil), values...)
		}
	}
	if ir.Periodic {
		for _, key := range []string{"from", "to"} {
			if values, exists := r.URL.Query()[key]; exists {
				query[key] = append([]string(nil), values...)
			}
		}
	}
	if l, err := strconv.Atoi(query.Get("limit")); err == nil && l > 0 && l <= storage.MaxListPageSize {
		limit = l
	}
	totalPages := 1
	if total > 0 {
		totalPages = 1 + (total-1)/limit
	}
	page := 1
	if p, err := strconv.Atoi(query.Get("page")); err == nil && p > 1 {
		page = min(p, totalPages)
	}
	// Clamp before multiplying: offset is bounded by total, even for a request
	// with page=MaxInt or after deletion of the last row on the last page.
	rows, err := s.store.InfoRegPageWithKeyValues(r.Context(), ir, flt, limit, (page-1)*limit)
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	maskedKey := len(s.maskedInfoRegKeyFields(r.Context(), ir)) != 0
	// Mask before resolving references: a protected UUID must not turn into a
	// readable label, and the detail-panel payload must receive only gated rows.
	s.maskInfoRegRecords(r.Context(), ir, rows)
	if maskedKey {
		// The lossless machine key is intentionally stronger than the display
		// value. Never leave it in the template data when any part of the primary
		// key is protected; this also removes period_key for periodic registers.
		for _, row := range rows {
			delete(row, storage.InfoRegKeyValuesField)
			delete(row, "period_key")
		}
	}
	s.resolveInfoRegRows(r.Context(), rows, ir)
	filterContext := cloneQuery(query)
	filterContext.Del("page")
	filterContext.Del("from")
	filterContext.Del("to")
	for _, dim := range ir.Dimensions {
		filterContext.Del("flt_" + dim.Name)
	}
	resetURL := "/ui/inforeg/" + strings.ToLower(ir.Name)
	if encoded := filterContext.Encode(); encoded != "" {
		resetURL += "?" + encoded
	}
	deleteURL := "/ui/inforeg/" + strings.ToLower(ir.Name) + "/delete"
	if len(query) > 0 {
		query.Set("page", strconv.Itoa(page))
		deleteURL += "?" + query.Encode()
	}
	query.Set("page", strconv.Itoa(page-1))
	prevURL := "?" + query.Encode()
	query.Set("page", strconv.Itoa(page+1))
	nextURL := "?" + query.Encode()
	return map[string]any{
		"ExcelURL":      registerExcelURL(r, "/ui/inforeg/"+strings.ToLower(ir.Name)+"/excel"),
		"InfoReg":       ir,
		"Rows":          rows,
		"FilterFields":  filterFields,
		"Filter":        filterFormValues(r, filterFields),
		"RefOpts":       s.loadRefOpts(r.Context(), filterFields, filterFormValues(r, filterFields)),
		"HasFilters":    !flt.IsEmpty(),
		"RequestURI":    r.URL.RequestURI(),
		"DeleteURL":     deleteURL,
		"PrevURL":       prevURL,
		"NextURL":       nextURL,
		"FilterContext": filterContext,
		"ResetURL":      resetURL,
		"Total":         total,
		"Page":          page,
		"TotalPages":    totalPages,
		"HasPrev":       page > 1,
		"HasNext":       page < totalPages,
	}, true
}

func (s *Server) loadInfoRegRefOpts(ctx context.Context, ir *metadata.InfoRegister, values map[string]string) map[string][]map[string]any {
	return s.loadRefOpts(ctx, ir.Dimensions, values)
}

func (s *Server) infoRegForm(w http.ResponseWriter, r *http.Request) {
	ir := s.getInfoReg(w, r)
	if ir == nil {
		return
	}
	if !s.requirePerm(w, r, "inforeg", ir.Name, "write") {
		return
	}
	now := time.Now().Format(dateInputLayout)
	s.render(w, r, "page-inforeg-form", map[string]any{
		"InfoReg": ir,
		"Values":  map[string]string{"period": now},
		"Error":   "",
		"RefOpts": s.loadInfoRegRefOpts(r.Context(), ir, map[string]string{}),
	})
}

func (s *Server) infoRegSubmit(w http.ResponseWriter, r *http.Request) {
	ir := s.getInfoReg(w, r)
	if ir == nil {
		return
	}
	formLimit := infoRegFormBodyLimit(ir)
	r.Body = http.MaxBytesReader(w, r.Body, formLimit)
	if !s.requirePerm(w, r, "inforeg", ir.Name, "write") {
		return
	}
	if err := parseBoundedForm(r, formLimit); err != nil {
		http.Error(w, s.errText(r, infoRegFormBodyError(err, ir)), uploadErrorStatus(err))
		return
	}
	if err := checkInfoRegRichTextLimits(r, ir); err != nil {
		http.Error(w, s.errText(r, err), http.StatusBadRequest)
		return
	}

	var periodPtr *time.Time
	if ir.Periodic {
		pStr := r.FormValue("period")
		if pStr == "" {
			s.render(w, r, "page-inforeg-form", map[string]any{
				"InfoReg": ir,
				"Values":  formValuesFromRequest(r, ir),
				"Error":   "Период обязателен для периодического регистра",
				"RefOpts": s.loadInfoRegRefOpts(r.Context(), ir, formValuesFromRequest(r, ir)),
			})
			return
		}
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, pStr, time.Local); err == nil {
				periodPtr = &t
				break
			}
		}
		if periodPtr == nil {
			s.render(w, r, "page-inforeg-form", map[string]any{
				"InfoReg": ir,
				"Values":  formValuesFromRequest(r, ir),
				"Error":   "Неверный формат даты периода",
				"RefOpts": s.loadInfoRegRefOpts(r.Context(), ir, formValuesFromRequest(r, ir)),
			})
			return
		}
	}

	dims := parseInfoRegFields(r, ir.Dimensions)
	resources := parseInfoRegFields(r, ir.Resources)

	// Общая точка записи (см. inforeg_write.go): строковая политика по
	// существующей и по новой записи, upsert и регистрация в планах обмена в
	// одной транзакции. DSL идёт туда же — копия разошлась бы именно в
	// проверке, которую легче всего забыть.
	denied := false
	allow := func(ctx context.Context, row map[string]any) error {
		if !s.rowAllowedFor(w, r, "inforeg", ir.Name, "write", storage.InfoRegisterPredicateEntity(ir), row) {
			denied = true
			return errRowPolicyDenied
		}
		return nil
	}
	if err := s.infoRegWrite(r.Context(), ir, dims, resources, periodPtr, allow); err != nil {
		if denied {
			return // rowAllowedFor уже отправил ответ
		}
		s.render(w, r, "page-inforeg-form", map[string]any{
			"InfoReg": ir,
			"Values":  formValuesFromRequest(r, ir),
			"Error":   err.Error(),
			"RefOpts": s.loadInfoRegRefOpts(r.Context(), ir, formValuesFromRequest(r, ir)),
		})
		return
	}
	http.Redirect(w, r, "/ui/inforeg/"+strings.ToLower(ir.Name), http.StatusFound)
}

func (s *Server) infoRegDelete(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, defaultFormMemoryBytes)
	ir := s.getInfoReg(w, r)
	if ir == nil {
		return
	}
	if !s.requirePerm(w, r, "inforeg", ir.Name, "delete") {
		return
	}
	s.limitMultipartRequest(w, r)
	if err := parseBoundedForm(r, defaultFormMemoryBytes); err != nil {
		http.Error(w, s.errText(r, err), uploadErrorStatus(err))
		return
	}

	// Ключ удаления не должен строиться из ОТОБРАЖАЕМЫХ значений: форма списка
	// кладёт в hidden-поля то, что видит пользователь, а под маской это «••••••».
	// Измерения и period периодического регистра вместе образуют первичный ключ.
	// Пока хотя бы одно из них замаскировано, роль физически не может назвать
	// удаляемую строку, поэтому не принимаем и угаданный ключ из forged POST.
	if masked := s.maskedInfoRegKeyFields(r.Context(), ir); len(masked) > 0 {
		http.Error(w, s.tr(s.resolveLang(r),
			"Удаление невозможно: у вашей роли закрыт доступ к полю ключа")+" ("+strings.Join(masked, ", ")+")",
			http.StatusForbidden)
		return
	}

	var periodPtr *time.Time
	if ir.Periodic {
		raw, err := requiredSinglePostFormValue(r, "period")
		if err != nil {
			http.Error(w, s.tr(s.resolveLang(r), "Некорректный ключ записи")+": "+err.Error(), http.StatusBadRequest)
			return
		}
		period, ok := storage.ParseRegPeriod(raw)
		if !ok {
			http.Error(w, s.tr(s.resolveLang(r), "Не удалось определить период записи для удаления"), http.StatusBadRequest)
			return
		}
		periodPtr = &period
	}
	dims, err := parseInfoRegDeleteKey(r, ir.Dimensions, s.store.IsPostgres())
	if err != nil {
		http.Error(w, s.tr(s.resolveLang(r), "Некорректный ключ записи")+": "+err.Error(), http.StatusBadRequest)
		return
	}

	decision, err := s.rowDecisionFor(r.Context(), "inforeg", ir.Name, "delete", storage.InfoRegisterPredicateEntity(ir))
	if err != nil || !decision.Allowed || (!decision.Unrestricted && decision.Predicate == nil) {
		s.renderForbidden(w, r)
		return
	}
	var rowFilter *storage.Predicate
	if !decision.Unrestricted {
		rowFilter = decision.Predicate
	}

	plans := s.reg.ExchangePlans()
	err = s.store.WithTxScope(r.Context(), func(ctx context.Context) error {
		deleted, err := s.store.InfoRegDeleteExactReturning(ctx, ir, dims, periodPtr, rowFilter)
		if err != nil {
			return err
		}
		if len(deleted) == 0 {
			return errInfoRegDeleteNotFound
		}
		if len(deleted) != 1 {
			return fmt.Errorf("delete information register %s: expected one row, deleted %d", ir.Name, len(deleted))
		}
		row := deleted[0]
		// SQL-предикат — основная защита. Повторная типизированная проверка
		// возвращённой строки страхует от расхождения SQL и in-memory семантики;
		// ошибка откатывает provisional DELETE вместе с tombstone.
		if !decision.Unrestricted && !s.matchRowPredicate(ctx, row, decision.Predicate) {
			return errInfoRegDeletePolicyDenied
		}
		actualDims, err := infoRegReturnedKeyDimensions(s.store, ir, row)
		if err != nil {
			return err
		}
		return exchange.RegisterInfoRegOnSave(ctx, s.store, plans, ir, actualDims, true)
	})
	if err != nil {
		switch {
		case errors.Is(err, errInfoRegDeletePolicyDenied):
			s.renderForbidden(w, r)
		case errors.Is(err, errInfoRegDeleteNotFound) && !decision.Unrestricted:
			// A restricted DELETE returning zero rows deliberately does not reveal
			// whether the key is absent or currently hidden by its row predicate.
			s.renderForbidden(w, r)
		case errors.Is(err, errInfoRegDeleteNotFound):
			http.Error(w, s.tr(s.resolveLang(r), "Запись не найдена: возможно, она уже удалена"), http.StatusNotFound)
		default:
			s.serverError(w, r, err)
		}
		return
	}
	redirectURL := "/ui/inforeg/" + strings.ToLower(ir.Name)
	if encoded := r.URL.Query().Encode(); encoded != "" {
		redirectURL += "?" + encoded
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func requiredSinglePostFormValue(r *http.Request, name string) (string, error) {
	values, ok := r.PostForm[name]
	if !ok || len(values) != 1 {
		return "", fmt.Errorf("поле %q должно быть задано ровно один раз", name)
	}
	return values[0], nil
}

func infoRegReturnedKeyDimensions(store *storage.DB, ir *metadata.InfoRegister, row map[string]any) (map[string]any, error) {
	dims := make(map[string]any, len(ir.Dimensions))
	keyValues, _ := row[storage.InfoRegKeyValuesField].(map[string]string)
	for _, field := range ir.Dimensions {
		if store.IsSQLite() && (field.Type == metadata.FieldTypeNumber || field.Type == metadata.FieldTypeDate) {
			value, ok := keyValues[field.Name]
			if !ok {
				return nil, fmt.Errorf("delete information register %s: missing returned key %q", ir.Name, field.Name)
			}
			dims[field.Name] = value
			continue
		}
		dims[field.Name] = rowValueFold(row, field.Name)
	}
	return dims, nil
}

func parseInfoRegDeleteKey(r *http.Request, fields []metadata.Field, postgres bool) (map[string]any, error) {
	result := make(map[string]any, len(fields))
	for _, field := range fields {
		raw, err := requiredSinglePostFormValue(r, field.Name)
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(raw)
		switch {
		case field.RefEntity != "":
			id, err := uuid.Parse(trimmed)
			if err != nil {
				return nil, fmt.Errorf("поле %q: некорректная ссылка", field.Name)
			}
			result[field.Name] = id
		case field.Type == metadata.FieldTypeDate:
			_, ok := storage.ParseRegPeriod(trimmed)
			if !ok {
				return nil, fmt.Errorf("поле %q: некорректная дата", field.Name)
			}
			// Validation is typed, but the exact predicate must retain the
			// SQLite TEXT spelling used by exchange/direct register writes.
			result[field.Name] = raw
		case field.Type == metadata.FieldTypeNumber:
			// Machine keys may legitimately contain exponent notation even though
			// ordinary human-entered number fields deliberately reject it. They may
			// also retain the comma form accepted by the write UI on SQLite.
			formNumber, formErr := parseFormNumber(trimmed)
			_, decimalErr := decimal.NewFromString(trimmed)
			if formErr != nil && decimalErr != nil {
				return nil, fmt.Errorf("поле %q: некорректное число", field.Name)
			}
			if postgres {
				if formErr == nil {
					result[field.Name] = formNumber
				} else {
					// Keep exponent notation as bounded request text. Converting a
					// maximal int32 exponent to decimal.Decimal and then letting pgx
					// call Value/String can expand billions of zeroes in-process.
					// PostgreSQL accepts text parameters and enforces its own numeric
					// range without that Go-side expansion.
					result[field.Name] = trimmed
				}
				continue
			}
			result[field.Name] = raw
		case field.Type == metadata.FieldTypeBool:
			switch strings.ToLower(trimmed) {
			case "true", "1":
				result[field.Name] = true
			case "false", "0":
				result[field.Name] = false
			default:
				return nil, fmt.Errorf("поле %q: некорректное логическое значение", field.Name)
			}
		default:
			// String keys are not presentation values: preserve their bytes,
			// including an empty or whitespace-only (but present) dimension.
			result[field.Name] = raw
		}
	}
	return result, nil
}

func parseInfoRegFields(r *http.Request, fields []metadata.Field) map[string]any {
	result := make(map[string]any, len(fields))
	for _, f := range fields {
		val := r.FormValue(f.Name)
		if val == "" {
			result[f.Name] = nil
			continue
		}
		if metadata.IsRichText(f.Type) {
			result[f.Name] = richtext.Sanitize(val)
			continue
		}
		result[f.Name] = parseInfoRegFieldValue(f, val)
	}
	return result
}

func checkInfoRegRichTextLimits(r *http.Request, infoReg *metadata.InfoRegister) error {
	for _, fields := range [][]metadata.Field{infoReg.Dimensions, infoReg.Resources} {
		for _, f := range fields {
			if metadata.IsRichText(f.Type) && len(r.FormValue(f.Name)) > richtext.MaxBytes {
				return i18nerr.Errorf("поле %s: превышен размер richtext (%d МБ)", f.Name, richtext.MaxBytes>>20)
			}
		}
	}
	return nil
}

func infoRegPolicyRow(ir *metadata.InfoRegister, dims, resources map[string]any, period *time.Time) map[string]any {
	row := make(map[string]any, len(dims)+len(resources)+1)
	if period != nil {
		row["period"] = *period
	}
	for k, v := range dims {
		row[k] = v
	}
	for k, v := range resources {
		row[k] = v
	}
	return row
}

func (s *Server) infoRegExistingPolicyRow(ctx context.Context, ir *metadata.InfoRegister, dims map[string]any, period *time.Time) (map[string]any, bool) {
	flt := storage.RegFilter{DimValues: map[string]any{}}
	for k, v := range dims {
		if v != nil {
			flt.DimValues[k] = v
		}
	}
	if period != nil {
		flt.From = period
		flt.To = period
	}
	rows, err := s.store.InfoRegList(ctx, ir, flt)
	if err == nil && len(rows) > 0 {
		if period != nil {
			rows[0]["period"] = *period
		}
		return rows[0], true
	}
	return infoRegPolicyRow(ir, dims, nil, period), false
}

func parseInfoRegFieldValue(f metadata.Field, val string) any {
	switch f.Type {
	case metadata.FieldTypeDate:
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
			if t, err := time.ParseInLocation(layout, val, time.Local); err == nil {
				return t
			}
		}
		return val
	case metadata.FieldTypeBool:
		return val == "true" || val == "on"
	default:
		return val
	}
}

// constantsList и constantsSave — только администратору. Прав на константы в
// ролях нет, а константа — типовое место для ключей внешних сервисов и
// адресов интеграций: без проверки любой вошедший читал их значения и мог
// переписать (адрес отправки, токен) из браузера.
func (s *Server) constantsList(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		s.renderForbidden(w, r)
		return
	}
	values, _ := s.store.ListConstants(r.Context())
	valStrs := make(map[string]string, len(values))
	for k, v := range values {
		valStrs[k] = fmt.Sprintf("%v", v)
	}
	s.renderConstantsPage(w, r, valStrs, r.URL.Query().Get("saved") == "1", "")
}

// renderConstantsPage рендерит форму «Константы» с заданными значениями. Общий
// путь для GET (сохранённые значения) и для ошибки валидации при POST (введённые
// значения + сообщение errMsg), чтобы оператор не терял ввод.
func (s *Server) renderConstantsPage(w http.ResponseWriter, r *http.Request, valStrs map[string]string, saved bool, errMsg string) {
	consts := s.reg.Constants()
	sort.Slice(consts, func(i, j int) bool { return consts[i].Name < consts[j].Name })

	lang := s.resolveLang(r)
	// Опции выбора для ссылочных и enum-констант.
	refOpts := make(map[string][]map[string]any)
	enumOpts := make(map[string][]EnumOption)
	for _, c := range consts {
		switch {
		case c.RefEntity != "":
			refEntity := s.reg.GetEntity(c.RefEntity)
			if refEntity == nil {
				continue
			}
			rows, err := s.initialReferenceOptions(r.Context(), refEntity, refOptionsChoice, []string{valStrs[c.Name]})
			if err != nil {
				continue
			}
			refOpts[c.Name] = rows
		case c.EnumName != "":
			en := s.reg.GetEnum(c.EnumName)
			if en == nil {
				continue
			}
			list := make([]EnumOption, 0, len(en.Values))
			for _, v := range en.Values {
				list = append(list, EnumOption{Value: v, Label: en.ValueTitle(v, lang)})
			}
			enumOpts[c.Name] = list
		}
	}

	s.render(w, r, "page-constants", map[string]any{
		"Constants": consts,
		"Values":    valStrs,
		"RefOpts":   refOpts,
		"EnumOpts":  enumOpts,
		"Saved":     saved,
		"Error":     errMsg,
	})
}

func (s *Server) constantsSave(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		s.renderForbidden(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, defaultFormMemoryBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, s.errText(r, err), 400)
		return
	}
	consts := s.reg.Constants()
	lang := s.resolveLang(r)

	// Сначала собираем и валидируем все значения — записываем, только если
	// всё корректно (иначе получился бы частичный upsert части констант).
	submitted := make(map[string]string, len(consts))
	for _, c := range consts {
		submitted[c.Name] = strings.TrimSpace(r.FormValue(c.Name))
	}
	for _, c := range consts {
		if msg := s.validateConstant(r.Context(), c, lang, submitted[c.Name]); msg != "" {
			s.renderConstantsPage(w, r, submitted, false, msg)
			return
		}
	}

	// Запись констант и регистрация изменений в планах обмена (план 86) — в одной
	// транзакции, чтобы сбой регистрации откатывал запись (как для сущностей).
	plans := s.reg.ExchangePlans()
	err := s.store.WithTx(r.Context(), func(ctx context.Context) error {
		for _, c := range consts {
			val := submitted[c.Name]
			var v any
			if val != "" {
				v = val
			}
			if err := s.store.SetConstant(ctx, c.Name, v); err != nil {
				return err
			}
			if err := exchange.RegisterConstantOnSave(ctx, s.store, plans, c.Name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	q := url.Values{"saved": {"1"}}
	if sub := visibleSubsystemName(r.URL.Query().Get("subsystem"), s.visibleSubsystems(r)); sub != "" {
		q.Set("subsystem", sub)
	}
	http.Redirect(w, r, "/ui/constants?"+q.Encode(), http.StatusSeeOther)
}

// validateConstant проверяет введённое значение константы против её описания:
// обязательность (required), принадлежность домену перечисления (enum) и
// существование элемента справочника (reference). Возвращает пустую строку,
// если значение допустимо, иначе — понятное сообщение об ошибке (на русском).
func (s *Server) validateConstant(ctx context.Context, c *metadata.Constant, lang, val string) string {
	label := c.DisplayLabel(lang)
	if val == "" {
		if c.Required {
			return fmt.Sprintf("Константа «%s» обязательна для заполнения", label)
		}
		return ""
	}
	switch {
	case c.EnumName != "":
		en := s.reg.GetEnum(c.EnumName)
		if en == nil {
			return fmt.Sprintf("Константа «%s»: перечисление %s не найдено", label, c.EnumName)
		}
		for _, v := range en.Values {
			if v == val {
				return ""
			}
		}
		return fmt.Sprintf("Константа «%s»: недопустимое значение «%s» (не входит в перечисление %s)", label, val, c.EnumName)
	case c.RefEntity != "":
		ent := s.reg.GetEntity(c.RefEntity)
		if ent == nil {
			return fmt.Sprintf("Константа «%s»: справочник %s не найден", label, c.RefEntity)
		}
		id, err := uuid.Parse(val)
		if err != nil {
			return fmt.Sprintf("Константа «%s»: неверная ссылка «%s»", label, val)
		}
		if _, err := s.store.GetByID(ctx, c.RefEntity, id, ent); err != nil {
			return fmt.Sprintf("Константа «%s»: выбранный элемент не найден", label)
		}
	}
	return ""
}

func formValuesFromRequest(r *http.Request, ir *metadata.InfoRegister) map[string]string {
	vals := map[string]string{"period": r.FormValue("period")}
	for _, f := range ir.Dimensions {
		vals[f.Name] = r.FormValue(f.Name)
	}
	for _, f := range ir.Resources {
		vals[f.Name] = r.FormValue(f.Name)
	}
	return vals
}
