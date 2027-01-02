package scheduler

// Точка входа очереди фоновых заданий (план 130, issue #848).
//
// Планировщик остаётся владельцем ИСПОЛНЕНИЯ (обработка, DSL-окружение,
// таймаут задания), но не владельцем ЦИКЛА: у задачи очереди свой журнал
// (`_job_queue`), свои попытки и своя аренда. Поэтому здесь нет ни
// single-flight, ни записи в `_scheduled_runs` — иначе у одной работы
// оказалось бы два хозяина, и они разъехались бы при первой же ошибке.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"time"

	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/processor"
)

var (
	// ErrJobNotFound — задания с таким именем нет в конфигурации.
	ErrJobNotFound = errors.New("scheduled job not found")
	// ErrJobNotQueueable — нативное Go-задание (автобэкап, сброс демо). Такие
	// живут своим циклом с журналом прогонов и статусом accepted; исполнять их
	// через очередь означало бы завести второго владельца цикла.
	ErrJobNotQueueable = errors.New("native Go job cannot be queued")
)

// QueueableJob проверяет, что задание можно поставить в очередь. Нужен, чтобы
// отказ был в момент ПОСТАНОВКИ: иначе опечатка в имени всплыла бы только после
// исчерпания попыток, задачей в карантине и через минуты после вызова.
func (s *Scheduler) QueueableJob(jobName string) error {
	_, err := s.queueableJob(jobName)
	return err
}

// queueableJob отдаёт КОПИЮ задания: параметры задачи перекрываются поверх
// job.Params, и правка общей структуры планировщика испортила бы все следующие
// прогоны этого задания.
func (s *Scheduler) queueableJob(jobName string) (*metadata.ScheduledJob, error) {
	key := jobKey(jobName)
	if key == "" {
		return nil, errors.New("scheduled job name is required")
	}
	s.mu.Lock()
	job := cloneScheduledJob(s.jobByKeyLocked(key))
	_, native := s.goJobs[key]
	s.mu.Unlock()
	if job == nil {
		return nil, fmt.Errorf("%w: %s", ErrJobNotFound, jobName)
	}
	if native {
		return nil, fmt.Errorf("%w: %s", ErrJobNotQueueable, jobName)
	}
	return job, nil
}

// ExecuteJobOnce исполняет обработку задания один раз с параметрами задачи.
//
// Отличия от обычного прогона, все намеренные:
//   - нет single-flight: параллельное исполнение одного задания — смысл очереди;
//   - нет записи в журнал прогонов: судьбу задачи пишет очередь;
//   - параметры задачи перекрывают params задания поимённо — 360 задач круга
//     отличаются ровно узлом.
//
// Паника обработки перехватывается здесь, а не у вызывающего: исполнитель
// очереди — обычная горутина, и паника в ней уронила бы весь процесс.
func (s *Scheduler) ExecuteJobOnce(ctx context.Context, jobName string, params map[string]any) (output string, err error) {
	s.mu.Lock()
	stopping := s.stopping || s.sealed
	s.mu.Unlock()
	if stopping {
		return "", ErrSchedulerStopping
	}
	job, err := s.queueableJob(jobName)
	if err != nil {
		return "", err
	}
	if len(params) > 0 {
		// Проверяем дубликаты внутри каждого набора до наложения.
		job.Params, err = processor.FoldInputKeys(job.Params)
		if err != nil {
			return "", err
		}
		overrides, err := processor.FoldInputKeys(params)
		if err != nil {
			return "", err
		}
		maps.Copy(job.Params, overrides)
	}
	if job.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(job.Timeout)*time.Second)
		defer cancel()
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v", recovered)
			s.log.Error("scheduler: queued job panic", "job", jobName,
				"panic", recovered, "stack", string(debug.Stack()))
		}
	}()
	return s.runProcessor(ctx, job)
}
