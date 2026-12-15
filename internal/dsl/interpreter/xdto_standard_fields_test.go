package interpreter

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ivantit66/onebase/internal/metadata"
)

// Стандартный элемент XDTO у 1С — наименование, код, номер и дата объекта.
// Когда у объекта есть и русский стандартный реквизит, и прикладной с
// английским именем того же элемента, стандартный элемент несёт русский
// (так его поймёт получатель-1С), а прикладной едет отдельным элементом
// Attribute.<Имя>. Обмен в обе стороны сохраняет оба значения, а XML,
// пришедший из 1С, заполняет русский реквизит, а не прикладной.
func TestXDTOSerializerStandardElementCarriesRussianField(t *testing.T) {
	const ref = "11111111-1111-1111-1111-111111111111"
	for _, tc := range []struct {
		kind             metadata.Kind
		english, russian string
		fieldType        metadata.FieldType
		fromOneC, app    string // значения в XML
		appLiteral       string // то же прикладное значение литералом DSL
	}{
		{metadata.KindCatalog, "Description", "Наименование", metadata.FieldTypeString,
			"Болт М6", "Длинное описание", `"Длинное описание"`},
		{metadata.KindCatalog, "Code", "Код", metadata.FieldTypeString,
			"002", "EXT-17", `"EXT-17"`},
		{metadata.KindDocument, "Number", "Номер", metadata.FieldTypeString,
			"000001", "ВХ-5", `"ВХ-5"`},
		{metadata.KindDocument, "Date", "Дата", metadata.FieldTypeDate,
			"2026-09-08T12:30:00", "2026-10-01T00:00:00", `Дата(2026, 10, 1)`},
	} {
		for _, englishFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/englishFirst=%t", tc.english, englishFirst), func(t *testing.T) {
				fields := []metadata.Field{
					{Name: tc.russian, Type: tc.fieldType},
					{Name: tc.english, Type: tc.fieldType},
				}
				if englishFirst {
					fields[0], fields[1] = fields[1], fields[0]
				}
				ent := &metadata.Entity{Name: "Товары", Kind: tc.kind, Fields: fields}
				root := "CatalogObject.Товары"
				if tc.kind == metadata.KindDocument {
					root = "DocumentObject.Товары"
				}
				// Так пишет объект сама 1С: стандартный элемент, без прикладного.
				fromOneC := "<" + root + ` xmlns="http://v8.1c.ru/8.1/data/enterprise/current-config">` +
					"<Ref>" + ref + "</Ref><DeletionMark>false</DeletionMark>" +
					"<" + tc.english + ">" + tc.fromOneC + "</" + tc.english + "></" + root + ">"
				result, err := runXDTOScript(t, ent, fromOneC, `
 Об = СериализаторXDTO.ПрочитатьXML(Вход);
 ЭтотОбъект.ИзОдинЭсРусский = Об.`+tc.russian+`;
 ЭтотОбъект.ИзОдинЭсПрикладной = Об.`+tc.english+`;
 Об.`+tc.english+` = `+tc.appLiteral+`;
 ЭтотОбъект.XML = СериализаторXDTO.ЗаписатьXML(Об);
 Повтор = СериализаторXDTO.ПрочитатьXML(ЭтотОбъект.XML);
 ЭтотОбъект.Русский = Повтор.`+tc.russian+`;
 ЭтотОбъект.Прикладной = Повтор.`+tc.english+`;`)
				if err != nil {
					t.Fatal(err)
				}
				if got := xdtoText(result.Get("ИзОдинЭсРусский")); got != tc.fromOneC {
					t.Errorf("стандартный <%s> из 1С попал не в %s: %s=%q, %s=%v",
						tc.english, tc.russian, tc.russian, got, tc.english, result.Get("ИзОдинЭсПрикладной"))
				}
				if got := xdtoText(result.Get("ИзОдинЭсПрикладной")); got != "" {
					t.Errorf("стандартный <%s> из 1С заполнил прикладной %s=%q", tc.english, tc.english, got)
				}
				xml := result.Get("XML").(string)
				for _, want := range []string{
					"<" + tc.english + ">" + tc.fromOneC + "</" + tc.english + ">",
					"<Attribute." + tc.english + ">" + tc.app + "</Attribute." + tc.english + ">",
				} {
					if strings.Count(xml, want) != 1 {
						t.Errorf("в XML нет ровно одного %s:\n%s", want, xml)
					}
				}
				if strings.Contains(xml, "<"+tc.russian+">") {
					t.Errorf("русский стандартный реквизит выгружен отдельным элементом:\n%s", xml)
				}
				if got := xdtoText(result.Get("Русский")); got != tc.fromOneC {
					t.Errorf("после обмена %s=%q, ожидалось %q", tc.russian, got, tc.fromOneC)
				}
				if got := xdtoText(result.Get("Прикладной")); got != tc.app {
					t.Errorf("после обмена %s=%q, ожидалось %q", tc.english, got, tc.app)
				}
			})
		}
	}
}

