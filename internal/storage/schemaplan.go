package storage

// Безопасная реструктуризация схемы (план 81) — аналог «реструктуризации» 1С.
//
// До этого миграция была чисто аддитивной: `AddColumnIfMissing` добавлял новые
// колонки и не трогал существующие. Значит, переименование реквизита выглядело
// как «одно поле исчезло, другое появилось» и заводило новую ПУСТУЮ колонку —
// накопленные данные оставались в осиротевшей старой, невидимой приложению.
// Смена типа игнорировалась молча: колонка уже есть, добавлять нечего.
//
// Здесь появляется недостающее звено — устойчивая идентичность поля. Поле несёт
// необязательный `id`, а база помнит, какой колонке этот `id` соответствовал
// (таблица `_schema_fields`). Сравнив желаемое с запомненным и с фактической
// схемой, миграция отличает переименование от «удалить и создать».
//
// Три инварианта, которые тут важнее удобства:
//
//  1. Трогаем только СВОИ колонки — те, что записаны в карте. Колонки полей без
//     `id`, служебные (id, deletion_mark, _version, posted, period) и всё, чего
//     мы не заводили, планировщик не рассматривает вовсе.
//  2. Удаление — только по явному разрешению. Без него колонка остаётся
//     осиротевшей, а в отчёт идёт предупреждение.
//  3. Преобразование типа отменяется ДО потери данных: непреобразуемые значения
//     ищутся заранее, и миграция отказывается, а не портит колонку.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/ivantit66/onebase/internal/metadata"
)

// ChangeKind — вид изменения схемы.
type ChangeKind string

// Виды изменений.
const (
	ChangeAdd           ChangeKind = "add"             // новое поле → новая колонка
	ChangeRename        ChangeKind = "rename"          // поле переименовано → колонка переименована, данные на месте
	ChangeRetype        ChangeKind = "retype"          // изменился тип → преобразование колонки
	ChangeDrop          ChangeKind = "drop"            // поле удалено из метаданных → колонка лишняя
	ChangeRebindFieldID ChangeKind = "rebind-field-id" // та же колонка получает канонический ID
)

// SchemaChange — одно запланированное изменение схемы.
type SchemaChange struct {
	Table   string
	FieldID string
	Kind    ChangeKind
	// From/To — для rename прежнее и новое имя колонки; для retype в From
	// прежняя подпись типа, а в To имя колонки (менять её retype не может);
	// для add имя колонки в To, для drop — в From.
	From string
	To   string
	// Field — желаемое состояние поля (пусто для drop: поля уже нет).
	Field metadata.Field
	// Note — пояснение для человека: почему изменение опасно или что оно
	// сделает с данными.
	Note string
}

// Destructive сообщает, что изменение необратимо теряет данные.
//
// Это не только drop. Сужающий ретайп числа тоже теряет данные молча:
// number(15,2) → number(15,0) на PostgreSQL уходит в ALTER … USING
// …::NUMERIC(15,0), а NUMERIC с меньшим scale округляет — копеек больше нет.
// Проверка преобразуемости этого не ловит: «10.55» разбирается как число, ей
// целевая точность неизвестна. Поэтому такое изменение требует того же явного
// разрешения, что и удаление колонки.
func (c SchemaChange) Destructive() bool {
	return c.Kind == ChangeDrop || (c.Kind == ChangeRetype && retypeNarrows(c.From, c.Field))
}

// retypeNarrows сообщает, что новый тип вмещает меньше прежнего, то есть часть
// значений будет округлена или обрезана.
//
// Расширение (scale 0 → 2, разрядность 5 → 15) и снятие ограничений
// (number(15,2) → number без параметров) сужением не считаются: данные при них
// сохраняются полностью. Смена самого типа (строка → число) здесь ни при чём —
// её сторожит checkConvertible, которая честно смотрит на значения.
func retypeNarrows(from string, to metadata.Field) bool {
	if !strings.HasPrefix(from, "number(") || to.Type != metadata.FieldTypeNumber {
		return false
	}
	oldLen, oldScale := parseSignatureNumber(from)
	newLen, newScale := to.Length, to.Scale
	if newLen == 0 && newScale == 0 {
		return false // ограничения сняты — NUMERIC без параметров вмещает всё
	}
	if newScale < oldScale {
		return true // дробная часть округляется
	}
	// Целая часть — это разрядность минус масштаб: number(5,2) держит три знака
	// до запятой, и переход к number(4,2) обрежет значения от 100.
	return newLen-newScale < oldLen-oldScale
}

