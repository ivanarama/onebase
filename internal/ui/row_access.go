package ui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/access"
	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/storage"
)

var (
	errSubmitRowAccessDenied = errors.New("submit row access denied")
	errSubmitFormHook        = errors.New("submit form hook failed")
	errCreateRowAccessDenied = errors.New("create row access denied")
	errCloseResultUnreadable = errors.New("close save result is unreadable")
)

func (s *Server) rowDecision(ctx context.Context, entity *metadata.Entity, op string) (access.Decision, error) {
	if entity == nil {
		return access.Decision{}, nil
	}
	return s.rowDecisionFor(ctx, string(entity.Kind), entity.Name, op, entity)
}

func (s *Server) rowDecisionFor(ctx context.Context, kind, name, op string, meta *metadata.Entity) (access.Decision, error) {
	return access.DecideWithContext(ctx, auth.UserFromContext(ctx), kind, name, op, meta, access.RuntimeContext(s.reg, s.store))
}

func (s *Server) applyRowFilter(w http.ResponseWriter, r *http.Request, entity *metadata.Entity, op string, params storage.ListParams) (storage.ListParams, bool) {
	dec, err := s.rowDecision(r.Context(), entity, op)
	if err != nil || !dec.Allowed {
		s.renderForbidden(w, r)
		return params, false
	}
	if !dec.Unrestricted {
		params.RowFilter = dec.Predicate
	}
	params.RowFilterEvaluated = true // план 79F: строковый доступ вычислен
	return params, true
}

// applyListFormFilter добавляет к отбору списка постоянные условия формы
// (ключ `filter` блока form:). Это правило ИНТЕРФЕЙСА, а не прав: записи,
// не прошедшие условие, в этом списке не показываются, но остаются доступны
// по ссылке, в отчётах и через API — иначе это был бы row_access.
//
// Условие с @ТекущийПользователь при неизвестном пользователе (фоновые
// задания, анонимные пути) не применяется вовсе: подставить туда нечего,
// а отбор «по никому» показал бы пустой список и выглядел бы поломкой.
func (s *Server) applyListFormFilter(r *http.Request, entity *metadata.Entity, params storage.ListParams) storage.ListParams {
	form := pickManagedForm(entity, "list")
	if form == nil || len(form.ListFilter) == 0 {
		return params
	}
	user := auth.UserFromContext(r.Context())
	off := listFormFilterOff(r)
	var fields, queries []storage.Predicate
	for i, cond := range form.ListFilter {
		// Снятый пользователем отбор по умолчанию не применяется; снять можно
		// только removable-условие — адресом остальные не отключить.
		if cond.Removable && off[i] {
			continue
		}
		var (
			pred    storage.Predicate
			ok      bool
			isQuery bool
		)
		if cond.ValueQuery != "" {
			isQuery = true
			pred, ok = s.listFilterValueQueryPredicate(r.Context(), entity, cond, user)
		} else if strings.TrimSpace(cond.Query) != "" {
			isQuery = true
			pred, ok = s.listFilterQueryPredicate(r.Context(), entity, cond, user)
		} else {
			pred, ok = s.listFilterPredicate(entity, cond, user)
		}
		if !ok {
			continue
		}
		if isQuery {
			queries = append(queries, pred)
		} else {
			fields = append(fields, pred)
		}
	}
	if len(fields) == 0 && len(queries) == 0 {
		return params
	}
	parts := queries
	if len(fields) != 0 {
		cond := storage.Predicate{All: fields}
		// Простой отбор по полю сохраняет папки для навигации. Условия query
		// и value_query ограничивают и папки, и записи; строковый доступ — через И.
		if entity.Hierarchical {
			cond = storage.Predicate{Any: []storage.Predicate{
				{Field: "is_folder", Op: "eq", Value: true},
				cond,
			}}
		}
		parts = append(parts, cond)
	}
	if params.RowFilter != nil {
		parts = append(parts, *params.RowFilter)
	}
	combined := storage.Predicate{All: parts}
	params.RowFilter = &combined
	return params
}

// listFormFilterOffParam — параметр адреса списка со снятыми отборами по
// умолчанию: номера условий filter через запятую.
const listFormFilterOffParam = "lf_off"

