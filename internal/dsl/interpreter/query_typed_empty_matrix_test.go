package interpreter_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dbtest"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dsl/lexer"
	"github.com/ivantit66/onebase/internal/dsl/parser"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/query"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
)

type typedQueryRegisterRegistry struct {
	registers []*metadata.Register
}

func (r *typedQueryRegisterRegistry) Registers() []*metadata.Register { return r.registers }
func (r *typedQueryRegisterRegistry) InfoRegisters() []*metadata.InfoRegister {
	return nil
}
func (r *typedQueryRegisterRegistry) AccountRegisters() []*metadata.AccountRegister {
	return nil
}
func (r *typedQueryRegisterRegistry) Entities() []*metadata.Entity { return nil }

func typedQueryEntities() []*metadata.Entity {
	return []*metadata.Entity{
		{
			Name: "Проекты", Kind: metadata.KindCatalog,
			Fields: []metadata.Field{{ID: "project_name", Name: "Наименование", Type: metadata.FieldTypeString}},
		},
		{
			Name: "Работы", Kind: metadata.KindDocument,
			Fields: []metadata.Field{
				{ID: "work_number", Name: "Номер", Type: metadata.FieldTypeString},
				{ID: "work_amount", Name: "Сумма", Type: metadata.FieldTypeNumber},
				{ID: "work_project", Name: "Проект", Type: metadata.FieldType("reference:Проекты"), RefEntity: "Проекты"},
			},
		},
	}
}

func TestQueryTypedEmpty_ПростаяПроекцияТипизируетNULLТолькоВДSL(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		entities := typedQueryEntities()
		require.NoError(t, db.Migrate(ctx, entities))
		require.NoError(t, db.Upsert(ctx, "Работы", uuid.New(), map[string]any{"Номер": "Р-1"}, entities[1]))

		compiled, err := query.Compile(
			`ВЫБРАТЬ Сумма ИЗ Документ.Работы`,
			query.CompileOpts{Entities: entities, Dialect: db.Dialect()},
		)
		require.NoError(t, err)
		rows, _, err := query.Run(ctx, db, &compiled)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Nil(t, rows[0]["сумма"], "общий query runner обязан сохранить SQL NULL")

		const src = `Процедура Тест()
			Запрос = Новый Запрос;
			Запрос.Текст = "ВЫБРАТЬ Сумма, Проект, Проект.Ссылка КАК ПроектСсылка ИЗ Документ.Работы";
			Стр = Запрос.Выполнить()[0];
			Возврат ТипЗнч(Стр.Сумма) + "|" + Строка(Стр.Сумма = 0)
				+ "|" + ТипЗнч(Стр.Проект) + "|" + Строка(Стр.Проект = "")
				+ "|" + ТипЗнч(Стр.ПроектСсылка) + "|" + Строка(ПустаяСсылка(Стр.ПроектСсылка));
		КонецПроцедуры`

		assert.Equal(t, "Число|true|Строка|true|СправочникСсылка.Проекты|true",
			runOnDBEntities(t, db, entities, src))
	})
}

func TestQueryTypedEmpty_СистемныеПоляРегистраДоступныВДSL(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		period := time.Date(2026, 9, 8, 12, 34, 56, 0, time.UTC)
		reg := &metadata.Register{
			Name:      "ОстаткиТипизация",
			Resources: []metadata.Field{{Name: "Количество", Type: metadata.FieldTypeNumber}},
		}
		registers := []*metadata.Register{reg}
		repository := &typedQueryRegisterRegistry{registers: registers}

		require.NoError(t, db.MigrateRegisters(ctx, registers))
		require.NoError(t, db.WriteMovements(ctx, reg.Name, "Пост", uuid.New(),
			[]map[string]any{{"ВидДвижения": "Приход", "Количество": float64(1)}}, reg, &period))

		const queryText = `ВЫБРАТЬ Период, ВидДвижения ИЗ РегистрНакопления.ОстаткиТипизация`
		periodResult := evalQuery(t, `Процедура Тест()
			Запрос = Новый Запрос;
			Запрос.Текст = "`+queryText+`";
			Возврат Запрос.Выполнить()[0].Период;
		КонецПроцедуры`, db, repository)
		actualPeriod, ok := periodResult.(time.Time)
		require.True(t, ok, "Период должен быть time.Time, получено %T", periodResult)
		assert.True(t, period.Equal(actualPeriod), "Период: %v", actualPeriod)

		movementResult := evalQuery(t, `Процедура Тест()
			Запрос = Новый Запрос;
			Запрос.Текст = "`+queryText+`";
			Возврат Запрос.Выполнить()[0].ВидДвижения;
		КонецПроцедуры`, db, repository)
		assert.Equal(t, "Приход", movementResult)
	})
}

