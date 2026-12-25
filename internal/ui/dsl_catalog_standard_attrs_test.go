package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/project"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestDSLCatalogStandardAttrs(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		dir := t.TempDir()
		for path, body := range map[string]string{
			"catalogs/кат.yaml":  "name: Кат\nhierarchical: true\nfields:\n  - {name: Наименование, type: string}\n",
			"catalogs/вид.yaml":  "name: Вид\nfields:\n  - {name: ПометкаУдаления, type: string}\n",
			"catalogs/узлы.yaml": "name: Узлы\nhierarchical: true\nfields:\n  - {name: Наименование, type: string}\n",
			"src/узлы.posting.os": `Процедура ПриСозданииНового(Объект)
 Объект.ЭтоГруппа = Истина;
 Объект.Parent = Неопределено;
КонецПроцедуры`,
			"processors/создание.yaml": "name: Создание\n",
			"src/создание.proc.os": `Процедура Выполнить()
 У = Справочники.Узлы.Создать();
 Сообщить(У.ЭтоГруппа);
 Сообщить(У.IsFolder);
 Сообщить(У.Родитель = Неопределено);
 У.Наименование = "Корень";
 У.Записать();
 Сообщить(У.ЭтоГруппа);
КонецПроцедуры`,
			"processors/проба.yaml": "name: Проба\n",
			"src/проба.proc.os": `Процедура Выполнить()
 Г = Справочники.Кат.Создать();
 Сообщить(Г.ПометкаУдаления);
 Сообщить(Г.IsFolder);
 Сообщить(Г.Родитель.Пустая());
 Г.Наименование = "Группа";
 Г.ЭтоГруппа = Истина;
 Сообщить(Г.IsFolder);
 Г.Записать();
 Сообщить(Г.IsFolder);
 Сообщить(Г.Ссылка.ПолучитьОбъект().ЭтоГруппа);
 Т = Справочники.Кат.Создать();
 Т.Наименование = "Товар";
 Т.Родитель = Г.Ссылка;
 Т.Записать();
 Сообщить(Т.Parent);
 О = Т.Ссылка.ПолучитьОбъект();
 Сообщить(О.Родитель = Г.Ссылка);
 Сообщить(О["Parent"].ПолучитьОбъект().Наименование);
 Сообщить(О.DeletionMark);
 Т.Parent = Неопределено;
 Сообщить(Т.Родитель = Неопределено);
 Т.Записать();
 Сообщить(О.УдалитьЕслиНеИзменен());
 О.Прочитать();
 Сообщить(О.Parent.Пустая());
 О.Записать();
 Г.IsFolder = Ложь;
 Сообщить(Г.ЭтоГруппа);
 Г.Записать();
 Сообщить(Г.Ссылка.ПолучитьОбъект().ЭтоГруппа);
 В = Справочники.Вид.Создать();
 В.ПометкаУдаления = "поле";
 В.Записать();
 В.Прочитать();
 Сообщить(В.ПометкаУдаления);
 Сообщить(В.DeletionMark);
 Сообщить(В.IsFolder = Неопределено);
КонецПроцедуры`,
			"processors/метка.yaml": "name: Метка\n",
			"src/метка.proc.os": `Процедура Выполнить()
 О = Справочники.Кат.НайтиПоНаименованию("Товар").ПолучитьОбъект();
 Сообщить(О.ПометкаУдаления);
 Сообщить(О["DeletionMark"]);
КонецПроцедуры`,
		} {
			p := filepath.Join(dir, path)
			if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		proj, err := project.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer proj.Close()
		ctx := t.Context()
		if err := db.Migrate(ctx, proj.Entities); err != nil {
			t.Fatal(err)
		}
		run := func(proc string, want ...string) {
			t.Helper()
			got, failure, err := RunProcessorOffline(ctx, proj, db, proc, nil, nil)
			if err != nil || failure != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: %v / %v, got %q want %q", proc, err, failure, got, want)
			}
		}
		run("Создание", "true", "true", "true", "true")
		run("Проба", "false", "false", "true", "true", "true", "true", "Группа", "true", "Группа", "false", "true", "false", "true", "false", "false", "поле", "false", "true")
		if _, err := db.Exec(ctx, "UPDATE кат SET deletion_mark = TRUE"); err != nil {
			t.Fatal(err)
		}
		run("Метка", "true", "true")
	})
}
