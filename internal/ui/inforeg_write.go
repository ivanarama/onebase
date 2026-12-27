package ui

import (
	"context"
	"errors"
	"time"

	"github.com/ivantit66/onebase/internal/exchange"
	"github.com/ivantit66/onebase/internal/i18n/i18nerr"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/storage"
)

// Общая точка записи регистра сведений (план 119). Ею пользуются форма в
// интерфейсе и объект DSL «РегистрыСведений».
//
// Это не про переиспользование кода. Запись регистра требует четырёх вещей:
// права на объект, проверки строковой политики для СУЩЕСТВУЮЩЕЙ записи по
// ключу, той же проверки для новой записи и регистрации изменения в планах
// обмена — всё в одной транзакции. Копия этой последовательности рано или
// поздно разойдётся с оригиналом, и разойдётся она именно в проверке, которую
// легче всего забыть. Проверка существующей записи как раз такая: без неё
// чужую, недоступную по строковой политике строку можно перезаписать вслепую —
// знать её содержимое для этого не нужно.
//
// Отсюда контракт: любой новый путь записи зовёт infoRegWrite/infoRegRemove, а
// не storage.InfoRegSet напрямую.

// infoRegAccess — проверка доступа, которую вызывающий обязан предоставить.
// Возвращает ошибку, если запись/удаление запрещено. Форма передаёт проверку,
// работающую с HTTP-запросом, DSL — свою, по контексту сессии.
type infoRegAccess func(ctx context.Context, row map[string]any) error

// errRowPolicyDenied — отказ строковой политики. Вызывающий из HTTP уже
// отправил ответ, поэтому текст ошибки наружу не идёт.
var errRowPolicyDenied = errors.New("строковая политика запрещает запись")

// infoRegWrite записывает (upsert) строку регистра сведений.
//
// dims/resources — значения измерений и ресурсов; period обязателен для
// периодического регистра и запрещён для непериодического: молча
// проигнорированный период положил бы запись не туда, где её потом ищет
// СрезПоследних.
func (s *Server) infoRegWrite(ctx context.Context, ir *metadata.InfoRegister,
	dims, resources map[string]any, period *time.Time, allow infoRegAccess) error {
	if err := infoRegCheckPeriod(ir, period); err != nil {
		return err
	}
	plans := s.reg.ExchangePlans()
	return s.store.WithTxIfNeeded(ctx, func(txCtx context.Context) error {
		if allow != nil {
			// The existing-row check and ON CONFLICT must share a write
			// serialization boundary. Otherwise a previously absent hidden row
			// can be inserted between them and overwritten without policy review.
			if err := s.store.LockInfoRegisterForPolicyWrite(txCtx, ir); err != nil {
				return err
			}
		}
		if err := s.infoRegCheckRows(txCtx, ir, dims, resources, period, allow); err != nil {
			return err
		}
		if err := s.store.InfoRegSet(txCtx, ir, dims, resources, period); err != nil {
			return err
		}
		return exchange.RegisterInfoRegOnSave(txCtx, s.store, plans, ir, dims, false)
	})
}

// infoRegWriteRecordSet is the no-existence-oracle variant used while a
// record-set replacement holds the register write lock. The proposed row is
// checked in memory, while a conflicting existing row is checked atomically by
// the upsert WHERE clause. A hidden conflict is a successful no-op and is not
// published to exchange plans.
func (s *Server) infoRegWriteRecordSet(ctx context.Context, ir *metadata.InfoRegister,
	dims, resources map[string]any, period *time.Time, allow infoRegAccess,
	writeFilter, existingFilter *storage.Predicate) error {
	if err := infoRegCheckPeriod(ir, period); err != nil {
		return err
	}
	if allow != nil {
		if err := allow(ctx, infoRegPolicyRow(ir, dims, resources, period)); err != nil {
			return err
		}
	}

	changed := true
	var err error
	if existingFilter == nil {
		err = s.store.InfoRegSet(ctx, ir, dims, resources, period)
	} else {
		changed, err = s.store.InfoRegSetIfExistingAllowed(ctx, ir, dims, resources, period, existingFilter)
	}
	if err != nil || !changed {
		return err
	}
	if writeFilter != nil {
		// The in-memory check above gives an early, side-effect-free denial, but
		// SQL remains the authority for type coercion and NULL semantics. Verify
		// the just-written exact primary key through the same predicate before
		// publishing an exchange event. A mismatch returns an error from the
		// surrounding transaction scope, which rolls the provisional upsert back.
		matches, err := s.store.InfoRegExactMatchesRowFilter(ctx, ir, dims, period, writeFilter)
		if err != nil {
			return err
		}
		if !matches {
			return errRowPolicyDenied
		}
	}
	return exchange.RegisterInfoRegOnSave(ctx, s.store, s.reg.ExchangePlans(), ir, dims, false)
}

