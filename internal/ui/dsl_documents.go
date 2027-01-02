package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/ivantit66/onebase/internal/dsl/interpreter"
	"github.com/ivantit66/onebase/internal/entityservice"
	"github.com/ivantit66/onebase/internal/exchange"
	"github.com/ivantit66/onebase/internal/metadata"
	"github.com/ivantit66/onebase/internal/runtime"
	"github.com/ivantit66/onebase/internal/storage"
	"github.com/ivantit66/onebase/internal/webhook"
)

// dispatchDocWebhook публикует исходящий веб-хук (план 29) с DSL-пути документов.
// Путь Документы.X (docWriter/docProxy) не проходит через entityservice.Save, где
// живёт dispatchSaved, поэтому документы, записанные обработкой, HTTP-сервисом или
// регламентным заданием, событий не порождали — интеграции их не видели.
// Справочников это не касалось: catWriter сохраняется через entityservice.Save.
//
// Как и в entityservice: если запись идёт внутри явной DSL-транзакции, публикация
// откладывается до коммита — не сообщаем наружу о данных, которые ещё могут
// откатиться. record передаётся только там, где поля записи под рукой.
func (s *Server) dispatchDocWebhook(ctx context.Context, name string, entity *metadata.Entity, id uuid.UUID, fields map[string]any) {
	if !s.cfg.Webhooks.Enabled() {
		return
	}
	event := webhook.Event{
		Name:   name,
		Entity: entity.Name,
		ID:     id.String(),
		User:   storage.AuditUserLogin(ctx),
	}
	if fields != nil {
		event.Record = webhookDSLRecord(fields)
	}
	dispatch := func() { s.cfg.Webhooks.Dispatch(event) }
	if storage.DeferUntilTxCommit(ctx, dispatch) {
		return
	}
	dispatch()
}

// webhookDSLRecord — копия полей для тела хука без служебного псевдо-реквизита
// «Ссылка» (*interpreter.Ref в шаблоне бесполезен). Зеркалит
// entityservice.webhookRecord.
func webhookDSLRecord(fields map[string]any) map[string]any {
	rec := make(map[string]any, len(fields))
	for k, v := range fields {
		if low := strings.ToLower(k); low == "ссылка" || low == "reference" {
			continue
		}
		rec[k] = v
	}
	return rec
}

// docsCtxSource предоставляет «живой» контекст (с открытой DSL-транзакцией,
// если она есть). Реализуется *interpreter.TxState.
type docsCtxSource interface {
	Ctx() context.Context
}

type dslMessageCollectorContextKey struct{}

func withDSLMessageCollector(ctx context.Context, messages *[]string) context.Context {
	if messages == nil {
		return ctx
	}
	return context.WithValue(ctx, dslMessageCollectorContextKey{}, messages)
}

func dslMessageCollectorFromContext(ctx context.Context) *[]string {
	messages, _ := ctx.Value(dslMessageCollectorContextKey{}).(*[]string)
	return messages
}

func appendDSLMessages(ctx context.Context, messages []string) {
	if dst := dslMessageCollectorFromContext(ctx); dst != nil && len(messages) > 0 {
		*dst = append(*dst, messages...)
	}
}

// refManagerFor строит менеджера для ссылки на сущность по её метаданным:
// CatalogProxy для справочников, docProxy для документов. Используется в
// enrichHeaderRefs/enrichTPRowsWithRefs и dsl_object_attr, чтобы ссылки,
// собранные из значений колонок БД, несли менеджера — иначе у Удалить()
// и ПолучитьОбъект() на них не было бы привязки к типу.
func (s *Server) refManagerFor(entity *metadata.Entity, ctx context.Context) interpreter.RefManager {
	return s.refManagerForSrc(entity, interpreter.NewStaticCtx(ctx), ctx)
}

// refKind — вид сущности для Ref.Kind, устойчивый к отсутствию метаданных.
// Ссылка на незнакомую сущность остаётся без вида: ТипЗнч() назовёт её
// обобщённой «Ссылка», а не соврёт про документ (issue #1137).
func refKind(entity *metadata.Entity) metadata.Kind {
	if entity == nil {
		return ""
	}
	return entity.Kind
}

// refManagerForSrc — та же сборка менеджера, но с ЖИВЫМ источником контекста.
// Менеджер ссылки создаётся в момент первого чтения реквизита, то есть ДО того,
// как модуль откроет НачатьТранзакцию. Со снимком контекста его ПолучитьОбъект()
// уходил за ВТОРЫМ соединением, а пул SQLite — одно соединение, занятое той самой
// транзакцией: запрос вставал намертво до таймаута. С живым источником вызов
// выполняется внутри открытой транзакции.
func (s *Server) refManagerForSrc(entity *metadata.Entity, ctxSrc interpreter.CtxSource, ctx context.Context) interpreter.RefManager {
	if entity == nil {
		return nil
	}
	if ctxSrc == nil {
		ctxSrc = interpreter.NewStaticCtx(ctx)
	}
	switch entity.Kind {
	case metadata.KindCatalog:
		return interpreter.NewCatalogProxy(entity, s.store, ctxSrc).
			WithEntityLookup(s.reg).
			WithRowAccessChecker(s.dslRowAccessChecker()).
			WithFieldSearchChecker(s.dslFieldSearchChecker()).
			WithExchangeRegistrar(s.exchangeRegistrar()).
			WithObjectFactory(s.catObjectFactory(ctxSrc)).
			WithDeleter(dslCatalogDeleter{s: s})
	case metadata.KindDocument:
		return &docProxy{
			s:        s,
			ctxSrc:   ctxSrc,
			entity:   entity,
			messages: dslMessageCollectorFromContext(ctx),
		}
	}
	return nil
}

// docsRoot — DSL-глобал Документы / Documents (
// Документы.X.Создать() → пишущий объект документа с табличными частями
// и методами Записать()/Провести().
type docsRoot struct {
	s        *Server
	ctxSrc   docsCtxSource
	messages *[]string
}

func newDocsRoot(s *Server, ctxSrc docsCtxSource) *docsRoot {
	root := &docsRoot{s: s, ctxSrc: ctxSrc}
	if ctxSrc != nil {
		root.messages = dslMessageCollectorFromContext(ctxSrc.Ctx())
	}
	return root
}

// SetDSLMessageCollector connects document-hook messages to the collector of
// the processor or scheduled job that owns this Documents root.
func (d *docsRoot) SetDSLMessageCollector(messages *[]string) {
	d.messages = messages
}

func (d *docsRoot) Get(name string) any {
	entity := d.s.reg.GetEntity(name)
	if entity == nil || entity.Kind != metadata.KindDocument {
		return nil
	}
	return &docProxy{s: d.s, ctxSrc: d.ctxSrc, entity: entity, messages: d.messages}
}

func (d *docsRoot) Set(_ string, _ any) {}

// GetDynamicField / SetDynamicField — индексный доступ Документы["Имя"] (#1434).
//
// Раньше такое выражение компилировалось, но возвращало Неопределено: корни
// менеджеров не реализовывали DynamicFieldAccessor, и универсальный цикл по
// списку типов приходилось заменять Соответствием из литералов.
//
// Только чтение. Имя сопоставляется без учёта регистра — этим занимается сам
// поиск в реестре. Неизвестное имя даёт ошибку, а не Неопределено: опечатка
// обязана падать там, где она написана.
func (d *docsRoot) GetDynamicField(name string) (any, bool) {
	v := d.Get(name)
	if v == nil {
		return nil, false
	}
	return v, true
}

// Индексная запись корню менеджера не открывается: Документы["Имя"] — способ
// получить менеджер, а не ячейка. Отказ явный, потому что молчаливое false
// дало бы сообщение «неизвестный реквизит» про существующий менеджер.
func (d *docsRoot) SetDynamicField(name string, _ any) bool {
	interpreter.RaiseUserError("Документы[\"" + name + "\"]: индексная запись не поддерживается, доступно только чтение")
	return false
}

