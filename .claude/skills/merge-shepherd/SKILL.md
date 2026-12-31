---
name: merge-shepherd
description: Безопасное слияние PR ivanarama/onebase через детерминированный pipelinectl с fallback для base-sync, конфликтов и recovery.
---

# MERGE

Применяй [правило самостоятельных технических решений](../technical-decisions.md) в пределах полномочий этого этапа.

<!-- pp:review-routing-v1-consumer stage=merge -->
<!-- pp:positive-review-v1-consumer stage=merge -->

До обычного пути прочитай
[контракт review-routing-v1](../review-queue/references/review-routing-v1.md).
Техническая передача, её attempt/phase/settlement и инженерная парковка не
являются положительным ревью. Положительный typed `reviewed` допускается только
штатным подписанным `positive-review-v1` путём, при совместимом выключенном по
умолчанию флаге и полном paired contract. Он сохраняет исходный typed proof:
не создавай legacy-пару и не используй ручной fallback или legacy base-sync
как обход. Неизвестная версия, edit/delete либо неполная история закрывают
gate соответствующей цели; остальные допустимые цели продолжаются.

Обрабатывай только PR с `ship` и без `hold`/`needs-decision`. Решение человека
старше сохранённого состояния.

Для разрешённого технического восстановления припаркованного PR применяй
[устойчивую передачу точного source](references/technical-recovery.md).
Она сохраняет причину и этап ожидания, но не расширяет allowlist MERGE и не
заменяет source/proof, actual-task delivery, REVIEW, CI8 или trusted ship.

## Обычный путь

Для trusted native fallback соблюдай
[порядок обновления runtime после долгой подготовки](references/runtime-publication-freshness.md).
Он сохраняет все source/CI/budget-гейты и единственный scheduling gate.

Если задача PromptPilot уже содержит команду `pipelinectl`, выполни её. При
ручном запуске используй Python окружения PromptPilot:

```powershell
python -m promptpilot.project_pipeline --config pipelinectl.json next merge
```

Команду `next <stage>` запускай ровно один раз за прогон. Если средство
исполнения вернуло идентификатор продолжающегося процесса (session/cell ID),
исходный процесс уже работает: опрашивай/возобновляй только этот идентификатор
до терминального результата. Пустой вывод или истечение локального окна ожидания
не разрешают запускать второй `next` параллельно.

Разбери поле `action`:

- `merge` — выполни показанную команду `complete merge` с неизменённым `lease`;
- `cleanup` — merge уже подтверждён GitHub; выполни показанную команду
  `complete merge-cleanup` с неизменённым `lease`, не вызывая merge повторно;
- `wait` или `empty` — ничего не меняй и закончи `ИТОГ: ПУСТО`;
- `fallback` — полностью прочитай
  [references/legacy-protocol.md](references/legacy-protocol.md) и продолжи по нему;
- `error` — закончи `ИТОГ: НЕ СМОГ`, не обходя отказ вручную.

`pipelinectl` начинает слияние по быстрому пути только для `CLEAN` PR с каноничным
обычным либо совместимым положительным typed review-proof, trusted `ship` и зелёными
обязательными проверками. Typed ticket имеет purpose, HMAC, конечный срок,
полную identity/source, config и SHA-256 четырёх reader trees. Его native путь
также проверяет, что HEAD содержит текущий main, а все обязательные проверки
точного HEAD завершены успешно приложением GitHub Actions. Перед
compare-and-merge он повторяет стабильный GraphQL snapshot, HEAD/label/proof и
CI-гейты. Для typed источника перед PUT расходуется постоянная one-send запись;
потерянный ответ не разрешает повтор. Если сервер подтвердит merge, следующий
`next merge` вернёт только cleanup. Open PR с неопределённым send требует
инженерного readback, а не второго PUT. Typed BEHIND ждёт нового независимого
content REVIEW свежего HEAD: legacy carry ему разрешений не добавляет.

До merge CLI публикует точный `pp:merge-cleanup-intent`. При восстановлении
открытого PR с обычным review-proof `pipelinectl` может продолжить этот intent
при `UNSTABLE`. Для этого PR должен быть `MERGEABLE`, HEAD должен совпадать с
intent и содержать текущий `main`. Все восемь обязательных проверок GitHub Actions
должны успешно завершиться на этом HEAD. Единственная причина `UNSTABLE` в
полном списке результатов — завершившийся с ошибкой необязательный `bench`.
Перед merge PUT CLI проверяет эти условия повторно вместе с proof и trusted `ship`.

Если процесс оборвался после успешного merge, следующий запуск находит intent
вне списка открытых PR и возвращает `action=cleanup`: проверяет серверный `MergedEvent`, снимает
`in-work` только с закрытых same-repository issues, идемпотентно завершает
PLAN-handoff, снимает `ship` и последним пишет `pp:merge-cleanup-done`.
Обычная очередь не продолжается, пока самый ранний intent не завершён или не
передан человеку как неоднозначный. Это recovery служебной транзакции, а не
повторное содержательное ревью и не второй merge.

После успешного merge `pipelinectl` также распознаёт plan-PR с соседними
строками `Plan-Issue: #N` и `Plan-Path: Plans/NNN-slug.md`. Он проверяет, что
issue открыта и сохраняет `approved` + `plan-in-review`, публикует
`pp:plan-ready`, добавляет `ready-fix`, затем снимает `plan-in-review` и
`needs-decision`. Это завершение уже одобренного PLAN-handoff, а не новое
решение за человека. Если post-merge handoff не завершился, сообщи настоящий
блокер: влитый план не даёт права молча оставить issue вне FIX.

Только `action=completed` означает полезную мутацию и допускает
`ИТОГ: ГОТОВО`. Наблюдение или ожидание без изменений — `ИТОГ: ПУСТО`.
Узкий `ИТОГ: УСТАРЕЛО (gate-fallback: <точный error/reason>)` допустим только
для trusted targeted-fallback envelope, где `next` уже выполнен, а единственный
структурированный `gate-fallback` доказал смену exact target, HEAD,
executable-позиции или истечение target lease **до первой внешней мутации**.
Ошибка команды,
авторизации, JSON, API/лимита, CI либо отказ после intent/другой начатой
транзакции — это не `УСТАРЕЛО`; используй настоящий `НЕ СМОГ` или
`НУЖЕН ЧЕЛОВЕК`.