// Прикладной реквизит с именем стандартного элемента без русского двойника —
// Ref или DeletionMark — тоже едет своим элементом: иначе второй <Ref> ронял
// разбор, а второй <DeletionMark> подменял пометку удаления объекта.
func TestXDTOSerializerAttributeNamedLikeStateElement(t *testing.T) {
	const ref = "11111111-1111-1111-1111-111111111111"
	ent := &metadata.Entity{Name: "Товары", Kind: metadata.KindCatalog, Fields: []metadata.Field{
		{Name: "Наименование", Type: metadata.FieldTypeString},
		{Name: "Ref", Type: metadata.FieldTypeString},
		{Name: "DeletionMark", Type: metadata.FieldTypeBool},
	}}
	input := `<CatalogObject.Товары xmlns="http://v8.1c.ru/8.1/data/enterprise/current-config">` +
		"<Ref>" + ref + "</Ref><DeletionMark>false</DeletionMark><Description>Болт</Description></CatalogObject.Товары>"
	result, err := runXDTOScript(t, ent, input, `
 Об = СериализаторXDTO.ПрочитатьXML(Вход);
 Об.Ref = "артикул-7";
 Об.DeletionMark = Истина;
 ЭтотОбъект.XML = СериализаторXDTO.ЗаписатьXML(Об);
 Повтор = СериализаторXDTO.ПрочитатьXML(ЭтотОбъект.XML);
 ЭтотОбъект.Ref = Повтор.Ref;
 ЭтотОбъект.DeletionMark = Повтор.DeletionMark;
 ЭтотОбъект.XML2 = СериализаторXDTO.ЗаписатьXML(Повтор);`)
	if err != nil {
		t.Fatal(err)
	}
	// Второй круг: ссылка и пометка удаления объекта пережили обмен, а не
	// подменились прикладными реквизитами с теми же именами.
	for _, key := range []string{"XML", "XML2"} {
		xml := result.Get(key).(string)
		for _, want := range []string{
			"<Ref>" + ref + "</Ref>", "<DeletionMark>false</DeletionMark>",
			"<Attribute.Ref>артикул-7</Attribute.Ref>", "<Attribute.DeletionMark>true</Attribute.DeletionMark>",
		} {
			if strings.Count(xml, want) != 1 {
				t.Errorf("%s: нет ровно одного %s:\n%s", key, want, xml)
			}
		}
	}
	if got := fmt.Sprint(result.Get("Ref")); got != "артикул-7" {
		t.Errorf("прикладной Ref после обмена = %q", got)
	}
	if got := result.Get("DeletionMark"); got != true {
		t.Errorf("прикладной DeletionMark после обмена = %v", got)
	}
}

func xdtoText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case time.Time:
		if t.IsZero() {
			return ""
		}
		return t.Format("2006-01-02T15:04:05")
	}
	return fmt.Sprint(v)
}
