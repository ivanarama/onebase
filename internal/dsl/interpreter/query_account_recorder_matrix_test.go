package interpreter_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

func TestQueryAccountRecorder(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		chart := &metadata.ChartOfAccounts{Name: "Главный", Accounts: []metadata.Account{
			{Code: "41", Name: "Товары", Kind: "active"},
			{Code: "60", Name: "Поставщики", Kind: "passive"},
		}}
		ar := &metadata.AccountRegister{Name: "Бух", Accounts: chart.Name, Resources: []metadata.Field{{Name: "Сумма", Type: "number"}}}
		reg := runtime.NewRegistry()
		reg.LoadAccountRegisters([]*metadata.AccountRegister{ar}, []*metadata.ChartOfAccounts{chart})
		require.NoError(t, db.EnsureAccountsTable(ctx))
		require.NoError(t, db.SyncAccounts(ctx, []*metadata.ChartOfAccounts{chart}))
		require.NoError(t, db.MigrateAccountRegisters(ctx, []*metadata.AccountRegister{ar}))
		period := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		id := uuid.New()
		for _, doc := range []uuid.UUID{uuid.New(), id} {
			require.NoError(t, db.WriteAccountMovements(ctx, ar.Name, "Операция", doc, []map[string]any{
				{"счётдт": "41", "счёткт": "60", "Сумма": 100},
			}, ar, &period))
		}
		for _, tc := range []struct{ name, query, field string }{
			{"bare", "ВЫБРАТЬ Регистратор ИЗ РегистрБухгалтерии.Бух ГДЕ Регистратор = &Док", "Регистратор"},
			{"alias", "ВЫБРАТЬ Б.Регистратор КАК Документ ИЗ РегистрБухгалтерии.Бух КАК Б ГДЕ Б.Регистратор = &Док", "Документ"},
			{"derived", "ВЫБРАТЬ П.Регистратор ИЗ (ВЫБРАТЬ Б.Регистратор ИЗ РегистрБухгалтерии.Бух КАК Б) КАК П ГДЕ П.Регистратор = &Док", "Регистратор"},
			{"star", "ВЫБРАТЬ П.Регистратор ИЗ (ВЫБРАТЬ Б.* ИЗ РегистрБухгалтерии.Бух КАК Б) КАК П ГДЕ П.Регистратор = &Док", "Регистратор"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := fmt.Sprintf(`Процедура Тест()
					Запрос = Новый Запрос;
					Запрос.Текст = "%s";
					Запрос.УстановитьПараметр("Док", "%s");
					Строки = Запрос.Выполнить();
					Если Строки.Количество() <> 1 Тогда
						ВызватьИсключение "Ожидалась одна проводка";
					КонецЕсли;
					Возврат Строки[0].%s;
				КонецПроцедуры`, tc.query, id.String(), tc.field)
				require.Equal(t, id.String(), fmt.Sprint(evalQuery(t, src, db, reg)))
			})
		}
	})
}
