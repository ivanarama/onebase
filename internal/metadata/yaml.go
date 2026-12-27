package metadata

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type rawField struct {
	Precision string `yaml:"precision"`
	// ID — устойчивый идентификатор поля (план 81). Не меняется при
	// переименовании, поэтому именно он связывает поле метаданных с колонкой
	// таблицы: без него rename неотличим от «удалили одно, добавили другое».
	ID     string            `yaml:"id"`
	Name   string            `yaml:"name"`
	Title  string            `yaml:"title"`
	Label  string            `yaml:"label"`
	Titles map[string]string `yaml:"titles"`
	Type   string            `yaml:"type"`
	// AllowInlineCreate — pointer to differ unset from explicit false. nil
	// means «keep context default» (true в шапке, false в ТЧ).
	AllowInlineCreate *bool `yaml:"allow_inline_create"`
	Required          bool  `yaml:"required"`
	// Default — значение по умолчанию при создании нового объекта (план 153).
	// Читается строкой: и `сейчас`, и `12`, и `Истина` попадают сюда как есть,
	// разбирает их metadata.ParseDefault.
	Default defaultScalar `yaml:"default"`
	// PII — реквизит содержит персональные данные (Field.PII).
	PII bool `yaml:"pii"`
}

type rawTablePart struct {
	Name   string            `yaml:"name"`
	Title  string            `yaml:"title"`
	Titles map[string]string `yaml:"titles"`
	Fields []rawField        `yaml:"fields"`
}

type rawNumerator struct {
	Prefix     string             `yaml:"prefix"`
	Length     int                `yaml:"length"`
	Period     string             `yaml:"period"`
	Scope      string             `yaml:"scope"`
	BasePrefix bool               `yaml:"base_prefix"`
	Unique     bool               `yaml:"unique"`
	Field      *rawNumeratorField `yaml:"field"`
}

// rawNumeratorField contains only properties that can vary on the synthesized
// string field. Its identity and type always come from the entity kind.
type rawNumeratorField struct {
	Title    string            `yaml:"title"`
	Label    string            `yaml:"label"`
	Titles   map[string]string `yaml:"titles"`
	Required bool              `yaml:"required"`
	Default  defaultScalar     `yaml:"default"`
	PII      bool              `yaml:"pii"`
}

func (f *rawNumeratorField) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("numerator.field: expected a mapping")
	}
	allowed := map[string]bool{"title": true, "label": true, "titles": true, "required": true, "default": true, "pii": true}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if !allowed[key] || seen[key] {
			return fmt.Errorf("numerator.field: key %q is not allowed or is duplicated", key)
		}
		seen[key] = true
	}
	type plain rawNumeratorField
	return node.Decode((*plain)(f))
}

type rawPredefined struct {
	Name   string                 `yaml:"name"`
	Fields map[string]interface{} `yaml:"fields"`
}

type rawActivity struct {
	Field          string `yaml:"field"`
	DefaultScope   string `yaml:"default_scope"`
	HideFromChoice *bool  `yaml:"hide_from_choice"`
}

type rawIndex struct {
	Fields []string `yaml:"fields"`
	Unique bool     `yaml:"unique"`
}

type rawStageTransition struct {
	From string   `yaml:"from"`
	To   []string `yaml:"to"`
}

type rawStages struct {
	Field        string               `yaml:"field"`
	Order        []string             `yaml:"order"`
	Transitions  []rawStageTransition `yaml:"transitions"`
	DeadlineDays map[string]int       `yaml:"deadline_days"`
	Enforce      string               `yaml:"enforce"`
}

