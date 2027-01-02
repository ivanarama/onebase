package metadata

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

// FormEventType represents types of form events (1C-style)
type FormEventType string

const (
	FormEventOnOpen         FormEventType = "ПриОткрытии"        // OnOpen (client-side, after render)
	FormEventOnReadAtServer FormEventType = "ПриЧтенииНаСервере" // OnReadAtServer (server-side, before render → может запретить чтение)
	FormEventBeforeWrite    FormEventType = "ПередЗаписью"       // BeforeWrite
	FormEventOnWrite        FormEventType = "ПриЗаписи"          // OnWrite
	FormEventAfterWrite     FormEventType = "ПослеЗаписи"        // AfterWrite
	FormEventBeforeClose    FormEventType = "ПередЗакрытием"     // BeforeClose
	FormEventOnClose        FormEventType = "ПриЗакрытии"        // OnClose
	FormEventOnActivate     FormEventType = "ПриАктивации"       // OnActivate
	FormEventItemChoice     FormEventType = "ОбработкаВыбора"    // ItemChoice
	FormEventStartChoice    FormEventType = "НачалоВыбора"       // StartChoice
	FormEventOnChange       FormEventType = "ПриИзменении"       // OnChange
	FormEventOnCreate       FormEventType = "ПриСоздании"        // OnCreate
	FormEventBeforeDelete   FormEventType = "ПередУдалением"     // BeforeDelete
	FormEventOnDelete       FormEventType = "ПриУдалении"        // OnDelete
	FormEventAfterDelete    FormEventType = "ПослеУдаления"      // AfterDelete
	// События для табличных частей (замечание #15): даём YAML-конфигу
	// возможность их объявлять. UI дёргает их generic-маршрутом через
	// handleManagedFormEvent (resolveHandlerProc + interp.Run) — кастомные
	// триггеры (auto-fill цены при добавлении/удалении строки и т.п.)
	// реализуются в конфиге пользователя.
	FormEventOnRowAdded     FormEventType = "ПриДобавленииСтроки"  // OnRowAdded
	FormEventOnRowChanged   FormEventType = "ПриИзмененииСтроки"   // OnRowChanged
	FormEventOnRowDeleted   FormEventType = "ПриУдаленииСтроки"    // OnRowDeleted
	FormEventOnRowActivated FormEventType = "ПриАктивизацииСтроки" // OnRowActivated
	// События, добавленные для управляемых форм (план 37). Используются
	// конвертером 1С и редактором; интерпретатор вызывает их по той же
	// generic-схеме что и существующие row-события.
	FormEventOnClick         FormEventType = "Нажатие"                // OnClick
	FormEventBeforeRowAdd    FormEventType = "ПередДобавлениемСтроки" // BeforeAddRow
	FormEventAfterRowAdd     FormEventType = "ПослеДобавленияСтроки"  // AfterAddRow
	FormEventBeforeRowDelete FormEventType = "ПередУдалениемСтроки"   // BeforeDeleteRow
	FormEventStartListChoice FormEventType = "НачалоВыбораИзСписка"   // StartListChoice
	FormEventAutoComplete    FormEventType = "АвтоПодбор"             // AutoComplete
	FormEventExecuteCommand  FormEventType = "ВыполнитьКоманду"       // Command
	// Выбор — вторая фаза диалога подбора (план 46): обработчик кнопки
	// показывает диалог через билтин ПоказатьПодбор (фаза 1, событие Нажатие),
	// а результат пользователь возвращает событием Выбор с переменной
	// ПодборРезультат. Generic: годится для любого диалога мультивыбора.
	FormEventOnChoice FormEventType = "Выбор" // OnChoice
	// Поиск — та же фаза 1 диалога подбора, вызванная повторно из уже открытого
	// окна (план 46). Строка поиска диалога фильтрует то, что уже приехало на
	// клиент; когда строк больше окна выдачи или часть колонок под маской ПДн
	// (план 88), фильтровать нечего — искать обязан сервер. Обработчик получает
	// набранный текст в переменной ПодборЗапрос и снова зовёт ПоказатьПодбор;
	// клиент заменяет строки в открытом окне, не открывая второго.
	FormEventOnSearch FormEventType = "Поиск" // OnSearch
	// Ответ — вторая фаза диалога вопроса (#1528): обработчик показывает
	// вопрос билтином ПоказатьВопрос (фаза 1, например Нажатие), ответ
	// пользователя приезжает событием Ответ с переменной ВопросОтвет.
	FormEventOnAnswer FormEventType = "Ответ" // OnAnswer
	// ПередПроведением — проверка перед проведением документа стандартными
	// «Провести» и «Провести и закрыть» управляемой формы, как ПередЗаписью
	// обычной формы 1С в режиме проведения. Обработчик вправе задать вопрос
	// (ПоказатьВопрос): ответ возвращается тем же событием в ВопросОтвет. Отказ
	// отменяет проведение; без отказа и без вопроса браузер проводит документ
	// как обычно.
	FormEventBeforePost FormEventType = "ПередПроведением" // BeforePost
	// ПриСменеСтраницы — пользователь открыл другую страницу набора
	// СтраницыФормы (ПриСменеСтраницы панели 1С). Имя открытой страницы —
	// переменная ТекущаяСтраница; сервер принимает только страницу этого же
	// набора.
	FormEventOnPageChange FormEventType = "ПриСменеСтраницы" // OnCurrentPageChange
)

var knownFormEventTypes = map[FormEventType]bool{
	FormEventOnOpen: true, FormEventOnReadAtServer: true,
	FormEventBeforeWrite: true, FormEventOnWrite: true, FormEventAfterWrite: true,
	FormEventBeforeClose: true, FormEventOnClose: true, FormEventOnActivate: true,
	FormEventItemChoice: true, FormEventStartChoice: true, FormEventOnChange: true,
	FormEventOnCreate: true, FormEventBeforeDelete: true, FormEventOnDelete: true,
	FormEventAfterDelete: true, FormEventOnRowAdded: true, FormEventOnRowChanged: true,
	FormEventOnRowDeleted: true, FormEventOnRowActivated: true, FormEventOnClick: true,
	FormEventBeforeRowAdd: true, FormEventAfterRowAdd: true,
	FormEventBeforeRowDelete: true, FormEventStartListChoice: true,
	FormEventAutoComplete: true, FormEventExecuteCommand: true, FormEventOnChoice: true,
	FormEventOnSearch:     true,
	FormEventOnAnswer:     true,
	FormEventOnPageChange: true,
	FormEventBeforePost:   true,
}

// formTablePartContextVars — имена, которые платформа инжектирует в обработчик
// события табличной части (и её колонки). Единственный источник значений —
// internal/ui/processor_form_event_context.go; здесь лежит только словарь имён,
// потому что он нужен и проверке конфигураций: без него `onebase check` ругался
// бы на документированный `ТекущаяСтрока` как на опечатку.
//
// Совпадение с рантаймом сторожит тест TestFormTablePartContextVars_СходитсяС
// Рантаймом в internal/ui: разъехавшийся словарь даёт либо ложное
// предупреждение, либо пропущенную опечатку.
var formTablePartContextVars = []string{
	"ИмяТабличнойЧасти", "ТекущаяТабличнаяЧасть", "TablePartName",
	"ВыделенныеСтроки", "SelectedRows",
	"ИндексСтроки", "НомерСтроки", "RowIndex", "RowNumber",
	"ТекущаяСтрока", "CurrentRow",
	"ТекущаяКолонка", "ИмяКолонки", "CurrentColumn", "ColumnName",
	"ИндексКолонки", "ColumnIndex",
}

