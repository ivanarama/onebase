package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

var schemaCmd = &cobra.Command{
	Use:   "schema [kind]",
	Short: "Вывести JSON Schema для YAML-конфигурации",
	Long: `Печатает JSON Schema для вида метаданных OneBase.
Без аргумента выводит объект со всеми схемами. Команда используется редакторами,
MCP-клиентами и ИИ-ассистентами как строгий машинный контракт YAML.`,
	Args:          cobra.MaximumNArgs(1),
	RunE:          runSchema,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	schemaCmd.Flags().String("kind", "", "вид объекта (catalog, document, register, widget, ...)")
	schemaCmd.Flags().Bool("list", false, "показать доступные виды схем")
	rootCmd.AddCommand(schemaCmd)
}

func runSchema(cmd *cobra.Command, args []string) error {
	if list, _ := cmd.Flags().GetBool("list"); list {
		outln(strings.Join(schemaKinds(), "\n"))
		return nil
	}
	kind, _ := cmd.Flags().GetString("kind")
	if kind == "" && len(args) > 0 {
		kind = args[0]
	}
	if kind != "" {
		s, ok := schemaByKind(kind)
		if !ok {
			return fmt.Errorf("неизвестный вид схемы %q\nдоступно:\n%s", kind, strings.Join(schemaKinds(), "\n"))
		}
		return encodeSchema(s)
	}
	all := map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"title":   "OneBase metadata schemas",
		"type":    "object",
		"$defs":   allSchemas(),
	}
	return encodeSchema(all)
}

