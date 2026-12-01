package access

import (
	"context"
	"fmt"
	"strings"

	"github.com/ivantit66/onebase/internal/auth"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

type Decision struct {
	Allowed      bool
	Unrestricted bool
	Predicate    *storage.Predicate
}

type EntityLookup interface {
	GetEntity(name string) *metadata.Entity
}

func Decide(u *auth.User, kind, entity, op string, meta *metadata.Entity) (Decision, error) {
	return DecideWithLookup(u, kind, entity, op, meta, nil)
}

func DecideWithLookup(u *auth.User, kind, entity, op string, meta *metadata.Entity, lookup EntityLookup) (Decision, error) {
	return DecideWithContext(context.Background(), u, kind, entity, op, meta, DecisionContext{Lookup: lookup})
}

func DecideWithContext(ctx context.Context, u *auth.User, kind, entity, op string, meta *metadata.Entity, dc DecisionContext) (Decision, error) {
	lookup := dc.Lookup
	if u == nil || u.IsAdmin {
		return Decision{Allowed: true, Unrestricted: true}, nil
	}
	// Сначала роли собираются целиком, компиляция — потом. Роль, дающая операцию
	// без политики, снимает ограничения для всей операции, и ответ не должен
	// зависеть от того, встретится ли раньше неё роль с политикой, которая не
	// компилируется. Раньше такая роль обрывала решение ошибкой, только если
	// шла первой, а роли загружаются по имени — доступ зависел от алфавита.
	var policies []auth.RowPolicy
	granted := false
	for _, role := range u.Roles {
		if role == nil || !auth.PermissionHas(role.Permissions, kind, entity, op) {
			continue
		}
		granted = true
		policy, ok := role.Permissions.RowAccess.Policy(kind, entity, op)
		if !ok {
			return Decision{Allowed: true, Unrestricted: true}, nil
		}
		policies = append(policies, policy)
	}
	if !granted {
		return Decision{}, nil
	}
	predicates := make([]storage.Predicate, 0, len(policies))
	for _, policy := range policies {
		prepared, missing, err := prepareCardPolicy(ctx, policy, u, meta, dc, false)
		if err != nil {
			return Decision{}, err
		}
		if missing {
			predicates = append(predicates, storage.Predicate{Deny: true})
			continue
		}
		pred, err := compilePolicy(prepared, u, meta, lookup)
		if err != nil {
			return Decision{}, err
		}
		predicates = append(predicates, pred)
	}
	if len(predicates) == 0 {
		return Decision{Allowed: true, Unrestricted: true}, nil
	}
	if len(predicates) == 1 {
		return Decision{Allowed: true, Predicate: &predicates[0]}, nil
	}
	return Decision{Allowed: true, Predicate: &storage.Predicate{Any: predicates}}, nil
}

func HasRestrictedPolicy(u *auth.User, kind, entity, op string) bool {
	if u == nil || u.IsAdmin {
		return false
	}
	restricted := false
	for _, role := range u.Roles {
		if role == nil || !auth.PermissionHas(role.Permissions, kind, entity, op) {
			continue
		}
		if _, ok := role.Permissions.RowAccess.Policy(kind, entity, op); !ok {
			return false
		}
		restricted = true
	}
	return restricted
}

// GuardedEntitiesFromRoles возвращает множество имён сущностей (lower-case), для
// которых хотя бы одна роль объявляет строковую политику (catalogs/documents).
// Используется strict-RLS чокпоинтом (план 79F) как guard для storage.List:
// список такой сущности без вычисленного строкового доступа — обход RLS.
func GuardedEntitiesFromRoles(roles []*auth.Role) map[string]bool {
	guarded := map[string]bool{}
	for _, role := range roles {
		if role == nil {
			continue
		}
		for name := range role.Permissions.RowAccess.Catalogs {
			guarded[strings.ToLower(name)] = true
		}
		for name := range role.Permissions.RowAccess.Documents {
			guarded[strings.ToLower(name)] = true
		}
	}
	return guarded
}

// ValidatePolicy checks a row policy with the same compiler path used at
// runtime. It is intended for diagnostics/lint: callers pass already resolved
// same_as policies.
func ValidatePolicy(p auth.RowPolicy, meta *metadata.Entity) error {
	return ValidatePolicyWithLookup(p, meta, nil)
}

func ValidatePolicyWithLookup(p auth.RowPolicy, meta *metadata.Entity, lookup EntityLookup) error {
	prepared, _, err := prepareCardPolicy(context.Background(), p, lintUser(), meta, DecisionContext{Lookup: lookup}, true)
	if err != nil {
		return err
	}
	pred, err := compilePolicy(prepared, lintUser(), meta, lookup)
	if err != nil {
		return err
	}
	_, _, _, err = storage.PredicateSQL(storage.SQLiteDialect{}, meta, &pred, 1)
	return err
}

func lintUser() *auth.User {
	return &auth.User{
		ID:               "_lint_user_id",
		Login:            "_lint_user_login",
		FullName:         "_lint_user_full_name",
		Lang:             "_lint_user_lang",
		IsAdmin:          false,
		DenyPasswdChange: false,
		ShowInList:       false,
		AIDataAccess:     false,
	}
}

func compilePolicy(p auth.RowPolicy, u *auth.User, meta *metadata.Entity, lookup EntityLookup) (storage.Predicate, error) {
	if p.SameReference != "" {
		return compileReferenceEquality(p, meta, lookup)
	}
	if len(p.All) > 0 {
		out := storage.Predicate{All: make([]storage.Predicate, 0, len(p.All))}
		for _, item := range p.All {
			compiled, err := compilePolicy(item, u, meta, lookup)
			if err != nil {
				return storage.Predicate{}, err
			}
			out.All = append(out.All, compiled)
		}
		return out, nil
	}
	if len(p.Any) > 0 {
		out := storage.Predicate{Any: make([]storage.Predicate, 0, len(p.Any))}
		for _, item := range p.Any {
			compiled, err := compilePolicy(item, u, meta, lookup)
			if err != nil {
				return storage.Predicate{}, err
			}
			out.Any = append(out.Any, compiled)
		}
		return out, nil
	}
	if p.Not != nil {
		compiled, err := compilePolicy(*p.Not, u, meta, lookup)
		if err != nil {
			return storage.Predicate{}, err
		}
		return storage.Predicate{Not: &compiled}, nil
	}
	field := strings.TrimSpace(p.Field)
	if field == "" {
		return storage.Predicate{}, fmt.Errorf("row policy has empty field")
	}
	if strings.Contains(field, ".") {
		return compileReferencePolicy(p, u, meta, lookup, field)
	}
	if !fieldAllowed(meta, field) {
		return storage.Predicate{}, fmt.Errorf("row policy references unknown field %q", field)
	}
	if (p.Op == "in" || p.Op == "not_in") && len(p.Value.List) == 0 {
		if _, ok := p.Value.Literal.([]any); !ok {
			return storage.Predicate{}, fmt.Errorf("row policy op %q requires list value", p.Op)
		}
	}
	value, values, err := resolveValue(p.Value, u)
	if err != nil {
		return storage.Predicate{}, err
	}
	numberField := storage.PredicateNumberField(meta, field)
	if err := validatePolicyNumberValues(numberField, p.Op, value, values); err != nil {
		return storage.Predicate{}, err
	}
	return storage.Predicate{
		Field:       field,
		Op:          p.Op,
		Value:       value,
		Values:      values,
		NumberField: numberField,
	}, nil
}

func validatePolicyNumberValues(field *metadata.Field, op string, value any, values []any) error {
	if field == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "in", "not_in":
		if len(values) == 0 {
			values, _ = value.([]any)
		}
		for _, item := range values {
			if err := storage.ValidatePredicateNumberValue(field, item); err != nil {
				return err
			}
		}
		return nil
	case "", "eq", "ne":
		return storage.ValidatePredicateNumberValue(field, value)
	default:
		return nil
	}
}