// infoRegRemove удаляет строку по ключу измерений (и периоду у периодического).
func (s *Server) infoRegRemove(ctx context.Context, ir *metadata.InfoRegister,
	dims map[string]any, period *time.Time, allow infoRegAccess) error {
	if err := infoRegCheckPeriod(ir, period); err != nil {
		return err
	}
	plans := s.reg.ExchangePlans()
	return s.store.WithTxIfNeeded(ctx, func(txCtx context.Context) error {
		if allow != nil {
			if err := s.store.LockInfoRegisterForPolicyWrite(txCtx, ir); err != nil {
				return err
			}
		}
		if err := s.infoRegCheckRows(txCtx, ir, dims, nil, period, allow); err != nil {
			return err
		}
		if err := s.store.InfoRegDelete(txCtx, ir, dims, period); err != nil {
			return err
		}
		return exchange.RegisterInfoRegOnSave(txCtx, s.store, plans, ir, dims, true)
	})
}

// infoRegCheckRows прогоняет строковую политику по существующей записи (если
// она есть) и по новой. Обе проверки обязательны, см. комментарий к файлу.
func (s *Server) infoRegCheckRows(ctx context.Context, ir *metadata.InfoRegister,
	dims, resources map[string]any, period *time.Time, allow infoRegAccess) error {
	if allow == nil {
		return nil
	}
	existing, err := s.store.InfoRegGetExact(ctx, ir, dims, period)
	if err != nil {
		return err
	}
	if existing != nil {
		if period != nil {
			existing["period"] = *period
		}
		if err := allow(ctx, existing); err != nil {
			return err
		}
	}
	return allow(ctx, infoRegPolicyRow(ir, dims, resources, period))
}

// infoRegCheckPeriod сверяет наличие периода с периодичностью регистра.
func infoRegCheckPeriod(ir *metadata.InfoRegister, period *time.Time) error {
	if ir.Periodic && period == nil {
		return i18nerr.Errorf("регистр сведений %s периодический: период обязателен", ir.Name)
	}
	if !ir.Periodic && period != nil {
		return i18nerr.Errorf("регистр сведений %s непериодический: период указывать нельзя", ir.Name)
	}
	return nil
}

// EditInfoReg applies an authorized server-side edit without exposing an HTTP route.
func (s *Server) EditInfoReg(ctx context.Context, ir *metadata.InfoRegister, e storage.InfoRegEdit) error {
	if ir == nil || len(s.maskedInfoRegKeyFields(ctx, ir)) != 0 {
		return storage.ErrInfoRegDenied
	}
	meta := storage.InfoRegisterPredicateEntity(ir)
	permission := func(op string) (bool, *storage.Predicate) {
		decision, err := s.rowDecisionFor(ctx, "inforeg", ir.Name, op, meta)
		if err != nil || !decision.Allowed {
			return false, nil
		}
		if decision.Unrestricted {
			return true, nil
		}
		return decision.Predicate != nil, decision.Predicate
	}
	e.CanRead, e.Read = permission("read")
	e.CanWrite, e.Write = permission("write")
	e.CanDelete, e.Delete = permission("delete")
	e.Protected = make(map[string]bool)
	fields := s.fieldDecisionsFor(ctx, "inforeg", ir.Name, meta)
	for _, f := range ir.Resources {
		if d, ok := fieldDecisionByName(fields, f.Name); ok && d.Masked() {
			e.Protected[f.Name] = true
		}
	}
	e.Check = s.matchRowPredicate
	plans := s.reg.ExchangePlans()
	return s.store.InfoRegEdit(ctx, ir, e, func(tx context.Context, deleted map[string]any, key storage.InfoRegEditKey) error {
		if deleted != nil && !ir.Periodic {
			dims, err := infoRegReturnedKeyDimensions(s.store, ir, deleted)
			if err != nil {
				return err
			}
			if err = exchange.RegisterInfoRegOnSave(tx, s.store, plans, ir, dims, true); err != nil {
				return err
			}
		}
		return exchange.RegisterInfoRegOnSave(tx, s.store, plans, ir, key.Dimensions, false)
	})
}
