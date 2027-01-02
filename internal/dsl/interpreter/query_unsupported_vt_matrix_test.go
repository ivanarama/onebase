package interpreter_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestQueryUnsupportedRegisterVT(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		reg := runtime.NewRegistry()
		reg.LoadAccountRegisters([]*metadata.AccountRegister{{Name: "Бух"}}, nil)
		for _, tc := range []struct{ source, table, kind, available string }{
			{"РегистрБухгалтерии.Бух", "ОборотыДтКт", "бухгалтерии", "Остатки(), Обороты()"},
			{"РегистрБухгалтерии.Бух", "ОстаткиИОбороты", "бухгалтерии", "Остатки(), Обороты()"},
			{"РегистрБухгалтерии.Бух", "СрезПоследних", "бухгалтерии", "Остатки(), Обороты()"},
			{"РегистрНакопления.Склад", "Остатк", "накопления", "Остатки(), Обороты(), ОстаткиИОбороты()"},
			{"РегистрСведений.Цены", "Обороты", "сведений", "СрезПоследних(), СрезПервых()"},
			{"AccountingRegister.Бух", "BalancesAndTurnovers", "бухгалтерии", "Остатки(), Обороты()"},
		} {
			t.Run(tc.table, func(t *testing.T) {
				src := fmt.Sprintf(`Процедура Тест()
					Запрос = Новый Запрос;
					Запрос.Текст = "ВЫБРАТЬ * ИЗ %s.%s()";
					Попытка
						Запрос.Выполнить();
					Исключение
						Возврат ОписаниеОшибки();
					КонецПопытки;
					Возврат "без ошибки";
				КонецПроцедуры`, tc.source, tc.table)
				got := evalQuery(t, src, db, reg)
				want := fmt.Sprintf("Ошибка запроса: виртуальная таблица %q у регистра %s не поддерживается. Доступны %s", tc.table, tc.kind, tc.available)
				require.Contains(t, got, want)
			})
		}
	})
}