// docProxy — Документы.ПоступлениеТоваров.
type docProxy struct {
	s        *Server
	ctxSrc   docsCtxSource
	entity   *metadata.Entity
	messages *[]string
}

func (p *docProxy) Get(_ string) any    { return nil }
func (p *docProxy) Set(_ string, _ any) {}

func (p *docProxy) ctx() context.Context {
	if p.ctxSrc != nil {
		return p.ctxSrc.Ctx()
	}
	return context.Background()
}

// create реализует Документы.X.Создать(): новый объект с применёнными
// значениями по умолчанию и запущенным хуком ПриСозданииНового (план 153).
//
// Дефолты берутся из entityservice — той же реализации, что у формы и REST.
// Отдельная подстановка здесь означала бы, что документ, созданный из
// обработки, отличается от созданного руками; ровно так уже расходились
// проведение и отмена проведения (#366).
func (p *docProxy) create() any {
	res, err := p.s.entitySvc.NewObject(p.ctx(), entityservice.NewObjectRequest{Entity: p.entity})
	if err != nil {
		interpreter.RaiseUserError("Создать(" + p.entity.Name + "): " + err.Error())
	}
	if res.DSLError != "" {
		// Ошибка ПриСозданииНового — отказ создания: в отличие от формы,
		// здесь некому увидеть сообщение и продолжить ввод руками.
		interpreter.RaiseUserError("ПриСозданииНового(" + p.entity.Name + "): " + res.DSLError)
	}
	if p.messages != nil {
		*p.messages = append(*p.messages, res.DSLMessages...)
	}
	// ID и Kind проставил runtime.NewObject внутри сервиса; переприсваивать
	// ID нельзя — хук ПриСозданииНового мог уже сослаться на него.
	return &docWriter{
		s:        p.s,
		ctxSrc:   p.ctxSrc,
		entity:   p.entity,
		messages: p.messages,
		obj:      res.Object,
	}
}

func (p *docProxy) CallMethod(method string, args []any) any {
	switch strings.ToLower(method) {
	case "создать", "create":
		return p.create()
	case "найтипономеру", "findbynumber":
		if len(args) == 0 {
			return nil
		}
		return p.findByField("Номер", fmt.Sprint(args[0]), args[0])
	case "найтипоидентификатору", "findbyid":
		// Ссылка по строковому UUID — для перебора документов из результата
		// запроса (р.Ссылка приходит UUID-строкой), когда номер неуникален и
		// НайтиПоНомеру() вернул бы не тот объект. Существование не проверяется:
		// .ПолучитьОбъект() поднимет понятную ошибку, если объекта нет.
		if len(args) == 0 {
			return nil
		}
		uuidStr := fmt.Sprint(args[0])
		if _, err := uuid.Parse(uuidStr); err != nil {
			interpreter.RaiseUserError("НайтиПоИдентификатору(" + p.entity.Name + "): неверный идентификатор ссылки: " + uuidStr)
		}
		return &interpreter.Ref{UUID: uuidStr, Name: uuidStr, Type: p.entity.Name, Kind: p.entity.Kind, Manager: p}
	case "найтипореквизиту", "findbyattribute":
		if len(args) < 2 {
			interpreter.RaiseUserError("НайтиПоРеквизиту(" + p.entity.Name + "): нужны имя реквизита и значение")
		}
		field, ok := args[0].(string)
		if !ok {
			interpreter.RaiseUserError("НайтиПоРеквизиту(" + p.entity.Name + "): имя реквизита должно быть строкой")
		}
		return p.findByField(field, fmt.Sprint(args[1]), args[1])
	case "проверитьсовпадениепореквизиту", "matchbyattribute":
		if len(args) < 2 {
			interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "): нужны имя реквизита и значение")
		}
		field, ok := args[0].(string)
		if !ok {
			interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "): имя реквизита должно быть строкой")
		}
		return p.matchByField(field, args[1])
	case "удалить", "delete":
		if len(args) == 0 {
			interpreter.RaiseUserError("Удалить(" + p.entity.Name + "): не передана ссылка")
		}
		ref, ok := args[0].(*interpreter.Ref)
		if !ok {
			interpreter.RaiseUserError(fmt.Sprintf("Удалить(%s): ожидается ссылка, получено %T", p.entity.Name, args[0]))
		}
		if err := p.DeleteRef(ref.UUID); err != nil {
			interpreter.RaiseUserError("Удалить(" + p.entity.Name + "): " + err.Error())
		}
		return nil
	case "провести", "post":
		// Прикладная процедура «Провести» в модуле менеджера СТАРШЕ встроенного
		// метода: пока метода не было, одноимённая процедура была единственным
		// способом провести документ по ссылке (#1168), и встроенный case
		// перекрыл бы её молча — ровно та беда, которую заявка и чинит. break
		// уводит на откат к модулю менеджера в конце функции.
		if p.s.reg.GetManagerProc(p.entity.Name, method) != nil {
			break
		}
		if len(args) == 0 {
			interpreter.RaiseUserError("Провести(" + p.entity.Name + "): не передана ссылка")
		}
		ref, ok := args[0].(*interpreter.Ref)
		if !ok {
			interpreter.RaiseUserError(fmt.Sprintf("Провести(%s): ожидается ссылка, получено %T", p.entity.Name, args[0]))
		}
		if err := p.postRef(ref.UUID); err != nil {
			interpreter.RaiseUserError("Провести(" + p.entity.Name + "): " + err.Error())
		}
		return nil
	case "отменитьпроведение", "unpost":
		if len(args) == 0 {
			interpreter.RaiseUserError("ОтменитьПроведение(" + p.entity.Name + "): не передана ссылка")
		}
		ref, ok := args[0].(*interpreter.Ref)
		if !ok {
			interpreter.RaiseUserError(fmt.Sprintf("ОтменитьПроведение(%s): ожидается ссылка, получено %T", p.entity.Name, args[0]))
		}
		if err := p.unpostRef(ref.UUID); err != nil {
			interpreter.RaiseUserError("ОтменитьПроведение(" + p.entity.Name + "): " + err.Error())
		}
		return nil
	case "пометитьнаудаление", "markfordeletion":
		if len(args) == 0 {
			interpreter.RaiseUserError("ПометитьНаУдаление(" + p.entity.Name + "): не передана ссылка")
		}
		ref, ok := args[0].(*interpreter.Ref)
		if !ok {
			interpreter.RaiseUserError(fmt.Sprintf("ПометитьНаУдаление(%s): ожидается ссылка, получено %T", p.entity.Name, args[0]))
		}
		if err := p.markRef(ref.UUID, true); err != nil {
			interpreter.RaiseUserError("ПометитьНаУдаление(" + p.entity.Name + "): " + err.Error())
		}
		return nil
	case "снятьпометку", "unmarkdeletion":
		if len(args) == 0 {
			interpreter.RaiseUserError("СнятьПометку(" + p.entity.Name + "): не передана ссылка")
		}
		ref, ok := args[0].(*interpreter.Ref)
		if !ok {
			interpreter.RaiseUserError(fmt.Sprintf("СнятьПометку(%s): ожидается ссылка, получено %T", p.entity.Name, args[0]))
		}
		if err := p.markRef(ref.UUID, false); err != nil {
			interpreter.RaiseUserError("СнятьПометку(" + p.entity.Name + "): " + err.Error())
		}
		return nil
	}
	// Fallback на модуль менеджера: Документы.X.МойМетод(…).
	if result, found, err := p.s.callManagerProc(p.ctx(), p.entity.Name, method, args); found {
		if err != nil {
			interpreter.RaiseUserError(p.entity.Name + "." + method + ": " + err.Error())
		}
		return result
	}
	return nil
}

