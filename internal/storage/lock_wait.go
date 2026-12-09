package storage

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Ожидание блокировок в транзакции, которая меняет схему (#2867).
//
// `onebase deploy` публикует конфигурацию одной транзакцией, и PostgreSQL
// держит взятые в ней блокировки таблиц до COMMIT. Пока такая транзакция ждёт
// таблицу, занятую работающим сервером, она держит всё, что уже захватила, а
// очередь за её запросом ACCESS EXCLUSIVE не пускает к таблице даже читателей.
// Поэтому ожидание ограничивается lock_timeout, а отказ по нему распознаётся по
// коду и называет таблицу, которую не удалось получить.

// pgLockNotAvailable — SQLSTATE PostgreSQL lock_not_available: истёк
// lock_timeout (или NOWAIT не получил блокировку).
const pgLockNotAvailable = "55P03"

// pgDeadlockDetected — SQLSTATE PostgreSQL deadlock_detected.
const pgDeadlockDetected = "40P01"

// IsLockTimeout сообщает, что команда отменена PostgreSQL, не дождавшись
// блокировки за lock_timeout.
func IsLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgLockNotAvailable
}

// IsDeadlock сообщает, что PostgreSQL прервал транзакцию, разрывая
// взаимоблокировку.
func IsDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgDeadlockDetected
}

// TableLockTimeoutError — изменение схемы не дождалось блокировки таблицы:
// её держит другая транзакция дольше lock_timeout.
type TableLockTimeoutError struct {
	Table string
	Err   error
}

func (e *TableLockTimeoutError) Error() string {
	return fmt.Sprintf("таблица %s занята другой транзакцией: %v", e.Table, e.Err)
}

func (e *TableLockTimeoutError) Unwrap() error { return e.Err }

// tableLockError называет таблицу в отказе по lock_timeout; прочие ошибки и
// уже названный отказ возвращает как есть.
func tableLockError(table string, err error) error {
	var named *TableLockTimeoutError
	if err == nil || errors.As(err, &named) || !IsLockTimeout(err) {
		return err
	}
	return &TableLockTimeoutError{Table: table, Err: err}
}

// SetLockTimeout ограничивает ожидание любой блокировки до конца текущей
// транзакции PostgreSQL (SET LOCAL lock_timeout); 0 снимает ограничение. На
// SQLite блокировок таблиц нет — вызов ничего не делает.
func (db *DB) SetLockTimeout(ctx context.Context, d time.Duration) error {
	if !db.IsPostgres() {
		return nil
	}
	if !HasTx(ctx) {
		return errors.New("lock_timeout: требуется транзакция")
	}
	if d < 0 {
		return fmt.Errorf("lock_timeout: отрицательное значение %s", d)
	}
	return db.setLocalLockTimeout(ctx, d)
}

func (db *DB) setLocalLockTimeout(ctx context.Context, d time.Duration) error {
	ms := d.Milliseconds()
	if d > 0 && ms == 0 {
		ms = 1 // доли миллисекунды — не «без ограничения»
	}
	_, err := db.Exec(ctx, "SELECT set_config('lock_timeout', $1, true)", strconv.FormatInt(ms, 10)+"ms")
	return err
}

// capLockTimeout ограничивает lock_timeout до конца транзакции значением
// limit, если действующий предел длиннее или не задан, и возвращает прежний
// предел (0 — без ограничения), чтобы вызывающий мог его вернуть. Одной
// командой: проведение по регистрам с итогами проходит здесь при каждой
// записи движений и не должно платить лишним обращением к серверу.
func (db *DB) capLockTimeout(ctx context.Context, limit time.Duration) (time.Duration, error) {
	var ms int64
	var applied string
	err := db.QueryRow(ctx, `SELECT ms, set_config('lock_timeout', (CASE WHEN ms > 0 AND ms < $1 THEN ms ELSE $1 END)::text || 'ms', true)
		FROM (SELECT setting::bigint AS ms FROM pg_settings WHERE name = 'lock_timeout') cur`, limit.Milliseconds()).Scan(&ms, &applied)
	if err != nil {
		return 0, err
	}
	return time.Duration(ms) * time.Millisecond, nil
}
