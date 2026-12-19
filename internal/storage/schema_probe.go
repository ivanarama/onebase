package storage

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

// Пробный прогон миграции объекта — без изменения схемы (#2867).
//
// Миграция сущности на PostgreSQL берёт ACCESS EXCLUSIVE на её таблицу ДО
// проверок: проверки и DDL обязаны видеть одно и то же состояние. Если
// таблица уже соответствует конфигурации, блокировка не нужна вовсе, а в
// транзакции deploy она держалась бы до COMMIT: работающий сервер не мог бы ни
// читать таблицу, ни писать в неё всё время публикации, и deploy вставал бы в
// очередь за каждой таблицей, которую сервер держит открытой транзакцией.
//
// Решать «менять нечего» отдельным планировщиком значило бы продублировать
// всю миграцию объекта — и при следующей её правке они бы разошлись. Поэтому
// миграция объекта сначала прогоняется пробно: тот же код, только команда,
// меняющая схему, не уходит в базу, а прерывает прогон. Прогон, не встретивший
// такой команды, и есть вся миграция объекта — менять было нечего, а его
// чтения и записи служебных таблиц остаются в силе. Прерванный прогон
// откатывается, и миграция объекта повторяется полностью, под блокировкой.

type schemaProbeKey struct{}

type schemaProbe struct {
	// changeNeeded — прогон встретил команду, меняющую схему. Флаг, а не
	// только ошибка: код по пути мог ошибку проглотить, а прогон, в котором
	// команда не выполнилась, всё равно не годится в результат.
	changeNeeded bool
	// kept — видимые снаружи побочные эффекты (предупреждения), которые
	// выполняются, только если пробный прогон стал результатом: иначе их
	// повторит основной прогон.
	kept []func()
}

// errSchemaChangeNeeded прерывает пробный прогон на первой команде, меняющей
// схему.
var errSchemaChangeNeeded = errors.New("storage: пробный прогон миграции встретил изменение схемы")

func withSchemaProbe(ctx context.Context) (context.Context, *schemaProbe) {
	p := &schemaProbe{}
	return context.WithValue(ctx, schemaProbeKey{}, p), p
}

func schemaProbeFrom(ctx context.Context) *schemaProbe {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(schemaProbeKey{}).(*schemaProbe)
	return p
}

// createTableIfNotExists — CREATE TABLE IF NOT EXISTS <таблица> ….
var createTableIfNotExists = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+("(?:[^"]|"")+"|[^\s"(]+)`)

// schemaProbeAllowed не пропускает в базу команду, меняющую схему, если идёт
// пробный прогон. Вызывается из Exec.
//
// Исключение — CREATE TABLE IF NOT EXISTS уже существующей таблицы: он схему
// не меняет и саму таблицу не блокирует (PostgreSQL ищет имя, не беря
// блокировку отношения), а служебные Ensure*Schema на пути миграции вызывают
// его на каждом прогоне. Считать его изменением значило бы никогда не
// обходиться без блокировок.
func (db *DB) schemaProbeAllowed(ctx context.Context, sqlText string) error {
	p := schemaProbeFrom(ctx)
	if p == nil || !changesSchema(sqlText) {
		return nil
	}
	if m := createTableIfNotExists.FindStringSubmatch(sqlText); m != nil {
		if exists, err := tableExistsErr(ctx, db, catalogIdentName(m[1])); err == nil && exists {
			return nil
		}
	}
	p.changeNeeded = true
	return errSchemaChangeNeeded
}

// deferUntilProbeKept откладывает fn до решения о пробном прогоне; без
// пробного прогона возвращает false — тогда вызывающий выполняет fn сам.
func deferUntilProbeKept(ctx context.Context, fn func()) bool {
	p := schemaProbeFrom(ctx)
	if p == nil {
		return false
	}
	p.kept = append(p.kept, fn)
	return true
}

// changesSchema — команда берёт блокировку таблицы или меняет каталог. Это
// все команды, которыми миграция меняет схему (и анонимный блок DO, внутри
// которого может быть что угодно); чтение, запись строк, SET, SAVEPOINT и
// advisory-блокировки (SELECT pg_advisory_xact_lock) сюда не относятся.
func changesSchema(sqlText string) bool {
	switch strings.ToUpper(firstSQLKeyword(sqlText)) {
	case "ALTER", "CREATE", "DROP", "LOCK", "TRUNCATE", "COMMENT", "GRANT", "REVOKE", "REINDEX", "CLUSTER", "VACUUM", "REFRESH", "DO":
		return true
	}
	return false
}

// firstSQLKeyword — первое слово команды после пробелов и комментариев.
func firstSQLKeyword(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n\f\v(")
		switch {
		case strings.HasPrefix(s, "--"):
			i := strings.IndexByte(s, '\n')
			if i < 0 {
				return ""
			}
			s = s[i+1:]
		case strings.HasPrefix(s, "/*"):
			i := strings.Index(s, "*/")
			if i < 0 {
				return ""
			}
			s = s[i+2:]
		default:
			end := 0
			for end < len(s) && (s[end] >= 'A' && s[end] <= 'Z' || s[end] >= 'a' && s[end] <= 'z') {
				end++
			}
			return s[:end]
		}
	}
}