// findByField ищет документ по значению реквизита. raw — исходный аргумент DSL,
// чтобы при передаче ссылки искать по её наименованию.
func (p *docProxy) findByField(field, value string, raw any) any {
	if r, ok := raw.(*interpreter.Ref); ok {
		value = r.Name
	}
	if p.s.dslFieldSearchDenied(p.ctx(), p.entity, field) {
		// Поиск по защищённому реквизиту восстанавливает скрытое маской значение
		// перебором — как отбор ГДЕ в запросе, закрываем целиком (план 88E).
		interpreter.RaiseUserError("Найти(" + p.entity.Name + "." + field + "): реквизит защищён политикой поля")
	}
	if p.s.rowAccessRestricted(p.ctx(), p.entity, "read") {
		ids, displays, err := p.visibleMatches(field, value)
		if err != nil {
			interpreter.RaiseUserError("Найти(" + p.entity.Name + "." + field + "): " + err.Error())
		}
		if len(ids) == 0 {
			return nil
		}
		return &interpreter.Ref{UUID: ids[0], Name: displays[0], Type: p.entity.Name, Kind: p.entity.Kind, Manager: p}
	}
	idStr, display, found, err := p.s.store.FindCatalogByField(p.ctx(), p.entity, field, value)
	if err != nil {
		interpreter.RaiseUserError("Найти(" + p.entity.Name + "." + field + "): " + err.Error())
	}
	if !found {
		return nil
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		interpreter.RaiseUserError("Найти(" + p.entity.Name + "." + field + "): неверный идентификатор найденной записи")
	}
	if err := p.s.checkDSLRowAccess(p.ctx(), p.entity, "read", id, nil); err != nil {
		if errors.Is(err, interpreter.ErrRowAccessDenied) {
			return nil
		}
		interpreter.RaiseUserError("Найти(" + p.entity.Name + "." + field + "): " + err.Error())
	}
	return &interpreter.Ref{UUID: idStr, Name: display, Type: p.entity.Name, Kind: p.entity.Kind, Manager: p}
}

// matchByField — safe-match по реквизиту документа: Структура со Статусом,
// Ссылкой (только при ровно одном совпадении) и Количеством.
func (p *docProxy) matchByField(field string, raw any) any {
	value := interpreter.MatchValueString(raw)
	if p.s.dslFieldSearchDenied(p.ctx(), p.entity, field) {
		interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "." + field + "): реквизит защищён политикой поля")
	}
	if p.s.rowAccessRestricted(p.ctx(), p.entity, "read") {
		ids, displays, err := p.visibleMatches(field, value)
		if err != nil {
			interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "." + field + "): " + err.Error())
		}
		var ref *interpreter.Ref
		if len(ids) == 1 {
			ref = &interpreter.Ref{UUID: ids[0], Name: displays[0], Type: p.entity.Name, Kind: p.entity.Kind, Manager: p}
		}
		return interpreter.NewMatchResultStruct(ref, len(ids))
	}
	idStr, display, count, err := p.s.store.MatchCatalogByField(p.ctx(), p.entity, field, value)
	if err != nil {
		interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "." + field + "): " + err.Error())
	}
	var ref *interpreter.Ref
	if count == 1 {
		id, err := uuid.Parse(idStr)
		if err != nil {
			interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "." + field + "): неверный идентификатор найденной записи")
		}
		if err := p.s.checkDSLRowAccess(p.ctx(), p.entity, "read", id, nil); err != nil {
			if errors.Is(err, interpreter.ErrRowAccessDenied) {
				return interpreter.NewMatchResultStruct(nil, 0)
			}
			interpreter.RaiseUserError("ПроверитьСовпадениеПоРеквизиту(" + p.entity.Name + "." + field + "): " + err.Error())
		}
		ref = &interpreter.Ref{UUID: idStr, Name: display, Type: p.entity.Name, Kind: p.entity.Kind, Manager: p}
	}
	return interpreter.NewMatchResultStruct(ref, count)
}

func (p *docProxy) visibleMatches(field, value string) ([]string, []string, error) {
	ids, displays, err := p.s.store.ListCatalogMatchesByField(p.ctx(), p.entity, field, value)
	if err != nil {
		return nil, nil, err
	}
	visibleIDs := make([]string, 0, len(ids))
	visibleDisplays := make([]string, 0, len(displays))
	for i, idStr := range ids {
		id, err := uuid.Parse(idStr)
		if err != nil {
			return nil, nil, fmt.Errorf("неверный идентификатор найденной записи")
		}
		if err := p.s.checkDSLRowAccess(p.ctx(), p.entity, "read", id, nil); err != nil {
			if errors.Is(err, interpreter.ErrRowAccessDenied) {
				continue
			}
			return nil, nil, err
		}
		visibleIDs = append(visibleIDs, idStr)
		visibleDisplays = append(visibleDisplays, displays[i])
	}
	return visibleIDs, visibleDisplays, nil
}

// DeleteRef реализует interpreter.RefManager — удаление документа по UUID.
// Для проводимых документов сначала очищает движения по всем регистрам —
// иначе после DELETE останутся осиротевшие движения (recorder указывает на
// удалённый документ), которые раздувают остатки. То же делает UI-удаление
// (deleteRecord в handlers.go) и API; раньше DSL-путь это пропускал, из-за
// чего повторные запуски обработок накапливали движения.
func (p *docProxy) DeleteRef(uuidStr string) error {
	id, err := uuid.Parse(uuidStr)
	if err != nil {
		return fmt.Errorf("неверный идентификатор ссылки: %q", uuidStr)
	}
	ctx := p.ctx()
	if err := p.s.checkDSLRowAccess(ctx, p.entity, "delete", id, nil); err != nil {
		return err
	}
	var delBefore map[string]any
	if p.entity.NotifyChanges {
		delBefore, _ = p.s.store.GetByID(ctx, p.entity.Name, id, p.entity)
	}
	// Через entityservice — тот же путь, что у UI и REST: хуки модуля объекта
	// «ПередУдалением»/«ПослеУдаления», движения, ТЧ, планы обмена.
	res, err := p.s.entityService().Delete(ctx, p.entity, id)
	if err != nil {
		return err
	}
	if p.messages != nil {
		*p.messages = append(*p.messages, res.DSLMessages...)
	} else {
		appendDSLMessages(ctx, res.DSLMessages)
	}
	if res.DSLError != "" {
		// Хук отменил удаление. Для вызывающего DSL-кода это обычная
		// прикладная ошибка, ловится Попыткой.
		interpreter.RaiseUserError(res.DSLError)
	}
	p.s.publishDocChange(ctx, p.entity, id, "удалён", delBefore)
	// Веб-хук <kind>.delete (план 29) — как в UI-обработчике физического
	// удаления. Пометка на удаление обратима и событием не считается (markRef).
	p.s.dispatchDocWebhook(ctx, string(p.entity.Kind)+".delete", p.entity, id, nil)
	return nil
}

// postRef проводит уже записанный документ по ссылке — с теми же наблюдаемыми
// последствиями, что кнопка «Провести» в списке: грузит объект целиком (шапка +
// ТЧ), проверяет построчное право post, запускает ОбработкаПроведения, пишет
// движения, признак проведения и веб-хук document.post в одной транзакции.
// Паритет зафиксирован тестом TestПроведение_ПаритетПутей.
//
// ОбработкаЗаписи при этом НЕ запускается: метод парный к ОтменитьПроведение и
// меняет только состояние проведения уже записанного документа. Нужна запись
// вместе с проведением — это объектный путь, Ссылка.ПолучитьОбъект().Провести().
func (p *docProxy) postRef(uuidStr string) error {
	obj, err := p.LoadObject(uuidStr)
	if err != nil {
		return err
	}
	w, ok := obj.(*docWriter)
	if !ok {
		return fmt.Errorf("неожиданный тип объекта документа: %T", obj)
	}
	return w.post()
}

