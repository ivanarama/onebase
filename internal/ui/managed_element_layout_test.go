package ui

// Раскладка элемента управляемой формы (#1185): width/height/halign/valign.
//
// Заявка ровно об этом: ключи объявлены в модели, приняты `onebase check` и
// перенесены конвертером 1С, а рантайм читал только width/height у
// ПолеКартинки. Поэтому главный тест здесь идёт через HTTP-обработчик формы —
// тот самый путь, которым открывает карточку пользователь; проверка на уровне
// шаблона рядом покрывает остальные виды элементов.

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/net/html"

	"github.com/ivantit66/onebase/internal/metadata"
)

func layoutTestEntity(el *metadata.FormElement) *metadata.Entity {
	ent := &metadata.Entity{
		Name: "Клиент",
		Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "Наименование", Type: metadata.FieldTypeString},
			{Name: "Комментарий", Type: metadata.FieldTypeString},
		},
	}
	ent.Forms = []*metadata.FormModule{{
		Name:       "Форма",
		EntityName: "Клиент",
		Kind:       "object",
		LayoutKind: metadata.FormLayoutManaged,
		Elements:   []*metadata.FormElement{el},
	}}
	return ent
}

func TestManagedGroup_FormHandlerUsesExplicitBorderColor(t *testing.T) {
	ent := layoutTestEntity(&metadata.FormElement{Kind: metadata.FormElementGroupBox, Name: "Обычная"})
	ent.Forms[0].Elements = append(ent.Forms[0].Elements,
		&metadata.FormElement{Kind: metadata.FormElementGroupBox, Name: "Акцент", BorderColor: "#586c83"},
		&metadata.FormElement{Kind: metadata.FormElementGroupBox, Name: "НекорректныйЦвет", BorderColor: "red;display:none"},
	)
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})
	req := httptest.NewRequest("GET", "/ui/catalog/клиент/new", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("entity", "клиент")
	rec := httptest.NewRecorder()
	s.form(rec, req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx)))
	if rec.Code != 200 {
		t.Fatalf("форма не открылась: %d", rec.Code)
	}
	doc, err := html.Parse(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	styles := map[string]string{}
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode || node.Data != "fieldset" {
			continue
		}
		var name, style string
		for _, attr := range node.Attr {
			switch attr.Key {
			case "data-ob-el":
				name = attr.Val
			case "style":
				style = attr.Val
			}
		}
		if name != "" {
			styles[name] = style
		}
	}
	const standard = "border:1px solid #e2e8f0;border-radius:8px;padding:12px 14px;margin-bottom:14px;"
	for name, want := range map[string]string{
		"Обычная":          standard,
		"Акцент":           standard + "border-color:#586c83;",
		"НекорректныйЦвет": standard,
	} {
		if got := styles[name]; got != want {
			t.Errorf("стиль группы %s: получен %q, ожидался %q", name, got, want)
		}
	}
}

