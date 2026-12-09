package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Коды завершения помощника проверки билетов на Ubuntu (kerberos_accept.py).
// Код 1 — необработанное исключение Python: билет клиента не принят.
const (
	kerberosHelperTicketRejected = 1
	kerberosHelperNoPackages     = 2
	kerberosHelperNoKeytab       = 3
)

// kerberosFaultLogEvery — пауза между записями об одной и той же поломке
// помощника: пока поломка не устранена, отказывает каждый вход каждого
// сотрудника, и без паузы журнал повторял бы одну строку на каждую попытку.
const kerberosFaultLogEvery = time.Minute

// kerberosHelperFailure переводит неудачное завершение помощника в ошибку
// входа. Отклонённый билет клиента — обычное событие: обработчик пишет его в
// Debug. Остальное — сбой на сервере, а не у клиента: при неверной настройке
// не пройдёт ни один вход через Windows, поэтому причина сразу уходит в
// обычный журнал уровнем Error. Зависание помощника бывает и от перегрузки —
// оно пишется уровнем Warn. ctx — контекст проверки с её тайм-аутом.
func kerberosHelperFailure(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		// Клиент ушёл, и помощник остановлен вместе с его запросом.
		return fmt.Errorf("вход через Kerberos: проверка билета прервана: %w", err)
	}
	level := slog.LevelError
	var fault error
	var exited interface{ ExitCode() int }
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		level = slog.LevelWarn
		fault = errors.New("вход через Kerberos: помощник проверки билетов не ответил вовремя")
	case !errors.As(err, &exited):
		// Обычно не найден интерпретатор: путь назовёт сама ошибка запуска.
		fault = fmt.Errorf("вход через Kerberos: сбой запуска помощника проверки билетов: %w", err)
	case exited.ExitCode() == kerberosHelperTicketRejected:
		return fmt.Errorf("вход через Kerberos: проверка билета: %w", err)
	case exited.ExitCode() == kerberosHelperNoPackages:
		fault = errors.New("вход через Kerberos: требуются пакеты python3-gssapi и python3-samba")
	case exited.ExitCode() == kerberosHelperNoKeytab:
		fault = errors.New("вход через Kerberos: проверьте права на keytab и наличие в нём принципала службы")
	default:
		fault = fmt.Errorf("вход через Kerberos: помощник проверки билетов завершился аварийно: %w", err)
	}
	kerberosHelperFaults.report(level, fault)
	return fault
}

// helperFaultLog пишет поломку помощника в журнал не чаще раза в
// kerberosFaultLogEvery на причину. Новая причина пишется сразу, повторы
// считаются и называются в следующей записи о той же причине.
type helperFaultLog struct {
	mu      sync.Mutex
	last    map[string]time.Time
	repeats map[string]int
}

func newHelperFaultLog() *helperFaultLog {
	return &helperFaultLog{last: map[string]time.Time{}, repeats: map[string]int{}}
}

var kerberosHelperFaults = newHelperFaultLog()

func (l *helperFaultLog) report(level slog.Level, fault error) {
	cause := fault.Error()
	now := time.Now()
	l.mu.Lock()
	if last, ok := l.last[cause]; ok && now.Sub(last) < kerberosFaultLogEvery {
		l.repeats[cause]++
		l.mu.Unlock()
		return
	}
	repeats := l.repeats[cause]
	l.last[cause] = now
	delete(l.repeats, cause)
	l.mu.Unlock()
	// Ни билет, ни ответ помощника сюда не попадают: только причина отказа.
	authLog().Log(context.Background(), level, "Windows: помощник проверки билетов Kerberos не работает",
		"err", fault, "repeats_since_last_record", repeats)
}