// FormTablePartContextVars возвращает копию словаря имён контекста события
// табличной части.
func FormTablePartContextVars() []string {
	out := make([]string, len(formTablePartContextVars))
	copy(out, formTablePartContextVars)
	return out
}

// IsKnownFormEventType reports whether event is part of the platform event
// vocabulary. Procedure names and YAML keys outside this allow-list remain
// ordinary helpers and must never become remotely invokable form handlers.
func IsKnownFormEventType(event FormEventType) bool {
	return knownFormEventTypes[event]
}

// FormElementType represents types of form elements
type FormElementType string

const (
	FormElementField      FormElementType = "ПолеВвода"      // InputField
	FormElementLabel      FormElementType = "Надпись"        // Label
	FormElementButton     FormElementType = "Кнопка"         // Button
	FormElementTable      FormElementType = "Таблица"        // Table
	FormElementGroupBox   FormElementType = "ГруппаФормы"    // FormGroup
	FormElementPage       FormElementType = "Страница"       // Page
	FormElementPages      FormElementType = "СтраницыФормы"  // FormPages
	FormElementCheckbox   FormElementType = "Флажок"         // Checkbox
	FormElementSwitch     FormElementType = "Переключатель"  // Switch
	FormElementInputList  FormElementType = "ПолеСписка"     // InputList
	FormElementDatePicker FormElementType = "ПолеДаты"       // DateField
	FormElementFormField  FormElementType = "ПолеФормы"      // FormField
	FormElementTablePart  FormElementType = "ТабличнаяЧасть" // TablePart
	// Управляемые формы (план 37): дополнения для покрытия XML 1С и UI-редактора.
	FormElementColumn           FormElementType = "Колонка"         // Column (Table inner)
	FormElementCommandBar       FormElementType = "КоманднаяПанель" // CommandBar
	FormElementPicture          FormElementType = "ПолеКартинки"    // PictureField
	FormElementCommandBarButton FormElementType = "КнопкаКП"        // CommandBar Button
	// ПолеКода — многострочный редактор с подсветкой синтаксиса. Нужен там, где
	// пользователь правит не текст, а код или структурированные данные: правила
	// обмена, шаблоны, запросы, JSON/XML-настройки. Отличается от Multiline
	// (обычная textarea) подсветкой, номерами строк и моноширинным вводом.
	FormElementCodeField FormElementType = "ПолеКода" // CodeField
)

// knownFormElementTypes — множество поддерживаемых движком видов элементов формы.
// Держится рядом с константами FormElementType: добавляя новый вид, впиши его
// сюда, иначе configcheck пометит его как неизвестный (см. CheckFormElementKind).
var knownFormElementTypes = map[FormElementType]bool{
	FormElementField: true, FormElementLabel: true, FormElementButton: true,
	FormElementTable: true, FormElementGroupBox: true, FormElementPage: true,
	FormElementPages: true, FormElementCheckbox: true, FormElementSwitch: true,
	FormElementInputList: true, FormElementDatePicker: true, FormElementFormField: true,
	FormElementTablePart: true, FormElementColumn: true, FormElementCommandBar: true,
	FormElementPicture: true, FormElementCommandBarButton: true,
	FormElementCodeField: true,
}

// IsKnownFormElementType сообщает, поддерживается ли вид элемента формы движком.
// Пустой kind считается известным (контейнер/дефолт проверяется отдельно).
// Нужна, чтобы ловить выдуманные виды (напр. «ПолеИзображения», «ПолеФайла») ещё
// на onebase check, а не показывать «рендеринг не реализован» уже в форме.
func IsKnownFormElementType(k FormElementType) bool {
	return k == "" || knownFormElementTypes[k]
}