// Карточка, открытая штатным обработчиком: ширина и выравнивание доезжают до
// разметки. До #1185 в HTML не было ни одного следа этих ключей.
func TestManagedLayout_FormHandlerAppliesSizeAndAlign(t *testing.T) {
	ent := layoutTestEntity(&metadata.FormElement{
		Kind:            metadata.FormElementField,
		Name:            "ПолеНаименование",
		DataPath:        "Объект.Наименование",
		Width:           220,
		HorizontalAlign: "center",
	})
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})

	req := httptest.NewRequest("GET", "/ui/catalog/клиент/new", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("entity", "клиент")
	req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	s.form(rec, req)

	if rec.Code != 200 {
		t.Fatalf("форма не открылась: %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "width:220px") {
		t.Errorf("ширина элемента не доехала до карточки:\n%s", firstFormGroup(body))
	}
	if !strings.Contains(body, "margin-left:auto;margin-right:auto") {
		t.Errorf("halign: center не доехал до карточки:\n%s", firstFormGroup(body))
	}
	// html/template подставляет в style= только доверенный template.CSS; иначе
	// на месте объявлений оказывается ZgotmplZ, и стиль пропадает целиком.
	if strings.Contains(body, "ZgotmplZ") {
		t.Errorf("стиль вырезан контекстным экранированием:\n%s", firstFormGroup(body))
	}
}

// Страница внутри СтраницыФормы имеет собственный внешний блок. Раньше ветка
// вкладок рендерила только её детей, поэтому layout страницы терялся, хотя
// onebase check и конструктор принимали ключи.
func TestManagedLayout_FormHandlerAppliesNestedPageLayout(t *testing.T) {
	ent := layoutTestEntity(&metadata.FormElement{
		Kind:  metadata.FormElementPages,
		Name:  "Страницы",
		Width: 500,
		Children: []*metadata.FormElement{{
			Kind:  metadata.FormElementPage,
			Name:  "Основное",
			Width: 310,
			Children: []*metadata.FormElement{{
				Kind:     metadata.FormElementField,
				Name:     "ПолеНаименование",
				DataPath: "Объект.Наименование",
			}},
		}},
	})
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})

	req := httptest.NewRequest("GET", "/ui/catalog/клиент/new", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("entity", "клиент")
	req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	s.form(rec, req)

	if rec.Code != 200 {
		t.Fatalf("форма не открылась: %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-tab-content="0" style="display:block;width:310px;max-width:100%;flex:0 0 auto;min-width:0;"`) {
		t.Errorf("layout вложенной страницы не применён к контейнеру вкладки:\n%s", body)
	}
}

// Внешний контейнер СтраницыФормы отделяет вкладки от полей, идущих ниже.
// Проверяем production-HTML штатного обработчика карточки: это одновременно
// фиксирует визуальные border/padding/margin и не даёт потерять elLayout при
// последующих правках оформления контейнера.
func TestManagedTabs_FormHandlerFramesContentBeforeFollowingFields(t *testing.T) {
	ent := layoutTestEntity(&metadata.FormElement{
		Kind:  metadata.FormElementPages,
		Name:  "Страницы",
		Width: 500,
		Children: []*metadata.FormElement{
			{
				Kind:     metadata.FormElementPage,
				Name:     "Основное",
				TitleMap: map[string]string{"ru": "Основное"},
				Children: []*metadata.FormElement{{
					Kind:     metadata.FormElementField,
					Name:     "ПолеНаименование",
					DataPath: "Объект.Наименование",
				}},
			},
			{
				Kind:     metadata.FormElementPage,
				Name:     "Дополнительно",
				TitleMap: map[string]string{"ru": "Дополнительно"},
			},
		},
	})
	ent.Forms[0].Elements = append(ent.Forms[0].Elements, &metadata.FormElement{
		Kind:     metadata.FormElementField,
		Name:     "ПолеКомментарий",
		DataPath: "Объект.Комментарий",
	})
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})

	req := httptest.NewRequest("GET", "/ui/catalog/клиент/new", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("entity", "клиент")
	req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	s.form(rec, req)

	if rec.Code != 200 {
		t.Fatalf("форма не открылась: %d", rec.Code)
	}
	body := rec.Body.String()
	const tabsAnchor = `class="managed-tabs" data-tabs="Страницы"`
	tabsAt := strings.Index(body, tabsAnchor)
	if tabsAt < 0 {
		t.Fatalf("внешний контейнер вкладок не найден:\n%s", body)
	}
	tagEnd := strings.Index(body[tabsAt:], ">")
	if tagEnd < 0 {
		t.Fatalf("открывающий тег контейнера вкладок не закрыт:\n%s", body[tabsAt:])
	}
	tabsTag := body[tabsAt : tabsAt+tagEnd]
	for _, want := range []string{
		"border:1px solid #e2e8f0",
		"border-radius:8px",
		"padding:12px 14px",
		"margin-bottom:14px",
		"width:500px",
		"max-width:100%",
		"flex:0 0 auto",
		"min-width:0",
	} {
		if !strings.Contains(tabsTag, want) {
			t.Errorf("контейнер вкладок не содержит %q: <%s>", want, tabsTag)
		}
	}
	if strings.Contains(tabsTag, "ZgotmplZ") {
		t.Errorf("стиль контейнера вкладок вырезан контекстным экранированием: <%s>", tabsTag)
	}

	belowAt := strings.Index(body, `data-ob-el="ПолеКомментарий"`)
	if belowAt < 0 {
		t.Fatalf("поле под вкладками не отрисовано:\n%s", body)
	}
	if belowAt <= tabsAt {
		t.Errorf("поле под вкладками оказалось раньше контейнера: tabs=%d field=%d", tabsAt, belowAt)
	}

	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("разобрать HTML формы: %v", err)
	}
	var findByAttr func(*html.Node, string, string) *html.Node
	findByAttr = func(node *html.Node, key, value string) *html.Node {
		for _, attr := range node.Attr {
			if attr.Key == key && attr.Val == value {
				return node
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if found := findByAttr(child, key, value); found != nil {
				return found
			}
		}
		return nil
	}
	tabsNode := findByAttr(doc, "data-tabs", "Страницы")
	belowNode := findByAttr(doc, "data-ob-el", "ПолеКомментарий")
	if tabsNode == nil || belowNode == nil {
		t.Fatalf("структура вкладок и поля под ними не разобрана: tabs=%v field=%v", tabsNode != nil, belowNode != nil)
	}
	for parent := belowNode.Parent; parent != nil; parent = parent.Parent {
		if parent == tabsNode {
			t.Fatal("поле под вкладками ошибочно вложено во внешний контейнер вкладок")
		}
	}
}