type rawEntity struct {
	Name               string            `yaml:"name"`
	Title              string            `yaml:"title"`
	Description        string            `yaml:"description"`
	Titles             map[string]string `yaml:"titles"`
	Fields             []rawField        `yaml:"fields"`
	TableParts         []rawTablePart    `yaml:"tableparts"`
	Indexes            []rawIndex        `yaml:"indexes"`
	Posting            bool              `yaml:"posting"`
	PostCaption        string            `yaml:"post_caption"`
	PostAndCloseHidden bool              `yaml:"post_and_close_hidden"`
	Numerator          *rawNumerator     `yaml:"numerator"`
	// Presentation принимает и строку, и список: «одно поле» — частый случай,
	// а список задаёт запасной вариант, если основной реквизит пуст.
	Presentation stringOrList `yaml:"presentation"`
	// OrderBy — порядок списка по умолчанию (см. Entity.OrderBy). Принимает и
	// строку, и список: «одно поле» — частый случай.
	OrderBy stringOrList `yaml:"order_by"`
	// ChoicePreview — реквизит, показываемый в области просмотра формы выбора.
	ChoicePreview string `yaml:"choice_preview"`
	// ChoicePreviewProc — «Модуль.Функция», собирающая тексты просмотра с учётом
	// контекста подбора (Entity.ChoicePreviewProc).
	ChoicePreviewProc string          `yaml:"choice_preview_proc"`
	Predefined        []rawPredefined `yaml:"predefined"`
	// Owner — справочник-владелец (1С: подчинённый справочник). См. Entity.Owner.
	Owner         string   `yaml:"owner"`
	Hierarchical  bool     `yaml:"hierarchical"`
	HierarchyKind string   `yaml:"hierarchy_kind"`
	ListForm      []string `yaml:"list_form"`
	// ItemForm принимает и строку, и запись {name: X, readonly: true} —
	// см. rawItemFormField.
	ItemForm []rawItemFormField `yaml:"item_form"`
	BasedOn  []string           `yaml:"based_on"`
	Activity *rawActivity       `yaml:"activity"`
	// ChoiceRowStyle — choice_row_style (см. Entity.ChoiceRowStyle).
	ChoiceRowStyle *rawChoiceRowStyle `yaml:"choice_row_style"`
	ListMode       string             `yaml:"list_mode"`
	ListRefreshOn  []string           `yaml:"list_refresh_on"`
	ListFilters    []string           `yaml:"list_filters"`
	NotifyChanges  bool               `yaml:"notify_changes"`
	// InteractiveCreate — указатель: отсутствие ключа значит «можно».
	InteractiveCreate *bool           `yaml:"interactive_create"`
	TileView          *rawTileView    `yaml:"tile_view"`
	DetailPanel       *rawDetailPanel `yaml:"detail_panel"`
	// FullText — указатель, чтобы отличить отсутствие ключа (умолчание: все
	// строковые реквизиты) от явного `fulltext: []` (объект вне поиска).
	FullText *[]string `yaml:"fulltext"`
	// Search — тоже указатель: отсутствие ключа (умолчание: все строковые
	// реквизиты) надо отличать от явного `search_fields: []` (поиск выключен).
	Search *[]string `yaml:"search_fields"`
	// Stages — этапы объекта (план 121).
	Stages *rawStages `yaml:"stages"`
}

// rawItemFormField — запись блока item_form. Историческая форма — просто имя
// реквизита; расширенная — `{name: X, readonly: true}` (#1011). Обе живут в
// одном списке, поэтому разбор идёт вручную: строка это или отображение.
type rawItemFormField struct {
	Name     string `yaml:"name"`
	ReadOnly bool   `yaml:"readonly"`
}

func (f *rawItemFormField) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&f.Name)
	}
	// Псевдоним типа обязателен: без него Decode снова позвал бы этот метод и
	// разбор ушёл бы в бесконечную рекурсию.
	type plain rawItemFormField
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*f = rawItemFormField(p)
	if strings.TrimSpace(f.Name) == "" {
		return fmt.Errorf("item_form: запись без ключа name (строка %d)", node.Line)
	}
	return nil
}

type rawDetailPanel struct {
	Title  string               `yaml:"title"`
	Width  int                  `yaml:"width"`
	Fields *[]string            `yaml:"fields"`
	Tabs   *[]rawDetailPanelTab `yaml:"tabs"`
}

type rawDetailPanelTab struct {
	Name   string            `yaml:"name"`
	Titles map[string]string `yaml:"titles"`
	Fields []string          `yaml:"fields"`
	// Зарезервировано под 118D (тяжёлые вкладки): читаем, чтобы `check` мог
	// сказать «пока не поддерживается», а не молча проглотить ключ.
	TableParts  *[]string `yaml:"tableparts"`
	Attachments *bool     `yaml:"attachments"`
}

type rawTileView struct {
	Image    string    `yaml:"image"`
	Title    string    `yaml:"title"`
	Subtitle string    `yaml:"subtitle"`
	Fields   *[]string `yaml:"fields"`
}