func compileReferencePolicy(p auth.RowPolicy, u *auth.User, meta *metadata.Entity, lookup EntityLookup, fieldPath string) (storage.Predicate, error) {
	parts := strings.Split(fieldPath, ".")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return storage.Predicate{}, fmt.Errorf("row policy reference field %q must use one-level path Ref.Field", fieldPath)
	}
	refFieldName := strings.TrimSpace(parts[0])
	refField, ok := referenceField(meta, refFieldName)
	if !ok {
		return storage.Predicate{}, fmt.Errorf("row policy reference field %q is not a reference", refFieldName)
	}
	if lookup == nil {
		return storage.Predicate{}, fmt.Errorf("row policy reference field %q requires entity lookup", fieldPath)
	}
	refEntity := lookup.GetEntity(refField.RefEntity)
	if refEntity == nil {
		return storage.Predicate{}, fmt.Errorf("row policy reference field %q targets unknown entity %q", refFieldName, refField.RefEntity)
	}
	innerPolicy := p
	innerPolicy.Field = strings.TrimSpace(parts[1])
	inner, err := compilePolicy(innerPolicy, u, refEntity, lookup)
	if err != nil {
		return storage.Predicate{}, err
	}
	return storage.Predicate{
		Field:        refField.Name,
		RefEntity:    refEntity,
		RefPredicate: &inner,
	}, nil
}