// ValueTable из реквизита формы идёт отдельной веткой production-шаблона, а не
// через метаданную табличную часть. Общий layout-контракт обязан применяться и
// к её внешнему блоку целиком: заголовку, таблице и кнопкам.
func TestManagedLayout_FormHandlerAppliesValueTableLayout(t *testing.T) {
	el := &metadata.FormElement{
		Kind:     metadata.FormElementTablePart,
		Name:     "ЭлементПодбор",
		DataPath: "Форма.Подбор",
		Width:    640,
		Height:   520,
	}
	ent := layoutTestEntity(el)
	ent.Forms[0].Attributes = []*metadata.FormAttribute{{
		Name:    "Подбор",
		TypeRef: "ValueTable",
		Columns: []*metadata.FormAttributeColumn{{Name: "Количество", TypeRef: "number"}},
	}}
	s, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})

	req := httptest.NewRequest("GET", "/ui/catalog/клиент/new", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("entity", "клиент")
	req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	s.form(rec, req)

	if rec.Code != 200 {
		t.Fatalf("форма не открылась: %d", rec.Code)
	}
	body := rec.Body.String()
	// Порядок атрибутов не значим: между data-ob-el и style законно встаёт
	// data-ob-el-path (#1543), поэтому проверяем их по отдельности.
	if !strings.Contains(body, `class="managed-vt-layout managed-vt-scroll" data-ob-el="ЭлементПодбор"`) {
		t.Errorf("layout ValueTable не применён к внешнему блоку:\n%s", body)
	}
	if !strings.Contains(body, `style="width:640px;max-width:100%;flex:0 0 auto;min-width:0;height:520px;"`) {
		t.Errorf("стиль раскладки ValueTable потерян:\n%s", body)
	}
	if !strings.Contains(body, `data-vt="Подбор"`) {
		t.Errorf("сама ValueTable пропала из карточки:\n%s", body)
	}
}