func LoadFile(path string, kind Kind) (*Entity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawEntity
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Name == "" {
		return nil, fmt.Errorf("%s: missing name", path)
	}
	e := &Entity{Name: raw.Name, Title: raw.Title, Description: raw.Description, Titles: raw.Titles, Kind: kind, Posting: raw.Posting, PostCaption: raw.PostCaption, PostAndCloseHidden: raw.PostAndCloseHidden, Hierarchical: raw.Hierarchical}
	if raw.Hierarchical {
		e.HierarchyKind = raw.HierarchyKind
		if e.HierarchyKind == "" {
			e.HierarchyKind = "folders_and_items"
		}
	}
	e.ListForm = raw.ListForm
	for _, f := range raw.ItemForm {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			continue
		}
		e.ItemForm = append(e.ItemForm, ItemFormField{Name: name, ReadOnly: f.ReadOnly})
	}
	e.BasedOn = raw.BasedOn
	if raw.Activity != nil {
		hide := true
		if raw.Activity.HideFromChoice != nil {
			hide = *raw.Activity.HideFromChoice
		}
		scope := strings.ToLower(strings.TrimSpace(raw.Activity.DefaultScope))
		if scope == "" {
			scope = ActivityScopeActive
		}
		e.Activity = &ActivityConfig{
			Field:          strings.TrimSpace(raw.Activity.Field),
			DefaultScope:   scope,
			HideFromChoice: hide,
		}
	}
	// Нормализуем: «Feed», «FEED», « feed » → «feed». Иначе resolveListMode
	// (сравнение с точной строкой "feed") молча откатывался бы на постранично.
	e.ListMode = strings.ToLower(strings.TrimSpace(raw.ListMode))
	// Живой список (план 87, ступень A): имена событий тримуем, пустые отбрасываем.
	for _, ev := range raw.ListRefreshOn {
		if ev = strings.TrimSpace(ev); ev != "" {
			e.ListRefreshOn = append(e.ListRefreshOn, ev)
		}
	}
	e.NotifyChanges = raw.NotifyChanges
	e.NoInteractiveCreate = raw.InteractiveCreate != nil && !*raw.InteractiveCreate
	e.ListFilters = trimStringList(raw.ListFilters)
	if raw.TileView != nil {
		e.TileView = &TileView{
			Image:    strings.TrimSpace(raw.TileView.Image),
			Title:    strings.TrimSpace(raw.TileView.Title),
			Subtitle: strings.TrimSpace(raw.TileView.Subtitle),
		}
		if raw.TileView.Fields != nil {
			e.TileView.Fields = trimStringList(*raw.TileView.Fields)
			e.TileView.FieldsSet = true
		}
	}
	if raw.DetailPanel != nil {
		dp := &DetailPanel{
			Title: strings.TrimSpace(raw.DetailPanel.Title),
			Width: raw.DetailPanel.Width,
		}
		if raw.DetailPanel.Fields != nil {
			dp.Fields = trimStringList(*raw.DetailPanel.Fields)
			dp.FieldsSet = true
		}
		if raw.DetailPanel.Tabs != nil {
			dp.TabsSet = true
			for _, rt := range *raw.DetailPanel.Tabs {
				tab := DetailPanelTab{
					Name:   strings.TrimSpace(rt.Name),
					Titles: rt.Titles,
					Fields: trimStringList(rt.Fields),
				}
				if rt.TableParts != nil {
					tab.TableParts = trimStringList(*rt.TableParts)
					tab.TablePartsSet = true
				}
				if rt.Attachments != nil {
					tab.Attachments = *rt.Attachments
					tab.AttachmentsSet = true
				}
				dp.Tabs = append(dp.Tabs, tab)
			}
		}
		e.DetailPanel = dp
	}
	if raw.FullText != nil {
		e.FullText = trimFieldPathList(*raw.FullText)
		e.FullTextSet = true
	}
	if raw.Search != nil {
		e.Search = trimFieldPathList(*raw.Search)
		e.SearchSet = true
	}
	if raw.Stages != nil {
		st := &Stages{
			Field:   strings.TrimSpace(raw.Stages.Field),
			Order:   trimStringList(raw.Stages.Order),
			Enforce: strings.ToLower(strings.TrimSpace(raw.Stages.Enforce)),
		}
		if st.Enforce == "" {
			st.Enforce = StageEnforceWarn
		}
		for _, tr := range raw.Stages.Transitions {
			from := strings.TrimSpace(tr.From)
			to := trimStringList(tr.To)
			if from == "" && len(to) == 0 {
				continue
			}
			st.Transitions = append(st.Transitions, StageTransition{From: from, To: to})
		}
		for stage, days := range raw.Stages.DeadlineDays {
			if stage = strings.TrimSpace(stage); stage == "" {
				continue
			}
			if st.DeadlineDays == nil {
				st.DeadlineDays = make(map[string]int, len(raw.Stages.DeadlineDays))
			}
			st.DeadlineDays[stage] = days
		}
		e.Stages = st
	}
	e.Presentation = raw.Presentation.values()
	e.OrderBy = raw.OrderBy.values()
	e.ChoicePreview = strings.TrimSpace(raw.ChoicePreview)
	e.ChoicePreviewProc = strings.TrimSpace(raw.ChoicePreviewProc)
	e.ChoiceRowStyle = parseChoiceRowStyle(raw.ChoiceRowStyle)
	if raw.Numerator != nil {
		n := &Numerator{
			Prefix:     raw.Numerator.Prefix,
			Length:     raw.Numerator.Length,
			Period:     raw.Numerator.Period,
			Scope:      raw.Numerator.Scope,
			BasePrefix: raw.Numerator.BasePrefix,
			Unique:     raw.Numerator.Unique,
		}
		if n.Length <= 0 {
			n.Length = 8
		}
		// Умолчание периода зависит от вида: у документа номера принято
		// начинать заново каждый год, у справочника код живёт с элементом всю
		// жизнь — сброс там означал бы выдачу уже занятого кода.
		n.Period = n.PeriodOrDefault(kind)
		e.Numerator = n
	}
	standardName, standardID := "", ""
	if e.Numerator != nil {
		switch kind {
		case KindCatalog:
			standardName, standardID = StandardCodeField, StandardCodeFieldID
		case KindDocument:
			standardName, standardID = StandardNumberField, StandardNumberFieldID
		}
	}
	var legacy *rawField
	for i := range raw.Fields {
		rf := raw.Fields[i]
		if standardName != "" && strings.EqualFold(strings.TrimSpace(rf.Name), standardName) {
			if legacy != nil {
				return nil, fmt.Errorf("%s: fields contains multiple %s entries alongside numerator", path, standardName)
			}
			legacy = &raw.Fields[i]
			continue
		}
		e.Fields = append(e.Fields, parseField(rf))
	}
	if standardName != "" {
		if legacy != nil && raw.Numerator.Field != nil {
			return nil, fmt.Errorf("%s: %s is defined in both fields and numerator.field", path, standardName)
		}
		rf := rawField{Name: standardName, ID: standardID, Type: "string"}
		if legacy != nil {
			if legacy.Type != "" && legacy.Type != "string" {
				return nil, fmt.Errorf("%s: legacy %s with numerator must have type string", path, standardName)
			}
			if legacy.AllowInlineCreate != nil {
				return nil, fmt.Errorf("%s: legacy %s has unsupported allow_inline_create", path, standardName)
			}
			rf = *legacy
		} else if nf := raw.Numerator.Field; nf != nil {
			rf.Title, rf.Label, rf.Titles = nf.Title, nf.Label, nf.Titles
			rf.Required, rf.Default, rf.PII = nf.Required, nf.Default, nf.PII
		}
		// Legacy IDs can be random. The standard field has one identity in
		// memory regardless of which compatible YAML representation was read.
		rf.ID, rf.Name, rf.Type = standardID, standardName, "string"
		e.Fields = append([]Field{parseField(rf)}, e.Fields...)
	}
	// Подчинённый справочник (1С: «Владелец»). Реквизит синтезируем, если его не
	// объявили руками: подчинение задаётся ОДНОЙ строкой `owner:`, а не строкой
	// плюс ссылочным реквизитом, который легко назвать иначе и потерять отбор.
	// Объявленный явно реквизит «Владелец» не трогаем — у него могут быть свои
	// подпись и обязательность, а тип всё равно проверит Validate.
	if strings.TrimSpace(raw.Owner) != "" {
		// Owner ставим независимо от вида: «owner у документа» должен падать на
		// Validate с внятным текстом, а не молча ничего не делать.
		e.Owner = strings.TrimSpace(raw.Owner)
		hasOwner := kind != KindCatalog
		for _, f := range e.Fields {
			if strings.EqualFold(f.Name, StandardOwnerField) {
				hasOwner = true
				break
			}
		}
		if !hasOwner {
			e.Fields = append([]Field{{
				ID:        StandardOwnerFieldID,
				Name:      StandardOwnerField,
				Type:      FieldType("reference:" + e.Owner),
				RefEntity: e.Owner,
			}}, e.Fields...)
		}
	}
	for _, ri := range raw.Indexes {
		idx := IndexSpec{Fields: trimStringList(ri.Fields), Unique: ri.Unique}
		if len(idx.Fields) > 0 {
			e.Indexes = append(e.Indexes, idx)
		}
	}
	for _, rtp := range raw.TableParts {
		tp := TablePart{Name: rtp.Name, Title: rtp.Title, Titles: rtp.Titles}
		for _, rf := range rtp.Fields {
			tp.Fields = append(tp.Fields, parseField(rf))
		}
		e.TableParts = append(e.TableParts, tp)
	}
	for _, rp := range raw.Predefined {
		fields := make(map[string]any, len(rp.Fields))
		for k, v := range rp.Fields {
			fields[k] = v
		}
		e.Predefined = append(e.Predefined, &PredefinedItem{Name: rp.Name, Fields: fields})
	}
	return e, nil
}