// KnownFormElementTypes возвращает отсортированный список поддерживаемых видов —
// для подсказок в ошибках check и в промпте каркас-генератора.
func KnownFormElementTypes() []FormElementType {
	out := make([]FormElementType, 0, len(knownFormElementTypes))
	for k := range knownFormElementTypes {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Layout kinds of a form module. Пустая строка трактуется как "autogen"
// ради backward-compat — все ранее загруженные .form.os формы остаются
// в авто-генерируемом представлении.
const (
	FormLayoutAutogen = "autogen"
	FormLayoutManaged = "managed"
)

// FormElement represents a single form element (field, button, etc.)
type FormElement struct {
	ID   string          `yaml:"id,omitempty"`
	Name string          `yaml:"name,omitempty"`
	Kind FormElementType `yaml:"kind,omitempty"`
	// Title — legacy строковый заголовок. В managed-формах используется
	// TitleMap (поле yaml:"title"); это поле не сериализуется в YAML
	// (тег "-"), и заполняется ToFormModule из TitleMap.Get("ru") как
	// fallback для legacy-рендерера.
	Title     string                   `yaml:"-"`
	FieldName string                   `yaml:"field,omitempty"`
	TablePart string                   `yaml:"table_part,omitempty"`
	Visible   bool                     `yaml:"visible,omitempty"`
	Enabled   bool                     `yaml:"enabled,omitempty"`
	Required  bool                     `yaml:"required,omitempty"`
	Handlers  map[FormEventType]string `yaml:"events,omitempty"`
	Props     map[string]any           `yaml:"props,omitempty"`
	Children  []*FormElement           `yaml:"children,omitempty"`
	Columns   []*FormElement           `yaml:"columns,omitempty"` // план 183: колонки ТЧ с отбором

	// Поля, добавленные планом 37. Все опциональны; YAML-загрузчик
	// заполняет их при чтении managed-формы, конвертер 1С использует
	// для round-trip, рендерер — для отрисовки HTML.
	OriginalID      string            `yaml:"original_id,omitempty"`    // id из Form.xml для round-trip
	TitleMap        map[string]string `yaml:"title,omitempty"`          // локализованный заголовок (ru, en, ...) — основной источник в managed-YAML
	DataPath        string            `yaml:"data_path,omitempty"`      // "Объект.Контрагент", "Список.Цена"
	Picture         string            `yaml:"picture,omitempty"`        // "_resources/.../Picture.png" или "stdpic:Post"
	ValuesPicture   string            `yaml:"values_picture,omitempty"` // палитра выбора (для PictureField/InputField)
	Width           int               `yaml:"width,omitempty"`          // ширина в пикселях
	Height          int               `yaml:"height,omitempty"`         // высота
	HorizontalAlign string            `yaml:"halign,omitempty"`         // left|center|right|stretch
	VerticalAlign   string            `yaml:"valign,omitempty"`         // top|center|bottom
	Orientation     string            `yaml:"orientation,omitempty"`    // vertical|horizontal для контейнеров
	EqualColumns    bool              `yaml:"equal_columns,omitempty"`  // равная ширина детей горизонтальной ГруппаФормы
	// ScrollX — горизонтальная группа не переносит содержимое на вторую строку,
	// а прокручивается. Нужна ряду кнопок: перенос рвёт панель действий пополам,
	// и половина кнопок читается как отдельный блок. По умолчанию перенос, как
	// было.
	ScrollX    bool   `yaml:"scroll_x,omitempty"`
	Background string `yaml:"background,omitempty"` // фон: ГруппаФормы (#1547), СтраницыФормы (весь набор с полосой закладок), Кнопка; цвет проверяет csssafe.Color
	// TitleColor / TitleBold — у kind: Страница: цвет и жирность заголовка её
	// закладки; цвет — и у нижней черты активной закладки. TabTitlesBold — у
	// СтраницыФормы: все заголовки набора жирные и крупнее (15px). Цвет
	// проверяет csssafe.Color, недопустимый игнорируется.
	TitleColor    string `yaml:"title_color,omitempty"`
	TitleBold     bool   `yaml:"title_bold,omitempty"`
	TabTitlesBold bool   `yaml:"tab_titles_bold,omitempty"`
	// HeaderBackground / HeaderBorderColor — фон и цвет границы шапки таблицы
	// ТабличнаяЧасть: на цветном фоне формы шапка иначе сливается со строками.
	// Цвета проверяет csssafe.Color.
	HeaderBackground  string `yaml:"header_background,omitempty"`
	HeaderBorderColor string `yaml:"header_border_color,omitempty"`
	ReadOnly          bool   `yaml:"readonly,omitempty"` // только чтение
	// EditableAdminOnly — поле редактирует только администратор, остальным оно
	// нередактируемо всегда. В отличие от ReadOnlyWhen условие тут не от данных
	// записи, а от того, кто смотрит, поэтому вычисляется на сервере при
	// отрисовке и при каждом ответе события — и там же, на сервере, отбрасывается
	// присланное значение: иначе запрет держался бы на разметке.
	EditableAdminOnly bool `yaml:"editable_admin_only,omitempty"`
	// Primary — кнопка основного действия формы: рисуется акцентным стилем.
	// Нужна формам, где штатный ряд «Записать / ОК / Закрыть» скрыт и
	// единственное действие объявлено своей кнопкой — без акцента она теряется
	// среди вспомогательных.
	Primary bool `yaml:"primary,omitempty"`
	// ReadOnlyWhen / HiddenWhen — условия по полям ЗАПИСИ (выражение того же
	// языка, что `when` условного оформления): элемент становится нередактируемым
	// либо вовсе не показывается, пока условие истинно. Нужны там, где запрет
	// живёт в бизнес-логике: без них форма показывает поле активным, а отказ
	// прилетает исключением уже при записи.
	//
	// Оба каскадят на потомков контейнера, как и постоянный ReadOnly (#1184).
	// Складывается это по «ИЛИ»: ложное условие предка не отпирает потомка с
	// собственным ReadOnly.
	// TextBold — жирное значение поля (ПолеВвода, ПолеДаты) или текст
	// надписи: выделить главное на форме — имя клиента в заявке. Подпись поля
	// остаётся обычной.
	TextBold bool `yaml:"text_bold,omitempty"`

	// LabelColor задаёт цвет подписи элемента ПолеВвода.
	LabelColor   string `yaml:"label_color,omitempty"`
	ReadOnlyWhen string `yaml:"readonly_when,omitempty"`
	HiddenWhen   string `yaml:"hidden_when,omitempty"`
	// TitleFrom — у колонки табличной части (kind: Колонка): имя реквизита
	// формы или шапки объекта, строковое значение которого заменяет заголовок
	// колонки, пока оно не пусто. Обновляется и после событий формы — аналог
	// Колонка.ТекстШапки 1С: шапка «1 пн … 31 ср» под выбранный месяц.
	TitleFrom string `yaml:"title_from,omitempty"`
	UseGrid   bool   `yaml:"use_grid,omitempty"` // (устар.) SlickGrid теперь включён по умолчанию
	NoGrid    bool   `yaml:"no_grid,omitempty"`  // отключить SlickGrid у ТЧ (вернуть простую таблицу)
	AutoSum   bool   `yaml:"auto_sum,omitempty"` // ТЧ: авто Сумма = Количество × Цена по именам колонок — opt-in (#215.1)
	Hint      string `yaml:"hint,omitempty"`     // всплывающая подсказка
	Mask      string `yaml:"mask,omitempty"`     // регулярное выражение проверки (HTML pattern), НЕ шаблон ввода
	// InputMask — настоящая маска ввода: заполнители подставляются по мере
	// набора, разделители ставятся сами (#763, п. 3). Отдельный ключ, потому что
	// `mask` — это regexp, и переиспользовать его под шаблон значило бы сломать
	// уже написанные проверки. Заполнители: 0 — цифра, X — буква, * — цифра или
	// буква; остальные символы литеральные.
	InputMask string `yaml:"input_mask,omitempty"`
	AccessKey string `yaml:"accesskey,omitempty"` // HTML accesskey для браузерной активации (Alt/Option+клавиша)
	HotKey    string `yaml:"hotkey,omitempty"`    // runtime shortcut для кнопок формы (F2/F4/F7/F8/F9/F10)
	Multiline bool   `yaml:"multiline,omitempty"` // обычное поле ввода рендерится как textarea
	// ChoiceContext — что вызывающая форма передаёт в подбор: «имя параметра» →
	// «путь к значению на форме» (Объект.Филиал, реквизит формы). Аналог
	// параметров выбора в 1С: форма выбора и область просмотра в ней обязаны
	// знать, ДЛЯ ЧЕГО выбирают, — памятка по направлению у филиалов разная.
	ChoiceContext map[string]string `yaml:"choice_context,omitempty"`
	// Language — язык подсветки для kind: ПолеКода. Пусто → plaintext.
	// Значения совпадают с идентификаторами языков редактора: bsl, sql, json,
	// xml, yaml, markdown, javascript, plaintext.
	Language string `yaml:"language,omitempty"`
	// Format/DisplayFormat распознаются, но для kind: ПолеДаты НЕ применяются в
	// рантайме: нативный <input type=date> показывает дату по локали браузера, а
	// значение всегда ISO (issue #219). Поля заведены, чтобы onebase check мог
	// явно предупредить об этом, а не молча проглатывать неизвестный ключ.
	Format        string `yaml:"format,omitempty"`
	DisplayFormat string `yaml:"display_format,omitempty"`
	Type          string `yaml:"type,omitempty"`   // "file" для файлового поля, и т.п.
	Choice        bool   `yaml:"choice,omitempty"` // включена кнопка выбора у InputField
	// ChoiceFolders — разрешить выбирать ГРУППЫ иерархического справочника
	// (1С: ВыборГруппИЭлементов). Подбор ссылочного поля всегда исключает папки,
	// и для справочника, где значение по смыслу является группой, поле
	// оказывается невыбираемым: список пуст, а уже записанное значение платформа
	// считает недопустимым. Так ведёт себя населённый пункт адресного
	// классификатора — у города есть улицы, поэтому он группа.
	ChoiceFolders bool `yaml:"choice_folders,omitempty"`
	// ChoiceDropdown — разворачивать ли варианты прямо в выпадающем списке
	// ссылочного поля. По умолчанию да: <select> получает предзагруженную
	// страницу, и мелкий справочник выбирается одним кликом.
	//
	// `choice_dropdown: false` оставляет в списке плейсхолдер и текущее значение,
	// а выбор уходит в форму подбора. Это нужно там, где предзагруженная страница
	// вводит в заблуждение: у большого справочника она показывает произвольные
	// первые N записей, и оператор выбирает из них, не подозревая, что видит не
	// весь список. Указатель отличает явное false от отсутствующего ключа.
	ChoiceDropdown *bool `yaml:"choice_dropdown,omitempty"`
	// ReferencePage opens a custom page with the selected reference UUID in ?ref= instead of its card.
	ReferencePage string `yaml:"reference_page,omitempty"`
	// RefCardButton — показывать ли у ЭТОГО ссылочного поля кнопку «Открыть
	// карточку» (🔍). Явное значение у поля сильнее обоих ключей формы
	// (ref_card_button и ref_card_button_admin_only) в обе стороны: может и
	// выключить кнопку при включённой форме, и показать её всем при выключенной
	// или «только администратору» (#1876). nil — решает форма.
	RefCardButton *bool `yaml:"ref_card_button,omitempty"`
	// ChoiceFilter ограничивает варианты ссылочного поля декларативными
	// условиями. Браузер передаёт только значения объявленных источников, а
	// сервер восстанавливает Field/Op из этих метаданных; SQL-фрагменты в
	// контракт не входят. Порядок условий сохраняется для стабильного YAML
	// round-trip, семантика списка — AND.
	ChoiceFilter []FormChoiceCondition `yaml:"choice_filter,omitempty"`
	// Choices — декларативный список значений для выбора (аналог 1С СписокВыбора).
	// Задаётся в .form.yaml на элементе kind: ПолеСписка; рендерер показывает
	// <select> с этими значениями, а выбор дёргает событие ПриИзменении.
	Choices    []FormChoice `yaml:"choices,omitempty"`
	UnknownXML []byte       `yaml:"unknown_xml,omitempty"` // экзотический XML, сохраняется как есть

	// Набор значений Переключателя/ПолеСписка (план 71b, batch C1). Options —
	// явный список значение→представление; для enum-поля рантайм берёт значения
	// из перечисления автоматически и Options можно не задавать. View управляет
	// представлением: "radio" (по умолчанию) или "select".
	Options []FormOption `yaml:"options,omitempty"`
	View    string       `yaml:"view,omitempty"`

	// VirtualColumns — колонки табличной части, которые показываются, но не
	// хранятся: реквизит по ссылке из строки (Клиент.Код). До них состав колонок
	// ТЧ был жёстко равен её собственным реквизитам, и «показать рядом код
	// клиента» закрывалось лишним реквизитом в схеме плюс ручным кодом в каждой
	// форме (#845).
	//
	// Ключ намеренно не `columns`: тот занят таблицей значений
	// (FormAttributeColumn). Дочерний элемент kind: ПолеВвода тоже не подошёл —
	// такая колонка выглядела бы редактируемой, а редактировать нечего.
	VirtualColumns []FormVirtualColumn `yaml:"virtual_columns,omitempty"`

	// DeadlineWarn — поле-срок: значение («ЧЧ:ММ» сегодня или дата со временем)
	// подсвечивается по часам браузера — меньше DeadlineWarn минут до срока
	// жёлтым, срок прошёл — красным.
	DeadlineWarn int `yaml:"deadline_warn,omitempty"`

	// HintInline — hint печатается текстом под полем, как раньше; по умолчанию
	// подсказка всплывающая: значок ⓘ у подписи и title.
	HintInline bool `yaml:"hint_inline,omitempty"`
	// Conceal hides a string object field until a successful trusted event
	// explicitly assigns its boolean form controller (optionally НЕ/NOT).
	// Disclosure is session/form/object-bound server state, never browser input.
	Conceal    bool   `yaml:"conceal,omitempty"`
	RevealWhen string `yaml:"reveal_when,omitempty"`
}

// FormChoiceOperator — закрытый набор операторов choice_filter v1.
type FormChoiceOperator string

const (
	FormChoiceOpEqual       FormChoiceOperator = "eq"
	FormChoiceOpInHierarchy FormChoiceOperator = "in_hierarchy"
	// FormChoiceOpEqualOrEmpty — «равно значению источника ИЛИ реквизит пуст».
	// Так 1С отбирает общие записи вместе со своими: запись без филиала
	// доступна любому филиалу, а отбор «Филиал = филиал документа» её прятал.
	// Пустой источник оставляет только записи с пустым реквизитом — как
	// список отбора 1С из одной пустой ссылки.
	FormChoiceOpEqualOrEmpty FormChoiceOperator = "eq_or_empty"
	// FormChoiceOpNotInHierarchy — точное дополнение in_hierarchy для того же
	// поля и источника (#1821): запись проходит, если значение поля НЕ лежит в
	// поддереве X (X включительно). Пустое значение поля проходит — оно ни в
	// каком поддереве не лежит. Пустой, несуществующий или закрытый источник
	// даёт пустую выдачу: «всё, кроме невидимой ветки» раскрыло бы её состав.
	FormChoiceOpNotInHierarchy FormChoiceOperator = "not_in_hierarchy"
)

// FormChoiceParentField — служебное поле choice_filter иерархического
// справочника: ссылка записи на родителя в том же справочнике (#1819). К нему
// применимы операторы ссылочного реквизита: `eq X` — непосредственные дети X,
// `in_hierarchy X` — записи, чей родитель лежит в поддереве X (сама X
// включена), то есть записи строго внутри X. У корневых записей родителя нет —
// они не проходят ни eq, ни in_hierarchy. `not_in_hierarchy X` — дополнение
// in_hierarchy: всё, что не строго внутри X, включая корневые записи и саму X.
const FormChoiceParentField = "parent_id"

// FormChoiceRootField — служебный булев признак корня иерархического
// справочника (#1823). При отсутствии одноимённого реквизита это условие
// по parent_id; объявленный реквизит сохраняет свой прежний смысл.
const FormChoiceRootField = "is_root"

// FormChoiceParentFieldOf — parent_id как ссылочный реквизит справочника на
// самого себя; nil, если справочник не иерархический.
func FormChoiceParentFieldOf(entity *Entity) *Field {
	if entity == nil || entity.Kind != KindCatalog || !entity.Hierarchical {
		return nil
	}
	return &Field{Name: FormChoiceParentField, Type: FieldType("reference:" + entity.Name), RefEntity: entity.Name}
}

// FormChoiceCondition описывает одно серверно проверяемое условие подбора.
// Ровно одно из From, Value и Ref обязательно.
//
// Value — литерал из конфигурации, boolean: служебные поля is_folder/is_root и булев
// реквизит справочника («только немуниципальные адреса»). Указатель отличает
// явное false от отсутствующего литерала. Литералов других типов в контракте
// нет сознательно: строка или число рядом с колонкой — это уже отбор, который
// пишется в конфигурации запросом, а не грамматикой подбора.
//
// From — путь к значению на форме: `Объект.<Поле>` / `Форма.<Поле>` (v1) либо
// `Объект.<Поле>.<Реквизит>` / `Форма.<Поле>.<Реквизит>` — ровно один переход
// по ссылке (план 183, срез B1). Разбирается через ParseFormChoiceSource.
// Конец такого пути — ссылочный реквизит либо, для строкового Field и eq,
// строковый: дом адресного классификатора хранит ИД улицы в ВладелецКод.
//
// Ref — постоянная ссылка: UUID записи справочника, на который ссылается Field
// (для parent_id — самого справочника), литералом в метаданных формы (#1820).
// Условие от выбора пользователя не зависит: «только из папки Рабочие». Браузер
// значение не присылает. Пустой, нулевой и неразбираемый UUID отклоняет
// onebase check. Если записи с таким UUID нет или пользователь её не видит,
// подбор пуст при любом операторе (fail-closed): иначе пропавшая папка
// раскрыла бы весь справочник.
//
// Query — условие запросом вместо field/op (как filter[].query у формы списка,
// #2181): допустимы только записи из первой колонки результата — ссылки или
// строки с UUID. Правило «какие товарные группы есть в соответствии объектов
// 1С для базы филиала» одним реквизитом не выражается. Params — параметры
// запроса из формы: имя параметра → путь Объект.<Реквизит> (ссылка) или
// Объект.<Ссылка>.<Реквизит> (ссылка или строка за одним переходом), те же
// источники, что from. Пустой источник закрывает подбор, как у eq; ошибка
// запроса и больше 10000 строк — тоже (fail-closed). Запрос исполняется с
// правами пользователя: строковый доступ его источников действует, закрытые
// источники и поля дают пустой подбор.
type FormChoiceCondition struct {
	Field         string             `yaml:"field,omitempty"`
	Op            FormChoiceOperator `yaml:"op,omitempty"`
	From          string             `yaml:"from,omitempty"`
	SkipWhenEmpty bool               `yaml:"skip_when_empty,omitempty"`
	Value         *bool              `yaml:"value,omitempty"`
	Ref           string             `yaml:"ref,omitempty"`
	Query         string             `yaml:"query,omitempty"`
	Params        map[string]string  `yaml:"params,omitempty"`
}

// IsQuery — условие задано запросом (query), а не реквизитом цели.
func (c FormChoiceCondition) IsQuery() bool { return strings.TrimSpace(c.Query) != "" }

// OptionalChoiceSource recognizes the direct object reference supported by
// skip_when_empty. The caller verifies that the target is a table-part column
// or a field of an internal managed processor form.
func (c FormChoiceCondition) OptionalChoiceSource() (FormChoiceSource, bool) {
	source, ok := ParseFormChoiceSource(c.From)
	return source, ok && strings.EqualFold(source.Root, "Объект") && !source.Deep() &&
		c.Op == FormChoiceOpEqual && c.Value == nil && strings.TrimSpace(c.Ref) == "" &&
		!c.IsQuery() && len(c.Params) == 0 && !strings.Contains(c.Field, ".")
}

// FormChoiceSource — разобранный источник условия подбора.
//
// Field — элемент формы, значение которого снимает браузер; Attr — реквизит
// объекта, на который это значение ссылается. Пустой Attr означает путь v1:
// значение элемента и есть значение фильтра.
type FormChoiceSource struct {
	Root  string
	Field string
	Attr  string
}

// Deep сообщает, что значение фильтра лежит не на форме, а за одним переходом
// по ссылке: сервер обязан прочитать его сам, под правами пользователя.
func (s FormChoiceSource) Deep() bool { return s.Attr != "" }

// ParseFormChoiceSource разбирает `from`. Допустимы ровно два и ровно три
// непустых сегмента: путь длиннее — ещё одно чтение на каждое открытие формы и
// ещё один посредник, права которого надо проверять, а путь короче неотличим
// от имени реквизита. Корень (`Объект`/`Форма`) проверяет вызывающая сторона:
// разбор одинаков для check, сервера форм и конфигуратора.
func ParseFormChoiceSource(path string) (FormChoiceSource, bool) {
	parts := strings.Split(strings.TrimSpace(path), ".")
	if len(parts) != 2 && len(parts) != 3 {
		return FormChoiceSource{}, false
	}
	source := FormChoiceSource{Root: strings.TrimSpace(parts[0]), Field: strings.TrimSpace(parts[1])}
	if len(parts) == 3 {
		source.Attr = strings.TrimSpace(parts[2])
		if source.Attr == "" {
			return FormChoiceSource{}, false
		}
	}
	if source.Root == "" || source.Field == "" {
		return FormChoiceSource{}, false
	}
	return source, true
}

// FormVirtualColumn — объявление виртуальной колонки табличной части.
//
// DataPath — путь ОТ СТРОКИ ТЧ ровно из двух сегментов:
// «<ссылочный реквизит строки>.<реквизит целевого объекта>». Больше двух
// сегментов не поддерживается сознательно: каждый следующий сегмент — ещё один
// батч чтений на открытие формы, а язык запросов такие пути уже умеет.
type FormVirtualColumn struct {
	Name     string            `yaml:"name"`
	DataPath string            `yaml:"data_path"`
	TitleMap map[string]string `yaml:"title,omitempty"`
	Width    int               `yaml:"width,omitempty"`
}

// IsReservedFormVirtualColumnName reports names occupied by the managed-form
// table runtime. A virtual column is copied into the same JS row object, so it
// must not be allowed to overwrite identity, stable-order or styling metadata.
func IsReservedFormVirtualColumnName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "id", "_ord", "_obrowclass", "_obcellclasses",
		"_form_row_class", "_form_cell_classes", "__proto__":
		return true
	default:
		return false
	}
}