// ValueTable с заданной высотой: строки сверх высоты прокручиваются внутри
// блока (а не вылезают поверх соседних элементов), шапка колонок закреплена.
// Без высоты блок не прокручивается — таблица растёт по строкам, как раньше.
func TestManagedLayout_ValueTableHeightScrolls(t *testing.T) {
	for _, tc := range []struct {
		name       string
		height     int
		wantScroll bool
	}{
		{"высота 90", 90, true},
		{"высота 180", 180, true},
		{"недопустимая высота", -1, false},
		{"без высоты", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			el := &metadata.FormElement{
				Kind:     metadata.FormElementTablePart,
				Name:     "ЭлементИстория",
				DataPath: "Форма.История",
				Width:    640,
				Height:   tc.height,
			}
			ent := layoutTestEntity(el)
			ent.Forms[0].Attributes = []*metadata.FormAttribute{{
				Name:    "История",
				TypeRef: "ValueTable",
				Columns: []*metadata.FormAttributeColumn{{Name: "Номер", TypeRef: "string"}},
			}}
			s, ctx := newSubmitTestServer(t, []*metadata.Entity{ent})
			req := httptest.NewRequest("GET", "/ui/catalog/клиент/new", nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("entity", "клиент")
			req = req.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rctx))
			rec := httptest.NewRecorder()
			s.form(rec, req)
			if rec.Code != 200 {
				t.Fatalf("форма не открылась: %d", rec.Code)
			}
			body := rec.Body.String()
			anchor := managedAnchorNode(t, body, "ЭлементИстория")
			if anchor == nil {
				t.Fatal("ValueTable потеряла якорь элемента")
			}
			if path, _ := managedHTMLAttr(anchor, "data-ob-el-path"); path != "0" {
				t.Errorf("ValueTable потеряла динамический якорь: %q", path)
			}
			gotScroll := strings.Contains(body, `class="managed-vt-layout managed-vt-scroll" data-ob-el="ЭлементИстория"`)
			if gotScroll != tc.wantScroll {
				t.Errorf("прокрутка блока = %v, ждали %v:\n%s", gotScroll, tc.wantScroll, body)
			}
			for _, rule := range []string{
				".managed-vt-scroll{overflow-y:auto}",
				".managed-vt-scroll>.tp-table{overflow:visible;margin-bottom:0}",
				".managed-vt-scroll>.tp-table thead th{position:sticky;top:0;z-index:1}",
			} {
				if !strings.Contains(body, rule) {
					t.Errorf("в стиле формы нет правила %q", rule)
				}
			}
		})
	}
}

// Обратная совместимость дороже удобства: форма без новых ключей обязана
// рендериться ровно как раньше — без атрибута style на блоке поля.
func TestManagedLayout_NoKeysNoStyle(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:     metadata.FormElementField,
		Name:     "ПолеНаименование",
		DataPath: "Объект.Наименование",
	})
	if !strings.Contains(out, `<div class="form-group" data-ob-el="ПолеНаименование">`) {
		t.Errorf("разметка поля без раскладки изменилась:\n%s", out)
	}
}

// height растягивает сам ввод, а не пустое место под ним: внешний блок получает
// класс растяжки, а правило для него лежит в стиле managed-формы.
func TestManagedLayout_HeightStretchesControl(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:      metadata.FormElementField,
		Name:      "ПолеКомментарий",
		DataPath:  "Объект.Комментарий",
		Multiline: true,
		Height:    180,
	})
	if !strings.Contains(out, metadata.FormLayoutFillClass) {
		t.Errorf("блок с высотой не помечен классом растяжки:\n%s", out)
	}
	if !strings.Contains(out, "height:180px") {
		t.Errorf("высота не применена:\n%s", out)
	}
	if !strings.Contains(managedFormStyles(t), ".form-group."+metadata.FormLayoutFillClass) {
		t.Error("в стиле managed-формы нет правила растяжки — класс остался бы декоративным")
	}
}