// unpostRef отменяет проведение документа через entityservice.Unpost — тем же
// путём, что UI-кнопка «Отменить проведение» и REST unpost: чистит движения,
// снимает posted и запускает ОбработкаУдаленияПроведения (OnUnpost) в одной
// транзакции (ошибка хука откатывает и движения, и признак проведения). Раньше
// DSL чистил движения и снимал posted напрямую, молча пропуская хук отката.
// WithTxIfNeeded внутри Unpost переиспользует открытую DSL-транзакцию, если она есть.
func (p *docProxy) unpostRef(uuidStr string) error {
	id, err := uuid.Parse(uuidStr)
	if err != nil {
		return fmt.Errorf("неверный идентификатор ссылки: %q", uuidStr)
	}
	ctx := p.ctx()
	if err := p.s.checkDSLRowAccess(ctx, p.entity, "unpost", id, nil); err != nil {
		return err
	}
	result, err := p.s.entitySvc.Unpost(ctx, p.entity, id)
	if err != nil {
		return err
	}
	if result.DSLError != "" {
		return fmt.Errorf("%s", result.DSLError)
	}
	// Веб-хук document.unpost (план 29) — как в UI-обработчике «Отменить проведение»
	// (entityservice.Unpost хуки не диспетчеризует, это делает вызывающий).
	p.s.dispatchDocWebhook(ctx, "document.unpost", p.entity, id, nil)
	return nil
}

// markRef помечает/снимает пометку на удаление (с авто-отменой проведения при
// пометке проведённого документа). Использует живой ctx.
func (p *docProxy) markRef(uuidStr string, mark bool) error {
	id, err := uuid.Parse(uuidStr)
	if err != nil {
		return fmt.Errorf("неверный идентификатор ссылки: %q", uuidStr)
	}
	if err := p.s.checkDSLRowAccess(p.ctx(), p.entity, "delete", id, nil); err != nil {
		return err
	}
	return p.s.markForDeletion(p.ctx(), p.entity, id, mark)
}

// LoadObject реализует interpreter.RefManager — загружает существующий документ
// (шапка + табличные части) по UUID и возвращает docWriter, через который
// Ссылка.ПолучитьОбъект().Поле = … → Записать()/Провести() обновят документ.
func (p *docProxy) LoadObject(uuidStr string) (any, error) {
	id, err := uuid.Parse(uuidStr)
	if err != nil {
		return nil, fmt.Errorf("неверный идентификатор ссылки: %q", uuidStr)
	}
	if err := p.s.checkDSLRowAccess(p.ctx(), p.entity, "read", id, nil); err != nil {
		return nil, err
	}
	// loadRuntimeObject грузит шапку + ТЧ и обогащает ссылочные поля до
	// *Ref{…,Manager}, чтобы DSL мог писать Док.СсылочноеПоле.ПолучитьОбъект().
	obj, row, err := p.s.loadRuntimeObjectRow(p.ctx(), p.entity, id)
	if err != nil {
		return nil, err
	}
	version, err := p.s.store.EntityVersion(p.ctx(), p.entity.Name, id)
	if err != nil {
		return nil, err
	}
	w := &docWriter{
		s:               p.s,
		ctxSrc:          p.ctxSrc,
		entity:          p.entity,
		obj:             obj,
		messages:        p.messages,
		loaded:          true,
		expectedVersion: &version,
	}
	w.setStandardAttrs(row)
	return w, nil
}

// docWriter — записываемый/проводимый документ.
//
//	Док = Документы.ПоступлениеТоваров.Создать();
//	Док.Дата = ТекущаяДата();
//	Стр = Док.Товары.Добавить();
//	Стр.Номенклатура = Ном; Стр.Количество = 100; Стр.Цена = 500;
//	Док.Записать();
//	Док.Провести();
type docWriter struct {
	s        *Server
	ctxSrc   docsCtxSource
	entity   *metadata.Entity
	obj      *runtime.Object
	messages *[]string
	// loaded — объект получен из БД (Ссылка.ПолучитьОбъект), а не создан.
	// saved — объект уже записан в этой сессии. Оба используются ЭтоНовый().
	loaded          bool
	saved           bool
	expectedVersion *int64
	// assigned — реквизиты, присвоенные модулем в этой сессии: их чтение не
	// маскируется, значение принадлежит текущей операции (план 88E).
	assigned map[string]bool
	resolver *dslRefAttrResolver
	// posted и deletionMark — стандартные реквизиты Проведен и ПометкаУдаления.
	// В obj.Fields их нет: объект несёт только объявленные реквизиты, и без
	// отдельного состояния Д.Проведен читался как Неопределено.
	posted       bool
	deletionMark bool
	// pendingMark — ПометкаУдаления, присвоенная модулем: применяется после
	// Записать() (раньше присваивание молча терялось).
	pendingMark *bool
}

// runtimeObject exposes identity for Заполнить; Fill reloads persisted data.
func (w *docWriter) runtimeObject() *runtime.Object {
	if w == nil {
		return nil
	}
	return w.obj
}

// setStandardAttrs берёт Проведен и ПометкаУдаления из строки шапки, прочитанной
// из БД.
func (w *docWriter) setStandardAttrs(row map[string]any) {
	w.posted = asBool(row["posted"])
	w.deletionMark = asBool(row["deletion_mark"])
}

// standardAttr отдаёт стандартный реквизит документа по имени. Проведен меняют
// Провести()/ОтменитьПроведение(); ПометкаУдаления — присваивание с последующим
// Записать(), УстановитьПометкуУдаления() и менеджер.
func (w *docWriter) standardAttr(name string) (any, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "проведен", "проведён", "posted":
		return w.posted, true
	case "пометкаудаления", "deletionmark":
		return w.deletionMark, true
	}
	return nil, false
}

func (w *docWriter) ctx() context.Context {
	if w.ctxSrc != nil {
		return w.ctxSrc.Ctx()
	}
	return context.Background()
}

func (w *docWriter) refResolver() *dslRefAttrResolver {
	if w.resolver == nil && w.s != nil {
		w.resolver = w.s.newDSLRefAttrResolver(w.ctx())
		w.resolver.ctxSrc = w.ctxSrc
		w.resolver.attachObject(w.entity, w.obj)
	}
	return w.resolver
}

// Get: имя табличной части → tpProxy, иначе значение поля шапки. Реквизит
// прочитанного из БД документа отдаётся по полевой политике роли (план 88E) —
// значение, присвоенное самим модулем, возвращается как есть.
func (w *docWriter) Get(name string) any {
	for i := range w.entity.TableParts {
		tp := &w.entity.TableParts[i]
		if strings.EqualFold(tp.Name, name) {
			return &tpProxy{obj: w.obj, tpName: tp.Name, tp: tp, resolver: w.refResolver()}
		}
	}
	v := w.obj.Get(name)
	field := findObjectAttributeField(w.entity, name)
	if field == nil {
		// Объявленный реквизит с тем же именем старше стандартного: такие
		// конфигурации читают прежнее значение.
		if std, ok := w.standardAttr(name); ok {
			return std
		}
		if isSelfRefName(name) {
			return w.selfRef(v)
		}
		return v
	}
	maskStored := w.loaded && !w.assigned[strings.ToLower(strings.TrimSpace(name))]
	if maskStored && w.s.dslFieldMasked(w.ctx(), w.entity, field.Name) {
		return w.s.maskDSLValue(w.ctx(), w.entity, field.Name, v)
	}
	return w.s.declaredEntityFieldValue(field, v, w.refResolver())
}

