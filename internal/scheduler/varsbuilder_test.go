package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ivantit66/onebase/internal/dsl/ast"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/dsl/lexer"
	"github.com/ivantit66/onebase/internal/dsl/parser"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/processor"
	"github.com/ivantit66/onebase/internal/runtime"
)

// runProcessor использует внешний VarsBuilder: переменные из него (например
// Справочники) доступны обработке задания; без builder'а — базовый набор.
func TestRunProcessor_UsesVarsBuilder(t *testing.T) {
	db, _ := openSchedulerTestDB(t)

	src := `Процедура Выполнить()
  Сообщить(МаркерВнешнегоОкружения());
КонецПроцедуры`
	l := lexer.New(src, "тест.proc.os")
	p := parser.New(l)
	prog, err := p.ParseProgram()
	require.NoError(t, err)

	reg := runtime.NewRegistry()
	reg.Load(runtime.LoadOptions{Programs: map[string]*ast.Program{"ТестЗадание": prog}})
	reg.LoadProcessors([]*processor.Processor{{Name: "ТестЗадание"}})

	interp := interpreter.New()
	interp.LookupProc = reg.GetModuleProc

	sched := New(db, reg, interp)
	marker := interpreter.BuiltinFunc(func(_ []any, _ string, _ int) (any, error) {
		return "из-внешнего-окружения", nil
	})
	collectorPassed := false
	sched.SetVarsBuilder(func(ctx context.Context, mc *runtime.MovementsCollector, messages *[]string) (map[string]any, *interpreter.TxState) {
		collectorPassed = messages != nil
		*messages = append(*messages, "из-хука-builder")
		return map[string]any{"МаркерВнешнегоОкружения": marker}, nil
	})

	out, err := sched.runProcessor(context.Background(), &metadata.ScheduledJob{
		Name: "Тест", Processor: "ТестЗадание",
	})
	require.NoError(t, err)
	assert.True(t, collectorPassed)
	assert.Equal(t, "из-хука-builder\nиз-внешнего-окружения", out)
}

// Регламентное задание не имеет документа-регистратора и не сбрасывает
// накопленные движения. Проверяем настоящий runProcessor, чтобы случайный
// WillPersist() в месте создания коллектора не превратил отказ в тихую потерю.
func TestRunProcessor_RejectsMovementsThatCannotPersist(t *testing.T) {
	db, _ := openSchedulerTestDB(t)

	src := `Процедура Выполнить()
  Движения.ОстаткиТоваров.Добавить();
КонецПроцедуры`
	prog, err := parser.New(lexer.New(src, "movements.proc.os")).ParseProgram()
	require.NoError(t, err)

	reg := runtime.NewRegistry()
	reg.Load(runtime.LoadOptions{
		Programs: map[string]*ast.Program{"ДвиженияЗадания": prog},
		Registers: []*metadata.Register{{
			Name:       "ОстаткиТоваров",
			Dimensions: []metadata.Field{{Name: "Номенклатура", Type: metadata.FieldTypeString}},
			Resources:  []metadata.Field{{Name: "Количество", Type: metadata.FieldTypeNumber}},
		}},
	})
	reg.LoadProcessors([]*processor.Processor{{Name: "ДвиженияЗадания"}})

	interp := interpreter.New()
	interp.LookupProc = reg.GetModuleProc
	sched := New(db, reg, interp)

	out, runErr := sched.runProcessor(context.Background(), &metadata.ScheduledJob{
		Name: "Проверка движений", Processor: "ДвиженияЗадания",
	})
	require.Error(t, runErr)
	assert.Empty(t, out)
	for _, want := range []string{
		"Движения.ОстаткиТоваров.Добавить()",
		"сохранять некуда",
		"регламентное задание",
	} {
		assert.Contains(t, runErr.Error(), want)
	}
}