// Составное поле растягивается в два шага: сначала строка select/input + кнопки,
// затем сам управляющий элемент внутри строки. Одного flex на непосредственном
// div недостаточно: align-items:center оставлял select/input однострочным.
func TestManagedLayout_HeightReachesCompositeControls(t *testing.T) {
	ent := &metadata.Entity{
		Name: "Клиент",
		Kind: metadata.KindCatalog,
		Fields: []metadata.Field{
			{Name: "Контрагент", Type: "reference:Контрагент", RefEntity: "Контрагент"},
			{Name: "Файл", Type: metadata.FieldTypeString},
		},
	}
	ent.Forms = []*metadata.FormModule{{
		Name:       "Форма",
		EntityName: ent.Name,
		Kind:       "object",
		LayoutKind: metadata.FormLayoutManaged,
		Elements: []*metadata.FormElement{
			{Kind: metadata.FormElementField, Name: "Ссылка", DataPath: "Объект.Контрагент", Height: 180},
			{Kind: metadata.FormElementField, Name: "Путь", DataPath: "Объект.Файл", Type: "file", Height: 180},
		},
	}}
	ctx := map[string]any{
		"Entity":     ent,
		"Form":       ent.Forms[0],
		"Values":     map[string]string{},
		"RefOptions": map[string]any{},
	}

	for _, el := range ent.Forms[0].Elements {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, "managed-element", map[string]any{"El": el, "Ctx": ctx}); err != nil {
			t.Fatalf("execute managed-element %s: %v", el.Name, err)
		}
		out := buf.String()
		if !strings.Contains(out, `class="managed-control-row"`) || !strings.Contains(out, `class="managed-fill-control"`) {
			t.Errorf("%s: составной control не помечен для растяжки:\n%s", el.Name, out)
		}
	}
	if !strings.Contains(managedFormStyles(t), ".managed-control-row>.managed-fill-control{height:100%;min-height:0}") {
		t.Error("стиль managed-формы не доводит высоту составной строки до select/input")
	}
}

// Auto-margin выравнивает блочный контейнер, но не inline-button. Layout живёт
// на обёртке с intrinsic width, а data-ob-* остаются на рабочей кнопке.
func TestManagedLayout_ButtonAlignmentUsesBlockWrapper(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:            metadata.FormElementButton,
		Name:            "КнопкаСправа",
		HorizontalAlign: "right",
		Handlers: map[metadata.FormEventType]string{
			metadata.FormEventOnClick: "КнопкаСправаНажатие",
		},
	})
	if !strings.Contains(out, `class="managed-btn-layout" data-ob-el="КнопкаСправа" style="margin-left:auto;"`) {
		t.Fatalf("halign применён не к блочной обёртке кнопки:\n%s", out)
	}
	if !strings.Contains(out, `class="btn btn-secondary managed-btn"`) ||
		!strings.Contains(out, `data-ob-fire-click="КнопкаСправа"`) {
		t.Fatalf("рабочие атрибуты потеряны при добавлении обёртки:\n%s", out)
	}
	if strings.Count(out, `data-ob-el="КнопкаСправа"`) != 1 {
		t.Fatalf("у кнопки должен быть один state-якорь на внешнем блоке:\n%s", out)
	}

	withoutLayout := renderLayoutElement(t, &metadata.FormElement{Kind: metadata.FormElementButton, Name: "Обычная"})
	if strings.Contains(withoutLayout, "managed-btn-layout") || !strings.Contains(withoutLayout, `managed-btn" data-ob-el="Обычная"`) {
		t.Fatalf("кнопка без layout получила новую обёртку:\n%s", withoutLayout)
	}
}

// Ширина обязана действовать и в горизонтальной группе: там flex-basis
// перебивает width, если рядом нет flex:0 0 auto.
func TestManagedLayout_WidthSurvivesHorizontalGroup(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:        metadata.FormElementGroupBox,
		Name:        "Группа",
		Orientation: "horizontal",
		Children: []*metadata.FormElement{{
			Kind:     metadata.FormElementField,
			Name:     "ПолеНаименование",
			DataPath: "Объект.Наименование",
			Width:    120,
		}},
	})
	if !strings.Contains(out, "width:120px;max-width:100%;flex:0 0 auto;min-width:0") {
		t.Errorf("в горизонтальной группе ширину съест flex-basis:\n%s", out)
	}
}

