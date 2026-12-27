package auth

import (
	"context"
	"errors"
	"sync"
	"time"
)

// kerberosBusyWarnEvery — отказ по занятости пишется в журнал не чаще раза в
// эту паузу: при перегрузке отказывает каждый следующий вход, а /auth/windows
// доступен без входа и без ограничения частоты.
const kerberosBusyWarnEvery = time.Minute

// errKerberosBusy — проверка не освободилась за время ожидания или очередь
// ожидающих заполнена.
var errKerberosBusy = errors.New("вход через Kerberos: сервер обрабатывает другие запросы входа")

// acceptSlots ограничивает число одновременных проверок билета и очередь
// запросов, которые ждут свободную проверку. Проверка билета на Ubuntu
// запускает отдельный процесс с нативными библиотеками, поэтому проверок
// немного (размеры — у kerberosAcceptSlots). Немедленный отказ при занятых
// проверках отправлял сотрудника с правильным билетом вводить пароль: утром
// базу открывают одновременно. Поэтому вход ждёт проверку, но недолго и в
// очереди ограниченной длины.
type acceptSlots struct {
	run   chan struct{} // идущие проверки
	queue chan struct{} // запросы, ждущие проверку
	wait  time.Duration // сколько запрос ждёт свободную проверку

	mu       sync.Mutex
	warnedAt time.Time // последняя запись об отказе в журнале
	rejected int       // отказы с этой записи, включая ещё не записанные
}

func newAcceptSlots(workers, queue int, wait time.Duration) *acceptSlots {
	return &acceptSlots{run: make(chan struct{}, workers), queue: make(chan struct{}, queue), wait: wait}
}

// acquire занимает проверку и возвращает функцию её освобождения. Без свободной
// проверки запрос ждёт в очереди не дольше wait и не дольше жизни ctx, а при
// заполненной очереди получает отказ сразу.
func (s *acceptSlots) acquire(ctx context.Context) (func(), error) {
	release := func() { <-s.run }
	select {
	case s.run <- struct{}{}:
		return release, nil
	default:
	}
	select {
	case s.queue <- struct{}{}:
		defer func() { <-s.queue }()
	default:
		return nil, s.reject("очередь ожидающих заполнена")
	}
	timer := time.NewTimer(s.wait)
	defer timer.Stop()
	select {
	case s.run <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		// Клиент ушёл сам: это не перегрузка, предупреждать не о чем.
		return nil, context.Cause(ctx)
	case <-timer.C:
		return nil, s.reject("проверка не освободилась за время ожидания")
	}
}

// reject считает отказ по занятости и пишет его в журнал уровнем Warn: без
// этой записи администратор не узнаёт, почему сотрудники вводят пароль.
func (s *acceptSlots) reject(reason string) error {
	now := time.Now()
	s.mu.Lock()
	s.rejected++
	if !s.warnedAt.IsZero() && now.Sub(s.warnedAt) < kerberosBusyWarnEvery {
		s.mu.Unlock()
		return errKerberosBusy
	}
	rejected := s.rejected
	s.warnedAt, s.rejected = now, 0
	s.mu.Unlock()
	authLog().Warn("Windows: вход через Kerberos отклонён, все проверки билетов заняты",
		"reason", reason, "rejected_since_last_warning", rejected,
		"workers", cap(s.run), "queue", cap(s.queue), "wait", s.wait)
	return errKerberosBusy
}