// listFormFilterMaxRows — сколько исходных строк условие-запрос может вернуть. Больше —
// отбор закрывается целиком: длинный список параметров упирается в предел СУБД,
// а молча обрезанный выглядел бы как «потерянные» записи.
const listFormFilterMaxRows = 10000

func listFormFilterOff(r *http.Request) map[int]bool {
	off := map[int]bool{}
	if r == nil {
		return off
	}
	for _, part := range strings.Split(r.URL.Query().Get(listFormFilterOffParam), ",") {
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(part), "%d", &n); err == nil && n >= 0 {
			off[n] = true
		}
	}
	return off
}

// listFormFilterToggle — переключатель снимаемого отбора над списком.
type listFormFilterToggle struct {
	Label string
	On    bool
	// Off — значение lf_off для адреса переключателя: с этим условием, если
	// оно включено, и без него, если снято.
	Off string
}

// listFormFilterToggles — переключатели снимаемых отборов формы списка для
// текущего пользователя: условие, которое к нему не относится (роль,
// администратор), переключателя не получает.
func (s *Server) listFormFilterToggles(r *http.Request, entity *metadata.Entity) []listFormFilterToggle {
	form := pickManagedForm(entity, "list")
	if form == nil {
		return nil
	}
	user := auth.UserFromContext(r.Context())
	off := listFormFilterOff(r)
	var out []listFormFilterToggle
	for i, cond := range form.ListFilter {
		if !cond.Removable || !listFormFilterApplies(cond, user) {
			continue
		}
		next := map[int]bool{}
		for k, v := range off {
			next[k] = v
		}
		next[i] = !off[i]
		var nums []string
		for j := range form.ListFilter {
			if next[j] {
				nums = append(nums, fmt.Sprint(j))
			}
		}
		out = append(out, listFormFilterToggle{
			Label: cond.DisplayLabel(s.resolveLang(r)),
			On:    !off[i],
			Off:   strings.Join(nums, ","),
		})
	}
	return out
}

// listFormFilterApplies — относится ли условие к пользователю: роль из roles,
// для @ТекущийПользователь и запроса — известный пользователь не-администратор.
func listFormFilterApplies(cond metadata.FormListCondition, user *auth.User) bool {
	if len(cond.Roles) > 0 && !userHasAnyRole(user, cond.Roles) {
		return false
	}
	if cond.ValueQuery != "" {
		return user != nil && !user.IsAdmin
	}
	if cond.Value == metadata.ListFilterCurrentUser || strings.TrimSpace(cond.Query) != "" {
		return user != nil && user.ID != "" && !user.IsAdmin
	}
	return true
}

// listFilterQueryPredicate — условие запросом: «Ссылка В (первая колонка
// результата)». Ошибка запроса или слишком длинный результат закрывают отбор
// (пустой список), а не открывают его: правило интерфейса сломалось, и
// показать всё вместо «своего» было бы хуже, чем ничего.
func (s *Server) listFilterQueryPredicate(ctx context.Context, entity *metadata.Entity, cond metadata.FormListCondition, user *auth.User) (storage.Predicate, bool) {
	if !listFormFilterApplies(cond, user) {
		return storage.Predicate{}, false
	}
	closed := storage.Predicate{Field: "id", Op: "in", Value: []any{}}
	ids, err := s.listFilterQueryIDs(ctx, cond.Query, user, nil)
	if err != nil {
		slog.Warn("list form filter query failed", "error", err)
		return closed, true
	}
	values := make([]any, 0, len(ids))
	for _, id := range ids {
		values = append(values, id)
	}
	return storage.Predicate{Field: "id", Op: "in", Value: values}, true
}

func (s *Server) listFilterValueQueryPredicate(ctx context.Context, entity *metadata.Entity, cond metadata.FormListCondition, user *auth.User) (storage.Predicate, bool) {
	if !listFormFilterApplies(cond, user) {
		return storage.Predicate{}, false
	}
	closed := storage.Predicate{Field: "id", Op: "in", Value: []any{}}
	field, err := cond.ValueQueryField(entity)
	if user.ID == "" || err != nil {
		return closed, true
	}
	rows, cols, err := s.listFilterQueryRows(ctx, cond.ValueQuery, user, nil, 1)
	if err != nil {
		slog.Warn("list form filter value query failed", "error", err)
		return closed, true
	}
	if len(rows) != 1 || len(cols) != 1 {
		return closed, true
	}
	id, ok := listFilterRowID(rows[0][cols[0]])
	if !ok {
		return closed, true
	}
	return storage.Predicate{Field: field, Op: "eq", Value: id}, true
}