// Preserve empty entries so path validation can report them instead of
// silently converting an invalid list into a disabled search.
func trimFieldPathList(in []string) []string {
	out := make([]string, len(in))
	for i, path := range in {
		out[i] = strings.TrimSpace(path)
	}
	return out
}

func trimStringList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

type rawRegister struct {
	Name       string            `yaml:"name"`
	Title      string            `yaml:"title"`
	Titles     map[string]string `yaml:"titles"`
	Kind       string            `yaml:"kind"` // balance (по умолчанию) | turnover/обороты
	Dimensions []rawField        `yaml:"dimensions"`
	Resources  []rawField        `yaml:"resources"`
	Attributes []rawField        `yaml:"attributes"`
	Totals     rawTotals         `yaml:"totals"`
}

// rawTotals — секция totals регистра: `totals: { enabled: true }` (план 80).
type rawTotals struct {
	Enabled bool `yaml:"enabled"`
}

// normalizeRegisterKind приводит вид регистра к каноническому значению.
// Принимает русские и английские синонимы; всё неизвестное — балансовый.
func normalizeRegisterKind(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "turnover", "обороты", "оборотный", "оборотов":
		return RegisterKindTurnover
	default:
		return RegisterKindBalance
	}
}

func LoadRegisterFile(path string) (*Register, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawRegister
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Name == "" {
		return nil, fmt.Errorf("%s: missing name", path)
	}
	reg := &Register{Name: raw.Name, Title: raw.Title, Titles: raw.Titles, Kind: normalizeRegisterKind(raw.Kind), Totals: RegisterTotals{Enabled: raw.Totals.Enabled}}
	for _, rf := range raw.Dimensions {
		reg.Dimensions = append(reg.Dimensions, parseField(rf))
	}
	for _, rf := range raw.Resources {
		reg.Resources = append(reg.Resources, parseField(rf))
	}
	for _, rf := range raw.Attributes {
		reg.Attributes = append(reg.Attributes, parseField(rf))
	}
	return reg, nil
}

