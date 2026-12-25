package interpreter_test

import (
	"testing"
	"time"
	_ "time/tzdata"
)

// Пустая дата не заполнена — как в 1С. Пока она считалась заполненной, типовая
// подстановка «нет даты — берём текущую» молча не срабатывала: срез версионного
// регистра уходил на 01.01.0001, правил там нет, и проверка, которая должна была
// заблокировать запись, просто не находилась. Ошибки при этом не было.
func TestEmptyDateIsNotFilled(t *testing.T) {
	localZone := time.FixedZone("UTC+3", 3*60*60)
	tests := []struct {
		name  string
		value time.Time
		want  string
	}{
		{name: "zero", value: time.Time{}, want: "false/true"},
		{name: "database UTC", value: time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), want: "false/true"},
		{name: "local zone", value: time.Date(1, 1, 1, 0, 0, 0, 0, localZone), want: "true/false"},
		{name: "zero in driver zone", value: time.Time{}.In(localZone), want: "false/true"},
		{name: "time on first day", value: time.Date(1, 1, 1, 12, 0, 0, 0, time.UTC), want: "true/false"},
		{name: "nanosecond on first day", value: time.Date(1, 1, 1, 0, 0, 0, 1, time.UTC), want: "true/false"},
		{name: "real date", value: time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC), want: "true/false"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := evalWithVars(t, `Функция Тест()
  Возврат Строка(ЗначениеЗаполнено(ДатаПроверки)) + "/" + Строка(Пустая(ДатаПроверки));
КонецФункции`, map[string]any{"ДатаПроверки": tt.value})
			if got != tt.want {
				t.Errorf("ЗначениеЗаполнено/Пустая(%v) = %v, ожидалось %s", tt.value, got, tt.want)
			}
		})
	}
}

func TestEmptyDateContract(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	for _, zone := range []string{"UTC", "Etc/GMT-3", "Etc/GMT+5", "Europe/Moscow", "America/New_York"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		time.Local = loc
		t.Run(zone, func(t *testing.T) {
			for expr, want := range map[string]any{
				`Строка(КонецГода(Дата(1,1,1)))`:                   "31.12.0001 23:59:59",
				`НачалоДня(КонецДня(Дата(0))) = Дата(0)`:           true,
				`ЗначениеЗаполнено(НачалоДня(Дата(1,1,1,12,0,0)))`: false,
			} {
				if got := evalWithVars(t, "Функция Тест()\n Возврат "+expr+";\nКонецФункции", nil); got != want {
					t.Errorf("%s = %v, ожидалось %v", expr, got, want)
				}
			}
			for _, expr := range []string{`'00010101'`, `'00010101000000'`, `Дата(0)`, `Дата(1,1,1)`, `Дата(1,1,1,0,0,0)`, `Дата("01.01.0001")`, `Дата("00010101000000")`, `Дата(10101000000)`, `Дата("0001-01-01T03:00:00+03:00")`, `Дата(ИзБазы)`} {
				got := evalWithVars(t, `Функция Тест()
 Д = `+expr+`;
 М = Новый Соответствие;
 М.Вставить(Д, 1);
 Возврат Д = '00010101' И М.Получить('00010101') = 1 И Пустая(Д)
 И Не ЗначениеЗаполнено(Д) И Число(Д) = 0 И Строка(Д) = "01.01.0001 00:00:00"
 И Формат(Д) = "" И Формат(Д,"ДФ=HH;ДП=нет") = "нет" И Формат(Д,"ХДП=нет") = ""
 И Формат(Д,"ДФ='x;ДП=ошибка';ДП='нет;даты'") = "нет;даты"
 И НачалоДня(Д) = Д И КонецДня(Д) = Дата(1,1,1,23,59,59)
 И Д + 0 = Д И Д + 1 > Д И Д + 1 = Следующая;
КонецФункции`, map[string]any{"ИзБазы": time.Time{}.In(loc), "Следующая": time.Time{}.Add(time.Second)})
				if got != true {
					t.Errorf("%s: %v", expr, got)
				}
			}
			for _, stamp := range []string{"0001-01-01T00:00:00+03:00", "0001-01-01T00:00:00.000000001Z", "0000-12-31T23:59:59Z", "2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00"} {
				want, err := time.Parse(time.RFC3339Nano, stamp)
				if err != nil {
					t.Fatal(err)
				}
				if got := evalWithVars(t, `Функция Тест()
 Д = Дата(Ввод);
 Возврат Д = Ожидание И Дата(Д) = Д И ЗначениеЗаполнено(Д) И Д <> '00010101';
КонецФункции`, map[string]any{"Ввод": stamp, "Ожидание": want}); got != true {
					t.Errorf("%s: %v", stamp, got)
				}
			}
		})
	}
}