func TestManagedLayout_StretchSurvivesHorizontalGroup(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:        metadata.FormElementGroupBox,
		Name:        "Группа",
		Orientation: "horizontal",
		Children: []*metadata.FormElement{{
			Kind:            metadata.FormElementField,
			Name:            "ПолеНаименование",
			DataPath:        "Объект.Наименование",
			HorizontalAlign: "stretch",
		}},
	})
	if !strings.Contains(out, "width:100%;flex:1 1 100%;min-width:0") {
		t.Errorf("stretch не перебил flex-basis горизонтальной группы:\n%s", out)
	}
}

// Остальные виды элементов: раскладка объявлена общей, значит и работать обязана
// у всех, а не у одного ПолеВвода — иначе это та же заявка следующей строкой.
func TestManagedLayout_AppliesToEveryKind(t *testing.T) {
	cases := []struct {
		name string
		el   *metadata.FormElement
		want string
	}{
		{"группа", &metadata.FormElement{Kind: metadata.FormElementGroupBox, Name: "Группа", Width: 400}, "width:400px"},
		{"страницы", &metadata.FormElement{Kind: metadata.FormElementPages, Name: "Страницы", Width: 500}, "width:500px"},
		{"флажок", &metadata.FormElement{Kind: metadata.FormElementCheckbox, Name: "Флажок", DataPath: "Объект.Комментарий", HorizontalAlign: "right"}, "margin-left:auto"},
		{"надпись", &metadata.FormElement{Kind: metadata.FormElementLabel, Name: "Надпись", Width: 300}, "width:300px"},
		{"кнопка", &metadata.FormElement{Kind: metadata.FormElementButton, Name: "Кнопка", Width: 160}, "width:160px"},
		{"поле даты", &metadata.FormElement{Kind: metadata.FormElementDatePicker, Name: "Дата", DataPath: "Объект.Комментарий", Width: 140}, "width:140px"},
		{"переключатель", &metadata.FormElement{Kind: metadata.FormElementSwitch, Name: "Выбор", DataPath: "Объект.Комментарий", VerticalAlign: "bottom"}, "align-self:flex-end"},
		{"поле кода", &metadata.FormElement{Kind: metadata.FormElementCodeField, Name: "Код", DataPath: "Объект.Комментарий", Width: 700}, "width:700px"},
		{"поле списка", &metadata.FormElement{Kind: metadata.FormElementInputList, Name: "Список", DataPath: "Объект.Комментарий", Width: 240}, "width:240px"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := renderLayoutElement(t, c.el)
			if !strings.Contains(out, c.want) {
				t.Errorf("раскладка не применена (%s не найдено):\n%s", c.want, out)
			}
		})
	}
}

// У ПолеКартинки width/height ограничивают саму картинку — так было до общего
// контракта, и переезд на «размер блока» перестроил бы готовые формы.
func TestManagedLayout_PictureKeepsOwnSizeSemantics(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:            metadata.FormElementPicture,
		Name:            "Логотип",
		Picture:         "logo.png",
		Width:           64,
		Height:          64,
		HorizontalAlign: "center",
	})
	if !strings.Contains(out, "max-width:64px;max-height:64px") {
		t.Errorf("размер картинки перестал быть размером картинки:\n%s", out)
	}
	if !strings.Contains(out, `class="form-picture" style="margin-left:auto;margin-right:auto;"`) {
		t.Errorf("выравнивание картинки не применено:\n%s", out)
	}
}

func TestManagedLayout_PictureStretchUsesWrapper(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:            metadata.FormElementPicture,
		Name:            "Логотип",
		Picture:         "logo.png",
		Width:           64,
		Height:          64,
		HorizontalAlign: "stretch",
	})
	if !strings.Contains(out, `class="form-picture" style="width:100%;flex:1 1 100%;min-width:0;"`) {
		t.Errorf("stretch не применён к обёртке картинки:\n%s", out)
	}
	if !strings.Contains(out, "max-width:64px;max-height:64px") {
		t.Errorf("stretch обёртки изменил max-size семантику картинки:\n%s", out)
	}
}