// selfRef отдаёт собственную ссылку документа копией, привязанной к живому
// контексту модуля. В объекте она лежит без менеджера (ensureSelfRef), и
// Д.Ссылка.ПолучитьОбъект() после Записать() отвечал «ссылка не привязана к
// менеджеру». У объекта из Ссылка.ПолучитьОбъект() и после Прочитать() ссылки
// в объекте нет вовсе — её строим по идентификатору. У нового, ещё не
// записанного документа ссылки нет, как и раньше.
func (w *docWriter) selfRef(stored any) any {
	ref, ok := stored.(*interpreter.Ref)
	if !ok {
		if !w.loaded && !w.saved {
			return stored
		}
		ref = &interpreter.Ref{UUID: w.obj.ID.String(), Name: w.displayName(), Type: w.entity.Name, Kind: w.entity.Kind}
	} else if ref != nil && ref.Name == "" && (w.loaded || w.saved) {
		// После Записать() ссылку кладёт в объект запись (entityservice.Save) —
		// без представления, и Строка(Об.Ссылка) давала пустую строку, хотя
		// представление у записанного объекта есть. Имя — копии: хранимая
		// ссылка остаётся как есть.
		named := *ref
		named.Name = w.displayName()
		ref = &named
	}
	return w.refResolver().bindRefToContext(ref, w.entity.Name)
}

func (w *docWriter) Set(name string, v any) {
	if isDeletionMarkName(name) && findObjectAttributeField(w.entity, name) == nil {
		mark := asBool(v)
		w.pendingMark, w.deletionMark = &mark, mark
		return
	}
	if w.assigned == nil {
		w.assigned = map[string]bool{}
	}
	w.assigned[strings.ToLower(strings.TrimSpace(name))] = true
	w.obj.Set(name, v)
}

func (w *docWriter) GetDynamicField(name string) (any, bool) {
	if w == nil || w.entity == nil || w.obj == nil {
		return nil, false
	}
	if findObjectAttributeField(w.entity, name) == nil {
		return w.standardAttr(name)
	}
	return w.Get(name), true
}

func (w *docWriter) SetDynamicField(name string, value any) bool {
	if w != nil && w.entity != nil && w.obj != nil && isDeletionMarkName(name) && findObjectAttributeField(w.entity, name) == nil {
		w.Set(name, value)
		return true
	}
	if w == nil || w.entity == nil || w.obj == nil || findObjectAttributeField(w.entity, name) == nil {
		return false
	}
	w.Set(name, value)
	return true
}

func (w *docWriter) CallMethod(method string, args []any) any {
	switch strings.ToLower(method) {
	case "записать", "write":
		if err := w.write(); err != nil {
			interpreter.RaiseUserError("Записать(" + w.entity.Name + "): " + err.Error())
		}
		if err := w.applyPendingMark(); err != nil {
			interpreter.RaiseUserError("Записать(" + w.entity.Name + "): пометка удаления: " + err.Error())
		}
		return w.ref()
	case "провести", "post":
		if w.pendingMark != nil && *w.pendingMark {
			interpreter.RaiseUserError("Провести(" + w.entity.Name + "): помеченный на удаление документ провести нельзя")
		}
		if err := w.conduct(); err != nil {
			interpreter.RaiseUserError("Провести(" + w.entity.Name + "): " + err.Error())
		}
		if err := w.applyPendingMark(); err != nil {
			interpreter.RaiseUserError("Провести(" + w.entity.Name + "): пометка удаления: " + err.Error())
		}
		return w.ref()
	case "установитьпометкуудаления", "setdeletionmark":
		if len(args) == 0 {
			interpreter.RaiseUserError("УстановитьПометкуУдаления(" + w.entity.Name + "): не передана пометка")
		}
		if !w.loaded && !w.saved {
			if err := w.write(); err != nil {
				interpreter.RaiseUserError("УстановитьПометкуУдаления(" + w.entity.Name + "): " + err.Error())
			}
		}
		mark := asBool(args[0])
		w.pendingMark = &mark
		if err := w.applyPendingMark(); err != nil {
			interpreter.RaiseUserError("УстановитьПометкуУдаления(" + w.entity.Name + "): " + err.Error())
		}
		return nil
	case "заполнить", "fill":
		if len(args) == 0 {
			interpreter.RaiseUserError("Заполнить(" + w.entity.Name + "): не передано основание")
		}
		if err := w.fill(args[0]); err != nil {
			interpreter.RaiseUserError("Заполнить(" + w.entity.Name + "): " + err.Error())
		}
		return nil
	case "установитьзначение", "setvalue":
		if len(args) >= 2 {
			if n, ok := args[0].(string); ok {
				w.Set(n, args[1])
			}
		}
	case "этоновый", "isnew":
		return !w.loaded && !w.saved
	case "прочитать", "read":
		if err := w.read(); err != nil {
			interpreter.RaiseUserError("Прочитать(" + w.entity.Name + "): " + err.Error())
		}
		return nil
	}
	return nil
}

// applyPendingMark применяет присвоенную ПометкаУдаления к записанному
// документу. Пометка проведённого снимает проведение (markForDeletion).
func (w *docWriter) applyPendingMark() error {
	if w.pendingMark == nil {
		return nil
	}
	mark := *w.pendingMark
	if err := w.s.dslSetDeletionMark(w.ctx(), w.entity, w.obj.ID, mark); err != nil {
		return err
	}
	w.pendingMark, w.deletionMark = nil, mark
	w.obj.DeletionMark = mark
	if mark {
		w.posted = false
	}
	return nil
}

// read перечитывает шапку и табличные части документа из БД
// (Документ.Прочитать()). Использует тот же путь загрузки, что и
// Ссылка.ПолучитьОбъект().
// forgetAssigned снимает признак «присвоено модулем» с перечисленных реквизитов:
// после этого Get() отдаёт их по полевой политике роли, а не как есть.
func (w *docWriter) forgetAssigned(names []string) {
	for _, n := range names {
		delete(w.assigned, strings.ToLower(strings.TrimSpace(n)))
	}
}

func (w *docWriter) read() error {
	if err := w.s.checkDSLRowAccess(w.ctx(), w.entity, "read", w.obj.ID, nil); err != nil {
		return err
	}
	row, err := w.s.store.GetByID(w.ctx(), w.entity.Name, w.obj.ID, w.entity)
	if err != nil {
		return err
	}
	fields := make(map[string]any, len(row))
	for _, f := range w.entity.Fields {
		if v, ok := row[f.Name]; ok && v != nil {
			fields[strings.ToLower(f.Name)] = v
		}
	}
	tpRows := make(map[string][]map[string]any, len(w.entity.TableParts))
	for _, tp := range w.entity.TableParts {
		rows, err := w.s.store.GetTablePartRows(w.ctx(), w.entity.Name, tp.Name, w.obj.ID, tp)
		if err != nil {
			return fmt.Errorf("табличная часть %s: %w", tp.Name, err)
		}
		tpRows[tp.Name] = rows
	}
	w.obj.Fields = fields
	w.obj.TablePartRows = tpRows
	w.setStandardAttrs(row)
	w.obj.DeletionMark = asBool(row["deletion_mark"])
	w.obj.Posted = asBool(row["posted"])
	// Прочитанный объект целиком приехал из БД: присвоенного модулем в нём
	// больше нет, а сохранённый признак снимал бы маску с реальных значений.
	w.assigned = nil
	w.s.enrichHeaderRefs(w.ctx(), w.entity, w.obj)
	for _, tp := range w.entity.TableParts {
		w.s.enrichTPRowsWithRefs(w.ctx(), tp, tpRows[tp.Name])
	}
	version, err := w.s.store.EntityVersion(w.ctx(), w.entity.Name, w.obj.ID)
	if err != nil {
		return err
	}
	w.expectedVersion = &version
	w.loaded = true
	return nil
}