func referenceField(entity *metadata.Entity, field string) (metadata.Field, bool) {
	if entity == nil {
		return metadata.Field{}, false
	}
	for _, f := range entity.Fields {
		if strings.EqualFold(f.Name, field) && f.RefEntity != "" {
			return f, true
		}
	}
	return metadata.Field{}, false
}

func resolveValue(v auth.RowValue, u *auth.User) (any, []any, error) {
	if v.UserCard != nil {
		return nil, nil, fmt.Errorf("user_card requires a runtime resolver")
	}
	if strings.TrimSpace(v.User) != "" && strings.TrimSpace(v.UserAttr) != "" {
		return nil, nil, fmt.Errorf("row policy value cannot use both user and user_attr")
	}
	switch v.User {
	case "":
	case "id":
		return u.ID, nil, nil
	case "login":
		return u.Login, nil, nil
	default:
		return nil, nil, fmt.Errorf("unknown row policy user value %q", v.User)
	}
	if strings.TrimSpace(v.UserAttr) != "" {
		value, ok := resolveUserAttr(u, v.UserAttr)
		if !ok {
			// Текст называет встроенные атрибуты: собственных платформа не
			// хранит (auth.User.Attrs никто не заполняет), и без подсказки
			// автор политики ищет, где их задать.
			return nil, nil, fmt.Errorf("unknown row policy user_attr %q: built-in attributes are %s; "+
				"custom user attributes are not stored by the platform yet", v.UserAttr, builtinUserAttrs)
		}
		return value, nil, nil
	}
	if len(v.List) > 0 {
		return nil, v.List, nil
	}
	return v.Literal, nil, nil
}

// builtinUserAttrs — встроенные атрибуты для user_attr, канонические имена
// из resolveUserAttr.
const builtinUserAttrs = "id, login, full_name, lang, is_admin, deny_passwd_change, show_in_list, ai_data_access"

func resolveUserAttr(u *auth.User, attr string) (any, bool) {
	if u == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(attr))
	switch key {
	case "id", "user_id":
		return u.ID, true
	case "login":
		return u.Login, true
	case "full_name", "fullname":
		return u.FullName, true
	case "lang", "language":
		return u.Lang, true
	case "is_admin", "admin":
		return u.IsAdmin, true
	case "deny_passwd_change":
		return u.DenyPasswdChange, true
	case "show_in_list":
		return u.ShowInList, true
	case "ai_data_access":
		return u.AIDataAccess, true
	}
	for name, value := range u.Attrs {
		if strings.EqualFold(strings.TrimSpace(name), key) {
			return value, true
		}
	}
	return nil, false
}