// Картинка сохраняет собственную семантику размеров, но не вправе обходить
// общий потолок: check предупреждает, а production-рендер значение игнорирует.
func TestManagedLayout_PictureRejectsOutOfRangeSize(t *testing.T) {
	out := renderLayoutElement(t, &metadata.FormElement{
		Kind:    metadata.FormElementPicture,
		Name:    "Логотип",
		Picture: "logo.png",
		Width:   metadata.FormLayoutMaxSize + 1,
		Height:  -10,
	})
	if !strings.Contains(out, "max-width:100px;max-height:100px") {
		t.Errorf("мусорный размер картинки не отброшен общим нормализатором:\n%s", out)
	}
	if strings.Contains(out, "4001px") || strings.Contains(out, "-10px") {
		t.Errorf("сырой размер картинки попал в HTML:\n%s", out)
	}
}

// Табличная часть: height перебивает высоту сетки, посчитанную по числу строк.
func TestManagedLayout_TablePartHeightOverridesRowGuess(t *testing.T) {
	ent := &metadata.Entity{
		Name: "Заказ",
		Kind: metadata.KindDocument,
		Fields: []metadata.Field{
			{Name: "Номер", Type: metadata.FieldTypeString},
		},
		TableParts: []metadata.TablePart{{
			Name:   "Товары",
			Fields: []metadata.Field{{Name: "Количество", Type: metadata.FieldTypeNumber}},
		}},
	}
	el := &metadata.FormElement{
		Kind:     metadata.FormElementTablePart,
		Name:     "Товары",
		DataPath: "Объект.Товары",
		Height:   520,
	}
	var buf bytes.Buffer
	ctx := map[string]any{
		"Entity":        ent,
		"Values":        map[string]string{},
		"RefOptions":    map[string]any{},
		"EnumOptions":   map[string]any{},
		"TablePartRows": map[string][]map[string]any{},
		"TPRefOptions":  map[string]any{},
		"TPEnumLabels":  map[string]any{},
		"CanWrite":      true,
	}
	if err := tmpl.ExecuteTemplate(&buf, "managed-element", map[string]any{"El": el, "Ctx": ctx}); err != nil {
		t.Fatalf("execute managed-element: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "height:520px") {
		t.Errorf("высота табличной части не применена:\n%s", out)
	}
	if strings.Contains(out, "height:200px") {
		t.Errorf("высота по числу строк осталась вместо заданной:\n%s", out)
	}
}

// renderLayoutElement рендерит элемент production-шаблоном managed-формы.
func renderLayoutElement(t *testing.T, el *metadata.FormElement) string {
	t.Helper()
	ent := layoutTestEntity(el)
	ctx := map[string]any{
		"Entity":        ent,
		"Form":          ent.Forms[0],
		"Values":        map[string]string{},
		"RefOptions":    map[string]any{},
		"EnumOptions":   map[string]any{},
		"ChoiceOptions": map[string]any{},
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "managed-element", map[string]any{"El": el, "Ctx": ctx}); err != nil {
		t.Fatalf("execute managed-element: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "ZgotmplZ") {
		t.Fatalf("стиль вырезан контекстным экранированием:\n%s", out)
	}
	return out
}

// managedFormStyles — CSS страницы управляемой формы (для проверки правил,
// которые нельзя выразить inline-стилем).
func managedFormStyles(t *testing.T) string {
	t.Helper()
	return tplManagedForm
}

// firstFormGroup вырезает окрестности первого блока поля — чтобы сообщение об
// ошибке не печатало страницу целиком.
func firstFormGroup(body string) string {
	i := strings.Index(body, `class="form-group`)
	if i < 0 {
		return body
	}
	end := i + 400
	if end > len(body) {
		end = len(body)
	}
	return body[i:end]
}