// fill реализует Документы.X.СоздатьДокумент().Заполнить(Источник): запускает
// ОбработкаЗаполнения у приёмника, переносит результат в obj.Fields/TablePartRows.
// Источник — *interpreter.Ref либо *runtime.Object напрямую или внутри адаптера
// формы, документа или lifecycle-хука. Делегирует entityservice.Fill, единую точку вызова OnFill
// вместе с UI-handler'ом.
func (w *docWriter) fill(src any) error {
	var srcType string
	var srcID uuid.UUID
	objectSource := true
	switch v := src.(type) {
	case *interpreter.Ref:
		objectSource = false
		if v == nil {
			return fmt.Errorf("ссылка пустая")
		}
		srcType = v.Type
		id, err := uuid.Parse(v.UUID)
		if err != nil {
			return fmt.Errorf("неверный UUID ссылки: %s", v.UUID)
		}
		srcID = id
	case *runtime.Object:
		if v == nil {
			return fmt.Errorf("объект-основание пустой")
		}
		srcType = v.Type
		srcID = v.ID
	case interface{ runtimeObject() *runtime.Object }:
		obj := v.runtimeObject()
		if obj == nil {
			return fmt.Errorf("объект-основание пустой")
		}
		srcType = obj.Type
		srcID = obj.ID
	default:
		return fmt.Errorf("ожидается ссылка или записанный объект документа или справочника, получено %s", interpreter.DiagnosticTypeName(src))
	}
	// UUID is allocated before the first write. The authoritative existence
	// check is Fill's database read, using the caller's live transaction.
	if objectSource {
		if srcID == uuid.Nil {
			return fmt.Errorf("основание не записано или удалено")
		}
		if source := w.s.reg.GetEntity(srcType); source != nil {
			if err := w.s.checkDSLRowAccess(w.ctx(), source, "read", srcID, nil); err != nil {
				if storage.IsNotFound(err) {
					return fmt.Errorf("основание не записано или удалено")
				}
				return err
			}
		}
	}
	result, err := w.s.entitySvc.Fill(w.ctx(), entityservice.FillRequest{
		Receiver:   w.entity,
		SourceType: srcType,
		SourceID:   srcID,
	})
	if err != nil {
		if objectSource && storage.IsNotFound(err) {
			return fmt.Errorf("основание не записано или удалено")
		}
		return err
	}
	if result.DSLError != "" {
		return fmt.Errorf("%s", result.DSLError)
	}
	for k, v := range result.Fields {
		w.obj.Fields[strings.ToLower(k)] = v
	}
	for tpName, rows := range result.TablePartRows {
		if rows != nil {
			w.obj.TablePartRows[tpName] = rows
		}
	}
	return nil
}

// write проставляет номер документа, вызывает ПриЗаписи (OnWrite), затем
// сохраняет шапку + табличные части. Автонумерация делегируется той же
// реализации entityservice, которой пользуются форма, ИИ и REST; вызов здесь
// остаётся нужен, потому что docWriter сохраняет документ напрямую.
// Использует живой ctx, поэтому при открытой DSL-транзакции запись
// участвует в ней; иначе автокоммит.
func (w *docWriter) write() error {
	return w.withLockScope(w.writeInContext)
}

// withLockScope — WithTxScope + LockCollector в контексте (если его ещё нет,
// как при вызове из обработки): внутрипроцессные мьютексы, взятые хуком через
// БлокировкаДанных без явного Разблокировать(), освобождаются после выхода из
// транзакции, а не утекают навсегда. Зеркалит entityservice.Save
// (service.go: lockCollector + defer ReleaseAll).
func (w *docWriter) withLockScope(fn func(ctx context.Context) error) error {
	base := w.ctx()
	if runtime.LockCollectorFromContext(base) != nil {
		return w.s.store.WithTxScope(base, fn)
	}
	lc := runtime.NewLockCollectorIn(base)
	defer lc.ReleaseAll()
	return w.s.store.WithTxScope(base, func(ctx context.Context) error {
		return fn(runtime.ContextWithLockCollector(ctx, lc))
	})
}

func (w *docWriter) writeInContext(ctx context.Context) error {
	return w.writeInContextForAction(ctx, false)
}

func (w *docWriter) writeInContextForAction(ctx context.Context, posting bool) error {
	if w.loaded || w.saved {
		if err := w.s.store.LockMovementRecorder(ctx, w.entity, w.obj.ID); err != nil {
			return err
		}
	}
	isNew := !w.loaded && !w.saved
	// Pre-образ живого списка (план 87): для существующего документа читаем строку
	// ДО записи, чтобы прежний владелец убрал её из списка при смене прав.
	var changeBefore map[string]any
	if w.entity.NotifyChanges && w.loaded {
		changeBefore, _ = w.s.store.GetByID(ctx, w.entity.Name, w.obj.ID, w.entity)
	}
	// Значения перечислений — до записи и до хука, тем же кодом, что и на пути
	// entityservice.Save (#962). Без этого модуль клал в реквизит-перечисление
	// произвольную строку: форма показывала пустой список, а сравнения вида
	// «Если Статус = "Закрыта"» молча не срабатывали. Правится это здесь, а не
	// копией проверки, потому что копий и так три.
	if msg := entityservice.ValidateEnumFields(w.s.reg, w.entity, w.obj.Fields, w.obj.TablePartRows); msg != "" {
		// Как на пути справочников (dsl_catalogs.go): текст проверки уходит
		// пользователю как есть, это не технический сбой.
		return fmt.Errorf("%s", msg)
	}
	// Number first so row-level write policy and the form/entity hook observe
	// the same value that will be persisted. writeInContext always owns a
	// transaction/savepoint, so rejection restores both counter and obj map.
	if err := w.s.entityService().EnsureAutoNumber(ctx, w.entity, w.obj); err != nil {
		return err
	}
	if w.accessID() == uuid.Nil {
		if err := w.s.autoFillRowAccessFields(ctx, w.entity, "write", w.obj.Fields); err != nil {
			return err
		}
		if posting {
			if err := w.s.autoFillRowAccessFields(ctx, w.entity, "post", w.obj.Fields); err != nil {
				return err
			}
		}
	}
	if err := w.s.checkDSLRowAccess(ctx, w.entity, "write", w.accessID(), w.obj.Fields); err != nil {
		return err
	}
	if posting {
		if err := w.s.checkDSLRowAccess(ctx, w.entity, "post", w.accessID(), w.obj.Fields); err != nil {
			return err
		}
	}
	// План 88E: реквизит, видный модулю только под маской, не перезаписывается —
	// тот же контракт, что у формы и REST («нельзя изменить то, что не видно»).
	if w.loaded || w.saved {
		restored, err := w.s.protectMaskedFieldsOnWrite(ctx, w.entity, w.obj.ID, w.obj.Fields)
		if err != nil {
			return err
		}
		// Восстановленное значение ложится в тот же набор, который читает
		// Get(): без снятия признака «присвоено модулем» защита записи сама
		// стала бы каналом раскрытия — после Записать() модуль прочитал бы
		// реальное значение, которого не видел до неё.
		w.forgetAssigned(restored)
	}
	// Псевдо-реквизит «Ссылка» самого документа — до запуска OnWrite, как это уже
	// делается на пути проведения (ensureSelfRef перед OnPost) и в entityservice.Save.
	// Без него this.Ссылка в ПриЗаписи был бы пуст на DSL-пути записи, из-за чего
	// запись ссылки на себя (Дв.X = this.Ссылка) или чтение пре-образа по своей
	// ссылке в хуке не работали. EnsureAutoNumber уже проставил Номер → displayName корректен.
	w.ensureSelfRef()
	mc := runtime.NewMovementsCollector(w.entity.Name, w.obj.ID).WillPersist()
	setPeriodFromFields(mc, w.entity, w.obj.Fields)
	if posting && isNew {
		// Keep a tx-local FK parent available to both hooks. Its lifecycle is
		// finalized only after OnPost; the intermediate snapshot is not a create.
		if err := w.s.store.UpsertProvisional(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity); err != nil {
			return err
		}
	}
	errMsg, hookMessages := w.s.runOnWriteCtx(ctx, w.obj, mc, w.hookXDTOState())
	w.appendHookMessages(hookMessages)
	if errMsg != "" {
		return fmt.Errorf("%s", errMsg)
	}
	// Хук мог присвоить реквизиту-перечислению недопустимое значение (#977):
	// входная проверка была до него. Транзакция ещё открыта — откат бесплатен.
	if msg := entityservice.ValidateEnumFields(w.s.reg, w.entity, w.obj.Fields, w.obj.TablePartRows); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	// A plain write ends here, so OnWrite has produced its final state and all
	// required values must be present. Posting is different: OnPost is also part
	// of the write contract and may fill a missing header or table-part value.
	// Its intermediate snapshot is persisted only by the two narrow tx-only
	// prelude writers below; the ordinary final backstops run after OnPost.
	if !posting {
		if msg := storage.ValidateRequiredObjectValues(w.entity, w.obj.Fields, w.obj.TablePartRows, true); msg != "" {
			return fmt.Errorf("%s", msg)
		}
	}
	switch {
	case posting && isNew:
		if err := w.s.store.UpdateProvisional(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity); err != nil {
			return err
		}
	case posting:
		if err := w.s.store.UpsertPostingPreludeVersioned(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity, w.expectedVersion); err != nil {
			return err
		}
	case w.expectedVersion == nil:
		if err := w.s.store.Upsert(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity); err != nil {
			return err
		}
	default:
		if err := w.s.store.UpsertVersioned(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity, w.expectedVersion); err != nil {
			return err
		}
	}
	if posting {
		if err := w.s.saveTablePartsPostingPrelude(ctx, w.entity, w.obj.ID, w.obj.TablePartRows); err != nil {
			return err
		}
	} else {
		if err := w.s.saveTablePartsDirect(ctx, w.entity, w.obj.ID, w.obj.TablePartRows); err != nil {
			return err
		}
	}
	if !posting {
		if err := exchange.RegisterOnSave(ctx, w.s.store, w.s.reg.ExchangePlans(), w.entity, w.obj.ID, false); err != nil {
			return err
		}
	}
	// Для непроводимых документов движения, записанные в ПриЗаписи, фиксируем.
	// У проводимых документов движения формирует проведение (post).
	if !w.entity.Posting {
		if err := w.s.saveMovements(ctx, w.entity.Name, w.obj.ID, mc); err != nil {
			return err
		}
	}
	version, err := w.s.store.EntityVersion(ctx, w.entity.Name, w.obj.ID)
	if err != nil {
		return err
	}
	wasSaved, previousVersion := w.saved, w.expectedVersion
	w.saved = true
	w.expectedVersion = &version
	storage.DeferUntilTxRollback(ctx, func() {
		w.saved = wasSaved
		w.expectedVersion = previousVersion
	})
	if !posting {
		entityservice.NotifySaveObserver(ctx, w.entity, entityservice.SaveResult{ID: w.obj.ID, Version: version})
		w.s.publishDocChange(ctx, w.entity, w.obj.ID, "записан", changeBefore)
		w.s.dispatchDocWebhook(ctx, "document.save", w.entity, w.obj.ID, w.obj.Fields)
	}

	return nil
}