type rawInfoRegister struct {
	Name       string            `yaml:"name"`
	Title      string            `yaml:"title"`
	Titles     map[string]string `yaml:"titles"`
	Periodic   bool              `yaml:"periodic"`
	Recorder   bool              `yaml:"recorder"`
	Dimensions []rawField        `yaml:"dimensions"`
	Resources  []rawField        `yaml:"resources"`
	Indexes    []rawIndex        `yaml:"indexes"`
}

func LoadInfoRegisterFile(path string) (*InfoRegister, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawInfoRegister
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Name == "" {
		return nil, fmt.Errorf("%s: missing name", path)
	}
	ir := &InfoRegister{Name: raw.Name, Title: raw.Title, Titles: raw.Titles,
		Periodic: raw.Periodic, Recorder: raw.Recorder}
	for _, rf := range raw.Dimensions {
		ir.Dimensions = append(ir.Dimensions, parseField(rf))
	}
	for _, rf := range raw.Resources {
		ir.Resources = append(ir.Resources, parseField(rf))
	}
	for _, ri := range raw.Indexes {
		ir.Indexes = append(ir.Indexes, IndexSpec{Fields: trimStringList(ri.Fields), Unique: ri.Unique})
	}
	if err := ValidateInfoRegisterIndexes(ir); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return ir, nil
}