func TestRunProcessorCleansOwnedDSLTransaction(t *testing.T) {
	db, _ := openSchedulerTestDB(t)

	l := lexer.New(`
Процедура Выполнить()
	НачатьТранзакцию();
КонецПроцедуры`, "open.proc.os")
	prog, err := parser.New(l).ParseProgram()
	require.NoError(t, err)
	reg := runtime.NewRegistry()
	reg.Load(runtime.LoadOptions{Programs: map[string]*ast.Program{"OpenJob": prog}})
	reg.LoadProcessors([]*processor.Processor{{Name: "OpenJob"}})
	interp := interpreter.New()
	interp.LookupProc = reg.GetModuleProc

	sched := New(db, reg, interp)
	sched.SetVarsBuilder(func(ctx context.Context, _ *runtime.MovementsCollector, _ *[]string) (map[string]any, *interpreter.TxState) {
		state := interpreter.NewTxState(ctx)
		return interpreter.NewTxFunctions(state, db), state
	})
	_, err = sched.runProcessor(context.Background(), &metadata.ScheduledJob{Name: "Open", Processor: "OpenJob"})
	if err == nil || !strings.Contains(err.Error(), interpreter.ErrTransactionLeftOpen.Error()) {
		t.Fatalf("runProcessor error = %v, want open-transaction error", err)
	}

	readCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var one int
	if err := db.QueryRow(readCtx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("scheduler left DB connection busy: one=%d err=%v", one, err)
	}
}

func TestExecuteJobOnceParameterContract(t *testing.T) {
	db, _ := openSchedulerTestDB(t)
	prog, err := parser.New(lexer.New("Процедура Выполнить(Region, Rate)\nСообщить(Region);\nСообщить(Rate);\nКонецПроцедуры", "budget.proc.os")).ParseProgram()
	require.NoError(t, err)
	reg := runtime.NewRegistry()
	reg.Load(runtime.LoadOptions{Programs: map[string]*ast.Program{"Budget": prog}})
	reg.LoadProcessors([]*processor.Processor{{Name: "Budget", Params: []processor.Param{
		{Name: "Region", Type: "string", Required: true},
		{Name: "Rate", Type: "number", Default: 20},
	}}})
	s := New(db, reg, interpreter.New())
	run := func(params map[string]any) (string, error) {
		t.Helper()
		require.NoError(t, s.LoadJobs([]*metadata.ScheduledJob{{
			Name: "Daily", Processor: "budget", Schedule: "@every 1h", Enabled: true, Params: params,
		}}))
		return s.ExecuteJobOnce(t.Context(), "Daily", nil)
	}
	out, err := run(map[string]any{"region": "North"})
	require.NoError(t, err)
	require.Equal(t, "North\n20", out)
	for _, params := range []map[string]any{nil, {"region": "  "}} {
		out, err := run(params)
		require.ErrorContains(t, err, "Region")
		require.Empty(t, out)
	}
	out, err = run(map[string]any{"region": "A", "REGION": "B"})
	require.ErrorContains(t, err, "несколько раз")
	require.Empty(t, out)
}

func TestExecuteJobOnceParameterOverrides(t *testing.T) {
	db, _ := openSchedulerTestDB(t)
	prog, err := parser.New(lexer.New("Процедура Выполнить(Region)\nСообщить(Region);\nКонецПроцедуры", "budget.proc.os")).ParseProgram()
	require.NoError(t, err)
	reg := runtime.NewRegistry()
	reg.Load(runtime.LoadOptions{Programs: map[string]*ast.Program{"Budget": prog}})
	reg.LoadProcessors([]*processor.Processor{{Name: "Budget", Params: []processor.Param{{Name: "Region", Type: "string"}}}})
	s := New(db, reg, interpreter.New())
	load := func(params map[string]any) {
		t.Helper()
		require.NoError(t, s.LoadJobs([]*metadata.ScheduledJob{{
			Name: "Daily", Processor: "Budget", Schedule: "@every 1h", Enabled: true, Params: params,
		}}))
	}
	for _, keys := range [][2]string{{"region", "Region"}, {"REGION", "region"}, {"Region", "Region"}} {
		load(map[string]any{keys[0]: "North"})
		out, err := s.ExecuteJobOnce(t.Context(), "Daily", map[string]any{keys[1]: "South"})
		require.NoError(t, err, "keys %v", keys)
		require.Equal(t, "South", out)
		out, err = s.ExecuteJobOnce(t.Context(), "Daily", nil)
		require.NoError(t, err)
		require.Equal(t, "North", out)
	}
	duplicates := map[string]any{"Region": "A", "region": "B"}
	_, err = s.ExecuteJobOnce(t.Context(), "Daily", duplicates)
	require.ErrorContains(t, err, "несколько раз")
	load(duplicates)
	_, err = s.ExecuteJobOnce(t.Context(), "Daily", map[string]any{"region": "South"})
	require.ErrorContains(t, err, "несколько раз")
}