func (w *docWriter) accessID() uuid.UUID {
	if w.loaded || w.saved {
		return w.obj.ID
	}
	return uuid.Nil
}

// conduct performs the implicit write and posting as one atomic operation.
// OnWrite, OnPost and all nested DSL writes share the same transaction/scope.
func (w *docWriter) conduct() error {
	return w.withLockScope(func(ctx context.Context) error {
		provisionalCreate := !w.loaded && !w.saved
		// Capture the pre-image only after a concurrent posting/write finishes.
		if !provisionalCreate {
			if err := w.s.store.LockMovementRecorder(ctx, w.entity, w.obj.ID); err != nil {
				return err
			}
		}
		var before map[string]any
		if w.entity.NotifyChanges && !provisionalCreate {
			before, _ = w.s.store.GetByID(ctx, w.entity.Name, w.obj.ID, w.entity)
		}
		if err := w.writeInContextForAction(ctx, true); err != nil {
			return err
		}
		return w.postInContextAfterAccess(ctx, true, provisionalCreate, before)
	})
}

func (w *docWriter) post() error {
	return w.withLockScope(w.postInContext)
}

// postInContext запускает OnPost, собирает движения и фиксирует проведение —
// та же логика, что в postDocument (UI-проведение).
func (w *docWriter) postInContext(ctx context.Context) error {
	if err := w.s.checkDSLRowAccess(ctx, w.entity, "post", w.obj.ID, w.obj.Fields); err != nil {
		return err
	}
	return w.postInContextAfterAccess(ctx, false, false, nil)
}

func (w *docWriter) postInContextAfterAccess(ctx context.Context, hasPrelude, provisionalCreate bool, before map[string]any) error {
	if err := w.s.store.LockMovementRecorder(ctx, w.entity, w.obj.ID); err != nil {
		return err
	}
	// Инвариант: помеченный на удаление документ нельзя провести (как в 1С).
	if marked, err := w.s.store.IsMarkedForDeletion(ctx, w.entity.Name, w.obj.ID); err != nil {
		return err
	} else if marked {
		return storage.ErrPostingDeletionMarked
	}
	w.ensureSelfRef()
	mc := runtime.NewMovementsCollector(w.entity.Name, w.obj.ID).WillPersist()
	setPeriodFromFields(mc, w.entity, w.obj.Fields)
	// Дата запрета проведения (свёртка базы, план 151).
	if !hasPrelude && mc.Period != nil {
		if lock, ok := w.s.store.GetPostingLockDate(ctx); ok && storage.PostingFrozen(lock, *mc.Period) {
			return storage.PostingFrozenError(lock)
		}
	}
	errMsg, hookMessages := w.s.runOnPostCtx(ctx, w.obj, mc, w.hookXDTOState())
	w.appendHookMessages(hookMessages)
	if errMsg != "" {
		return fmt.Errorf("%s", errMsg)
	}
	mc.Period = nil
	setPeriodFromFields(mc, w.entity, w.obj.Fields)
	if mc.Period != nil {
		if lock, ok := w.s.store.GetPostingLockDate(ctx); ok && storage.PostingFrozen(lock, *mc.Period) {
			return storage.PostingFrozenError(lock)
		}
	}
	// Хук мог присвоить реквизиту-перечислению недопустимое значение (#977):
	// входная проверка была до него. Транзакция ещё открыта — откат бесплатен.
	if msg := entityservice.ValidateEnumFields(w.s.reg, w.entity, w.obj.Fields, w.obj.TablePartRows); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	// OnPost may change both header fields and table-part rows. Revalidate the
	// full, loaded document before persisting hook effects and movements.
	if msg := storage.ValidateRequiredObjectValues(w.entity, w.obj.Fields, w.obj.TablePartRows, true); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	// Persist exactly the live map inspected by the post-hook enum/required
	// checks. Conduct() has explicit header/table-part preludes which must each
	// be consumed by a matching final writer; a standalone post uses ordinary
	// validated writers and creates its own logical version.
	if hasPrelude {
		if err := w.s.finalizeTablePartsPostingPrelude(ctx, w.entity, w.obj.ID, w.obj.TablePartRows); err != nil {
			return err
		}
		if provisionalCreate {
			if err := w.s.store.UpsertPreserveVersion(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity); err != nil {
				return err
			}
		} else {
			if err := w.s.store.UpsertAfterVersionBump(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity); err != nil {
				return err
			}
		}
	} else {
		if err := w.s.store.UpsertVersioned(ctx, w.entity.Name, w.obj.ID, w.obj.Fields, w.entity, w.expectedVersion); err != nil {
			return err
		}
		if err := w.s.saveTablePartsDirect(ctx, w.entity, w.obj.ID, w.obj.TablePartRows); err != nil {
			return err
		}
		version, err := w.s.store.EntityVersion(ctx, w.entity.Name, w.obj.ID)
		if err != nil {
			return err
		}
		wasSaved, previousVersion := w.saved, w.expectedVersion
		w.saved = true
		w.expectedVersion = &version
		storage.DeferUntilTxRollback(ctx, func() {
			w.saved = wasSaved
			w.expectedVersion = previousVersion
		})
	}
	if err := w.s.saveMovements(ctx, w.entity.Name, w.obj.ID, mc); err != nil {
		return err
	}
	if err := w.s.store.SetPosted(ctx, w.entity.Name, w.obj.ID, true); err != nil {
		return err
	}
	// Признак объекта следует за транзакцией, как saved и версия: откат
	// проведения возвращает прежнее значение.
	wasPosted, wasXDTOPosted := w.posted, w.obj.Posted
	w.posted = true
	w.obj.Posted = true
	storage.DeferUntilTxRollback(ctx, func() {
		w.posted = wasPosted
		w.obj.Posted = wasXDTOPosted
	})
	if err := exchange.RegisterOnSave(ctx, w.s.store, w.s.reg.ExchangePlans(), w.entity, w.obj.ID, false); err != nil {
		return err
	}
	version, err := w.s.store.EntityVersion(ctx, w.entity.Name, w.obj.ID)
	if err != nil {
		return err
	}
	entityservice.NotifySaveObserver(ctx, w.entity, entityservice.SaveResult{ID: w.obj.ID, Version: version})
	// Живой список (план 87): «проведён» после успешного проведения из DSL.
	w.s.publishDocChange(ctx, w.entity, w.obj.ID, "проведён", before)
	// Веб-хук document.post (план 29).
	w.s.dispatchDocWebhook(ctx, "document.post", w.entity, w.obj.ID, w.obj.Fields)
	return nil
}