// rawEnumValue принимает значение перечисления как скаляр (старый формат
// stringOrList — ключ, который принимает и «одно значение», и список.
//
// `presentation: Артикул` — частый случай, `presentation: [Артикул,
// Наименование]` задаёт запасной вариант. Заставлять писать список из одного
// элемента значило бы менять формат ради удобства кода.
// defaultScalar — значение ключа `default:` реквизита, каким бы скаляром его ни
// написали. YAML разбирает `12` числом, `true` булевым, `сейчас` строкой; для
// механизма дефолтов (план 153) все три — исходный текст, который дальше читает
// metadata.ParseDefault. Без этого типа `default: 12` на числовом реквизите
// ронял бы разбор всего файла ошибкой «cannot unmarshal !!int into string» —
// то есть конфигурация переставала грузиться из-за самого естественного
// написания.
type defaultScalar string

func (v *defaultScalar) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: default должен быть скаляром", node.Line)
	}
	*v = defaultScalar(strings.TrimSpace(node.Value))
	return nil
}

type stringOrList []string

func (v *stringOrList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		// Не отбрасываем пустое явно заданное значение: отсутствие ключа и
		// `presentation: ""` различаются. Второе должен отклонить Validate, а
		// не молча превратить в старое правило по именам.
		*v = stringOrList{strings.TrimSpace(node.Value)}
		return nil
	}
	var list []string
	if err := node.Decode(&list); err != nil {
		return err
	}
	if len(list) == 0 {
		*v = stringOrList{""}
		return nil
	}
	out := make(stringOrList, 0, len(list))
	for _, item := range list {
		out = append(out, strings.TrimSpace(item))
	}
	*v = out
	return nil
}

func (v stringOrList) values() []string { return []string(v) }

// "values: [A, B]") ИЛИ как маппинг {name, titles} (новый, с переводами).
type rawEnumValue struct {
	Name   string
	Titles map[string]string
}

func (v *rawEnumValue) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		v.Name = node.Value
		return nil
	}
	var s struct {
		Name   string            `yaml:"name"`
		Titles map[string]string `yaml:"titles"`
	}
	if err := node.Decode(&s); err != nil {
		return err
	}
	v.Name, v.Titles = s.Name, s.Titles
	return nil
}

type rawEnum struct {
	Name   string         `yaml:"name"`
	Values []rawEnumValue `yaml:"values"`
}

func LoadEnumFile(path string) (*Enum, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawEnum
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Name == "" {
		return nil, fmt.Errorf("%s: missing name", path)
	}
	e := &Enum{Name: raw.Name}
	for _, rv := range raw.Values {
		e.Values = append(e.Values, rv.Name)
		if len(rv.Titles) > 0 {
			if e.ValueTitles == nil {
				e.ValueTitles = map[string]map[string]string{}
			}
			e.ValueTitles[rv.Name] = rv.Titles
		}
	}
	return e, nil
}

type rawConstant struct {
	Name     string            `yaml:"name"`
	Type     string            `yaml:"type"`
	Default  string            `yaml:"default"`
	Required bool              `yaml:"required"`
	Label    string            `yaml:"label"`
	Labels   map[string]string `yaml:"labels"`
}

type rawConstantsFile struct {
	Constants []rawConstant `yaml:"constants"`
}

func LoadConstantsFile(path string) ([]*Constant, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawConstantsFile
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var result []*Constant
	for _, rc := range raw.Constants {
		if IsLocalDateDeclaration(rc.Type) {
			return nil, fmt.Errorf("константа %s: localdate не поддерживается", rc.Name)
		}
		c := &Constant{
			Name:     rc.Name,
			Type:     FieldType(rc.Type),
			Default:  rc.Default,
			Required: rc.Required,
			Label:    rc.Label,
			Labels:   rc.Labels,
		}
		if strings.HasPrefix(rc.Type, "reference:") {
			c.RefEntity = strings.TrimPrefix(rc.Type, "reference:")
		} else if strings.HasPrefix(rc.Type, "enum:") {
			c.EnumName = strings.TrimPrefix(rc.Type, "enum:")
		} else if l, s, ok := parseNumberSpec(rc.Type); ok {
			c.Type = FieldTypeNumber
			c.Length = l
			c.Scale = s
		}
		result = append(result, c)
	}
	return result, nil
}