// String — строка плана для вывода `onebase migrate --dry-run`.
func (c SchemaChange) String() string {
	switch c.Kind {
	case ChangeAdd:
		return fmt.Sprintf("%s: добавить колонку %s (поле %s)", c.Table, c.To, c.Field.Name)
	case ChangeRename:
		return fmt.Sprintf("%s: переименовать колонку %s → %s (поле %s, данные сохраняются)", c.Table, c.From, c.To, c.Field.Name)
	case ChangeRetype:
		return fmt.Sprintf("%s: изменить тип колонки %s: %s → %s (поле %s)", c.Table, c.To, c.From, metadata.FieldSignature(c.Field), c.Field.Name)
	case ChangeDrop:
		return fmt.Sprintf("%s: удалить колонку %s вместе с данными (поле с id %s убрано из конфигурации)", c.Table, c.From, c.FieldID)
	case ChangeRebindFieldID:
		return fmt.Sprintf("%s: перепривязать колонку %s: id %s → %s (данные и колонка не меняются)", c.Table, c.To, c.From, c.FieldID)
	}
	return c.Table + ": " + string(c.Kind)
}

// SchemaOptions управляют реструктуризацией. Живут на подключении, а не в
// сигнатуре Migrate: миграцию вызывают из CLI, конфигуратора, проверки
// конфигурации и десятка тестов, и протаскивать флаги через все точки —
// шум, который ничего не даёт.
type SchemaOptions struct {
	// AllowDestructive разрешает удаление колонок. Без него лишние колонки
	// остаются осиротевшими и попадают в отчёт предупреждением.
	//
	// Пробного прогона здесь намеренно нет: Migrate в любом случае создаёт
	// таблицы и добавляет недостающие колонки, поэтому «dry-run миграции»
	// был бы обещанием, которого эта функция не выполняет. План строится
	// отдельным входом — PlanMigration, он не меняет ничего.
	AllowDestructive bool
	// AdoptIndexes confirms exact legacy definitions, never names or wildcards.
	AdoptIndexes []IndexAdoption
	// Report вызывается на каждое изменение — применённое или отложенное.
	// Второй аргумент: применено ли оно на самом деле.
	Report func(change SchemaChange, applied bool)
	// Warn receives diagnostics for untracked physical types, independently of
	// applied/skipped changes. Without a callback they go to the storage log.
	Warn func(warning SchemaTypeWarning)
}

// SetSchemaOptions задаёт режим реструктуризации для последующих миграций.
func (db *DB) SetSchemaOptions(opts SchemaOptions) { db.schemaOpts = opts }

// SchemaOptions возвращает текущий режим.
func (db *DB) SchemaOptions() SchemaOptions { return db.schemaOpts }

// EnsureSchemaMapSchema создаёт таблицу соответствия «id поля → колонка».
//
// Соответствие приходится хранить в базе: сама база знает только имена колонок,
// а связать имя с идентификатором поля можно лишь по памяти о том, как это поле
// называлось в прошлый раз.
func (db *DB) EnsureSchemaMapSchema(ctx context.Context) error {
	if _, err := db.Exec(ctx,
		`CREATE TABLE IF NOT EXISTS _schema_fields (
			table_name  TEXT NOT NULL,
			field_id    TEXT NOT NULL,
			column_name TEXT NOT NULL,
			field_type  TEXT NOT NULL,
			PRIMARY KEY (table_name, field_id)
		)`); err != nil {
		return fmt.Errorf("schema map: create _schema_fields: %w", err)
	}
	return nil
}

// schemaMapEntry — запомненное состояние поля.
type schemaMapEntry struct {
	Column string
	Type   string
}