func (w *docWriter) appendHookMessages(messages []string) {
	if w.messages != nil && len(messages) > 0 {
		*w.messages = append(*w.messages, messages...)
	}
}

// ensureSelfRef устанавливает псевдо-реквизит «Ссылка» самого документа, чтобы
// this.Ссылка в OnPost/OnWrite указывал на сам документ (нужно для записи
// DocumentRef на себя в регистр сведений: Дв.Спецификация = this.Ссылка).
func (w *docWriter) ensureSelfRef() {
	if w.obj.Fields == nil {
		w.obj.Fields = map[string]any{}
	}
	selfRef := &interpreter.Ref{UUID: w.obj.ID.String(), Name: w.displayName(), Type: w.entity.Name, Kind: w.entity.Kind}
	w.obj.Fields["ссылка"] = selfRef
	w.obj.Fields["reference"] = selfRef
}

// TypeName — «Документ.X» для ТипЗнч(Документы.X.Создать()). Без него из DSL
// утекало Go-имя обёртки (issue #1137).
func (w *docWriter) TypeName() string {
	if w == nil || w.entity == nil {
		return "Неопределено"
	}
	return metadata.ObjectTypeName(w.entity.Kind, w.entity.Name)
}

// ref строит ссылку на записанный документ с привязкой к менеджеру,
// чтобы Ссылка.Удалить() работала.
func (w *docWriter) ref() *interpreter.Ref {
	return &interpreter.Ref{
		UUID:    w.obj.ID.String(),
		Name:    w.displayName(),
		Type:    w.entity.Name,
		Kind:    w.entity.Kind,
		Manager: &docProxy{s: w.s, ctxSrc: w.ctxSrc, entity: w.entity, messages: w.messages},
	}
}

func (w *docWriter) displayName() string {
	if value, configured := explicitPresentationValue(w.entity, w.obj.Fields); configured {
		if value != "" {
			return value
		}
		id := w.obj.ID.String()
		if len(id) >= 8 {
			return w.entity.Name + ":" + id[:8]
		}
		return w.entity.Name
	}

	for _, k := range []string{"номер", "number"} {
		if v, ok := w.obj.Fields[k]; ok && v != nil {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				return s
			}
		}
	}
	id := w.obj.ID.String()
	if len(id) >= 8 {
		return w.entity.Name + ":" + id[:8]
	}
	return w.entity.Name
}

// tpProxy — табличная часть документа (Док.Товары).
// tpProxy — табличная часть записываемого объекта (документа или справочника).
type tpProxy struct {
	obj      *runtime.Object
	tpName   string
	tp       *metadata.TablePart
	resolver *dslRefAttrResolver
}

func (t *tpProxy) Get(_ string) any    { return nil }
func (t *tpProxy) Set(_ string, _ any) {}

// IterateRows реализует контракт цикла «Для Каждого Стр Из Док.ТЧ» — отдаёт
// загруженные строки ТЧ. Без этого ТЧ документа, полученного из БД
// (Ссылка.ПолучитьОбъект / НайтиПоНомеру), нельзя было прочитать в DSL.
func (t *tpProxy) IterateRows() []map[string]any {
	return t.obj.TablePartRows[t.tpName]
}

func (t *tpProxy) IterateThis() []interpreter.This {
	rows := t.IterateRows()
	out := make([]interpreter.This, 0, len(rows))
	for _, row := range rows {
		out = append(out, newRefAwareMapThis(row, t.tp, t.resolver))
	}
	return out
}

// KnownMethods реализует interpreter.MethodLister: опечатка в имени метода
// обязана быть слышной. Список общий с обработчиками и событиями формы — у
// одной табличной части не должно быть трёх разных наборов методов в
// зависимости от того, откуда до неё добрались (issue #842).
func (t *tpProxy) KnownMethods() (string, []string) {
	return "ТабличнаяЧасть", runtime.TablePartMethods()
}

func (t *tpProxy) CallMethod(method string, args []any) any {
	rows := t.obj.TablePartRows[t.tpName]
	switch strings.ToLower(method) {
	case "добавить", "add":
		row := map[string]any{}
		t.obj.TablePartRows[t.tpName] = append(rows, row)
		return newRefAwareMapThis(row, t.tp, t.resolver)
	case "очистить", "clear":
		t.obj.TablePartRows[t.tpName] = nil
	case "количество", "count":
		return float64(len(rows))
	case "получить", "get":
		if len(args) > 0 {
			if idx := runtime.RowIndexArg(args[0]); idx >= 0 && idx < len(rows) {
				return newRefAwareMapThis(rows[idx], t.tp, t.resolver)
			}
		}
	case "удалить", "delete":
		if len(args) > 0 {
			if idx := runtime.RowIndexArg(args[0]); idx >= 0 && idx < len(rows) {
				t.obj.TablePartRows[t.tpName] = append(rows[:idx], rows[idx+1:]...)
			}
		}
	case "итог", "total":
		if len(args) > 0 {
			return runtime.SumRowsColumn(rows, fmt.Sprintf("%v", args[0]))
		}
	}
	return nil
}

// dslFieldSearchChecker отдаёт полевую политику прокси справочников: поиск по
// защищённому реквизиту обязан отклоняться и там, а не только у документов,
// где гейт стоял с самого начала (план 88E).
type dslFieldSearch struct{ s *Server }

func (c dslFieldSearch) IsFieldSearchDenied(ctx context.Context, entity *metadata.Entity, field string) bool {
	return c.s.dslFieldSearchDenied(ctx, entity, field)
}

func (s *Server) dslFieldSearchChecker() interpreter.FieldSearchChecker { return dslFieldSearch{s: s} }

// XDTOObject отдаёт внутреннее представление документа сериализатору XDTO:
// шапку вместе с табличными частями. Без этого СериализаторXDTO.ЗаписатьXML
// видел бы только Get/Set обёртки и не смог бы прочитать строки ТЧ.
func (w *docWriter) XDTOObject() *runtime.Object { return w.obj }

func (w *docWriter) hookXDTOState() *entityHookXDTOState {
	if w.assigned == nil {
		w.assigned = map[string]bool{}
	}
	return &entityHookXDTOState{loaded: w.loaded, assigned: w.assigned}
}

// XDTOMaskField — полевая политика для СериализаторXDTO.ЗаписатьXML: XDTOObject()
// отдаёт сырой объект, минуя маскирование в Get().
func (w *docWriter) XDTOMaskField() func(string, any) any {
	return w.s.xdtoFieldMask(w.ctx(), w.entity, w.loaded, w.assigned)
}
