package converter_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivantit66/onebase/internal/converter"
	"github.com/ivantit66/onebase/internal/metadata"
)

// Регистр сведений 1С переносится целиком: реквизиты — значения записи, как и
// ресурсы, — доезжают до загруженного регистра, а режим записи «подчинён
// регистратору» становится recorder: true. Раньше конвертер писал реквизиты
// ключом attributes:, которого загрузчик регистра сведений не знает, и оба
// свойства пропадали молча — без строки в conversion_report.txt.
func TestConvertInformationRegisterAttributesAndWriteMode(t *testing.T) {
	type register struct {
		name, periodicity, writeMode string
	}
	registers := []register{
		{name: "КурсыВалют", periodicity: "RecorderPosition", writeMode: "RecorderSubordinate"},
		{name: "ЦеныНоменклатуры", periodicity: "Day", writeMode: "Independent"},
		{name: "СтатусыЗаказов", periodicity: "Nonperiodical", writeMode: "RecorderSubordinate"},
		// Периодичность по позиции регистратора бывает только у подчинённого
		// регистра: без явного режима записи он всё равно не независимый.
		{name: "ДвиженияКурсов", periodicity: "RecorderPosition"},
		{name: "Будущий", periodicity: "Day", writeMode: "UnknownWriteMode"},
	}
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			src := t.TempDir()
			out := filepath.Join(t.TempDir(), "result")
			for _, reg := range registers {
				writeInfoRegisterXML(t, src, legacy, reg.name, reg.periodicity, reg.writeMode)
			}
			if _, err := converter.Convert(converter.Options{SourceDir: src, OutDir: out}); err != nil {
				t.Fatal(err)
			}

			for name, want := range map[string]bool{
				"курсывалют": true, "ценыноменклатуры": false, "статусызаказов": true,
				"движениякурсов": true, "будущий": false,
			} {
				ir, err := metadata.LoadInfoRegisterFile(filepath.Join(out, "inforegs", name+".yaml"))
				if err != nil {
					t.Fatal(err)
				}
				if ir.Recorder != want {
					t.Errorf("%s: recorder=%t, ожидалось %t", name, ir.Recorder, want)
				}
				if got := fieldNames(ir.Dimensions); got != "Валюта" {
					t.Errorf("%s: измерения %q", name, got)
				}
				// Реквизит Источник — такое же значение записи, как ресурс Курс.
				if got := fieldNames(ir.Resources); got != "Курс,Источник" {
					t.Errorf("%s: ресурсы %q, ожидалось «Курс,Источник»", name, got)
				}
			}

			report := readFile(t, filepath.Join(out, "conversion_report.txt"))
			for _, note := range []string{
				`КурсыВалют: WriteMode="RecorderSubordinate" перенесено как recorder: true`,
				`КурсыВалют: реквизиты Источник перенесены в resources`,
				`ДвиженияКурсов: режим записи не указан, но периодичность RecorderPosition`,
				`Будущий: WriteMode="UnknownWriteMode" не распознан`,
			} {
				if !strings.Contains(report, note) {
					t.Errorf("нет пояснения %q в отчёте:\n%s", note, report)
				}
			}
			if strings.Contains(report, `ЦеныНоменклатуры: WriteMode`) {
				t.Errorf("независимый регистр не требует пояснения о режиме записи:\n%s", report)
			}
		})
	}
}

// writeInfoRegisterXML кладёт регистр сведений с измерением Валюта, ресурсом
// Курс и реквизитом Источник в формате выгрузки 8.3 либо в старом Metadata.xml.
func writeInfoRegisterXML(t *testing.T, src string, legacy bool, name, periodicity, writeMode string) {
	t.Helper()
	props := "<Name>" + name + "</Name><InformationRegisterPeriodicity>" + periodicity + "</InformationRegisterPeriodicity>"
	if writeMode != "" {
		props += "<WriteMode>" + writeMode + "</WriteMode>"
	}
	dir := filepath.Join(src, "InformationRegisters")
	if legacy {
		field := func(tag, fieldName, typ string) string {
			return "<" + tag + "><Properties><Name>" + fieldName + "</Name><Type><Types><Type>" + typ +
				"</Type></Types></Type></Properties></" + tag + ">"
		}
		xml := "<Properties>" + props +
			"<Dimensions>" + field("Dimension", "Валюта", "xs:string") + "</Dimensions>" +
			"<Resources>" + field("Resource", "Курс", "xs:decimal") + "</Resources>" +
			"<Attributes>" + field("Attribute", "Источник", "xs:string") + "</Attributes>" +
			"</Properties>"
		extDir := filepath.Join(dir, name, "Ext")
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(extDir, "Metadata.xml"), []byte(xml), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	field := func(tag, fieldName, typ string) string {
		return "<" + tag + "><Properties><Name>" + fieldName + "</Name>" +
			`<Type><Type xmlns="http://v8.1c.ru/8.1/data/core">` + typ + "</Type></Type>" +
			"</Properties></" + tag + ">"
	}
	writeV83(t, dir, name, "<MetaDataObject><InformationRegister><Properties>"+props+"</Properties><ChildObjects>"+
		field("Dimension", "Валюта", "xs:string")+
		field("Resource", "Курс", "xs:decimal")+
		field("Attribute", "Источник", "xs:string")+
		"</ChildObjects></InformationRegister></MetaDataObject>")
}

func fieldNames(fields []metadata.Field) string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	return strings.Join(names, ",")
}