// loadSchemaMap читает соответствие для таблицы (id поля → колонка и тип).
func (db *DB) loadSchemaMap(ctx context.Context, table string) (map[string]schemaMapEntry, error) {
	out := map[string]schemaMapEntry{}
	exists, err := db.TableExists(ctx, "_schema_fields")
	if err != nil {
		return nil, err
	}
	if !exists {
		return out, nil
	}
	rows, err := db.Query(ctx,
		`SELECT field_id, column_name, field_type FROM _schema_fields WHERE table_name = `+db.dialect.Placeholder(1),
		table)
	if err != nil {
		return nil, fmt.Errorf("schema map: read %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, col, typ string
		if err := rows.Scan(&id, &col, &typ); err != nil {
			return nil, fmt.Errorf("schema map: read %s: %w", table, err)
		}
		out[id] = schemaMapEntry{Column: col, Type: typ}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schema map: read %s: %w", table, err)
	}
	return out, nil
}

// saveSchemaMap перезаписывает соответствие для таблицы по текущим полям.
// Поля без id в карту не попадают — они живут в старом аддитивном режиме.
//
// deferred (field_id → подпись) переопределяет тип для полей, чьё изменение
// отложено: в карту тогда уходит фактическое состояние колонки, а не желаемое, —
// иначе следующий прогон не увидел бы отложенного расхождения (#612). Обычно пуст.
func (db *DB) saveSchemaMap(ctx context.Context, table string, fields []metadata.Field, deferred map[string]string) error {
	if err := db.EnsureSchemaMapSchema(ctx); err != nil {
		return err
	}
	d := db.dialect
	keep := map[string]bool{}
	for _, f := range fields {
		if f.ID == "" {
			continue
		}
		keep[f.ID] = true
		sig := metadata.FieldSignature(f)
		if actual, ok := deferred[f.ID]; ok {
			sig = actual // изменение отложено — храним прежнюю подпись колонки
		}
		q := fmt.Sprintf(
			`INSERT INTO _schema_fields (table_name, field_id, column_name, field_type) VALUES (%s, %s, %s, %s)
			 ON CONFLICT (table_name, field_id) DO UPDATE SET column_name = EXCLUDED.column_name, field_type = EXCLUDED.field_type`,
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		if _, err := db.Exec(ctx, q, table, f.ID, metadata.ColumnName(f), sig); err != nil {
			return fmt.Errorf("schema map: save %s.%s: %w", table, f.ID, err)
		}
	}
	// Забываем поле, только когда его колонки в таблице уже нет.
	//
	// Пока колонка жива, запись в карте — единственное, что помнит: эта колонка
	// принадлежала полю, которое убрали из конфигурации. Сотри её раньше — и
	// колонка станет «ничьей», а значит, `--allow-destructive` на следующем
	// запуске уже не найдёт, что удалять (ровно на это упал регресс).
	stored, err := db.loadSchemaMap(ctx, table)
	if err != nil {
		return err
	}
	actual, err := db.tableColumns(ctx, table)
	if err != nil {
		return err
	}
	for id, st := range stored {
		if keep[id] {
			continue
		}
		if _, exists := actual[strings.ToLower(st.Column)]; exists {
			continue
		}
		if _, err := db.Exec(ctx,
			`DELETE FROM _schema_fields WHERE table_name = `+d.Placeholder(1)+` AND field_id = `+d.Placeholder(2),
			table, id); err != nil {
			return fmt.Errorf("schema map: forget %s.%s: %w", table, id, err)
		}
	}
	return nil
}

// tableColumns возвращает фактические колонки таблицы: имя (в нижнем регистре)
// → тип, как его отдаёт диалект. Отсутствие таблицы — пустая карта.
func (db *DB) tableColumns(ctx context.Context, table string) (map[string]string, error) {
	out := map[string]string{}
	var (
		rows Rows
		err  error
	)
	if db.IsSQLite() {
		// PRAGMA не принимает параметр — имя таблицы приходит из метаданных
		// (не из запроса пользователя) и уже нормализовано ColumnName/TableName.
		rows, err = db.Query(ctx, `SELECT name, type FROM pragma_table_info(?)`, table)
	} else {
		// current_schema(), а не жёстко 'public': при schema-изоляции (план 136)
		// таблицы лежат в эфемерной схеме, и фильтр по 'public' возвращал пустоту.
		// Планировщик считал таблицу несуществующей и вместо retype/rename выдавал
		// add на каждое поле — то есть вся реструктуризация плана 81 молча
		// превращалась в no-op везде, кроме схемы public. При обычном подключении
		// current_schema() и есть 'public', поэтому поведение не меняется.
		rows, err = db.Query(ctx,
			`SELECT column_name, data_type FROM information_schema.columns
			  WHERE table_schema = current_schema() AND table_name = $1`, table)
	}
	if err != nil {
		return nil, fmt.Errorf("schema: колонки %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			return nil, fmt.Errorf("schema: колонки %s: %w", table, err)
		}
		out[strings.ToLower(name)] = typ
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schema: колонки %s: %w", table, err)
	}
	return out, nil
}

// standardFieldProvenance can only be produced from an entire entity. Its
// standard code or number keeps the same ID after numbering is disabled;
// table parts and registers cannot provide this provenance.
type standardFieldProvenance struct {
	id, name string
}

func standardProvenance(e *metadata.Entity) standardFieldProvenance {
	if e == nil {
		return standardFieldProvenance{}
	}
	var p standardFieldProvenance
	switch e.Kind {
	case metadata.KindCatalog:
		p = standardFieldProvenance{metadata.StandardCodeFieldID, metadata.StandardCodeField}
	case metadata.KindDocument:
		p = standardFieldProvenance{metadata.StandardNumberFieldID, metadata.StandardNumberField}
	default:
		return standardFieldProvenance{}
	}
	count := 0
	for _, f := range e.Fields {
		if f.ID == p.id && f.Name != p.name {
			return standardFieldProvenance{}
		}
		if strings.EqualFold(f.Name, p.name) {
			if f.Name != p.name || f.ID != p.id || f.Type != metadata.FieldTypeString {
				return standardFieldProvenance{}
			}
			count++
		}
	}
	if count != 1 {
		return standardFieldProvenance{}
	}
	return p
}

// PlanMigration строит план реструктуризации по всей конфигурации, не меняя
// базу, — это и есть пробный прогон `onebase migrate --dry-run`.
//
// Таблицы, которых ещё нет, пропускаются: их создаст обычная миграция, и
// перечислять каждое поле новой сущности как «добавить колонку» — шум, за
// которым потеряется единственное, ради чего план читают: что будет
// переименовано, преобразовано и удалено в уже существующих таблицах.
func (db *DB) PlanMigration(
	ctx context.Context,
	entities []*metadata.Entity,
	registers []*metadata.Register,
	infoRegs []*metadata.InfoRegister,
) ([]SchemaChange, error) {
	if err := db.CheckTemporalTypes(ctx, entities, registers, infoRegs); err != nil {
		return nil, err
	}
	var out []SchemaChange
	plan := func(table string, fields []metadata.Field, provenance standardFieldProvenance) error {
		if !anyFieldHasID(fields) {
			return nil
		}
		cols, err := db.tableColumns(ctx, table)
		if err != nil {
			return err
		}
		if len(cols) == 0 {
			return nil // таблицы ещё нет
		}
		changes, err := db.planTableChanges(ctx, table, fields, provenance)
		if err != nil {
			return err
		}
		out = append(out, changes...)
		return nil
	}

	for _, e := range entities {
		if err := plan(metadata.TableName(e.Name), e.Fields, standardProvenance(e)); err != nil {
			return nil, err
		}
		for _, tp := range e.TableParts {
			if err := plan(metadata.TablePartTableName(e.Name, tp.Name), tp.Fields, standardFieldProvenance{}); err != nil {
				return nil, err
			}
		}
	}
	for _, reg := range registers {
		fields := append(append([]metadata.Field{}, reg.Dimensions...), append(reg.Resources, reg.Attributes...)...)
		if err := plan(metadata.RegisterTableName(reg.Name), fields, standardFieldProvenance{}); err != nil {
			return nil, err
		}
	}
	for _, ir := range infoRegs {
		fields := append(append([]metadata.Field{}, ir.Dimensions...), ir.Resources...)
		if err := plan(metadata.InfoRegTableName(ir.Name), fields, standardFieldProvenance{}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PlanTableChanges строит план приведения таблицы к желаемым полям.
//
// План строится только по полям с `id` и только по колонкам, записанным в
// карте: всё остальное — не наше, и планировщик о нём не рассуждает.
func (db *DB) PlanTableChanges(ctx context.Context, table string, fields []metadata.Field) ([]SchemaChange, error) {
	if err := db.temporalTable(ctx, table, fields, false); err != nil {
		return nil, err
	}
	return db.planTableChanges(ctx, table, fields, standardFieldProvenance{})
}

func (db *DB) planTableChanges(ctx context.Context, table string, fields []metadata.Field, provenance standardFieldProvenance) ([]SchemaChange, error) {
	stored, err := db.loadSchemaMap(ctx, table)
	if err != nil {
		return nil, err
	}
	actual, err := db.tableColumns(ctx, table)
	if err != nil {
		return nil, err
	}

	var changes []SchemaChange
	alive := map[string]bool{}
	desiredIDs := map[string]bool{}
	desiredColumns := map[string]int{}
	for _, f := range fields {
		desiredColumns[metadata.ColumnName(f)]++
		if f.ID != "" {
			desiredIDs[f.ID] = true
		}
	}
	reboundIDs := map[string]bool{}
	for _, f := range fields {
		if f.ID == "" {
			continue
		}
		alive[f.ID] = true
		want := metadata.ColumnName(f)
		sig := metadata.FieldSignature(f)
		st, known := stored[f.ID]

		if !known {
			if provenance.id == f.ID && provenance.name == f.Name {
				var oldID string
				for id, entry := range stored {
					if strings.EqualFold(entry.Column, want) {
						if oldID != "" {
							return nil, fmt.Errorf("%s.%s: multiple schema-map owners %s and %s; standard ID %s cannot be rebound", table, want, oldID, id, f.ID)
						}
						oldID = id
					}
				}
				if oldID != "" {
					if _, exists := actual[want]; !exists {
						return nil, fmt.Errorf("%s.%s: schema-map owner %s exists but the physical column is missing; standard ID %s cannot be rebound", table, want, oldID, f.ID)
					}
					old := stored[oldID]
					if desiredIDs[oldID] || desiredColumns[want] != 1 || old.Type != sig {
						return nil, fmt.Errorf("%s.%s: unsafe schema-map rebind %s → %s (type %s → %s or ID/column in use)", table, want, oldID, f.ID, old.Type, sig)
					}
					changes = append(changes, SchemaChange{
						Table: table, Kind: ChangeRebindFieldID, FieldID: f.ID,
						From: oldID, To: want, Field: f,
					})
					reboundIDs[oldID] = true
					continue
				}
			}
			// Поле впервые видят с идентификатором. Колонка уже есть — значит,
			// это существующая база, которой просто дописали id: изменение не
			// нужно, достаточно запомнить соответствие (это делает saveSchemaMap).
			if _, exists := actual[want]; !exists {
				changes = append(changes, SchemaChange{
					Table: table, FieldID: f.ID, Kind: ChangeAdd, To: want, Field: f,
				})
			}
			continue
		}

		if st.Column != want {
			_, oldExists := actual[st.Column]
			_, newExists := actual[want]
			switch {
			case oldExists && !newExists:
				changes = append(changes, SchemaChange{
					Table: table, FieldID: f.ID, Kind: ChangeRename,
					From: st.Column, To: want, Field: f,
				})
			case !oldExists && !newExists:
				changes = append(changes, SchemaChange{
					Table: table, FieldID: f.ID, Kind: ChangeAdd, To: want, Field: f,
				})
			case oldExists && newExists:
				// Колонка с новым именем уже занята — вероятно, второе поле с
				// тем же именем или ручная правка. Молча слить данные нельзя.
				return nil, fmt.Errorf(
					"%s: поле %s (id %s) переименовано в %s, но колонка %s уже существует — разберите вручную",
					table, st.Column, f.ID, want, want)
			case !oldExists && newExists:
				// Переименование уже применено, а карта после сбоя не
				// сохранилась (saveSchemaMap идёт последним). Делать нечего:
				// колонка на месте под нужным именем, карту обновит
				// saveSchemaMap в конце этого же прогона.
			}
			// Переименование могло совпасть со сменой типа: тип проверим ниже
			// уже по новому имени.
		}

		if st.Type != sig {
			note := retypeNote(st.Type, sig)
			if retypeNarrows(st.Type, f) {
				note = narrowNote(st.Type, f)
			}
			changes = append(changes, SchemaChange{
				Table: table, FieldID: f.ID, Kind: ChangeRetype,
				From: st.Type, To: want, Field: f,
				Note: note,
			})
		}
	}

	// Имена колонок, которые нужны живым полям: колонку, занятую живым полем,
	// удалять нельзя, даже если по карте она принадлежит убранному.
	wanted := map[string]string{}
	for _, f := range fields {
		if f.ID != "" {
			wanted[metadata.ColumnName(f)] = f.Name
		}
	}
	for id, st := range stored {
		// Удаление id у временного поля сохраняет колонку и её подпись.
		if st.Type == "date" || localSignature(st.Type) {
			for _, f := range fields {
				if f.ID == "" && metadata.ColumnName(f) == st.Column && metadata.FieldSignature(f) == st.Type {
					alive[id] = true
					break
				}
			}
		}
		if alive[id] || reboundIDs[id] {
			continue
		}
		if _, exists := actual[st.Column]; !exists {
			continue
		}
		// Коллизия имён: поле убрали, а другое поле с тем же именем колонки
		// добавили. Add для него не создаётся (колонка-то есть), зато drop по
		// карте удалил бы колонку, а следующий AddColumnIfMissing завёл бы её
		// пустой — данные нового поля пропали бы, и по выводу это выглядело бы
		// штатным удалением. Разбираться должен человек, как и при
		// переименовании в занятое имя.
		if fieldName, taken := wanted[st.Column]; taken {
			return nil, fmt.Errorf(
				"%s: колонка %s числится за убранным полем (id %s), но её же занимает поле %s — "+
					"уберите одно из них или задайте разные имена; разберите вручную%s",
				table, st.Column, id, fieldName, standardFieldIDHint(id, fieldName))
		}
		changes = append(changes, SchemaChange{
			Table: table, FieldID: id, Kind: ChangeDrop, From: st.Column,
			Note: "данные колонки будут потеряны безвозвратно",
		})
	}

	sort.SliceStable(changes, func(i, j int) bool { return changeOrder(changes[i]) < changeOrder(changes[j]) })
	return changes, nil
}

// standardFieldIDHint — уточнение к отказу сторожа для одного частого случая:
// стандартное поле («Код» справочника, «Номер» документа) лежит в fields с
// собственным id, хотя колонка числится за устойчивым std_code / std_number.
// Так делал конфигуратор, пока не научился засевать эти id при сохранении
// (#1161).
//
// Подсказка нужна и после того фикса: уже сохранённые YAML он не чинит, и
// человек остаётся с базой, которая не мигрирует. Общее «разберите вручную» тут
// не помогает — правка ровно одна и её лучше назвать. Пустая строка, если
// случай другой: гадать про чужие коллизии сторож не должен.
func standardFieldIDHint(storedID, fieldName string) string {
	standard := map[string]string{
		metadata.StandardCodeFieldID:   metadata.StandardCodeField,
		metadata.StandardNumberFieldID: metadata.StandardNumberField,
	}
	if name, ok := standard[storedID]; ok && strings.EqualFold(name, fieldName) {
		return fmt.Sprintf(
			". Поле «%s» платформа заводит сама: пропишите ему в YAML `id: %s` "+
				"или уберите его строку из fields целиком (блок numerator не трогайте)",
			fieldName, storedID)
	}
	return ""
}

// changeOrder задаёт порядок применения: сначала переименования (иначе
// добавление создало бы колонку с новым именем и переименовывать было бы не во
// что), затем смена типа, затем добавления, и в самом конце — удаления.
func changeOrder(c SchemaChange) int {
	switch c.Kind {
	case ChangeRebindFieldID:
		return 0
	case ChangeRename:
		return 1
	case ChangeRetype:
		return 2
	case ChangeAdd:
		return 3
	default:
		return 4
	}
}

// retypeNote объясняет, чем грозит конкретное преобразование.
func retypeNote(from, to string) string {
	if strings.HasPrefix(from, "ref:") && strings.HasPrefix(to, "ref:") {
		return "колонка не меняется (обе ссылки — UUID), но записанные ссылки указывают на прежний справочник — проверьте данные"
	}
	return ""
}

// narrowNote — примечание сужающего ретайпа. Ставится в план вместо retypeNote,
// потому что здесь речь не «проверьте данные», а «данные изменятся».
func narrowNote(from string, to metadata.Field) string {
	return "новый тип " + metadata.FieldSignature(to) + " вмещает меньше прежнего " + from +
		": значения будут округлены или обрезаны безвозвратно"
}