// ColumnTitle — подпись колонки для языка с откатом на ru и на имя колонки.
func (c FormVirtualColumn) ColumnTitle(lang string) string {
	if c.TitleMap != nil {
		if t, ok := c.TitleMap[lang]; ok && t != "" {
			return t
		}
		if t, ok := c.TitleMap["ru"]; ok && t != "" {
			return t
		}
	}
	return c.Name
}

// RefFieldName и TargetFieldName разбирают DataPath. ok=false — путь не из двух
// непустых сегментов; такую форму отклоняет onebase check, а рантайм колонку
// молча пропускает.
func (c FormVirtualColumn) RefFieldName() (string, bool) {
	ref, _, ok := splitVirtualColumnPath(c.DataPath)
	return ref, ok
}

func (c FormVirtualColumn) TargetFieldName() (string, bool) {
	_, target, ok := splitVirtualColumnPath(c.DataPath)
	return target, ok
}

func splitVirtualColumnPath(path string) (ref, target string, ok bool) {
	parts := strings.Split(path, ".")
	if len(parts) != 2 {
		return "", "", false
	}
	ref = strings.TrimSpace(parts[0])
	target = strings.TrimSpace(parts[1])
	if ref == "" || target == "" {
		return "", "", false
	}
	return ref, target, true
}

