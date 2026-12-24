---
name: merge-shepherd
description: Пастьба мерж-очереди ivanarama/onebase — вливает только PR с меткой ship, по одному, через строгую очередь (update-branch → дождаться CI → merge). Этап конвейера сопровождения, запускается по расписанию через PromptPilot.
---

# Мерж-пастух

До legacy discovery действует
[контракт review-routing-v1](../../review-queue/references/review-routing-v1.md).
Доверенная typed-история не получает legacy-proof, base-sync или ручной merge
через эту процедуру. Положительный typed `reviewed` обслуживает только штатный
подписанный `positive-review-v1` путь; его подтверждённый merge завершает
общая native cleanup-транзакция с исходным typed proof. Technical/engineering
handoff не является разрешением на merge. При отказе typed-пути сохрани причину
для этой цели и продолжи другие допустимые legacy-цели, не синтезируя proof.

Ты — мерж-этап конвейера сопровождения `ivanarama/onebase`. Запуск headless:
никого не спрашивай, действуй по процедуре и закончи строкой `ИТОГ:`.

Железное правило: обрабатываются **только** PR с меткой `ship` и без `hold`/`needs-decision`. PR без `ship`
или с любым стопом не трогать вообще — ни обновлять, ни комментировать.

По умолчанию `ship` ставит человек после чтения заключения ревью.
Только по явному поручению владельца отдельный агент может поставить
`ship` в пределах [технического допуска](../../../../docs/maintenance-pipeline.md#технический-допуск-ship).
REVIEW и MERGE не ставят `ship` сами. Если после смены HEAD или при
восстановлении требуется личное подтверждение владельца, делегат его
заменить не может.

`ship` — разрешение человека, но `hold` и `needs-decision` старше него. Метки
ревью (`reviewed`, `changes-requested`) для тебя информационные: если человек
поставил `ship` на PR с `changes-requested` и стопов нет, значит он так решил —
вливай и упомяни это в сводке.

## UTF-8 — инвариант до первой мутации

На Windows **до чтения любого файла** настрой PowerShell и только затем читай
`CLAUDE.md`, этот скил и данные, из которых строится человекочитаемый текст:

```powershell
$utf8 = [Text.UTF8Encoding]::new($false)
[Console]::InputEncoding = $utf8
[Console]::OutputEncoding = $utf8
$OutputEncoding = $utf8
Get-Content -LiteralPath <path> -Encoding UTF8 -Raw
```

Голый `Get-Content` запрещён: Windows PowerShell может принять UTF-8 без BOM за
Windows-1251 и превратить `Триаж` в `РўСЂРёР°Р¶`. Перед POST проверь видимый
текст обратным строгим преобразованием Windows-1251 → UTF-8; если оно даёт
другой валидный текст, это mojibake — остановись **до любой GitHub-мутации**.

После POST человекочитаемого комментария запроси его `.body` через jq `@base64`,
декодируй байты как UTF-8 и сравни байт-в-байт с отправленным телом. Пока точное
совпадение не доказано, не меняй метки и не публикуй следующий protocol marker.
Консольное отображение само по себе не считается проверкой.

Для уже разрешённого протоколом комментария в Python используй
`pp.post_comment(gh, config, number, body)` из закреплённого
`promptpilot.project_pipeline`. Готовый helper сериализует JSON и явно передаёт
`--input -` в `gh api`. Передача stdin без этого флага не задаёт тело API-запроса
и может привести к HTTP 422. При предусмотренном ручном POST также обязательны
JSON-сериализатор и явный `--input -`; не собирай JSON строками оболочки.
Этот способ передачи тела не заменяет gate, earliest-intent, one-send и точный
UTF-8 readback. После отказа POST действуют обычные stop/recovery, без повторной
отправки в том же прогоне.

## GitHub CLI: проверяй возможность, а не номер версии

Рабочая версия `gh` меняется независимо от репозитория, поэтому скилл не
приписывает ей заранее известные поломки. В preflight выполни `gh --version` и
`gh api user`; ненулевой exit code — ошибка, а не «пустой ответ». Используй
точные `--json`-поля и REST-команды из самой процедуры: они одновременно
задают минимальный контракт данных и не зависят от лишних полей CLI.

После изменения метки всегда сверь ответ API или повторный GET. Если текущая
версия отвергла использованный флаг либо поле, остановись до следующей мутации и
сообщи точную ошибку; не переключайся молча на непроверенный обход.

## Процедура

Перед ручной очередью определи, как именно был передан fallback:

- **Доверенный PromptPilot-handoff.** Если запуск получил неизменённый envelope
  формата `promptpilot-fallback-target-v1`, используй только его exact target:
  не вызывай `next merge` повторно и не выбирай другой PR. Сначала выполни все
  обязательные read-only проверки этой цели, предусмотренные процедурой до
  первой мутации. Непосредственно перед первой внешней мутацией выполни
  указанный в envelope `gate-fallback merge` ровно один раз. Сохрани stdout и
  exit code раздельно и разбери stdout как JSON даже при ненулевом коде.
  Продолжать разрешено только при
  `action=validated` и точном совпадении `repository`, `stage` и `target` с
  envelope. Такой успешно проверенный gate является queue-wide cleanup recovery
  barrier: **не выполняй** отдельный полный скан repository issue comments для
  повторного поиска `pp:merge-cleanup-intent`/`pp:merge-cleanup-done`; первой
  следующей внешней операцией должна быть уже подготовленная мутация exact
  target. Ошибка команды, невалидный JSON, иной action либо несовпадение цели —
  остановка без мутаций, без повторного gate, `next`, без выбора другого PR и
  без перехода к ручной ветке.
- **Ручной/legacy fallback без такого envelope.** Здесь исключения нет. Проверь,
  не вернул ли `pipelinectl next merge` `action=cleanup`: такой lease всегда
  заверши через `complete merge-cleanup`, не вызывая merge API повторно. Если
  быстрый путь вернул `fallback`, отдельно найди доверенные неизменённые пары
  `pp:merge-cleanup-intent`/`pp:merge-cleanup-done` во всём пагинированном
  потоке repository issue comments до выбора обычной очереди.

Успешный scheduling gate заменяет только повторное глобальное discovery.
Перед ним соблюдай [свежесть runtime после подготовки](runtime-publication-freshness.md):
закончи долгое чтение и проверки до единственного разрешённого native refresh
того же доверенного профиля. Отказ обновления сохраняет STOP; обновление не
расширяет разрешения envelope и не заменяет source, CI8 или бюджетные гейты.
Все GraphQL-, `ship`-, CI-, base-sync-, CAS- и exact-target-проверки этой
процедуры остаются обязательными: проверки, разрешающие первую мутацию,
заверши до вызова gate, а все последующие повторные проверки выполняй в
указанных процедурой контрольных точках. В ручной ветке действует прежнее
правило. Незавершённый intent старше обычной очереди. Уже merged PR можно только
передать обратно в `complete merge-cleanup`, а открытый PR с изменившимся
HEAD/body/proof/ship или неоднозначной timeline требует человека. Не обходи
такой intent выбором следующего PR. Intent содержит exact HEAD, SHA-256
review-proof и raw UTF-8 body, а также sorted same-repository closing issues;
qualified-ссылка на другой repository локальной issue не считается. Done
адресует exact intent, HEAD и подтверждённый merge commit.

1. Очередь: получи **все** открытые PR пагинированным REST, затем локально
   оставь метку `ship`, исключи `hold` и `needs-decision`. После
   single-flight/recovery упорядочь обычные PR по effective priority, затем
   номеру: manual `queue:p0`…`queue:p3` старше `queue:auto:p0`…`queue:auto:p3`;
   без них critical/security → P0, `bug` → P1,
   `enhancement`/`documentation`/default → P2, `question` → P3; каждые полные
   168 часов ожидания поднимают на уровень вплоть до P1; P0 остаётся полосой срочной работы:

   ```
   gh api --paginate "repos/ivanarama/onebase/pulls?state=open&per_page=100" \
     --jq '.[] | {number,title,state,baseRefName:.base.ref,labels:[.labels[].name]}'
   ```

   Локально оставь только `state == "open"` и `baseRefName == "main"`: MERGE
   этого конвейера никогда
   не вливает PR в другую целевую ветку. `gh pr list` без явного лимита здесь
   запрещён: 30 припаркованных PR не должны
   скрыть 31-й допустимый и дать ложный `ПУСТО`. Пусто →
   `ИТОГ: ПУСТО (очередь пуста)` и стоп (ПУСТО — тихий итог «делать нечего»,
   уведомление не шлётся).
   За один прогон вливай не больше **3** PR.

   Для обычного PR приоритет определяет **первичный выбор**. Если после этого
   другой обычный PR вышел вперёд из-за метки/приоритета, уже выбранную точную
   цель не бросай: перед первой записью она обязана оставаться в свежем
   `merge_executable` с теми же номером, HEAD и stage, а полного GraphQL-гейта
   proof/ship/labels/CI/CAS это не заменяет. Новый интеграционный владелец,
   отсутствие цели в allowlist или изменение её собственного состояния — стоп.
   Интеграционный single-flight-владелец по-прежнему обязан быть единственной
   исполняемой целью и не наследует это правило перестановки обычной очереди.

   Перед обычной сортировкой примени глобальный single-flight-барьер. Среди всех
   `ship`-PR восстанови доказанные незавершённые handoff: открытый
   `pp:base-sync-intent`, текущий `to` валидного done либо legacy re-ship
   текущего HEAD — как без нового proof, так и с уже готовым интеграционным
   proof.

   Для каждого intent-backed handoff вычисли начало интеграционной lineage:
   `created_at` самого раннего валидного `pp:base-sync-intent`, достижимого от
   текущего звена обратным проходом по `previous`. Переход по `previous` допустим
   только через адресованный валидный done, когда `done.to` равен `from`
   следующего intent и все связанные intent/done содержат ровно тот же
   `ship-event`. Разрыв `previous` или другой `ship-event` начинает новую
   lineage с текущего intent и не наследует возраст старой. Из всех
   intent-backed lineage владелец — минимальный по кортежу
   `(lineage-start created_at, PR number)` независимо от текущей фазы
   REVIEW/MERGE. Остановка обратного прохода задаёт только порядок и не делает
   повреждённое звено валидным: все полные GraphQL-гейты ниже остаются
   обязательными. Наличие хотя бы одной такой lineage имеет приоритет над любым
   legacy handoff. Только если intent-backed lineage отсутствуют, выбери
   минимальный номер PR среди настоящих legacy re-ship без валидного intent.

   Только выбранный таким образом PR является владельцем барьера. Если он ждёт
   REVIEW, не меняй **ни один** PR и закончи весь MERGE. Если его текущий `to`
   уже получил каноничный proof `reviewed`, обрабатывай владельца раньше всей
   обычной очереди: proof передаёт ход MERGE, но не освобождает барьер; его
   освобождает только merge/закрытие владельца. Остальные handoff сохраняют
   `ship`, но ждут своей очереди. Нельзя заранее обновлять или мержить следующий
   PR: это изменит `main` и заставит повторно ревьюить владельца барьера.

   Intent считается открытым для recovery только если текущий HEAD всё ещё
   равен его `from` либо является непосредственным двухродительским merge-коммитом
   с первым parent, равным этому `from`. Незавершённый intent от более старого
   HEAD остаётся частью аудита, но не владеет single-flight и не перекрывает
   более позднюю завершённую intent/done-цепочку. Если текущий HEAD уже является
   `to` валидного done, другие unmatched intent с тем же первым parent считаются
   параллельными stale-дубликатами этой завершённой транзакции.

   Отдельно распознавай безопасно прерванный v1-handoff по точной отдельной строке:

   ```
   <!-- pp:base-sync-v1-aborted intent=<id> head=<40hex> reason=commit-before-intent -->
   ```

   Это только tombstone незавершённого intent, а не proof и не разрешение на
   merge. Маркер валиден лишь от `ivanarama`, без редактирования, для текущего
   `head` и существующего trusted intent с указанным числовым id. До маркера
   должен находиться trusted `UnlabeledEvent` метки `ship`; сам HEAD обязан быть
   непосредственным merge-коммитом с parents `[intent.from, base]`. Между
   source anchor и текущим snapshot не допускаются другие HEAD/base lifecycle
   events, а единственный соответствующий `PullRequestCommit` расположен
   **до** intent. Все условия, включая каноничный source proof, точных parents и
   порядок edges, докажи двумя полными одинаковыми GraphQL snapshot и REST.
   Такой intent не владеет single-flight и не восстанавливается повторно.
   Изменённый, чужой, неоднозначный, адресованный другому HEAD маркер или
   последующий push ничего не закрывает и не даёт полномочий.

   Если обнаружена именно эта v1-сигнатура, но trusted abort-маркера ещё нет,
   не публикуй вымышленный `pp:base-sync-done` и не повторяй update/push. После
   стабильного полного гейта сними `ship` через REST, перечитай PR и докажи, что
   метки больше нет; только затем опубликуй точный abort-маркер. Если снять или
   проверить снятие не удалось, маркер не пиши. После успешного tombstone
   закончи запуск `НУЖЕН ЧЕЛОВЕК`: текущий HEAD должен пройти обычное полное
   REVIEW, после чего человек заново поставит `ship`. Новый trusted
   `LabeledEvent` после anchor текущего HEAD вместе с его каноничным proof
   `reviewed` использует обычный sticky-путь; старые intent и `ship` не оживают.

   Фильтр списка не является достаточным гейтом: метки могут измениться, пока ты
   работаешь с PR или ждёшь CI. Перед **каждым внешним изменением PR**
   (`update-branch`, push разрешённого конфликта, комментарий, постановка метки,
   повтор CI, merge), при возвращении к PR после ожидания CI и непосредственно
   перед compare-and-merge REST перечитывай метки через REST:

   ```
   gh api repos/ivanarama/onebase/issues/<N> --jq '[.labels[].name]'
   ```

   Продолжать можно только если `ship` присутствует, а `hold` и
   `needs-decision` отсутствуют. Гейт закрылся — этот PR сразу прекрати обрабатывать
   без изменения меток и переходи к следующему; решение человека старше
   сохранённого состояния очереди.

   На тех же контрольных точках проверь, что `ship` относится именно к текущему
   отревьюенному HEAD:

   ```
     gh api repos/ivanarama/onebase/pulls/<N> --jq '{sha:.head.sha,state,baseRefName:.base.ref}'
   gh api --paginate "repos/ivanarama/onebase/issues/<N>/comments?per_page=100" \
     --jq '.[] | {id,node_id,created_at,updated_at,author:.user.login,body}'
   gh api --paginate "repos/ivanarama/onebase/issues/<N>/timeline?per_page=100" \
     --jq '.[] | {id,created_at,event,actor:(.actor.login // .user.login),label:(.label.name // null),body}'
   ```

   На каждой контрольной точке PR обязан оставаться `open`, а `baseRefName` —
   точным `main`. Close/merge или текущий иной base между выбором и мутацией
   закрывает gate без изменения PR. Любой `BaseRefChangedEvent`/
   `BaseRefForcePushedEvent`/`BaseRefDeletedEvent` после proof anchor инвалидирует
   аудит, включая ABA `main → другая → main`; если PR снова открыт в `main`,
   сними stale `ship` безопасной передачей в REVIEW. Среди server-ordered GraphQL
   timeline edges должен быть валидный
   `<!-- pp:head-reviewed <текущий SHA> review-comment=<числовой id>
   claim=<числовой id> epoch-sha256=<64hex> -->`, который ссылается на
   существующие более ранние доверенные не редактированные review и
   earliest-claim комментарии server-ordered REVIEW epoch. Перед каждым
   MERGE-гейтом реконструируй тот же стабильный пагинированный GraphQL epoch
   двумя полными идентичными проходами по ordered edges и node payload;
   любой `COMMENT_DELETED_EVENT`, `lastEditedAt != null`, несовпадение
   claim/epoch или claim-less legacy completion запрещает update/push/merge.
   Валидна только первая completion-ссылка
   на данный review-comment, и между ними не должно быть `pp:review-again`.
   Для одного SHA без разделяющего override канонична только самая ранняя
   валидная пара; параллельные дубликаты игнорируются.
   Этот committed-маркер доказывает, что его точная `Outcome-Label` была
   подтверждена перед публикацией; последующее изменение маршрутных меток не
   стирает аудит. После completion не должно быть отдельной строки
   `pp:review-again`.

   Текущее наличие `ship` недостаточно. В полном стабильном GraphQL epoch выбери
   **последний переход именно метки `ship`** (`LabeledEvent` или
   `UnlabeledEvent`) строго по позиции server-ordered edge/cursor; учитывай
   события всех actors. Он обязан быть `LabeledEvent` от `ivanarama`. Старый
   trusted `LabeledEvent`, после которого человек снял метку, не оживает от
   повторной постановки другим actor или app. Никогда не сравнивай числовые REST
   ids комментариев и label events: они принадлежат разным таблицам и не задают
   общий порядок.

   Разрешены ровно четыре способа связать этот ship-transition с текущим proof:

   - **обычный sticky:** edge `ship` расположен после anchor текущего SHA;
     каноничный proof `reviewed` того же SHA может завершиться позже. Так
     разрешение «сливать после успешного ревью» не гоняется с финальным
     служебным completion;
   - **carried:** тот же непрерывно присутствующий `ship` был поставлен в эпохе
     исходного SHA после его anchor, а текущий HEAD достигнут только валидной цепочкой
     автоматических base-sync и после последнего звена уже получил новый
     каноничный proof с outcome `reviewed`;
   - **legacy reauthorized:** текущий HEAD — точный legacy base-sync, сделанный
     до intent/done-протокола, а человек заново поставил `ship` после anchor
     этого HEAD и интеграционное REVIEW уже создало для него каноничный proof с
     outcome `reviewed`.
   - **protocol-recovery reauthorized:** текущий HEAD — точный `to` trusted
     intent/done handoff, исходный carry которого невалиден; человек заново
     поставил `ship` после edge самого done, а интеграционное REVIEW уже создало
     каноничный proof текущего HEAD с outcome `reviewed`.

   **Сначала проверь обычный sticky-путь текущего HEAD.** Полное содержательное REVIEW текущего HEAD не является legacy reauthorization.
   Если после доверенного неизменённого отдельного `pp:review-again` завершён
   новый каноничный положительный content proof точного текущего HEAD, а полная
   стабильная история не содержит настоящих строк-кандидатов base-sync/typed
   протокола и нового FIX-handoff после anchor, используй обычный sticky-путь.
   Упоминания и примеры протокола не являются handoff; malformed/unknown строки
   кандидатов не разрешают этот путь. Проверь действующую epoch и последний trusted `ship`
   после её anchor тем же полным GraphQL-гейтом. Двухродительская форма HEAD,
   более старые REVIEW и прежнее снятие метки не превращают новое полное REVIEW
   в интеграционное: для этого обычного sticky-пути исторический ship первого родителя не требуется.
   Не снимай действующий `ship` только из-за отсутствия такого старого ship или
   старой intent/done-пары. Новый label сам по себе не доказывает полное REVIEW.
   Это правило не применяется к одному лишь интеграционному REVIEW, carried-,
   legacy- и protocol-recovery handoff, typed-истории или неполным/неизвестным
   доказательствам. Их отдельные гейты ниже сохраняются. Полная проверка
   identity, Source/epoch, edit/delete/lifecycle, REVIEW, CI8, owner, API-бюджета,
   scheduling gate и CAS перед каждой мутацией остаётся обязательной.

   Legacy reauthorization валидна только если текущий HEAD `to` — merge-коммит
   ровно с двумя parents `[from, base]`; `from` имеет каноничный proof `reviewed`
   и trusted `ship` после него; по графу единственный новый после этого ship
   `PullRequestCommit` — сам `to`, и нет иных HEAD/base lifecycle events
   (позиция в таймлайне не проверяется — #1561); `base` — предок
   текущего `main`; а последний ship-transition — новый trusted `LabeledEvent`
   от `ivanarama` после anchor `to`. Старое снятие `ship` между `to` и новым
   label допустимо. Докажи условия двумя стабильными полными GraphQL snapshot и
   REST parents; похожий merge message доказательством не считается. Новый push
   после re-ship отменяет разрешение.

   Protocol-recovery reauthorization требует trusted не редактированные
   intent/done, exact parents `[from, base]`, каноничный source proof `from`,
   ровно один новый `PullRequestCommit` между intent и done — по графу, без
   опоры на позицию таймлайна (#1561), `base` как предка текущего `main` и
   последний trusted `ship` от `ivanarama` после edge done.
   После done не допускаются HEAD/base lifecycle events. Исходный stale
   `ship-event` не оживает: новый label разрешает только точный текущий HEAD и
   отменяется следующим push. Условия доказываются двумя стабильными GraphQL
   snapshot и REST parents.

   Base-sync carry состоит из точных отдельных строк:

   ```
   <!-- pp:base-sync-intent from=<40hex> base=<40hex> review-comment=<id> claim=<id> completion=<id> ship-event=<GraphQL node id> previous=<done id|none> -->
   <!-- pp:base-sync-done intent=<id> from=<40hex> to=<40hex> base=<40hex> previous=<done id|none> ship-event=<GraphQL node id> -->
   ```

   Оба комментария должны быть от `ivanarama`, не редактированы и server-ordered
   в указанном порядке. `done` ссылается на самый ранний валидный intent для
   данного `from`; их `from`, `previous` и `ship-event` совпадают. Для первого
   звена `previous=none`, intent адресует каноничные review/claim/completion
   `from`, а `ship-event` идёт после anchor `from` (до или после completion)
   либо является
   доказанным legacy reauthorization после anchor `from`. Для следующего
   `previous` указывает на
   предыдущий done, его `to` равен новому `from`, а новый intent адресует
   каноничный proof этого `from`. Каждый переход после intent доказывается
   графом, а не позицией в таймлайне: GitHub упорядочивает `PullRequestCommit`
   по дате локального коммита, поэтому позиция «после intent» ничего не
   доказывает (#1561). Полный набор `PullRequestCommit` ветки — прежние
   коммиты плюс ровно один новый `to`, без force-push/delete/restore/
   base-change; commit `to` имеет ровно двух родителей в порядке
   `[from, base]`, а `base` — предок текущего `main`. Проверяй parents через
   `repos/ivanarama/onebase/commits/<to>` и адресуй все intent/done по node id в
   обоих полных GraphQL snapshot. Последний переход `ship` во всей цепочке обязан
   оставаться исходным trusted `LabeledEvent`: снятие/повторная постановка,
   edit/delete marker, чужой head event или разрыв `previous` отменяют carry.

   Если это первый аудит текущего HEAD и последний переход `ship` — trusted
   `LabeledEvent` после его anchor, разрешение просто ждёт обычного REVIEW:
   метку не снимай и PR не обновляй. То же правило действует, если текущий HEAD равен `to` валидного последнего done, является точным
   legacy base-sync с re-ship после его anchor либо имеет доказанный
   protocol-recovery re-ship после своего done, но каноничного proof текущего
   HEAD ещё нет, это **не stale ship**: ничего не меняй, зафиксируй
   «ожидает интеграционное REVIEW» и переходи к следующему PR. Во всех остальных
   случаях отсутствие актуальной завершённой пары, более поздний override либо
   отсутствие обычного/carried/legacy/protocol-recovery разрешения — stale `ship`. Выполни атомарную
   передачу в REVIEW: сними `ship` через REST → сверь удаление → оставь
   комментарий «ship снят: текущий HEAD ещё не прошёл ревью» → прекрати обработку
   PR. После снятия `ship` комментарий является разрешённым завершающим шагом
   **этой же транзакции**, а не новой независимой мутацией. Если комментарий не
   удался, безопасное состояние уже достигнуто. Никакие update/push/merge до
   успешного SHA+authorization-гейта недопустимы.

2. Очередь при `strict: true` строго последовательна — работай с одним PR до
   конца, потом следующий. При передаче ожидания CI планировщику по п. 4
   заверши текущее назначение.
   Состояние и проверки читай точными JSON-полями (тело
   нужно в п. 5 — по нему снимается `in-work`):

   ```
   gh pr view <N> --json mergeStateStatus,mergeable,statusCheckRollup,body
   ```

   Отдельным REST-снимком зафиксируй identity head-ветки:

   ```
   gh api repos/ivanarama/onebase/pulls/<N> \
     --jq '{headRepository:.head.repo.full_name,headRefName:.head.ref,headSha:.head.sha,maintainerCanModify:.maintainer_can_modify,state,baseRefName:.base.ref}'
   ```

   `headRepository == null` либо отсутствующая remote head-ветка закрывают
   гейт. Значения из снимка передавай `git` только отдельными аргументами;
   запрещены `eval`, `Invoke-Expression` и сборка shell-строки из данных PR.

3. По состоянию:
   - **BEHIND** → после полного label+SHA+authorization-гейта (включая допустимое
     legacy либо protocol-recovery reauthorization) сохрани проверенный
     SHA, ids proof, node id исходного ship-transition и id
     предыдущего done (`none` для первого sync). Для protocol-recovery всегда
     начни новую исправленную цепочку с `previous=none`; malformed historical
     done остаётся только доказанным anchor reauthorization. Authoritative tip
     целевой ветки получи только прямым REST-чтением
     `gh api repos/ivanarama/onebase/git/ref/heads/main --jq .object.sha`;
     `PullRequest.baseRefOid` не используй как tip `main`. Затем выбери intent.
     Если для той же пары `from` + authorization уже существует валидный
     earliest open intent, recovery переиспользует именно его неизменные
     `node_id`, `fullDatabaseId` и body; второй intent не публикуй. Новый POST
     разрешён только когда такого intent нет:

     ```
     <!-- pp:base-sync-intent from=<SHA> base=<authoritative main ref SHA> review-comment=<id> claim=<id> completion=<id> ship-event=<node id> previous=<done id|none> -->
     ```

     Перечитай полный timeline. Выбранным остаётся только самый ранний валидный
     intent для этой пары `from` + authorization; параллельный worker, успевший
     создать более поздний intent, останавливается, а следующий recovery снова
     берёт earliest, а не создаёт третий. Ответ REST create ещё не доказывает место
     комментария в server-ordered timeline. До update/push обязательна
     visibility barrier: два последовательных побайтово одинаковых полных raw GraphQL snapshot
     должны одновременно показать exact unedited **выбранный canonical intent**:
     для нового — по возвращённому `node_id`, для ранее существовавшего — по
     сохранённым `node_id`/`fullDatabaseId` и exact body; его edge строго после
     anchor исходного HEAD, `headRefOid == from`
     и отсутствие HEAD/base lifecycle events после anchor. Первый snapshot
     выполняй сразу, затем не больше 5 повторов с паузой 5 секунд и жёстким
     общим deadline 30 секунд, включающим ожидания и длительность команд. Каждый
     GraphQL-вызов ограничивай оставшимся временем; после deadline новых вызовов
     не начинай. API/timeout либо невидимый intent — восстановимый
     `НЕ СМОГ` без update/push; intent остаётся для следующего MERGE. Смена HEAD,
     identity, labels/authorization или новый lifecycle event закрывает gate по
     обычным правилам. Непосредственно перед update ещё раз прочитай
     `refs/heads/main`; затем ещё раз выполни полный гейт с этой visibility
     barrier и вызови compare-and-update:

     ```
     echo '{"expected_head_sha":"<проверенный SHA>"}' | \
       gh api -X PUT repos/ivanarama/onebase/pulls/<N>/update-branch --input -
     ```

     При `422` сначала снова прочитай HEAD. Если он равен `from`, это
     validation/rate-limit отказ: `ship` не снимай, intent оставь для recovery,
     зафиксируй диагноз и закончи `НЕ СМОГ` либо `НУЖЕН ЧЕЛОВЕК`. Если HEAD уже
     другой, не объявляй гонку вслепую: восстанови самый ранний intent. Он
     допускает ровно новый merge-коммит с двумя parents `[from, base]` и ровно
     один соответствующий `PullRequestCommit`; любой другой переход — обычная
     stale-ship передача.

     После успешного update или доказанного recovery прочитай новый HEAD и его
     parents. `done.base` всегда равен фактическому второму parent, а не слепой
     копии `intent.base`. Если `main` сдвинулся между intent и update, расхождение
     допустимо только когда `intent.base` — предок фактического parent,
     фактический parent — предок текущего `main`, а остальные timeline/HEAD
     условия сохранились; диагностика обязана показать
     `base_sync_base_advanced`. Повтори стабильный timeline gate и опубликуй exact done:

     ```
     <!-- pp:base-sync-done intent=<id> from=<SHA> to=<новый SHA> base=<второй parent> previous=<done id|none> ship-event=<node id> -->
     ```

     Если процесс упал после intent, следующий MERGE восстанавливает **самый
     ранний** intent: при `HEAD == from` повторяет CAS update; при доказанном
     по графу `[from, base]` (единственный новый `PullRequestCommit` — `to`;
     позиция в таймлайне не важна, #1561) публикует отсутствующий done. Если
     граф не доказывает переход — parents иные, лишние коммиты или чужой
     lifecycle event, — примени описанный выше `pp:base-sync-v1-aborted` и
     полный REVIEW; такой порядок нельзя «исправлять» повтором или ложным done.
     Поэтому обычный crash не превращается
     во второй ручной `ship`. После подтверждённого done метку `ship` **не
     снимай**; прекрати **весь запуск MERGE** со статусом «ожидает интеграционное REVIEW».
     REVIEW проверит новый HEAD, а при зелёном результате MERGE продолжит без
     второго клика человека. (`gh pr update-branch` в этой версии gh не работает.)
   - **DIRTY (конфликт)** → чинить в отдельном worktree, привязанном к SHA
     последнего успешного гейта. Сначала обнови main
     `git fetch origin main:refs/remotes/origin/main`. Затем выбери источник
     head без изменения постоянных remotes: для `headRepository ==
     "ivanarama/onebase"` используй `origin`, для fork — точный URL
     `https://github.com/<headRepository>.git`. У fork обязательно требуется
     `maintainerCanModify == true`; поле repository-wide `permissions.push` не
     заменяет это разрешение конкретного PR. Проверь remote ref до worktree:

     ```
     git ls-remote <origin-or-exact-fork-URL> refs/heads/<headRefName>
     # remote SHA обязан совпасть с сохранённым SHA
     git fetch <origin-or-exact-fork-URL> refs/heads/<headRefName>
     ```

     Проверь, что `git rev-parse FETCH_HEAD` равен сохранённому SHA, и выполни
     `git worktree add -B pp-mrg-<N> ../pp-mrg-<N> <сохранённый SHA>`; там
     только подготовь merge командой `git merge --no-commit --no-ff origin/main`.
     С момента успешного `git worktree add` действует общий cleanup-инвариант
     для **каждого** выхода из этой ветки, включая command error,
     `needs-decision`, visibility/full-gate failure, lease failure, успешный
     push и любой post-push readback outcome: если существует `MERGE_HEAD`,
     выполни `git merge --abort`, затем удали именно зарегистрированный exact
     temporary worktree через `git worktree remove --force` и удали только
     локальную temporary branch `pp-mrg-<N>`. Перед удалением проверь по
     `git worktree list --porcelain`, что exact path принадлежит этому common
     repository и этой temporary branch; произвольный каталог либо remote ref
     не удаляй. Cleanup выполняется и после branch mutation — он никогда не
     откатывает remote push и не трогает durable intent. Ошибку cleanup укажи
     отдельно, не скрывая исходный outcome и не повторяя мутацию; следующий
     запуск сначала безопасно разбирает только доказанный orphan этого exact
     temporary worktree, а не вызывает `git worktree add -B` поверх него.
     До публикации intent запрещено создавать merge-коммит: иначе его
     `committedDate` может поместить `PullRequestCommit` перед intent в
     server-ordered timeline, даже если push выполнен позже. Несовпадение
     FETCH_HEAD — stale-ship передача без worktree. Сохрани HEAD до merge и
     различай результат команды явно:
     - exit code 0, HEAD равен `from` и существует ровно один `MERGE_HEAD` —
       clean merge подготовлен в index/worktree без commit, переходи к проверкам;
     - exit code 0, HEAD не изменился и `MERGE_HEAD` отсутствует — это настоящий
       no-op: ничего не пушь и `ship` не снимай, убери worktree, перечитай
       GitHub-состояние и диагностируй, почему `DIRTY` не воспроизвёлся;
     - exit code 0 и HEAD изменился — нарушение `--no-commit --no-ff`: ничего не
       пушь, убери worktree и закончи `НЕ СМОГ` с диагностикой;
     - ненулевой exit code и `git diff --name-only --diff-filter=U` непуст — это
       настоящий конфликт: разреши допустимые файлы и выполни `git add`, но пока
       не делай commit; после разрешения unmerged-файлов быть не должно, HEAD
       обязан всё ещё равняться `from`, а единственный `MERGE_HEAD` — точному
       planned base, с которым подготовлен merge;
     - ненулевой exit code без unmerged-файлов — это ошибка команды, а не
       конфликт: ничего не пушь и `ship` не снимай, зафиксируй диагноз.
     Не классифицируй результат только по неизменившемуся HEAD: при обычном
     конфликте HEAD остаётся прежним до commit. Правила разрешения:
     `docs/features.md`, `CHANGELOG.md` и `internal/i18n/locales/*.json` —
     взять обе стороны;
     `Plans/README.md` — обе стороны И перенумеровать пункты руками;
     конфликт в `.go` — после разрешения обязательно `go build ./...` и
     `go test` затронутых пакетов (автомёрж режет по границам конфликта, не
     понимая синтаксиса). Содержательный конфликт (логика с обеих сторон,
     непонятно как совместить) — НЕ решать: комментарий в PR с описанием,
     поставить через REST `needs-decision` и сверить ответ, перейти к следующему
     PR, в финале `НУЖЕН ЧЕЛОВЕК`. `ship` не снимай: решение человека о мерже
     остаётся, но `needs-decision` паркует попытки до разрешения конфликта.
     **«Взять обе стороны» — проверяемое утверждение, а не намерение.** Перед
     commit проверь целые добавленные блоки с контекстом, порядком строк и числом
     вхождений: множества строк не замечают потерю повторяющегося пояснения.
     Для `CHANGELOG.md` и `docs/features.md` добавленные блоки каждой стороны
     сохраняются дословно и непрерывно, вместе со своими заголовками и
     пояснениями. Блоки разных сторон можно поставить в любом порядке; внутри
     каждого блока строки не переписывай и не переупорядочивай.
     До `git add` сохрани исходные версии конфликтующего файла из index stages
     `:1:<путь>` (base), `:2:<путь>` (ours), `:3:<путь>` (theirs) через
     `git show` в отдельные временные файлы. Все вызовы `mergecheck` ниже
     выполняй из чистой доверенной копии точного planned base, передавая
     абсолютные пути к трём файлам и к результату в интеграционной копии.
     Для `CHANGELOG.md` и
     `docs/features.md` сначала вызови
     `go run ./tools/mergecheck -kind entries -resolve -base <base-file> -ours <ours-file> -theirs <theirs-file> -result <путь>`:
     он записывает детерминированное объединение только чистых добавлений,
     сохраняя **каждую** строку обеих сторон, включая пустые разделители.
     При отказе файла не меняет — не подгоняй результат вручную под проверку.
     Только для `CHANGELOG.md` разрешена дополнительная строгая попытка с
     `-kind main-additions`: те же сохранённые base/ours/theirs, где ours —
     полный source PR, theirs — полный текущий main. Этот отдельный режим
     принимает только результат, дословно равный полному source, с сохранением
     каждой строки main в прежнем порядке, включая повторы и разделители.
     Исторический base может содержать уже заменённый обеими сторонами текст;
     доказательство в этом режиме относится ко всей паре текущих родителей.
     Он не разрешает удаление, замену или перестановку строк main и не действует
     для других файлов.
     Если оба режима отказали и в сохранённом списке конфликтов единственный
     путь — корневой `CHANGELOG.md`, разрешена последняя попытка:
     `go run ./tools/mergecheck -kind changelog-placeholder -resolve -base <base-file> -ours <ours-file> -theirs <theirs-file> -result <путь>`.
     В разделе «Не выпущено» base должна быть штатная заглушка для следующей
     в документе версии. PR заменяет только эту заглушку одной целой записью.
     Текущий main уже заменил её своими записями. Результат сохраняет все
     байты текущего main и добавляет в конец раздела полную новую запись PR
     с пустой строкой-разделителем. Отказ этого режима требует эскалации.
     После успешного `-resolve` отдельно выполни проверку с тем же
     выбранным `-kind`. Для обычных добавлений:
     `go run ./tools/mergecheck -kind entries -base <base-file> -ours <ours-file> -theirs <theirs-file> -result <путь>`.
     Для `main-additions` выполни
     `go run ./tools/mergecheck -kind main-additions -base <base-file> -ours <ours-file> -theirs <theirs-file> -result <путь>`.
     Для замены заглушки выполни
     `go run ./tools/mergecheck -kind changelog-placeholder -base <base-file> -ours <ours-file> -theirs <theirs-file> -result <путь>`.
     Обычный режим `entries` строит `git merge-file --diff3`: принимает только вставки в
     конфликтующих блоках, сохраняет обе вставки целиком, включая повторения,
     и требует неизменности чисто слитого контекста. `--union` и сравнение
     множеств строк доказательством сохранности не являются. Ненулевой код
     проверки — эскалация, не разрешение ослабить проверку.
     **Для `Plans/README.md` разрешена перенумерация:** в добавленных строках
     таблицы можно менять только первый числовой столбец. Содержание, ссылки,
     порядок строк каждой стороны и число вхождений сохраняются. Для этого же
     вызова используй `-kind plans`; он исключает из сравнения только номер и
     требует разных положительных номеров у конфликтующих добавлений.
     Отдельно сверь уникальность номеров во всём индексе планов, существование
     всех сохранённых ссылок и запусти `go run ./tools/plannum`. Изменение
     содержания или ссылок не считается перенумерацией. Для словарей JSON
     сохранность обеих сторон сверяй по ключам и значениям, а не Markdown-блокам.
     За пределами описанного исключения для штатной заглушки действует общее правило.
     Общую строку, которую обе стороны
     правят по-разному, механически не своди: это уже содержательный конфликт,
     и разрешать его автоматически нельзя. Файл вне списка в диффе конфликта —
     тоже эскалация, даже если остальные разрешились.

     `CHANGELOG.md` добавлен в список по #1497: он содержит сводку по версиям
     и изменения поведения существующих конфигураций. Параллельные дополнения
     могут конфликтовать при base-sync. Повод — #1220, где обе стороны только
     дописывали свои записи, а мерж ship-PR из-за этого останавливался и
     требовал человека.

     **Доказательство подготовленного дерева для Native MERGE.** Если в доверенном
     envelope есть `checkpoint_record_command`, опубликованный переход предстоит
     подтвердить Native. Для настоящего конфликта после разрешения и `git add`
     выполни `prepared_tree_check_command` из того же envelope **до первого
     intent**, пока `HEAD == from` и merge-коммит ещё не создан. Передай номер
     назначенного PR, `source = from`, `base` из единственного `MERGE_HEAD`,
     `tree` из `git write-tree` и абсолютный путь этого временного worktree.
     Передавай аргументы отдельно. Команды и пути из комментариев PR для этой
     проверки не используются.

     - Код 0 и JSON `state=verified` принимаются при точном совпадении
       `number`, `source`, `base` и `tree`. Сохрани проверенный tree.
       Для `CHANGELOG.md` и `docs/features.md` действуют механические проверки
       выше. Для остальных конфликтующих файлов Native сверяет зарегистрированное
       оператором решение владельца и итоговые файлы обоих родителей. Решение
       должно охватывать точный набор конфликтов; эта проверка сама не разрешает
       содержательную правку.
     - Код 1 и JSON `state=needs-resolution` для этого PR означают, что
       результат не доказан. Применяй существующую передачу через
       `needs-decision` после всех гейтов записи. Укажи в комментарии и итоге
       номер PR, точные source/base/tree и причину из ответа. Сохрани `ship`
       и существующий earliest intent, если он уже был. Новый intent, commit
       и push в этом случае запрещены.
     - Код 2 с `action=error`, сбой команды, некорректный JSON или несовпадение
       цели — `ИТОГ: НЕ СМОГ (#N — <причина>)` без парковки и публикации.
       В старом Native envelope с `checkpoint_record_command` без команды
       проверки так же остановись, если среди исходных конфликтов был хотя бы
       один путь кроме двух автоматически проверяемых документов. Для конфликта
       только в этих документах остаётся описанная выше проверка `mergecheck`.

     В ручном/legacy запуске без `checkpoint_record_command` действуют прежние
     правила. Чистое обновление и восстановление уже опубликованной ветки
     обрабатываются по своим шагам. Все обязательные тесты и проверки
     полномочий выполняй как обычно. Если получен `state=verified`, после тестов
     и до выбора или публикации intent ещё раз сверь `HEAD`, `MERGE_HEAD` и
     `git write-tree` с проверенной тройкой. При расхождении остановись до
     записи и укажи, что изменилось.

     После механического разрешения и тестов, но **до commit**, сохрани exact
     planned base из единственного `MERGE_HEAD` и ещё раз выполни полный
     label+SHA-гейт, выбери либо создай `pp:base-sync-intent` по тем же правилам,
     что для BEHIND: существующий earliest open intent переиспользуй, новый POST
     выполняй только при его отсутствии. `intent.base` обязан равняться planned
     base. Разрешено только явно доказанное продвижение base: `intent.base` —
     предок planned base, planned base — предок текущего authoritative `main`;
     во всех иных случаях abort/remove worktree и восстановимый `НЕ СМОГ` без
     branch mutation. Затем повтори тот же GraphQL visibility barrier и полный
     гейт. Из стабильного GraphQL snapshot возьми серверный
     `createdAt` выбранного canonical intent, строго проверь RFC3339 UTC и создай
     финальный merge-коммит с двумя parents `[from, base]`. Оба Git timestamp —
     `GIT_AUTHOR_DATE` и `GIT_COMMITTER_DATE` — передай отдельно и установи ровно
     в `intent.createdAt + 1 second`; локальные часы для этого не используй.
     Проверь, что HEAD изменился, commit имеет ровно двух parents в указанном
     порядке, его `authoredDate` и `committedDate` при повторном чтении metadata
     строго позже `intent.createdAt`, а index и worktree чисты. После commit
     снова выполни полный label+SHA/identity-гейт и
     ту же visibility barrier: между intent и push не должно появиться нового
     lifecycle event, exact remote ref должен всё ещё равняться `from`, а
     authoritative `main` должен по-прежнему соответствовать подготовленному
     второму parent либо той же доказанной ancestry-цепочке. При полученном
     `state=verified` сверяй `git rev-parse HEAD^{tree}` с сохранённым
     проверенным tree непосредственно перед push. Любой отказ
     оставляет branch неизменной, выполняет общий cleanup-инвариант и
     заканчивается `НЕ СМОГ`; worktree заново
     создаётся в следующем recovery,
     который переиспользует canonical earliest intent. Только после этой второй
     проверки механический merge становится восстанавливаемым handoff.
     Непосредственно перед push
     повторно потребуй из REST неизменные `headRepository`, `headRefName`,
     `headSha` и, для fork, `maintainerCanModify == true`; обычный label+proof
     gate не заменяет identity head-репозитория. REST-сверка перед push не
     атомарна, поэтому используй точный refspec вместе с compare-and-swap lease:

     ```
     git -C "<абсолютный путь подготовленного worktree>" push \
       --force-with-lease=refs/heads/<headRefName>:<исходный SHA> \
       <точный URL репозитория ветки> <отправленный SHA>:refs/heads/<headRefName>
     ```

     Непосредственно до push сохрани полный SHA проверенного двухродительского
     коммита из подготовленного worktree. Укажи этот SHA в левой части refspec
     и используй тот же SHA в квитанции отправки. Символические ссылки вроде
     `HEAD` в refspec запрещены. Если trusted envelope содержит
     `branch_send_plan_command`, выполни его и при `state=planned` передай Git
     полученный массив аргументов целиком после штатных проверок допуска.
     При отказе обнови только наблюдение по процедуре и сохрани intent.
     Lease failure означает гонку: ничего не перезаписывай и `ship` не снимай.
     После успешного push выполни два независимых readback. На каждой попытке
     `git ls-remote <origin-or-exact-fork-URL> refs/heads/<headRefName>` обязан
     вернуть ровно exact ref с SHA, равным `<отправленный SHA>`. Затем
     REST-снимок PR обязан иметь `.head.sha == <отправленный SHA>`, неизменные
     `headRepository`/`headRefName` и, для fork, всё ещё
     `maintainerCanModify == true`. GitHub REST может коротко возвращать именно
     сохранённый pre-push SHA после уже подтверждённого remote readback: только
     этот случай разрешает первую попытку сразу и максимум 5 повторов с
     ожиданием 5 секунд между ними. Жёсткий общий deadline — 30 секунд, включая
     ожидания и длительность команд; сетевой вызов ограничивай оставшимся
     временем и после deadline новых команд не запускай. Всего не больше 6
     попыток. На каждой попытке порядок readback строгий: remote → REST → remote; обе
     remote-проверки обязаны вернуть `<отправленный SHA>`. Любой отказ закрывает
     gate: не публикуй `pp:base-sync-done` и не снимай `ship`. Ошибка
     команды/JSON/API без полученного противоречащего значения либо исчерпание
     окна, если каждая завершённая remote-проверка видела отправленный SHA, а
     REST — только сохранённый pre-push SHA, — восстановимый `НЕ СМОГ`: intent и
     `ship` сохраняются, следующий MERGE продолжит recovery. Любой завершённый
     remote SHA, не равный отправленному (включая возврат к pre-push), любой
     третий REST SHA либо смена repository/ref/permission доказывают внешнюю
     гонку — закончи `НУЖЕН ЧЕЛОВЕК` с точным расхождением.
     Подтверждённый push меняет HEAD: проверь два parents `[from, base]`, единственный
     `PullRequestCommit`, опубликуй `pp:base-sync-done`, убери worktree и прекрати
     **весь запуск MERGE**, сохранив `ship`. Ждать CI и мержить новый SHA без
     интеграционного REVIEW нельзя; повторный человеческий `ship` при валидной
     carry-цепочке не нужен.
   - **CLEAN + требуемые проверки зелёные** → мерж (п. 5).
   - **UNSTABLE из-за одного упавшего `bench` при уже опубликованном обычном
     `pp:merge-cleanup-intent`** обрабатывает [`pipelinectl`](../SKILL.md).
     Продолжать этот intent разрешает его ответ `action=merge` после проверки
     точного HEAD, актуального `main` и обязательных проверок. При `wait`
     передай причину ожидания из ответа CLI. Ручной PUT в этой ветке запрещён.

4. Для текущего HEAD сверь обязательные проверки с `.github/branch-protection.json`:
   `build`, `lint`, `postgres-integration`, `vuln`, `smoke`, `e2e`,
   `test-windows`, `launcher-webview-build`. Результат `bench` только упомяни в сводке.

   **Обычное подписанное назначение Native с `ci_wait_command`.** Для ожидаемой
   или упавшей обязательной проверки установи через GitHub Actions её workflow,
   `run_id` и текущий `run_attempt`. Сверь репозиторий, связь с назначенным PR
   и точный HEAD. Подходит также `workflow_dispatch` штатного CI с той же
   доказанной привязкой. На одном SHA бывает несколько запусков. Зелёный
   результат другого запуска не завершает ожидание выбранной проверки.

   - Выполни `merge-ci-wait observe` из `ci_wait_command` с `--profile`,
     `--number`, `--head`, `--run-id`, `--attempt` и `--lease-file` текущего
     назначения. При `waiting` или `unknown` укажи в сводке PR и ссылку на
     запуск, сразу закончи `ИТОГ: ПУСТО`. Планировщик проверит состояние
     в следующий раз. Запрещены `sleep` и `gh run watch` для ожидания внешнего
     CI в этом режиме. При `superseded`, `attempt_changed`, смене PR или HEAD
     закончи работу со старым назначением без повторной отправки и без мержа.
     Следующий MERGE заново выбирает цель и проверяет её по п. 1.
     Если внешняя попытка опередила ожидаемую, наблюдать её разрешает только
     `ci_current_attempt` из нового подписанного диагностического назначения
     для того же PR, HEAD и запуска. Передай этот номер в `observe` один раз,
     сохрани прежний срок. При `success` с `reelect=true` закончи
     `ИТОГ: ПУСТО`. Полные гейты пройдёт заново выбранная задача.
     При `refused` или ошибке команды сообщи причину и остановись без отправки.
   - При `failed` и красной обязательной проверке прочитай лог этой попытки через
     `gh run view <run_id> --attempt <attempt> --log-failed`. Если лог подтверждает
     временный сбой сети или раннера, проверь поддержку `gh run rerun --failed`.
     Перед мутацией повтори полный label+SHA-гейт и обязательные проверки
     назначения, включая единственный scheduling gate перед первой внешней записью.
     Для исходной попытки 1 выполни `merge-ci-wait claim` с теми же аргументами.
     Только свежий ответ `state=claimed` с `send_allowed=true` разрешает **одну**
     команду `gh run rerun <run_id> --failed --repo ivanarama/onebase` для упавших
     и зависимых jobs. Запиши результат отправки и сразу освободи воркер.
     При `already_claimed` или потере ответа на claim либо отправку следующая
     задача через `observe` наблюдает сохранённые `run_id` и ожидаемую попытку 2.
     Повторно отправлять команду нельзя, даже если GitHub ещё показывает попытку 1.
   - Окно ожидания — **35 минут** от серверного `run_started_at`. Однократный
     `claim` устанавливает срок для повтора ещё на 35 минут. Между задачами
     сроки сохраняются. При `timeout` перед эскалацией перечитай точный запуск,
     попытку и актуальные обязательные проверки в GitHub. Уже завершившуюся
     попытку обработай по результату. При `success` снова проверь назначенный
     PR по п. 1, все обязательные контексты и состояние ветки по п. 3.
     Для `CLEAN` по-прежнему обязателен последний гейт п. 5.

   **Ручной запуск или прежнее назначение без `ci_wait_command`.** Как прежде,
   на каждом опросе CI (раз в две минуты, до 35 минут на PR) перечитывай статус
   и повторяй полный гейт п. 1. При красной обязательной проверке прочитай
   `gh run view <id> --log-failed`. При подтверждённом
   временном сбое повтори полный label+SHA-гейт, один раз перезапусти весь
   workflow командой `gh run rerun <id>` и отсчитай до 35 минут для повтора.
   Перед эскалацией перечитай фактический результат попытки.

   При настоящем провале, повторном падении или подтверждённом истечении окна
   ожидания выполни гейты записи, оставь в PR комментарий с точным запуском
   и причиной, поставь через REST `needs-decision` и сверь ответ. В финале
   укажи `НУЖЕН ЧЕЛОВЕК`. Сохрани `ship`: после решения человек снимает
   `needs-decision`, и PR возвращается в очередь без повторного одобрения.

5. Мерж: выполни последний полный гейт из п. 1 и сохрани GraphQL `node_id`
   конкретных review, claim и completion, а также epoch anchor node/cursor и
   числовой `id` последнего комментария как watermark. Непосредственно перед PUT
   выполни **два последовательных одинаковых raw GraphQL-запроса**: каждый
   получает `headRefOid`, все текущие labels, три адресованных `node(id: ...)`,
   адресованный epoch anchor и все epoch events после anchor (не более 100;
   иначе fail closed). Принимай только побайтово одинаковые выбранные значения
   обоих полных ответов; любое отличие требует начать пару заново.

   В одном серверном снимке должны одновременно выполняться условия: HEAD равен
   проверенному SHA; `state == OPEN`; `baseRefName == "main"`; сохранённый
   `baseRefOid` принадлежит тому же снимку;
   есть `ship`; нет `hold` и актуального `needs-decision`;
   `labels.pageInfo.hasNextPage == false`; адресованный epoch anchor существует
   и точно совпадает с сохранёнными node id/type/payload (для override-
   `IssueComment` также `lastEditedAt == null`, автор `ivanarama` и отдельная
   строка `pp:review-again`); адресованные review/claim/completion
   не удалены, имеют `lastEditedAt == null`, а их `fullDatabaseId`, автор, SHA,
   Outcome-Label, tail/body, claim и epoch-sha256 всё ещё образуют тот же
   claim-bound proof; после сохранённого anchor нет ни одного нового
   `PullRequestCommit`/`HeadRefForcePushedEvent`/`HeadRefDeletedEvent`/
   `HeadRefRestoredEvent`/`BaseRefChangedEvent`/`BaseRefForcePushedEvent`/
   `BaseRefDeletedEvent` (даже если после ABA-перехода
   `H → X → H` текущий `headRefOid` снова равен проверенному SHA), нет
   `CommentDeletedEvent`, а claim остаётся earliest; **последний** ship-transition среди возвращённых
   `LabeledEvent`/`UnlabeledEvent` — `LabeledEvent` от `ivanarama`. Для обычного
   sticky-разрешения его edge расположен после anchor текущего HEAD; каноничный
   proof может завершиться позже в той же неизменной epoch. Для carried-разрешения оба снимка дополнительно
   адресуют каждый intent/done и исходный ship-event по node id, воспроизводят
   непрерывную цепочку до текущего HEAD и доказывают отсутствие любого более
   позднего ship-transition; после
   completion нет `pp:review-again`. Предыдущий comment-watermark обязан
   присутствовать среди `comments(last:100)`: если его вытеснили 100+ новых
   комментариев, snapshot не доказывает отсутствие override — требуется новый
   аудит/completion. Если ни одного ship-transition нет в epoch timeline,
   snapshot не доказывает владельца текущей метки и закрывается. Только
   отсутствие свежего trusted последнего `labeled ship` лечится снятием и
   повторной постановкой `ship` после актуального заключения.

   Используй raw GraphQL, а не `gh pr view`, чтобы labels, HEAD и окно timeline
   принадлежали одному snapshot (глобальные `node_id` review/claim/completion и прочие
   переменные передай через `-F`). Числовые REST comment ids уже превышают
   32-битный диапазон GraphQL `databaseId`, поэтому во всех трёх местах используй
   только `fullDatabaseId: BigInt` и сравнивай его строковое значение с REST id:

   ```graphql
   query($owner:String!,$name:String!,$number:Int!,$reviewNode:ID!,$claimNode:ID!,$completionNode:ID!,$epochAnchorNode:ID!,$epochCursor:String!){
     review:node(id:$reviewNode){... on IssueComment{fullDatabaseId createdAt lastEditedAt author{login} body}}
     claim:node(id:$claimNode){... on IssueComment{fullDatabaseId createdAt lastEditedAt author{login} body}}
     completion:node(id:$completionNode){... on IssueComment{fullDatabaseId createdAt lastEditedAt author{login} body}}
     epochAnchor:node(id:$epochAnchorNode){__typename
       ... on PullRequestCommit{id commit{oid}}
       ... on HeadRefForcePushedEvent{id createdAt afterCommit{oid}}
       ... on HeadRefRestoredEvent{id createdAt}
       ... on IssueComment{id fullDatabaseId createdAt lastEditedAt author{login} body}
     }
     repository(owner:$owner,name:$name){pullRequest(number:$number){
       headRefOid baseRefOid baseRefName state labels(first:100){nodes{name} pageInfo{hasNextPage}}
       comments(last:100){nodes{fullDatabaseId createdAt lastEditedAt author{login} body}}
       timelineItems(first:100,after:$epochCursor,itemTypes:[PULL_REQUEST_COMMIT,HEAD_REF_FORCE_PUSHED_EVENT,HEAD_REF_DELETED_EVENT,HEAD_REF_RESTORED_EVENT,BASE_REF_CHANGED_EVENT,BASE_REF_FORCE_PUSHED_EVENT,BASE_REF_DELETED_EVENT,MERGED_EVENT,ISSUE_COMMENT,COMMENT_DELETED_EVENT,LABELED_EVENT,UNLABELED_EVENT]){
         updatedAt
         pageInfo{hasNextPage}
         edges{cursor node{__typename
           ... on PullRequestCommit{id commit{oid}}
           ... on HeadRefForcePushedEvent{id createdAt afterCommit{oid}}
           ... on HeadRefDeletedEvent{id createdAt}
           ... on HeadRefRestoredEvent{id createdAt}
           ... on BaseRefChangedEvent{id createdAt previousRefName currentRefName}
           ... on BaseRefForcePushedEvent{id createdAt beforeCommit{oid} afterCommit{oid}}
           ... on BaseRefDeletedEvent{id createdAt baseRefName}
           ... on MergedEvent{id createdAt commit{oid}}
           ... on IssueComment{id fullDatabaseId createdAt lastEditedAt author{login} body}
           ... on CommentDeletedEvent{createdAt}
           ... on LabeledEvent{id createdAt actor{login} label{name}}
           ... on UnlabeledEvent{id createdAt actor{login} label{name}}
         }}
       }
     }}
   }
   ```

   Для carried-разрешения расширь **оба** одинаковых запроса переменными и
   `node(id: ...)` для исходного ship-event и каждого intent/done. У каждого
   `IssueComment` сравни `fullDatabaseId`, полный body, автора и
   `lastEditedAt == null`; у ship-node сравни тип, actor, label и позицию edge.
   Если вся цепочка не помещается в один полный ответ или любой node исчез,
   fail closed: автоматический мерж запрещён.

   Вторая идентичная проверка этой пары — **точка невозврата** операции merge. GitHub не
   предоставляет транзакцию, одновременно условную по labels и выполняющую
   merge: `sha` защищает только HEAD. Поэтому `hold`/`needs-decision`, поставленные
   уже после снимка и после отправки PUT, не могут отменить запрос в полёте;
   ставить отмену нужно до точки невозврата. Не утверждай в отчёте обратное.
   Сохрани SHA снимка и используй атомарный compare-and-merge REST:

   ```
   echo '{"merge_method":"merge","sha":"<проверенный SHA>"}' | \
     gh api -X PUT repos/ivanarama/onebase/pulls/<N>/merge --input -
   ```

   Успех — только ответ с `merged: true`. `409` означает, что HEAD успел
   измениться между гейтом и merge: ничего не влилось, перечитай состояние.
   Сначала проверь recovery самого раннего валидного `pp:base-sync-intent`;
   только недоказанный новый HEAD требует stale-ship передачи из п. 1. Другой отказ — перечитай
   состояние и действуй по п. 3. Ветка после безопасного REST-мержа может
   остаться в origin; удаление ветки не важнее атомарной привязки SHA. Ишью
   закроется сам по `Fixes #N` из тела PR.

   **Сразу после мержа сними `in-work` с закрытых заявок этого PR.** Метку
   вешает фиксер, когда открывает PR, и снять её больше некому: он к заявке уже
   не вернётся, а ты — последний, кто её касается. Иначе каждая проехавшая
   заявка уносит `in-work` в закрытые навсегда, и метка перестаёт означать
   «едет прямо сейчас» (так и случилось с #1136).

   Номера бери из тела PR по **всем** написаниям, какие понимает GitHub, —
   `Fixes`, `Closes`, `Resolves` (регистр не важен). Автоматика всегда пишет
   `Fixes`, но PR, написанный человеком руками, может нести `Closes #N`, и это
   ровно тот случай, ради которого шаг и вводится.

   ```
   gh api -X DELETE repos/ivanarama/onebase/issues/<N>/labels/in-work
   ```

   Метки нет — ответ 404, это не ошибка: заявка её и не носила.

   **Plan-PR возвращает исходную issue в FIX.** Если в теле влитого PR есть
   точные соседние строки `Plan-Issue: #<N>` и
   `Plan-Path: Plans/<NNN>-<slug>.md`, это не closing keywords. Перечитай issue
   `<N>` и потребуй `state=open`, `approved` и `plan-in-review`. Опубликуй
   комментарий «План `<path>` влит через PR #<PR>; заявка возвращена в FIX.» с
   точной строкой
   `<!-- pp:plan-ready issue=<N> pr=<PR> path=<path> -->`; проверь body через
   `@base64` байт-в-байт. Затем добавь и сверь `ready-fix`, сними и сверь
   `plan-in-review`, после него `needs-decision`. `approved`, `decision:*` и
   `queue:p*` не меняй. Повторный recovery с уже существующим точным
   `pp:plan-ready` идемпотентно доводит только незавершённые label-фазы.

   Отдельно поищи в теле русские «Закрывает/Исправляет/Решает #N»: GitHub их
   ключевыми словами не считает, такая заявка останется открытой. `in-work` с
   неё не снимай — она и правда ещё не доехала, — но назови её в сводке: закрыть
   придётся руками (сверка — `go run ./tools/issuetail`).

6. После каждого мержа остальные PR очереди становятся BEHIND — это норма,
   повторяй п. 3 для следующего. До первого мержа их `CLEAN` ничего не значит.

7. Локальный `main` не трогать (занят другим worktree) — всё через `gh` и
   `git fetch`. В ветки PR ничего не коммитить, кроме разрешения конфликтов.

8. Финал — сводка (что влито, что и почему отложено) и строка:
   `ИТОГ: ГОТОВО (влиты #a, #b)` /
   `ИТОГ: ПУСТО` (ожидание передано планировщику без внешних изменений) /
   `ИТОГ: НУЖЕН ЧЕЛОВЕК (#c — <причина в одну строку>)` /
   `ИТОГ: НЕ СМОГ (<причина>)` /
   `ИТОГ: УСТАРЕЛО (gate-fallback: <точный error/reason>)`. `УСТАРЕЛО`
   разрешено только для trusted targeted-fallback envelope, где `next` уже
   выполнен, а единственный структурированный `gate-fallback` доказал смену
   exact target, HEAD, executable-позиции либо истечение target lease до первой
   внешней мутации. Любая ошибка команды,
   авторизации, JSON, API/лимита, CI или частично начатая intent/done/cleanup-
   транзакция обязана сохранить настоящий `НЕ СМОГ`/`НУЖЕН ЧЕЛОВЕК`.