func parseField(rf rawField) Field {
	title := rf.Title
	if title == "" {
		title = rf.Label
	}
	f := Field{Precision: rf.Precision, ID: strings.TrimSpace(rf.ID), Name: rf.Name, Title: title, Titles: rf.Titles, Type: FieldType(rf.Type),
		AllowInlineCreate: rf.AllowInlineCreate, Required: rf.Required, Default: string(rf.Default), PII: rf.PII}
	if strings.HasPrefix(rf.Type, "reference:") {
		f.RefEntity = strings.TrimPrefix(rf.Type, "reference:")
	} else if strings.HasPrefix(rf.Type, "enum:") {
		f.EnumName = strings.TrimPrefix(rf.Type, "enum:")
	} else if l, s, ok := parseNumberSpec(rf.Type); ok {
		// "number(10,2)" / "decimal(15,2)" / "decimal(15)" → number с разрядностью.
		f.Type = FieldTypeNumber
		f.Length = l
		f.Scale = s
	}
	return f
}

// parseNumberSpec разбирает инлайн-нотацию разрядности числового типа:
// "number(10,2)" → 10,2; "decimal(15,2)" → 15,2; "decimal(15)" → 15,0.
// Возвращает ok=false для всех остальных строк (включая голый "number").
// Семантика как в SQL NUMERIC(precision, scale) и в 1С (Длина, Точность).
func parseNumberSpec(typ string) (length, scale int, ok bool) {
	t := strings.TrimSpace(typ)
	idx := strings.Index(t, "(")
	if idx <= 0 || !strings.HasSuffix(t, ")") {
		return 0, 0, false
	}
	base := strings.TrimSpace(t[:idx])
	if base != "number" && base != "decimal" {
		return 0, 0, false
	}
	params := t[idx+1 : len(t)-1]
	parts := strings.Split(params, ",")
	if len(parts) >= 1 {
		if _, err := fmt.Sscanf(strings.TrimSpace(parts[0]), "%d", &length); err != nil {
			return 0, 0, false
		}
	}
	if len(parts) >= 2 {
		// Неразбираемая дробная часть оставляет 0 — так было и раньше: спека
		// типа уже прошла валидацию, а 0 означает целое число.
		if n, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
			scale = n
		}
	}
	return length, scale, true
}

// IsLocalDateDeclaration also recognizes the parameterized form syntax.
func IsLocalDateDeclaration(s string) bool {
	name, _, _ := strings.Cut(s, "(")
	return strings.EqualFold(strings.TrimSpace(name), string(FieldTypeLocalDate))
}

func (f *rawField) UnmarshalYAML(n *yaml.Node) error {
	type plain rawField
	if err := n.Decode((*plain)(f)); err != nil {
		return err
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "precision" && f.Precision == "" {
			return fmt.Errorf("%s: пустая precision", f.Name)
		}
	}
	if IsLocalDateDeclaration(f.Type) && f.Type != "localdate" {
		return fmt.Errorf("%s: используйте type: localdate и precision: day или second", f.Name)
	}
	if f.Type == "localdate" {
		if f.Default != "" {
			return fmt.Errorf("%s: default для localdate не поддерживается", f.Name)
		}
		if f.Precision == "" {
			f.Precision = "day"
		}
		if f.Precision != "day" && f.Precision != "second" {
			return fmt.Errorf("%s: localdate precision должен быть day или second", f.Name)
		}
	} else if f.Precision != "" {
		return fmt.Errorf("%s: precision допустима только для localdate", f.Name)
	}
	return nil
}

func (a *FormAttribute) UnmarshalYAML(n *yaml.Node) error {
	type plain FormAttribute
	if err := n.Decode((*plain)(a)); err != nil {
		return err
	}
	if IsLocalDateDeclaration(a.TypeRef) {
		return fmt.Errorf("реквизит формы %s: localdate не поддерживается", a.Name)
	}
	for _, c := range a.Columns {
		if c != nil && IsLocalDateDeclaration(c.TypeRef) {
			return fmt.Errorf("колонка ValueTable %s.%s: localdate не поддерживается", a.Name, c.Name)
		}
	}
	return nil
}