func fieldAllowed(entity *metadata.Entity, field string) bool {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "id", "ссылка", "deletion_mark", "пометкаудаления", "пометка_удаления", "_version":
		return true
	case "period", "период":
		return entityHasField(entity, "period")
	case "recorder", "регистратор":
		return entityHasField(entity, "recorder") || entityHasField(entity, "регистратор")
	case "recorder_type", "типрегистратора", "тип_регистратора":
		return entityHasField(entity, "recorder_type") || entityHasField(entity, "регистратор_тип")
	case "line_number", "номерстроки", "номер_строки":
		return entityHasField(entity, "line_number")
	case "вид_движения", "виддвижения":
		return entityHasField(entity, "вид_движения")
	case "posted", "проведен", "проведён":
		return entity != nil && entity.Kind == metadata.KindDocument
	case "parent_id", "is_folder":
		return entity != nil && entity.Hierarchical
	}
	if entity == nil {
		return false
	}
	for _, f := range entity.Fields {
		if strings.EqualFold(f.Name, field) {
			return true
		}
	}
	return false
}

func entityHasField(entity *metadata.Entity, field string) bool {
	if entity == nil {
		return false
	}
	for i := range entity.Fields {
		if strings.EqualFold(entity.Fields[i].Name, field) {
			return true
		}
	}
	return false
}

// AutoFillPredicateFields fills missing fields implied by a simple row policy.
// It is intentionally conservative: direct Field eq Value predicates are filled,
// All groups combine such predicates, and Any/Not/reference predicates are ignored.
// A caller should still run the normal row check afterwards; explicit conflicting
// user input is never overwritten here.
func AutoFillPredicateFields(p *storage.Predicate, fields map[string]any, meta *metadata.Entity) []string {
	if p == nil || fields == nil || meta == nil {
		return nil
	}
	values := map[string]any{}
	if !collectAutoFillValues(*p, values) {
		return nil
	}
	var filled []string
	for name, value := range values {
		field, ok := concreteField(meta, name)
		if !ok || value == nil || fieldPresentNonEmpty(fields, field.Name) {
			continue
		}
		setFieldEqualFold(fields, field.Name, value)
		filled = append(filled, field.Name)
	}
	return filled
}

func collectAutoFillValues(p storage.Predicate, out map[string]any) bool {
	if len(p.Any) > 0 || p.Not != nil || p.RefPredicate != nil {
		return false
	}
	if len(p.All) > 0 {
		for _, item := range p.All {
			if !collectAutoFillValues(item, out) {
				return false
			}
		}
		return true
	}
	op := strings.ToLower(strings.TrimSpace(p.Op))
	if (op != "" && op != "eq") || strings.TrimSpace(p.Field) == "" || len(p.Values) > 0 {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(p.Field))
	if existing, ok := out[key]; ok && fmt.Sprintf("%v", existing) != fmt.Sprintf("%v", p.Value) {
		return false
	}
	out[key] = p.Value
	return true
}

func concreteField(entity *metadata.Entity, name string) (metadata.Field, bool) {
	for _, f := range entity.Fields {
		if strings.EqualFold(f.Name, name) {
			return f, true
		}
	}
	return metadata.Field{}, false
}

func fieldPresentNonEmpty(fields map[string]any, name string) bool {
	for k, v := range fields {
		if !strings.EqualFold(k, name) {
			continue
		}
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			if strings.TrimSpace(s) != "" {
				return true
			}
			continue
		}
		return true
	}
	return false
}

// setFieldEqualFold keeps form-originated PascalCase keys and Object.Set-style
// lowercase keys coherent. This matters when a form hook canonicalizes fields
// after row-policy autofill: no stale empty duplicate may win afterwards.
func setFieldEqualFold(fields map[string]any, name string, value any) {
	updated := false
	for key := range fields {
		if strings.EqualFold(key, name) {
			fields[key] = value
			updated = true
		}
	}
	if !updated {
		fields[name] = value
	}
}