// InputMaskPlaceholders — символы-заполнители маски ввода. Остальные символы
// шаблона считаются литеральными и подставляются автоматически.
const InputMaskPlaceholders = "0X*"

// InputMaskDigitsOnly сообщает, состоит ли маска только из цифровых
// заполнителей: по такому полю разумно просить у мобильной клавиатуры цифры.
func InputMaskDigitsOnly(mask string) bool {
	seen := false
	for _, r := range mask {
		switch r {
		case '0':
			seen = true
		case 'X', '*':
			return false
		}
	}
	return seen
}

// InputMaskHint — подсказка пустого поля по маске ввода: заполнители
// (InputMaskPlaceholders) заменяются подчёркиванием, литералы остаются на
// местах. «(000)000-00-00» превращается в «(___)___-__-__», «Пл0000000» — в
// «Пл_______».
//
// Нужна потому, что маска до первого символа ничем себя не выдаёт: поле
// выглядит обычным, и человек не знает ни формата, ни того, что «Пл»
// подставится само.
func InputMaskHint(mask string) string {
	if mask == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range mask {
		if strings.ContainsRune(InputMaskPlaceholders, r) {
			b.WriteRune('_')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// FormChoice — один пункт списка значений элемента ПолеСписка. Value хранится
// в реквизите (строкой), Title — локализованная подпись (ru, en, ...) по образцу
// Enum.ValueTitles; если перевода нет, в качестве подписи используется Value.
type FormChoice struct {
	Value string            `yaml:"value"`
	Title map[string]string `yaml:"title,omitempty"`
}

// ChoiceLabel возвращает подпись пункта для указанного языка с откатом на Value.
func (c FormChoice) ChoiceLabel(lang string) string {
	if c.Title != nil {
		if t, ok := c.Title[lang]; ok && t != "" {
			return t
		}
		if t, ok := c.Title["ru"]; ok && t != "" {
			return t
		}
	}
	return c.Value
}

// FormOption — один элемент набора значений Переключателя/ПолеСписка (C1).
// Value хранит значение под тип поля (число/строка); Label — локализованное
// представление (ключ "ru" и т.п., как TitleMap у элементов).
type FormOption struct {
	Value  any               `yaml:"value"`
	Labels map[string]string `yaml:"label,omitempty"`
}

// ValueStr возвращает значение опции как строку (для атрибута value у radio/
// option и для сравнения с текущим значением формы, которое всегда строковое).
func (o FormOption) ValueStr() string {
	if o.Value == nil {
		return ""
	}
	return fmt.Sprintf("%v", o.Value)
}

// Label возвращает представление опции: ru-локаль → любая непустая локаль →
// строковое значение как fallback.
func (o FormOption) Label() string {
	if o.Labels != nil {
		if v := o.Labels["ru"]; v != "" {
			return v
		}
		for _, v := range o.Labels {
			if v != "" {
				return v
			}
		}
	}
	return o.ValueStr()
}

// FormAction — переопределение стандартного действия формы объекта (issue #151).
type FormAction struct {
	// Visible — показывать ли кнопку действия. nil = поведение по умолчанию
	// (для delete — по праву CanDelete). false = скрыть кнопку.
	Visible *bool `yaml:"visible,omitempty"`
	// Post — только для ok: у проводимого документа «ОК» записывает, проводит
	// и закрывает форму, как в 1С (обычное «ОК» — записать и закрыть). Без
	// права «Провести» и у помеченного на удаление документа «ОК» остаётся
	// записью. У непроводимой сущности ключ игнорируется (check предупреждает).
	Post *bool `yaml:"post,omitempty"`
}

// OKPosts — «ОК» формы проводит документ (actions.ok.post: true).
func (f *FormModule) OKPosts() bool {
	if f == nil || f.Actions == nil {
		return false
	}
	a := f.Actions["ok"]
	return a != nil && a.Post != nil && *a.Post
}

// FormCondRule описывает декларативное условное оформление строк и ячеек
// табличных частей managed-формы. Target — имя табличной части/ValueTable или
// элемента формы. Пустой Field означает оформление всей строки.
type FormCondRule struct {
	When   string
	Target string
	Field  string
	Style  FormCellStyle
}

// FormCellStyle — безопасное подмножество CSS-оформления ячейки формы.
type FormCellStyle struct {
	Color      string
	Background string
	Bold       bool
	Italic     bool
}

// FormModule represents a form module with event handlers
type FormModule struct {
	EntityName string                    `yaml:"entity,omitempty"`
	Name       string                    `yaml:"name,omitempty"`
	Kind       string                    `yaml:"kind,omitempty"` // "object", "list", "choice", "folder", "custom"
	Elements   []*FormElement            `yaml:"elements,omitempty"`
	Handlers   map[FormEventType]string  `yaml:"events,omitempty"`
	Procedures map[string]*FormProcedure `yaml:"-"`

	// Actions — переопределение стандартных действий формы объекта. Ключи
	// delete/save/ok/close/copy управляют видимостью платформенных кнопок, а
	// attachments — панелью вложений (plan 181C, #1621); права и серверные
	// проверки они не ослабляют.
	Actions map[string]*FormAction `yaml:"actions,omitempty"`

	// Conditional — декларативное условное оформление табличных частей формы.
	// YAML-загрузчик принимает ключи conditional и conditional_formatting.
	Conditional []FormCondRule `yaml:"conditional,omitempty"`

	// Поля, добавленные планом 37 для управляемых форм.
	LayoutKind             string            `yaml:"layout_kind,omitempty"`      // "managed"|"autogen" (пусто=autogen)
	Title                  map[string]string `yaml:"title,omitempty"`            // локализованный заголовок формы
	OriginalID             string            `yaml:"original_id,omitempty"`      // id корневого узла из 1С
	Attributes             []*FormAttribute  `yaml:"attributes,omitempty"`       // реквизиты формы
	Commands               []*FormCommand    `yaml:"commands,omitempty"`         // команды формы
	AutoCommandBar         *FormCommandBar   `yaml:"auto_command_bar,omitempty"` // авто-командная панель
	AutoSaveDataInSettings bool              `yaml:"auto_save_data_in_settings,omitempty"`
	VerticalScroll         string            `yaml:"vertical_scroll,omitempty"` // auto|never|always
	// RefCardButton — показывать ли у ссылочного ПОЛЯ ФОРМЫ кнопку «Открыть
	// карточку» (🔍), включая ячейки no_grid-ТЧ. Ячейки SlickGrid ключ не
	// затрагивает: у них отдельный браузерный редактор.
	// Указатель нужен, чтобы отличить явное false от отсутствующего ключа:
	// nil и true семантически одинаковы и оба оставляют кнопку видимой. Плотная
	// форма, повторяющая раскладку 1С, из-за этой кнопки у каждой заполненной ссылки
	// становится втрое шире и перестаёт быть узнаваемой — там её выключают одним
	// ключом на форму.
	RefCardButton *bool `yaml:"ref_card_button,omitempty"`
	// ListFilter — постоянный отбор ФОРМЫ СПИСКА. Отличается от фильтров в
	// адресе страницы тем, что неснимаемое условие (без removable) нельзя
	// отключить параметром адреса. removable включает снимаемый отбор по
	// умолчанию; query задаёт ссылки на записи вместо сравнения field/value.
	//
	// Нужен там, где «мои записи» — это правило интерфейса, а не прав:
	// оператор должен видеть в списке задач свои, но остальные ему не
	// запрещены (их видно в отчётах и по ссылке), поэтому RLS здесь не
	// подходит — он скрыл бы записи везде разом.
	//
	// Поле допускает ОДНО разыменование: «Инициатор.УчётнаяЗапись» отбирает
	// по реквизиту связанной записи. Значение — литерал или @ТекущийПользователь
	// (идентификатор учётной записи смотрящего).
	ListFilter []FormListCondition `yaml:"filter,omitempty"`
	// ListProcessors adds links to runnable processors in the list toolbar.
	ListProcessors []FormListProcessor `yaml:"list_processors,omitempty"`

	// RefCardButtonAdminOnly — кнопку «Открыть карточку» видит только
	// администратор (#1876). Оператору справочники вести не положено, и лупа у
	// каждого значения мешает читать плотную форму; администратору она нужна
	// именно на форме — разбирать ошибки и править записи.
	//
	// Отдельный ключ, а не значение ref_card_button: тот отвечает «рисовать ли
	// вообще», этот — «кому». Порядок: явный ref_card_button поля →
	// ref_card_button: false формы (скрыть у всех) → этот ключ. Это настройка
	// интерфейса, не защита: карточку по прямому адресу и запись решают права.
	RefCardButtonAdminOnly bool `yaml:"ref_card_button_admin_only,omitempty"`
	// EnterSubmitsForm возвращает ПРЕЖНЕЕ поведение клавиши Enter: обычное
	// нажатие может отправить форму (неявный HTML-submit). По умолчанию платформа
	// переводит Enter в навигацию по полям — как в 1С и как ожидает оператор,
	// вводящий данные потоком (#1486). Ctrl+S, Ctrl+Enter и кнопки записи
	// работают всегда, независимо от этого ключа.
	EnterSubmitsForm bool `yaml:"enter_submits_form,omitempty"`
	// OneCMeta — служебный блок, используемый только конвертером 1С,
	// рантайм его игнорирует. Может содержать version, unknown_xml и т.п.
	OneCMeta map[string]any `yaml:"oneC_meta,omitempty"`

	// SourcePath — путь файла, из которого форма прочитана, относительно корня
	// проекта и всегда со слэшами: `forms/Инвентаризация/объекта.form.yaml`.
	// Имя файла и `Name` формы совпадать не обязаны (`name: ФормаОбъекта` в
	// `объекта.form.yaml`), поэтому локатор предупреждения check синтезировать
	// из `Name` нельзя — по такому пути файла на диске нет (#1356). Регистр
	// каталога сохраняется таким, как он лежит на диске: после `ExportToDir`
	// из configdb путь с приведённым регистром открывается на Windows и не
	// открывается на Linux.
	//
	// Пусто у форм, у которых файла нет вовсе: автоформы из `src/*.form.os` и
	// формы, собранные в тестах или редактором в памяти.
	SourcePath string `yaml:"-"`

	// ProgramAST — распарсенный AST модуля .form.os (тип *dsl/ast.Program).
	// Хранится через any, чтобы пакет metadata не зависел от пакета ast
	// (избегаем циклической зависимости). Заполняется FormLoader при
	// загрузке модуля; рантайм событий формы достаёт отсюда конкретные
	// *ast.ProcedureDecl по имени для запуска через interp.Run(...).
	// Если поле nil — обработчики событий не запускаются (loader не
	// сохранил AST или модуль не загружен).
	ProgramAST any `yaml:"-"`

	// idCounter — приватный счётчик для GenerateID. Стартует с 10000,
	// чтобы новые id из редактора не пересекались с диапазоном 1С.
	idCounter int        `yaml:"-"`
	idMu      sync.Mutex `yaml:"-"`
}

type FormListProcessor struct {
	Name  string            `yaml:"name"`
	Title map[string]string `yaml:"title,omitempty"`
}

// FormListCondition — одно условие постоянного отбора формы списка.
type FormListCondition struct {
	Field string `yaml:"field"`
	Op    string `yaml:"op,omitempty"`    // eq (умолчание), ne, empty, not_empty
	Value string `yaml:"value,omitempty"` // литерал или @ТекущийПользователь
	// Roles — условие действует только для пользователя с одной из этих
	// ролей; пусто — для всех. «Мои записи» нужны оператору, а сотрудник
	// контроля качества разбирает весь список: одна форма, разный отбор.
	Roles []string `yaml:"roles,omitempty"`
	// Query — условие запросом вместо Field/Value: первая колонка результата —
	// ссылки на записи этой сущности, список показывает только их. Правило
	// «чьи записи» бывает сложнее одного поля — например, менеджеру задачи по
	// направлениям из его карточки, остальным — по подразделению. Параметры
	// &ТекущийПользователь (идентификатор учётки) и &ТекущийЛогин подставляются
	// сами; как и у @ТекущийПользователь, администратора условие не касается.
	Query string `yaml:"query,omitempty"`
	// ValueQuery supplies a single nonempty UUID for equality on Field.
	// Invalid or ambiguous results close the list for the applicable user.
	ValueQuery string `yaml:"value_query,omitempty"`
	// Removable — отбор по умолчанию: над списком переключатель с подписью
	// Label, снятый переключатель отключает условие (как «Только активные» в
	// рабочем списке задач 1С). Без Removable условие снять нельзя.
	Removable bool              `yaml:"removable,omitempty"`
	Label     map[string]string `yaml:"label,omitempty"`
}

// ValueQueryField validates the configuration and resolves the reference field.
func (c FormListCondition) ValueQueryField(entity *Entity) (string, error) {
	op := strings.ToLower(strings.TrimSpace(c.Op))
	if strings.TrimSpace(c.ValueQuery) == "" || c.Query != "" || c.Value != "" || op != "" && op != "eq" {
		return "", fmt.Errorf("value_query требует непустой запрос и оператор eq без query или value")
	}
	name := strings.TrimSpace(c.Field)
	if entity != nil {
		for _, field := range entity.Fields {
			if strings.EqualFold(field.Name, name) && field.RefEntity != "" {
				return field.Name, nil
			}
		}
	}
	return "", fmt.Errorf("value_query: поле %q должно быть ссылочным реквизитом", name)
}

// DisplayLabel — подпись переключателя снимаемого отбора на языке lang
// (ru — запасной), без подписи — «Отбор».
func (c FormListCondition) DisplayLabel(lang string) string {
	if v := strings.TrimSpace(c.Label[lang]); v != "" {
		return v
	}
	if v := strings.TrimSpace(c.Label["ru"]); v != "" {
		return v
	}
	for _, v := range c.Label {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return "Отбор"
}

// ListFilterCurrentUser — подстановка «тот, кто смотрит» в значении условия.
const ListFilterCurrentUser = "@ТекущийПользователь"

// FormProcedure represents a procedure in form module
type FormProcedure struct {
	Name     string          `yaml:"name,omitempty"`
	Params   []FormProcParam `yaml:"params,omitempty"`
	Body     string          `yaml:"body,omitempty"`
	IsExport bool            `yaml:"export,omitempty"`
}

// FormProcParam represents a procedure parameter
type FormProcParam struct {
	Name string `yaml:"name,omitempty"`
	Type string `yaml:"type,omitempty"`
}

// FormAttribute — реквизит формы (живёт только в форме, отдельно от полей сущности).
// При импорте из 1С строится из Form.xml/Attributes.
type FormAttribute struct {
	ID            string                 `yaml:"id,omitempty"`          // ID из IR, опционально
	OriginalID    string                 `yaml:"original_id,omitempty"` // id из 1С
	Name          string                 `yaml:"name"`
	Title         map[string]string      `yaml:"title,omitempty"`
	TypeRef       string                 `yaml:"type"` // "string(40)", "decimal(15,2)", "CatalogRef.Контрагенты", "ValueTable"
	Length        int                    `yaml:"length,omitempty"`
	Precision     int                    `yaml:"precision,omitempty"`
	AllowedLength string                 `yaml:"allowed_length,omitempty"` // "Variable"|"Fixed"
	Save          bool                   `yaml:"save,omitempty"`
	FillingValue  string                 `yaml:"filling_value,omitempty"`
	MainAttribute bool                   `yaml:"main,omitempty"`    // соответствует <MainAttribute>true</MainAttribute>
	Columns       []*FormAttributeColumn `yaml:"columns,omitempty"` // для ValueTable
	Props         map[string]any         `yaml:"props,omitempty"`
}

// FormAttributeColumn — колонка реквизита-таблицы (ValueTable).
type FormAttributeColumn struct {
	ID         string            `yaml:"id,omitempty"`
	OriginalID string            `yaml:"original_id,omitempty"`
	Name       string            `yaml:"name"`
	Title      map[string]string `yaml:"title,omitempty"`
	TypeRef    string            `yaml:"type"`
	Length     int               `yaml:"length,omitempty"`
	Precision  int               `yaml:"precision,omitempty"`
	Props      map[string]any    `yaml:"props,omitempty"`
}

// FormCommand — команда формы (соответствует <Commands>/<Command> из 1С).
type FormCommand struct {
	ID         string            `yaml:"id,omitempty"`
	OriginalID string            `yaml:"original_id,omitempty"`
	Name       string            `yaml:"name"`
	Title      map[string]string `yaml:"title,omitempty"`
	Group      string            `yaml:"group,omitempty"`   // form_command_bar|...
	Picture    string            `yaml:"picture,omitempty"` // "_resources/..." или "stdpic:Post"
	Action     string            `yaml:"action,omitempty"`  // имя процедуры-обработчика
	Props      map[string]any    `yaml:"props,omitempty"`
}

// FormCommandBar — описание авто-командной панели формы.
type FormCommandBar struct {
	ID         string                  `yaml:"id,omitempty"`
	OriginalID string                  `yaml:"original_id,omitempty"`
	Name       string                  `yaml:"name,omitempty"`
	Visible    bool                    `yaml:"visible,omitempty"`
	Buttons    []*FormCommandBarButton `yaml:"buttons,omitempty"`
}

// FormCommandBarButton — кнопка в командной панели.
type FormCommandBarButton struct {
	ID             string            `yaml:"id,omitempty"`
	OriginalID     string            `yaml:"original_id,omitempty"`
	Name           string            `yaml:"name"`
	Title          map[string]string `yaml:"title,omitempty"`
	CommandName    string            `yaml:"command,omitempty"`        // ссылка на FormCommand.Name
	Representation string            `yaml:"representation,omitempty"` // PictureAndText|Picture|Text
	Picture        string            `yaml:"picture,omitempty"`
}

// EventHandlerInfo contains information about event handler
type EventHandlerInfo struct {
	ElementName string        // element name (empty for form-level events)
	EventType   FormEventType // event type
	ProcName    string        // procedure name to call
}

// GetEventHandler returns handler for element event
func (fm *FormModule) GetEventHandler(elementName string, eventType FormEventType) (string, bool) {
	// First check element handlers
	if elementName != "" {
		for _, el := range fm.Elements {
			if handler := findElementHandler(el, eventNameToID(elementName), eventType); handler != "" {
				return handler, true
			}
		}
	}
	// Then check form-level handlers
	if fm.Handlers != nil {
		if handler, ok := fm.Handlers[eventType]; ok {
			return handler, true
		}
	}
	return "", false
}

// findElementHandler recursively searches for element handler
func findElementHandler(el *FormElement, elementID string, eventType FormEventType) string {
	if el.ID == elementID {
		if el.Handlers != nil {
			if handler, ok := el.Handlers[eventType]; ok {
				return handler
			}
		}
		return ""
	}
	for _, child := range el.Children {
		if handler := findElementHandler(child, elementID, eventType); handler != "" {
			return handler
		}
	}
	return ""
}

// eventNameToID converts element name to ID format
func eventNameToID(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", "_"))
}

// GetElementByName finds element by name
func (fm *FormModule) GetElementByName(name string) *FormElement {
	for _, el := range fm.Elements {
		if el := findElementByName(el, name); el != nil {
			return el
		}
	}
	return nil
}

func findElementByName(el *FormElement, name string) *FormElement {
	if el.Name == name {
		return el
	}
	for _, child := range el.Children {
		if found := findElementByName(child, name); found != nil {
			return found
		}
	}
	return nil
}

// StandardFormNames returns standard form names for 1C compatibility
func StandardFormNames() []string {
	return []string{
		"ФормаОбъекта", // ObjectForm
		"ФормаСписка",  // ListForm
		"ФормаВыбора",  // ChoiceForm
		"ФормаГруппы",  // FolderForm (for hierarchical catalogs)
	}
}

// IsStandardForm checks if form name is standard
func IsStandardForm(name string) bool {
	for _, std := range StandardFormNames() {
		if strings.EqualFold(name, std) {
			return true
		}
	}
	return false
}

// FormModuleFileName returns .os filename for form module
func FormModuleFileName(entityName, formName string) string {
	base := strings.ToLower(entityName)
	if formName != "" && !IsStandardForm(formName) {
		return base + "_" + strings.ToLower(formName) + ".form.os"
	}
	return base + ".form.os"
}

// ObjectFormFileName returns .os filename for object form
func ObjectFormFileName(entityName string) string {
	return strings.ToLower(entityName) + ".form.os"
}

// IsManaged возвращает true для управляемой формы (LayoutKind=managed).
// Пустой LayoutKind трактуется как autogen — backward-compat для существующих
// форм, загружаемых из src/*.form.os.
func (fm *FormModule) IsManaged() bool {
	return fm != nil && fm.LayoutKind == FormLayoutManaged
}

// GenerateID выдаёт стабильный id для новых элементов формы.
// Счётчик стартует с 10000 чтобы не пересекаться с диапазоном id 1С (обычно <10000).
func (fm *FormModule) GenerateID() string {
	fm.idMu.Lock()
	defer fm.idMu.Unlock()
	if fm.idCounter < 10000 {
		fm.idCounter = 10000
	}
	fm.idCounter++
	return fmt.Sprintf("fm-%d", fm.idCounter)
}

// FindByID находит элемент в дереве по идентификатору (ID или OriginalID).
func (fm *FormModule) FindByID(id string) *FormElement {
	if fm == nil || id == "" {
		return nil
	}
	for _, el := range fm.Elements {
		if found := findElementByID(el, id); found != nil {
			return found
		}
	}
	return nil
}

func findElementByID(el *FormElement, id string) *FormElement {
	if el == nil {
		return nil
	}
	if el.ID == id || el.OriginalID == id {
		return el
	}
	for _, child := range el.Children {
		if found := findElementByID(child, id); found != nil {
			return found
		}
	}
	return nil
}

// Walk вызывает fn для каждого элемента дерева в порядке pre-order.
// Если fn возвращает false, обход поддерева прерывается.
func (fm *FormModule) Walk(fn func(*FormElement) bool) {
	if fm == nil || fn == nil {
		return
	}
	for _, el := range fm.Elements {
		walkElement(el, fn)
	}
}

func walkElement(el *FormElement, fn func(*FormElement) bool) {
	if el == nil {
		return
	}
	if !fn(el) {
		return
	}
	for _, child := range el.Children {
		walkElement(child, fn)
	}
	for _, child := range el.Columns {
		walkElement(child, fn)
	}
}

// IsContainer возвращает true для элементов, способных содержать дочерние.
// Используется UI-редактором и рендерером для рекурсивной отрисовки.
func (el *FormElement) IsContainer() bool {
	if el == nil {
		return false
	}
	switch el.Kind {
	case FormElementGroupBox,
		FormElementPage,
		FormElementPages,
		FormElementTable,
		FormElementTablePart,
		FormElementCommandBar:
		return true
	}
	return false
}

// FormTitleSourceName — имя реквизита из title_from колонки: префикс «Форма.»
// или «Объект.» (как в data_path) отбрасывается.
func FormTitleSourceName(source string) string {
	name := strings.TrimSpace(source)
	for _, prefix := range []string{"Форма.", "Объект.", "Form.", "Object."} {
		if len(name) > len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
			return strings.TrimSpace(name[len(prefix):])
		}
	}
	return name
}