func TestQueryJoinNumber(t *testing.T) {
	dbtest.ForEachDialect(t, func(t *testing.T, db *storage.DB) {
		ctx := context.Background()
		es := typedQueryEntities()
		es[1].Fields = append(es[1].Fields, metadata.Field{ID: "moment", Name: "Момент", Type: metadata.FieldTypeDate})
		es[0].Fields = append(es[0].Fields, metadata.Field{ID: "code", Name: "Сумма", Type: metadata.FieldTypeString})
		require.NoError(t, db.Migrate(ctx, es))
		for _, tc := range []struct {
			name   string
			amount any
			want   string
		}{
			{"Десять", 10, "Число|20"}, {"Ноль", 0, "Число|0"}, {"Дробь", 1.25, "Число|2.5"}, {"Пусто", nil, "Неопределено"}, {"Нет", nil, "Неопределено"},
		} {
			id := uuid.New()
			require.NoError(t, db.Upsert(ctx, "Проекты", id, map[string]any{"Наименование": tc.name, "Сумма": "10"}, es[0]))
			if tc.name != "Нет" {
				require.NoError(t, db.Upsert(ctx, "Работы", uuid.New(), map[string]any{"Номер": tc.name, "Проект": id.String(), "Сумма": tc.amount, "Момент": time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)}, es[1]))
			}
			for _, alias := range []string{"", " КАК Итог", " КАК ОченьДлинноеИмяЧисловогоПоляДляПроверкиВосстановления"} {
				key := "Сумма"
				if alias != "" {
					key = alias[len(" КАК "):]
				}
				expr := "ТипЗнч(Х)"
				if tc.amount != nil {
					expr += ` + "|" + Строка(Х + Х)`
				}
				run := func(sql string) any {
					return runOnDBEntities(t, db, es, `Процедура Тест()
 Запрос = Новый Запрос;
 Запрос.Текст = "`+sql+`";
 Стр = Запрос.Выполнить()[0];
 Х = Стр.`+key+`;
 Возврат `+expr+`;
 КонецПроцедуры`)
				}
				if tc.amount != nil {
					assert.Equal(t, tc.want, run("ВЫБРАТЬ Р.Сумма"+alias+" ИЗ Документ.Работы КАК Р ГДЕ Р.Номер = '"+tc.name+"'"))
				}
				expr += ` + "|" + ТипЗнч(Стр.Код) + "|" + Стр.Код`
				field := "Р.Сумма" + alias
				const code = "П.Сумма КАК Код"
				suffix := " ИЗ Справочник.Проекты КАК П ЛЕВОЕ СОЕДИНЕНИЕ Документ.Работы КАК Р ПО П.Ссылка = Р.Проект ГДЕ П.Наименование = '" + tc.name + "'"
				check := func(columns string) {
					assert.Equal(t, tc.want+"|Строка|10", run("ВЫБРАТЬ "+columns+suffix), columns)
				}
				check(field + ", " + code)
				if tc.name == "Десять" {
					// При совпадении физических имён последнее строковое поле не типизируется.
					assert.Equal(t, "Строка|1010|Строка|10", run("ВЫБРАТЬ "+field+", Цел(1.25), П.Сумма КАК "+key+", "+code+suffix))
				}
				for _, extra := range []string{
					"Цел(1.25)", "Цел(1.25) КАК Округлено", "АБС(Цел(-1.25))", "Цел(Окр(1.25))",
					"ЕстьNULL(Цел(1.25), 0)", "ВРег(НРег('abc'))", "Год(НачалоМесяца(Р.Момент))",
					"НачалоГода(Р.Момент)", "КонецДня(Р.Момент)", "Месяц(Р.Момент)", "День(НачалоДня(Р.Момент))",
					"1", "-1.25", "(1)", "'сумма'", "NULL", "ПУСТО", "АБС(1)", "АБС(2) КАК Функция", "1 КАК Один", "'10' КАК Текст", "NULL КАК Пропуск",
				} {
					check(field + ", " + extra + ", " + code)
					if tc.name == "Десять" {
						check(extra + ", " + field + ", " + code)
						check(code + ", " + field + ", " + extra)
					}
				}
			}
		}

		// Ссылка и id дают один SQL-ключ. Строка "10" из проекта
		// не должна получить тип числового поля работы (1.25).
		for _, tc := range []struct{ projection, want string }{
			{"Р.Сумма КАК Ссылка", "Число|1.25"},
			{"Р.Сумма КАК id, Цел(1.25), '10' КАК id", "Строка|10"},
			{"Р.Сумма КАК id, '10' КАК id", "Строка|10"},
			{"Р.Сумма КАК id, П.Сумма КАК Ссылка", "Строка|10"},
		} {
			got := runOnDBEntities(t, db, es, `Процедура Тест()
 Запрос = Новый Запрос;
 Запрос.Текст = "ВЫБРАТЬ `+tc.projection+` ИЗ Справочник.Проекты КАК П ЛЕВОЕ СОЕДИНЕНИЕ Документ.Работы КАК Р ПО П.Ссылка = Р.Проект ГДЕ Р.Номер = 'Дробь'";
 Стр = Запрос.Выполнить()[0];
 Возврат ТипЗнч(Стр.id) + "|" + Строка(Стр.id);
 КонецПроцедуры`)
			assert.Equal(t, tc.want, got, tc.projection)
		}

		const masked = `Процедура Тест()
 Запрос = Новый Запрос;
 Запрос.Текст = "ВЫБРАТЬ Р.Сумма, 1 ИЗ Справочник.Проекты КАК П ЛЕВОЕ СОЕДИНЕНИЕ Документ.Работы КАК Р ПО П.Ссылка = Р.Проект ГДЕ Р.Номер = 'Десять'";
 Возврат Запрос.Выполнить()[0].Сумма;
 КонецПроцедуры`
		prog, err := parser.New(lexer.New(masked, "test.os")).ParseProgram()
		require.NoError(t, err)
		guard := func(_ context.Context, _ query.Result, rows []map[string]any) (interpreter.GuardedColumns, error) {
			require.Len(t, rows, 1)
			rows[0]["сумма"] = "000"
			return interpreter.GuardedColumns{{"сумма": {}}}, nil
		}
		factory := interpreter.NewQueryFactoryGuarded(ctx, db, &entityReg{entities: es}, nil, guard)
		var result any
		require.NoError(t, interpreter.New().RunWithResult(prog.Procedures[0], runtime.NewObject("Test", metadata.KindDocument), &result, map[string]any{"__factory_Запрос": factory}))
		assert.Equal(t, "000", result)
	})
}