// listFilterQueryIDs исполняет запрос условия с правами смотрящего (RLS его
// источников действует, как у виджета) и возвращает идентификаторы из первой
// колонки. Лимит исходных строк проверяется до удаления повторов и пропуска
// пустых и не-UUID значений. extra — параметры запроса
// сверх служебных (choice_filter: значения из формы); служебные
// &ТекущийПользователь и &ТекущийЛогин ими не перекрываются.
func (s *Server) listFilterQueryIDs(ctx context.Context, text string, user *auth.User, extra map[string]any) ([]string, error) {
	rows, cols, err := s.listFilterQueryRows(ctx, text, user, extra, listFormFilterMaxRows)
	if err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, errors.New("запрос отбора не вернул колонок")
	}
	seen := make(map[string]bool, len(rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		id, ok := listFilterRowID(row[cols[0]])
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

// Both filter modes use the same source permissions, mask and row policies.
func (s *Server) listFilterQueryRows(ctx context.Context, text string, user *auth.User, extra map[string]any, limit int) ([]map[string]any, []string, error) {
	rowFilters, err := access.QueryRowFiltersWithContext(ctx, user, s.reg.Entities(), s.reg.Registers(), s.reg.InfoRegisters(), s.reg.AccountRegisters(), access.RuntimeContext(s.reg, s.store))
	if err != nil {
		return nil, nil, err
	}
	params := make(map[string]any, len(extra)+2)
	for name, value := range extra {
		params[name] = value
	}
	params["ТекущийПользователь"], params["ТекущийЛогин"] = nil, nil
	if user != nil {
		params["ТекущийПользователь"], params["ТекущийЛогин"] = user.ID, user.Login
	}
	compiled, err := query.Compile(text, query.CompileOpts{
		Params:      params,
		Entities:    s.reg.Entities(),
		Registers:   s.reg.Registers(),
		InfoRegs:    s.reg.InfoRegisters(),
		AccountRegs: s.reg.AccountRegisters(),
		RowFilters:  rowFilters,
		Dialect:     s.store.Dialect(),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("compile: %w", err)
	}
	if denied := s.deniedQuerySource(ctx, compiled.Sources); denied != "" {
		return nil, nil, errors.New("нет доступа к источнику запроса отбора")
	}
	maskPlan := s.queryMaskPlan(ctx, compiled)
	if maskPlan.Denied != "" {
		return nil, nil, errors.New("нет доступа к полю запроса отбора")
	}
	rows, cols, truncated, err := query.RunLimit(ctx, s.store, &compiled, limit)
	if err != nil {
		return nil, nil, err
	}
	if truncated {
		return nil, nil, fmt.Errorf("запрос отбора вернул больше %d строк", limit)
	}
	if err := maskPlan.Apply(rows); err != nil {
		return nil, nil, err
	}
	return rows, cols, nil
}

func listFilterRowID(v any) (string, bool) {
	var raw string
	switch t := v.(type) {
	case nil:
		return "", false
	case uuid.UUID:
		raw = t.String()
	case []byte:
		raw = string(t)
	default:
		raw = fmt.Sprint(t)
	}
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil || id == uuid.Nil {
		return "", false
	}
	return id.String(), true
}

// listFilterPredicate переводит одно условие формы списка в предикат хранилища.
// Поле допускает одно разыменование: «Инициатор.УчётнаяЗапись» проверяет
// реквизит связанной записи.
// userHasAnyRole — есть ли у пользователя хотя бы одна из ролей (имя роли
// без учёта регистра, как в остальных проверках ролей).
func userHasAnyRole(user *auth.User, roles []string) bool {
	if user == nil {
		return false
	}
	for _, have := range user.Roles {
		if have == nil {
			continue
		}
		for _, want := range roles {
			if strings.EqualFold(strings.TrimSpace(have.Name), strings.TrimSpace(want)) {
				return true
			}
		}
	}
	return false
}

func (s *Server) listFilterPredicate(entity *metadata.Entity, cond metadata.FormListCondition, user *auth.User) (storage.Predicate, bool) {
	field := strings.TrimSpace(cond.Field)
	if field == "" {
		return storage.Predicate{}, false
	}
	if len(cond.Roles) > 0 && !userHasAnyRole(user, cond.Roles) {
		return storage.Predicate{}, false
	}
	op := strings.TrimSpace(cond.Op)
	if op == "" {
		op = "eq"
	}
	value := any(cond.Value)
	if cond.Value == metadata.ListFilterCurrentUser {
		if user == nil || user.ID == "" {
			return storage.Predicate{}, false
		}
		// Администратора правило «мои записи» не касается: он разбирает чужие
		// документы, и список, показывающий ему только своё, мешал бы работе.
		// Та же логика, что у маскирования ПДн.
		if user.IsAdmin {
			return storage.Predicate{}, false
		}
		value = user.ID
	}

	head, attr, nested := strings.Cut(field, ".")
	refField, ok := entityFieldByName(entity, head)
	// _users.id is the reference itself, including its NULL semantics. Do not
	// resolve it through the configuration registry or expose private user fields.
	if ok && strings.EqualFold(refField.RefEntity, metadata.SystemUsersEntity) && (!nested || strings.EqualFold(attr, "id")) {
		return listFormFilterLeaf(entity, head, op, value), true
	}
	if !nested {
		return listFormFilterLeaf(entity, head, op, value), true
	}
	if !ok || refField.RefEntity == "" {
		return storage.Predicate{}, false
	}
	target := s.reg.GetEntity(refField.RefEntity)
	if target == nil {
		return storage.Predicate{}, false
	}
	leaf := listFormFilterLeaf(target, attr, op, value)
	return storage.Predicate{
		Field:        head,
		RefEntity:    target,
		RefPredicate: &leaf,
	}, true
}

// Form filters accept empty/not_empty for any reference leaf. UUID columns
// store NULL rather than empty strings on both dialects; the generic predicate
// also compares with an empty string, which PostgreSQL rejects for UUID.
// Normalize only form-filter leaves, preserving string and row-access semantics.
func listFormFilterLeaf(entity *metadata.Entity, field, op string, value any) storage.Predicate {
	if storage.PredicateFieldIsReference(entity, field) {
		switch strings.ToLower(op) {
		case "empty":
			op, value = "eq", nil
		case "not_empty":
			op, value = "ne", nil
		}
	}
	return storage.Predicate{Field: field, Op: op, Value: value}
}

func (s *Server) rowAllowed(w http.ResponseWriter, r *http.Request, entity *metadata.Entity, op string, row map[string]any) bool {
	dec, err := s.rowDecision(r.Context(), entity, op)
	return s.renderRowDecision(w, r, dec, err, row)
}

func (s *Server) rowAllowedContext(ctx context.Context, entity *metadata.Entity, op string, row map[string]any) bool {
	allowed, err := s.rowAllowedContextResult(ctx, entity, op, row)
	return err == nil && allowed
}

// rowAllowedContextResult preserves the distinction between a proven policy
// denial and a technical failure while resolving a reference predicate. Close
// intent may destroy a form only for the former; treating an unavailable
// referenced row lookup as false would lose unsaved client edits.
func (s *Server) rowAllowedContextResult(ctx context.Context, entity *metadata.Entity, op string, row map[string]any) (bool, error) {
	dec, err := s.rowDecision(ctx, entity, op)
	if err != nil {
		return false, err
	}
	if !dec.Allowed {
		return false, nil
	}
	if dec.Unrestricted {
		return true, nil
	}
	return s.matchRowPredicateResult(ctx, row, dec.Predicate)
}

func (s *Server) rowAllowedFor(w http.ResponseWriter, r *http.Request, kind, name, op string, meta *metadata.Entity, row map[string]any) bool {
	dec, err := s.rowDecisionFor(r.Context(), kind, name, op, meta)
	return s.renderRowDecision(w, r, dec, err, row)
}

func (s *Server) renderRowDecision(w http.ResponseWriter, r *http.Request, dec access.Decision, err error, row map[string]any) bool {
	if err != nil || !dec.Allowed {
		s.renderForbidden(w, r)
		return false
	}
	if dec.Unrestricted || s.matchRowPredicate(r.Context(), row, dec.Predicate) {
		return true
	}
	s.renderForbidden(w, r)
	return false
}

func (s *Server) applyRegRowFilter(w http.ResponseWriter, r *http.Request, kind, name, op string, meta *metadata.Entity, params storage.RegFilter) (storage.RegFilter, bool) {
	dec, err := s.rowDecisionFor(r.Context(), kind, name, op, meta)
	if err != nil || !dec.Allowed {
		s.renderForbidden(w, r)
		return params, false
	}
	if !dec.Unrestricted {
		params.RowFilter = dec.Predicate
	}
	return params, true
}

func (s *Server) rowAllowedID(w http.ResponseWriter, r *http.Request, entity *metadata.Entity, op string, id uuid.UUID) bool {
	dec, err := s.rowDecision(r.Context(), entity, op)
	if err != nil || !dec.Allowed {
		s.renderForbidden(w, r)
		return false
	}
	if dec.Unrestricted {
		return true
	}
	row, err := s.store.GetByID(r.Context(), entity.Name, id, entity)
	if err != nil || !s.matchRowPredicate(r.Context(), row, dec.Predicate) {
		s.renderForbidden(w, r)
		return false
	}
	return true
}

func (s *Server) rowAllowedUpdate(w http.ResponseWriter, r *http.Request, entity *metadata.Entity, op string, id uuid.UUID, fields map[string]any) bool {
	dec, err := s.rowDecision(r.Context(), entity, op)
	if err != nil || !dec.Allowed {
		s.renderForbidden(w, r)
		return false
	}
	if dec.Unrestricted {
		return true
	}
	row, err := s.store.GetByID(r.Context(), entity.Name, id, entity)
	if err != nil || !s.matchRowPredicate(r.Context(), row, dec.Predicate) {
		s.renderForbidden(w, r)
		return false
	}
	if !s.matchRowPredicate(r.Context(), storage.MergeRowFields(row, fields), dec.Predicate) {
		s.renderForbidden(w, r)
		return false
	}
	return true
}

func (s *Server) rowAllowsOwnerID(r *http.Request, ownerKind, ownerName, op string, id uuid.UUID) bool {
	entity := s.ownerEntity(ownerKind, ownerName)
	if entity == nil {
		return s.can(r, ownerKind, ownerName, op)
	}
	return s.rowAllowsID(r.Context(), entity, op, id)
}

func (s *Server) requireOwnerRow(w http.ResponseWriter, r *http.Request, ownerKind, ownerName, op string, id uuid.UUID) bool {
	if s.rowAllowsOwnerID(r, ownerKind, ownerName, op, id) {
		return true
	}
	s.renderForbidden(w, r)
	return false
}

func (s *Server) ownerEntity(ownerKind, ownerName string) *metadata.Entity {
	if s == nil || s.reg == nil {
		return nil
	}
	entity := s.reg.GetEntity(ownerName)
	if entity == nil {
		return nil
	}
	if ownerKind != "" && !strings.EqualFold(string(entity.Kind), ownerKind) {
		return nil
	}
	return entity
}

func (s *Server) rowAllowsID(ctx context.Context, entity *metadata.Entity, op string, id uuid.UUID) bool {
	allowed, err := s.rowAllowsIDResult(ctx, entity, op, id)
	return err == nil && allowed
}

func (s *Server) rowAllowsIDResult(ctx context.Context, entity *metadata.Entity, op string, id uuid.UUID) (bool, error) {
	dec, err := s.rowDecision(ctx, entity, op)
	if err != nil {
		return false, err
	}
	if !dec.Allowed {
		return false, nil
	}
	if dec.Unrestricted {
		return true, nil
	}
	row, err := s.store.GetByID(ctx, entity.Name, id, entity)
	if err != nil {
		return false, err
	}
	return s.matchRowPredicateResult(ctx, row, dec.Predicate)
}

func (s *Server) rowAccessRestricted(ctx context.Context, entity *metadata.Entity, op string) bool {
	if entity == nil {
		return false
	}
	return access.HasRestrictedPolicy(auth.UserFromContext(ctx), string(entity.Kind), entity.Name, op)
}

func (s *Server) rowAllowsSelected(ctx context.Context, entity *metadata.Entity, row map[string]any) bool {
	dec, err := s.rowDecision(ctx, entity, "read")
	if err != nil || !dec.Allowed {
		return false
	}
	return dec.Unrestricted || s.matchRowPredicate(ctx, row, dec.Predicate)
}

func (s *Server) rowFilterFor(ctx context.Context, entity *metadata.Entity, op string, params storage.ListParams) (storage.ListParams, error) {
	dec, err := s.rowDecision(ctx, entity, op)
	if err != nil || !dec.Allowed {
		if err != nil {
			return params, err
		}
		return params, fmt.Errorf("forbidden")
	}
	if !dec.Unrestricted {
		params.RowFilter = dec.Predicate
	}
	params.RowFilterEvaluated = true // план 79F: строковый доступ вычислен
	return params, nil
}

func (s *Server) queryRowFilters(ctx context.Context) (map[query.SourceRef]*storage.Predicate, error) {
	return access.QueryRowFiltersWithContext(ctx,
		auth.UserFromContext(ctx),
		s.reg.Entities(),
		s.reg.Registers(),
		s.reg.InfoRegisters(),
		s.reg.AccountRegisters(),
		access.RuntimeContext(s.reg, s.store),
	)
}

func (s *Server) compileQueryWithRowAccess(ctx context.Context, text string, params map[string]any, filterPaths ...map[string][]string) (query.Result, error) {
	rowFilters, err := s.queryRowFilters(ctx)
	if err != nil {
		return query.Result{}, err
	}
	opts := query.CompileOpts{
		Entities:    s.reg.Entities(),
		Params:      params,
		Registers:   s.reg.Registers(),
		InfoRegs:    s.reg.InfoRegisters(),
		AccountRegs: s.reg.AccountRegisters(),
		RowFilters:  rowFilters,
		Dialect:     s.store.Dialect(),
	}
	if len(filterPaths) != 0 {
		opts.ReportFilterPaths = filterPaths[0]
	}
	return query.Compile(text, opts)
}

func (s *Server) compileDSLQueryWithRowAccess(ctx context.Context, text string, params map[string]any) (query.Result, error) {
	if isTrustedDSLContext(ctx) {
		return query.Compile(text, query.CompileOpts{
			Entities:    s.reg.Entities(),
			Params:      params,
			Registers:   s.reg.Registers(),
			InfoRegs:    s.reg.InfoRegisters(),
			AccountRegs: s.reg.AccountRegisters(),
			Dialect:     s.store.Dialect(),
		})
	}
	res, err := s.compileQueryWithRowAccess(ctx, text, params)
	if err != nil {
		return query.Result{}, err
	}
	if denied := s.deniedQuerySource(ctx, res.Sources); denied != "" {
		return query.Result{}, fmt.Errorf("нет доступа к объекту: %s", denied)
	}
	return res, nil
}

func (s *Server) deniedQuerySource(ctx context.Context, sources []query.SourceRef) string {
	return access.DeniedReadSource(auth.UserFromContext(ctx), sources)
}

func (s *Server) matchRowPredicate(ctx context.Context, row map[string]any, p *storage.Predicate) bool {
	matched, err := s.matchRowPredicateResult(ctx, row, p)
	return err == nil && matched
}

func (s *Server) matchRowPredicateResult(ctx context.Context, row map[string]any, p *storage.Predicate) (bool, error) {
	var lookupErr error
	matched := storage.MatchPredicateWithRefs(row, p, func(entity *metadata.Entity, id uuid.UUID) (map[string]any, bool) {
		if entity == nil {
			return nil, false
		}
		refRow, err := s.store.GetByID(ctx, entity.Name, id, entity)
		if err != nil {
			// A missing referenced row makes SQL EXISTS false. Any other storage
			// error is indeterminate and must not be collapsed into policy denial.
			if !storage.IsNotFound(err) && lookupErr == nil {
				lookupErr = err
			}
			return nil, false
		}
		return refRow, true
	})
	if lookupErr != nil {
		return false, lookupErr
	}
	return matched, nil
}

func (s *Server) autoFillRowAccessFields(ctx context.Context, entity *metadata.Entity, op string, fields map[string]any) error {
	dec, err := s.rowDecision(ctx, entity, op)
	if err != nil || !dec.Allowed || dec.Unrestricted {
		return err
	}
	access.AutoFillPredicateFields(dec.Predicate, fields, entity)
	return nil
}