func encodeSchema(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func schemaKinds() []string {
	out := make([]string, 0, len(schemaAliases))
	seen := map[string]bool{}
	for _, k := range schemaAliases {
		if !seen[k] {
			out = append(out, k)
			seen[k] = true
		}
	}
	sort.Strings(out)
	return out
}

func schemaByKind(kind string) (map[string]any, bool) {
	key := strings.ToLower(strings.TrimSpace(kind))
	key = strings.ReplaceAll(key, "_", "-")
	canon, ok := schemaAliases[key]
	if !ok {
		return nil, false
	}
	s, ok := allSchemas()[canon]
	return s, ok
}

var schemaAliases = map[string]string{
	"catalog": "entity", "справочник": "entity",
	"document": "entity", "документ": "entity",
	"entity":   "entity",
	"register": "register", "регистр": "register",
	"inforeg": "inforeg", "info-register": "inforeg", "регистр-сведений": "inforeg",
	"enum": "enum", "перечисление": "enum",
	"constants": "constants", "constant": "constants", "константы": "constants",
	"processor": "processor", "обработка": "processor",
	"report": "report", "отчёт": "report", "отчет": "report",
	"widget": "widget", "виджет": "widget",
	"form": "form", "форма": "form",
	"role": "role", "роль": "role",
	"page": "page", "страница": "page",
	"service": "service", "http-service": "service", "сервис": "service",
	"subsystem": "subsystem", "подсистема": "subsystem",
	"journal": "journal", "журнал": "journal",
	"scheduled": "scheduled", "job": "scheduled", "регламентное-задание": "scheduled",
	"accounts": "accounts", "chart-of-accounts": "accounts", "план-счетов": "accounts",
	"accountreg": "accountreg", "account-register": "accountreg", "регистр-бухгалтерии": "accountreg",
	"home-page": "home-page", "homepage": "home-page",
}

func allSchemas() map[string]map[string]any {
	// Состав ключей обязан совпадать с metadata.rawField — это и есть перечень
	// того, что движок читает у реквизита. Сторож полноты —
	// TestSchemaField_CoversAllRawKeys: при additionalProperties:false ключ,
	// забытый здесь, редактор подчёркивает как ошибку в корректном YAML.
	//
	// Объект переиспользуется для полей табличной части (tablePart.fields) и
	// измерений/ресурсов регистров накопления и сведений. Признак pii движок
	// принимает не везде: в табличной части его отвергает metadata.Validate.
	// Разводить отдельный объект ради одного ключа не стали: расхождение здесь
	// в безопасную сторону — схема разрешает больше, чем движок, ложной ошибки
	// в редакторе это не даёт, а отказ приходит из `onebase check`.
	//
	// У ресурсов и субконто регистра бухгалтерии переиспользования больше нет
	// (#1567): их читает отдельная структура metadata.rawAccountRegField без
	// id/required/default/label/allow_inline_create, и переиспользование
	// общего field обещало в схеме ключи, которые загрузчик молча игнорирует.
	field := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name", "type"},
		"properties": map[string]any{
			"name":                stringSchema("Имя реквизита"),
			"title":               stringSchema("Синоним"),
			"label":               stringSchema("Алиас синонима"),
			"titles":              stringMapSchema(),
			"type":                stringSchema("string|number|date|bool|text|richtext|image|reference:<Объект>|enum:<Перечисление>|number(10,2)"),
			"allow_inline_create": map[string]any{"type": "boolean"},
			"id":                  stringSchema("Устойчивый идентификатор реквизита: не меняется при переименовании, по нему миграция переименовывает колонку, а не заводит новую"),
			"required":            boolSchema("Реквизит обязателен к заполнению; проверяется при записи"),
			"pii":                 boolSchema("Реквизит содержит персональные данные: закрыт маской для роли, которая про него не сказала read: full"),
			// default читается как исходный текст скаляра: metadata.defaultScalar
			// принимает любой скаляр, потому что `сейчас`, `12` и `Истина` YAML
			// разбирает строкой, числом и булевым. Сузить тип до строки значило
			// бы подчёркивать `default: 12` на числовом реквизите — самое
			// естественное написание.
			"default": map[string]any{
				"type": []string{"string", "number", "boolean"},
				// Перечислены все источники, которые принимает metadata.ParseDefault:
				// русская и английская форма каждого синонима, регистр не важен
				// (#1568) — контракт читают редакторы и ИИ-клиенты.
				"description": "Значение при создании нового объекта: литерал, сегодня|today, сейчас|now, текущийпользователь|currentuser, единственный|single, константа.<Имя>|constant.<Имя> — регистр не важен",
			},
		},
	}
	fieldProperties := field["properties"].(map[string]any)
	standardField := map[string]any{
		"type": "object", "additionalProperties": false,
		"description": "Свойства стандартного строкового Кода/Номера; имя, тип и ID задаёт платформа",
		"properties": map[string]any{
			"title": fieldProperties["title"], "label": fieldProperties["label"],
			"titles": fieldProperties["titles"], "required": fieldProperties["required"],
			"default": fieldProperties["default"], "pii": fieldProperties["pii"],
		},
	}
	tablePart := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name"},
		"properties": map[string]any{
			"name":   stringSchema("Имя табличной части"),
			"title":  stringSchema("Синоним"),
			"titles": stringMapSchema(),
			"fields": arrayOf(field),
		},
	}
	// Ресурс/субконто бухрегистра — собственный объект (metadata.rawAccountRegField,
	// #1567): состав обязан совпадать с его yaml-тегами в обе стороны. Сторож —
	// TestSchemaAccountRegField_CoversAllRawAccountRegKeys. pii включён явно,
	// хотя исполнение его не читает: LoadAccountRegisterFile отвергает ключ с
	// внятным отказом, и схема должна описывать это, а не делать вид, что
	// ключа нет.
	accountRegField := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name", "type"},
		"properties": map[string]any{
			"name":   stringSchema("Имя ресурса или субконто"),
			"title":  stringSchema("Синоним"),
			"titles": stringMapSchema(),
			"type":   stringSchema("string|number|date|bool|text|richtext|image|reference:<Объект>|enum:<Перечисление>|number(10,2)"),
			"pii":    boolSchema("Персональные данные в бухрегистре не поддерживаются: check отвергает ключ с объяснением"),
		},
	}
	param := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name", "type"},
		"properties": map[string]any{
			"name":       stringSchema("Имя параметра"),
			"type":       stringSchema("Тип параметра"),
			"label":      stringSchema("Подпись"),
			"labels":     stringMapSchema(),
			"default":    stringSchema("Значение параметра по умолчанию"),
			"options":    arrayOf(stringSchema("Значение")),
			"period_end": boolSchema("Для type: date — использовать конец выбранного дня (23:59:59)"),
		},
	}
	// Параметр ОБРАБОТКИ знает обязательность, параметр отчёта — нет
	// (report.Param такого поля не имеет). Схемы разведены, чтобы редактор не
	// подсказывал ключ, который в отчёте молча ничего не сделает.
	procParam := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name", "type"},
		"properties": map[string]any{
			"name":     stringSchema("Имя параметра"),
			"type":     stringSchema("Тип параметра"),
			"label":    stringSchema("Подпись"),
			"labels":   stringMapSchema(),
			"default":  map[string]any{"description": "Значение параметра по умолчанию"},
			"options":  arrayOf(stringSchema("Значение")),
			"required": boolSchema("Обязательный параметр"),
		},
	}
	detailPanelTab := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name", "fields"},
		"properties": map[string]any{
			"name":   stringSchema("Имя закладки"),
			"titles": stringMapSchema(),
			"fields": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items":    stringSchema("Реквизит на закладке"),
			},
			"tableparts":  arrayOf(stringSchema("Табличная часть (зарезервировано для 118D)")),
			"attachments": map[string]any{"type": "boolean", "description": "Вложения (зарезервировано для 118D)"},
		},
	}
	detailPanel := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"description":          "Состав боковой панели деталей списка. Без блока — автокомпоновка: все реквизиты шапки, картинки и размеченный текст на своих закладках",
		"allOf": []any{
			map[string]any{"not": map[string]any{"required": []string{"fields", "tabs"}}},
		},
		"properties": map[string]any{
			"title": stringSchema("Реквизит-заголовок карточки; по умолчанию — представление записи"),
			"width": map[string]any{
				"description": "Ширина по умолчанию, px; 0 или отсутствие — 320",
				"anyOf": []any{
					map[string]any{"const": 0},
					map[string]any{"type": "integer", "minimum": 220, "maximum": 640},
				},
			},
			"fields": arrayOf(stringSchema("Реквизит панели (короткая форма без явных закладок)")),
			"tabs": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items":    detailPanelTab,
			},
		},
	}

	stages := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"field", "order"},
		"description":          "Этапы объекта: порядок состояний и допустимые переходы на существующем реквизите-перечислении. Гейт стоит в слое хранения, поэтому его не обойти ни формой, ни обработкой, ни REST",
		"properties": map[string]any{
			"field": stringSchema("Реквизит типа enum:…, ведущий этапы"),
			"order": map[string]any{
				"type":        "array",
				"minItems":    1,
				"items":       stringSchema("Значение перечисления"),
				"description": "Порядок этапов; первый считается начальным — объект без заполненного этапа стоит на нём",
			},
			"transitions": map[string]any{
				"type":        "array",
				"description": "Допустимые переходы; всё, чего здесь нет, запрещено",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"from", "to"},
					"properties": map[string]any{
						"from": stringSchema("Этап, из которого разрешён переход"),
						"to": map[string]any{
							"type":     "array",
							"minItems": 1,
							"items":    stringSchema("Этап назначения"),
						},
					},
				},
			},
			"deadline_days": map[string]any{
				"type":                 "object",
				"description":          "Этап → сколько дней объект вправе на нём стоять; просрочка попадает в отчёт «где застряло»",
				"additionalProperties": map[string]any{"type": "integer", "minimum": 1},
			},
			"enforce": stringSchema("warn (умолчание: нарушение только в лог) | strict (недопустимый переход отвергается)"),
		},
	}

	return map[string]map[string]any{
		"entity": {
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"title":                "OneBase catalog/document",
			"type":                 "object",
			"required":             []string{"name"},
			"additionalProperties": false,
			"properties": map[string]any{
				"name":                  stringSchema("Имя объекта"),
				"title":                 stringSchema("Синоним"),
				"description":           stringSchema("Описание объекта"),
				"titles":                stringMapSchema(),
				"fields":                arrayOf(field),
				"tableparts":            arrayOf(tablePart),
				"posting":               map[string]any{"type": "boolean"},
				"post_caption":          stringSchema("Подпись кнопки проведения (пусто → «Провести»)"),
				"post_and_close_hidden": map[string]any{"type": "boolean"},
				"hierarchical":          map[string]any{"type": "boolean"},
				"hierarchy_kind":        stringSchema("folders_and_items|items_only"),
				"based_on":              arrayOf(stringSchema("Имя исходного объекта")),
				"list_form":             arrayOf(stringSchema("Имя поля")),
				// item_form принимает обе формы записи: имя строкой и
				// `{name: X, readonly: true}` — «показывать, но не давать
				// править» (#1011). Без oneOf редактор подчёркивал бы
				// расширенную запись как ошибку.
				"item_form": arrayOf(map[string]any{
					"description": "Реквизит формы элемента: имя или запись с признаком «только просмотр»",
					"oneOf": []any{
						map[string]any{"type": "string", "minLength": 1, "description": "Имя поля"},
						map[string]any{
							"type":                 "object",
							"required":             []string{"name"},
							"additionalProperties": false,
							"properties": map[string]any{
								"name":     stringSchema("Имя поля"),
								"readonly": map[string]any{"type": "boolean", "description": "Показывать, но не давать править"},
							},
						},
					},
				}),
				"list_mode":     stringSchema("pages|feed"),
				"fulltext":      arrayOf(stringSchema("Реквизит шапки для полнотекстового поиска (по умолчанию — все строковые шапки; пути ТЧ пока отклоняются)")),
				"search_fields": arrayOf(stringSchema("Реквизит шапки или ТабличнаяЧасть.Поле для поиска подстроки в списке и подборе; без ключа — только строковые шапки, [] выключает поиск; ссылки, служебные колонки и дубликаты запрещены")),
				// Схема принимает обе формы записи: `presentation: Артикул` и
				// `presentation: [Артикул, Наименование]` — иначе редактор
				// подчёркивал бы как ошибку ровно тот вариант, который в
				// документации назван основным.
				"choice_preview": stringSchema("Реквизит, текст которого показывается в области просмотра формы выбора (диалога подбора)"),
				"choice_row_style": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"description":          "Оформление строк выбора ссылок на справочник (выпадающий список, форма подбора, быстрый ввод) по реквизитам элемента",
					"properties": map[string]any{
						"for_roles": arrayOf(stringSchema("Роль: оформление только пользователям с одной из ролей")),
						"for_user": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"description":          "Оформление только пользователям, у которых реквизит карточки сотрудника равен предопределённому элементу, либо функция конфигурации вернула Истина",
							"properties": map[string]any{
								"func":          stringSchema("«Модуль.Функция» без параметров, возвращает Булево; только чтение"),
								"card":          stringSchema("Справочник карточки сотрудника"),
								"account_field": stringSchema("Реквизит карточки reference:_users; можно опустить, если он один"),
								"field":         stringSchema("Реквизит карточки"),
								"equals":        stringSchema("<Справочник>.<предопределённый элемент>"),
							},
						},
						"rules": arrayOf(map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"required":             []string{"when"},
							"properties": map[string]any{
								"when":       stringSchema("Условие на реквизиты элемента: имя булева реквизита или выражение"),
								"color":      stringSchema("Цвет текста: hex, rgb() или имя цвета"),
								"background": stringSchema("Цвет фона: hex, rgb() или имя цвета"),
								"bold":       boolSchema("Жирный"),
								"italic":     boolSchema("Курсив"),
							},
						}),
					},
				},
				"choice_preview_proc": stringSchema("«Модуль.Функция», собирающая тексты просмотра формы выбора с учётом контекста подбора: Функция(Ссылки, Контекст) → Соответствие"),
				"presentation": map[string]any{
					"description": "Реквизит(ы) представления объекта; по умолчанию — правило по именам, «Код» последним",
					"oneOf": []any{
						map[string]any{
							"type": "string", "minLength": 1,
							"description": "Имя строкового реквизита",
						},
						map[string]any{
							"type": "array", "minItems": 1, "uniqueItems": true,
							"items": map[string]any{
								"type": "string", "minLength": 1,
								"description": "Имя строкового реквизита; первый непустой становится подписью",
							},
						},
					},
				},
				"detail_panel": detailPanel,
				"stages":       stages,
				"numerator": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"prefix":      stringSchema("Префикс номера/кода; поддерживает маски даты {YYYY}, {YY}, {MM}, {DD}"),
						"length":      map[string]any{"type": "integer", "minimum": 1},
						"period":      stringSchema("year|month|day|none (у справочника — none)"),
						"scope":       stringSchema("Поле области нумерации"),
						"base_prefix": map[string]any{"type": "boolean", "description": "Подставлять префикс этой базы (для обмена между базами)"},
						"unique":      map[string]any{"type": "boolean", "description": "Требовать уникальность кода/номера"},
						"field":       standardField,
					},
				},
				"predefined": arrayOf(map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name":   stringSchema("Имя предопределённого элемента"),
						"fields": map[string]any{"type": "object"},
					},
					"required": []string{"name"},
				}),
				"tile_view": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"image":    stringSchema("Поле картинки"),
						"title":    stringSchema("Поле заголовка"),
						"subtitle": stringSchema("Поле подзаголовка"),
						"fields":   arrayOf(stringSchema("Поле")),
					},
				},
			},
		},
		"register": fieldGroupSchema("OneBase accumulation register", field, []string{"dimensions", "resources", "attributes"}, map[string]any{"kind": stringSchema("balance|turnover")}),
		"inforeg": fieldGroupSchema("OneBase information register", field, []string{"dimensions", "resources"}, map[string]any{
			"periodic": map[string]any{"type": "boolean"},
			"recorder": map[string]any{"type": "boolean", "description": "регистр подчинён регистратору: строки формирует проведение документа, программная запись отклоняется"},
		}),
		"enum": {
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"title":                "OneBase enum",
			"type":                 "object",
			"required":             []string{"name", "values"},
			"additionalProperties": false,
			"properties": map[string]any{
				"name": stringSchema("Имя перечисления"),
				"values": map[string]any{"type": "array", "items": map[string]any{"oneOf": []any{
					stringSchema("Имя значения"),
					map[string]any{"type": "object", "properties": map[string]any{"name": stringSchema("Имя"), "titles": stringMapSchema()}, "required": []string{"name"}},
				}}},
			},
		},
		"constants": {
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"title":                "OneBase constants file",
			"type":                 "object",
			"required":             []string{"constants"},
			"additionalProperties": false,
			"properties": map[string]any{"constants": arrayOf(map[string]any{
				"type": "object", "required": []string{"name", "type"},
				"properties": map[string]any{"name": stringSchema("Имя"), "type": stringSchema("Тип"), "default": stringSchema("Значение"), "label": stringSchema("Подпись"), "labels": stringMapSchema()},
			})},
		},
		"processor": {
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"title":                "OneBase processor",
			"type":                 "object",
			"required":             []string{"name"},
			"additionalProperties": true,
			"properties":           map[string]any{"name": stringSchema("Имя"), "title": stringSchema("Синоним"), "params": arrayOf(procParam), "tableparts": arrayOf(tablePart)},
		},
		"report": {
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"title":                "OneBase report",
			"type":                 "object",
			"required":             []string{"name"},
			"additionalProperties": true,
			"properties": map[string]any{"name": stringSchema("Имя"), "title": stringSchema("Синоним"), "params": arrayOf(param), "query": stringSchema("Текст запроса"), "chart_proc": stringSchema("Процедура диаграммы"), "composition": map[string]any{"type": "object"}, "variants": arrayOf(map[string]any{
				"type": "object", "required": []string{"name"}, "properties": map[string]any{
					"name": stringSchema("Имя варианта"), "query": stringSchema("Запрос варианта; пусто — основной"), "composition": map[string]any{"type": "object"},
					"filters": arrayOf(map[string]any{"type": "object", "required": []string{"field", "op", "value"}, "properties": map[string]any{
						"field": stringSchema("Поле результата запроса"), "op": map[string]any{"type": "string", "enum": []string{"eq", "ne", "gt", "ge", "lt", "le"}}, "value": map[string]any{"type": []string{"string", "number", "boolean", "null"}},
					}}),
				},
			})},
		},
		"widget": {
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"title":                "OneBase widget",
			"type":                 "object",
			"required":             []string{"name", "type"},
			"additionalProperties": false,
			"properties": map[string]any{
				"name": stringSchema("Имя"), "type": enumSchema("kpi", "list", "chart", "actions", "recent"), "title": stringSchema("Заголовок"), "titles": stringMapSchema(),
				"query": stringSchema("Запрос"), "params": stringMapSchema(), "format": stringSchema("money|number|percent"), "compare_to": stringSchema("prev_period"), "limit": map[string]any{"type": "integer"},
				"columns":    arrayOf(map[string]any{"type": "object", "properties": map[string]any{"field": stringSchema("Поле"), "label": stringSchema("Подпись"), "labels": stringMapSchema(), "format": stringSchema("Формат"), "align": stringSchema("left|right|center")}}),
				"chart_kind": stringSchema("bar|line|pie"), "chart_type": stringSchema("legacy alias: bar|line|pie"), "x_field": stringSchema("Поле X"), "y_fields": arrayOf(stringSchema("Поле Y")),
				"items":    arrayOf(map[string]any{"type": "object", "properties": map[string]any{"label": stringSchema("Подпись"), "labels": stringMapSchema(), "entity": stringSchema("Объект"), "url": stringSchema("URL"), "new_tab": boolSchema("Открывать в новой вкладке")}}),
				"entities": arrayOf(stringSchema("Объект")), "scope": stringSchema("current_user|all"),
			},
		},
		"form":      managedFormSchema(),
		"role":      roleRowAccessSchema(),
		"page":      looseNamedSchema("OneBase page"),
		"service":   looseNamedSchema("OneBase HTTP service"),
		"subsystem": navigationContainerSchema(false),
		"journal":   looseNamedSchema("OneBase document journal"),
		"scheduled": looseNamedSchema("OneBase scheduled job"),
		"accounts": {
			"$schema":  "https://json-schema.org/draft/2020-12/schema",
			"title":    "OneBase chart of accounts",
			"type":     "object",
			"required": []string{"name"},
			"properties": map[string]any{
				"name": stringSchema("Имя плана счетов"), "title": stringSchema("Синоним"), "titles": stringMapSchema(),
				"accounts": arrayOf(map[string]any{
					"type": "object",
					"properties": map[string]any{
						"code": map[string]any{"type": []string{"string", "number"}, "description": "Код счёта"},
						"name": stringSchema("Наименование счёта"), "names": stringMapSchema(),
						"kind": stringSchema("Вид счёта"), "parent": map[string]any{"type": []string{"string", "number"}, "description": "Код родительского счёта"},
						"off_balance": boolSchema("Забалансовый счёт: заполняется только дебет или только кредит проводки"),
					},
				}),
			},
		},
		"accountreg": fieldGroupSchema("OneBase accounting register", accountRegField, []string{"resources", "subconto"}, map[string]any{
			"accounts": stringSchema("Имя плана счетов"),
		}),
		"home-page": navigationContainerSchema(true),
	}
}

func stringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func boolSchema(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

func stringMapSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}
}

func enumSchema(vals ...string) map[string]any {
	return map[string]any{"type": "string", "enum": vals}
}

func arrayOf(item any) map[string]any {
	return map[string]any{"type": "array", "items": item}
}

func fieldGroupSchema(title string, field map[string]any, groups []string, extra map[string]any) map[string]any {
	props := map[string]any{"name": stringSchema("Имя"), "title": stringSchema("Синоним"), "titles": stringMapSchema()}
	for _, g := range groups {
		props[g] = arrayOf(field)
	}
	for k, v := range extra {
		props[k] = v
	}
	return map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"title":                title,
		"type":                 "object",
		"required":             []string{"name"},
		"additionalProperties": false,
		"properties":           props,
	}
}

func looseNamedSchema(title string) map[string]any {
	return map[string]any{
		"$schema":  "https://json-schema.org/draft/2020-12/schema",
		"title":    title,
		"type":     "object",
		"required": []string{"name"},
		"properties": map[string]any{
			"name":   stringSchema("Имя"),
			"title":  stringSchema("Синоним"),
			"titles": stringMapSchema(),
		},
		"additionalProperties": true,
	}
}

// managedFormSchema publishes the typed part of managed-form YAML that other
// tools must be able to author safely. The rest of the historically broad form
// document remains open for compatibility; choice_filter itself is closed and
// typed because its field/operator pairs become trusted server-side SQL
// predicates after configcheck validation.
func managedFormSchema() map[string]any {
	condition := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"field", "op"},
		"properties": map[string]any{
			"field": stringSchema("Реквизит выбираемого справочника, служебное поле is_folder / is_root / parent_id или <ТЧ>.<Колонка> — ссылочная колонка его табличной части (только eq)"),
			"op":    enumSchema("eq", "eq_or_empty", "in_hierarchy", "not_in_hierarchy"),
			"from":  stringSchema("Источник Объект.<Поле>, Форма.<Поле> или Объект.<Поле>.<Реквизит> — один переход по ссылке; конец пути — ссылка или, для строкового field и eq, строковый реквизит"),
			"value": boolSchema("Булев литерал: is_folder, is_root или булев реквизит справочника"),
			"ref": map[string]any{
				"type":        "string",
				"format":      "uuid",
				"pattern":     "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
				"description": "Постоянная ссылка: UUID записи справочника, на который ссылается field (для parent_id — самого справочника). Записи нет или она не видна пользователю — подбор пуст при любом операторе",
			},
		},
		"oneOf": []any{
			map[string]any{"required": []string{"from"}, "not": map[string]any{"anyOf": []any{map[string]any{"required": []string{"value"}}, map[string]any{"required": []string{"ref"}}}}},
			map[string]any{"required": []string{"value"}, "not": map[string]any{"anyOf": []any{map[string]any{"required": []string{"from"}}, map[string]any{"required": []string{"ref"}}}}},
			map[string]any{"required": []string{"ref"}, "not": map[string]any{"anyOf": []any{map[string]any{"required": []string{"from"}}, map[string]any{"required": []string{"value"}}}}},
		},
	}
	// Условие запросом (как filter[].query формы списка): допустимы записи из
	// первой колонки результата; params — значения из формы.
	queryCondition := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"query"},
		"properties": map[string]any{
			"query": map[string]any{"type": "string", "minLength": 1, "description": "Запрос: первая колонка — ссылки (или строки с UUID) допустимых записей; исполняется с правами пользователя, ошибка или больше 10000 строк — пустой подбор"},
			"params": map[string]any{
				"type":                 "object",
				"additionalProperties": map[string]any{"type": "string"},
				"description":          "Параметры запроса: Имя → Объект.<Ссылка>, Форма.<Ссылка> или Объект.<Ссылка>.<Реквизит> (ссылка или строка); пустое значение — пустой подбор",
			},
		},
	}
	element := map[string]any{
		"$dynamicAnchor":       "formElement",
		"type":                 "object",
		"additionalProperties": true,
		"properties": map[string]any{
			"id":                  stringSchema("Устойчивый уникальный id элемента формы"),
			"kind":                stringSchema("Вид элемента формы"),
			"data_path":           stringSchema("Путь к значению элемента"),
			"equal_columns":       boolSchema("Равная ширина детей горизонтальной ГруппаФормы без scroll_x; по умолчанию false"),
			"label_color":         stringSchema("CSS-цвет подписи ПолеВвода"),
			"title_color":         stringSchema("CSS-цвет заголовка Страница и нижней черты активной закладки"),
			"title_bold":          boolSchema("Жирный заголовок закладки Страница"),
			"tab_titles_bold":     boolSchema("Жирные заголовки всех закладок СтраницыФормы"),
			"header_background":   stringSchema("CSS-цвет фона шапки ТабличнаяЧасть, включая сетку, простую таблицу и таблицу значений"),
			"header_border_color": stringSchema("CSS-цвет границы шапки ТабличнаяЧасть"),
			"choice_folders":      boolSchema("Разрешить выбор элементов и групп иерархического справочника в ссылочном поле; по умолчанию false"),
			"choice_dropdown":     boolSchema("Предзагружать варианты в выпадающий список ссылочного поля; отсутствие ключа или true включает варианты, false оставляет плейсхолдер и текущее значение для выбора через форму подбора"),
			"editable_admin_only": boolSchema("Разрешить редактирование поля только администратору; сервер отклоняет изменения от остальных пользователей; по умолчанию false"),
			"primary":             boolSchema("Выделить кнопку основного действия акцентным стилем; по умолчанию false"),
			"deadline_warn":       map[string]any{"type": "integer", "minimum": 1, "description": "Поле-срок: за столько минут до срока — жёлтая подсветка, срок прошёл — красная (по часам браузера)"},
			"hint_inline":         boolSchema("Печатать hint текстом под полем; по умолчанию подсказка всплывающая (значок ⓘ у подписи)"),
			"conceal":             boolSchema("Скрытое string-поле объекта, включая multiline: раскрывает только серверный обработчик, разрешение до 10 минут"),
			"reveal_when":         stringSchema("Булев реквизит формы либо НЕ/NOT перед ним; только явное присваивание успешным серверным обработчиком выдаёт или отзывает разрешение"),
			"scroll_x":            boolSchema("Прокручивать горизонтальную ГруппаФормы вместо переноса содержимого на следующую строку; по умолчанию false"),
			"children": map[string]any{
				"type":  "array",
				"items": map[string]any{"$dynamicRef": "#formElement"},
			},
			"ref_card_button": boolSchema("Кнопка «Открыть карточку» у этого ссылочного поля: явное значение сильнее ключей формы ref_card_button и ref_card_button_admin_only"),
			"choice_filter": map[string]any{
				"type":        "array",
				"minItems":    1,
				"maxItems":    8,
				"uniqueItems": false,
				"items":       map[string]any{"oneOf": []any{condition, queryCondition}},
				"description": "Условия зависимого подбора; соединяются через AND",
			},
		},
	}
	return map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"title":                "OneBase managed form",
		"type":                 "object",
		"additionalProperties": true,
		"properties": map[string]any{
			"schema": stringSchema("Версия схемы, сейчас onebase.form/v1"),
			"actions": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
				"properties": map[string]any{
					"copy": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"properties": map[string]any{
							"visible": boolSchema("false — скрыть кнопку «Скопировать»; отсутствие ключа или true сохраняет кнопку при праве создания. Право создания, «Создать» и прямой адрес ?copy= не меняются"),
						},
					},
				},
			},
			"form": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
				"properties": map[string]any{
					"ref_card_button":            boolSchema("false — убрать кнопку «Открыть карточку» у всех ссылочных полей формы"),
					"ref_card_button_admin_only": boolSchema("true — кнопку «Открыть карточку» видит только администратор; настройка интерфейса, не защита"),
				},
			},
			"elements": arrayOf(element),
		},
	}
}
