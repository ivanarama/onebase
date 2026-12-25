package ui

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestEmptyDateMatrix(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	for _, name := range []string{"UTC", "Etc/GMT-3", "Etc/GMT+5", "Europe/Moscow", "America/New_York"} {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		time.Local = loc
		t.Run(name, func(t *testing.T) {
			dbtest.ForEachDialect(t, checkStoredDates)
		})
	}
}

func checkStoredDates(t *testing.T, db *storage.DB) {
	t.Helper()
	ctx := t.Context()
	date := metadata.Field{Name: "Момент", Type: metadata.FieldTypeDate}
	cat := &metadata.Entity{Name: "Даты", Kind: metadata.KindCatalog,
		Fields: []metadata.Field{{Name: "Наименование", Type: metadata.FieldTypeString}, date, {Name: "НеЗадан", Type: metadata.FieldTypeDate}}}
	doc := &metadata.Entity{Name: "Акт", Kind: metadata.KindDocument,
		Fields:     []metadata.Field{{Name: "Номер", Type: metadata.FieldTypeString}, date},
		TableParts: []metadata.TablePart{{Name: "Строки", Fields: []metadata.Field{date}}}}
	ir := &metadata.InfoRegister{Name: "Сроки", Periodic: true,
		Dimensions: []metadata.Field{{Name: "КлючДата", Type: metadata.FieldTypeDate}},
		Resources:  []metadata.Field{date}}
	opts := runtime.LoadOptions{Entities: []*metadata.Entity{cat, doc}, InfoRegs: []*metadata.InfoRegister{ir}}
	if err := db.Migrate(ctx, opts.Entities); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateInfoRegisters(ctx, opts.InfoRegs); err != nil {
		t.Fatal(err)
	}
	reg := runtime.NewRegistry()
	reg.Load(opts)
	s := &Server{store: db, reg: reg, interp: interpreter.New(), lockMgr: runtime.NewLockManager(), messages: NewMessageStore()}
	s.entitySvc = s.newEntityService(nil)
	script := `
 К = Справочники.Даты.Создать();
 К.Наименование = "тест";
 Если К.НеЗадан <> '00010101' Тогда Возврат "новый объект"; КонецЕсли;
 К.Момент = Дата(1,1,1);
 К.Записать();
 К = К.Ссылка.ПолучитьОбъект();
 К.Записать();
 Д = Документы.Акт.Создать();
 Д.Номер = "001";
 Д.Момент = '00010101';
 Стр = Д.Строки.Добавить();
 Стр.Момент = Дата(1,1,1);
 Д.Записать();
 Д = Д.Ссылка.ПолучитьОбъект();
 Р = РегистрыСведений.Сроки.СоздатьМенеджерЗаписи();
 Р.Период = '00010101';
 Р.КлючДата = Дата(1,1,1);
 Р.Момент = Дата("00010101");
 Р.Записать();
 Р.Момент = Дата(2026,1,1);
 Если Не Р.Прочитать() Тогда Возврат "ключ"; КонецЕсли;
 Р.Записать();
 `
	check := func(expr string) {
		script += "Зн = " + expr + ";\n" + `Если Зн <> '00010101' Или ЗначениеЗаполнено(Зн)
 Или Год(Зн) <> 1 Или Месяц(Зн) <> 1 Или День(Зн) <> 1
 Или Час(Зн) <> 0 Или Минута(Зн) <> 0 Или Секунда(Зн) <> 0
 Или Формат(Зн,"ДФ=HH") <> "" Или Формат(Зн,"ДП=нет;ДЛФ=D") <> "нет" Тогда Возврат "` + expr + `"; КонецЕсли;
 `
	}
	for _, expr := range []string{"К.Момент", "К.НеЗадан", "Д.Момент", "Д.Строки.Получить(0).Момент", "Р.Момент"} {
		check(expr)
	}
	for _, src := range []string{"Справочник.Даты", "Документ.Акт", "РегистрСведений.Сроки"} {
		fields := "Момент"
		if strings.HasPrefix(src, "Регистр") {
			fields += ", КлючДата, Период"
		}
		script += `З = Новый Запрос; З.Текст = "ВЫБРАТЬ ` + fields + ` ИЗ ` + src + `"; Результат = З.Выполнить();
 Если Результат.Количество() <> 1 Тогда Возврат "число строк"; КонецЕсли; В = Результат[0];
 `
		for _, field := range strings.Split(fields, ", ") {
			check("В." + field)
		}
	}
	got, err := runFindDSL(t, s, ctx, "Функция Тест()\n"+script+"Возврат Истина;\nКонецФункции")
	if err != nil || got != true {
		t.Fatalf("result=%v err=%v", got, err)
	}
	// Проверяем повторную запись уже прочитанного значения. Два осенних
	// 01:30 в Нью-Йорке должны остаться разными моментами.
	for _, stamp := range []string{
		"0000-12-31T23:59:59Z", "0001-01-01T00:00:01Z",
		"2026-03-08T01:59:59-05:00", "2026-03-08T03:00:00-04:00",
		"2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00",
	} {
		want, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			t.Fatal(err)
		}
		result, err := runFindDSL(t, s, ctx, `Функция Тест()
 К = Справочники.Даты.НайтиПоНаименованию("тест").ПолучитьОбъект();
 К.Момент = Дата("`+stamp+`");
 К.Записать();
 К = К.Ссылка.ПолучитьОбъект();
 Если Не ЗначениеЗаполнено(К.Момент) Тогда Возврат Ложь; КонецЕсли;
 К.Записать();
 З = Новый Запрос;
 З.Текст = "ВЫБРАТЬ Момент ИЗ Справочник.Даты";
 Возврат З.Выполнить()[0].Момент;
КонецФункции`)
		if value, ok := result.(time.Time); err != nil || !ok || !value.Equal(want) {
			t.Fatalf("%s: %v, %v", stamp, result, err)
		}
	}

	// Старый UTC+3: в PostgreSQL астрономический год 0 — 1 BC.
	raw := "0000-12-31T21:00:00Z"
	if db.IsPostgres() {
		raw = "0001-12-31 21:00:00+00 BC"
	}
	if _, err := db.Exec(ctx, `UPDATE "даты" SET "момент"=$1, "незадан"=NULL`, raw); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		t.Helper()
		var v string
		if err := db.QueryRow(ctx, `SELECT CAST("момент" AS TEXT) FROM "даты" WHERE "незадан" IS NULL`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := snapshot()
	// В DSL объявленное поле получает типизированную пустоту. SQL NULL сохраняется.
	got, err = runFindDSL(t, s, ctx, `Функция Тест()
 З = Новый Запрос;
 З.Текст = "ВЫБРАТЬ Момент, НеЗадан ИЗ Справочник.Даты";
 В = З.Выполнить()[0];
 Возврат В.Момент = Дата("0001-01-01T00:00:00+03:00") И ЗначениеЗаполнено(В.Момент)
 И В.НеЗадан = '00010101' И Не ЗначениеЗаполнено(В.НеЗадан);
КонецФункции`)
	if err != nil || got != true || snapshot() != before {
		t.Fatalf("historical date %q: %v, %v", before, got, err)
	}
}
