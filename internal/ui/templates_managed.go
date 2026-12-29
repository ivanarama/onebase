package ui

import "github.com/ivantit66/onebase/internal/metadata"

// tplManagedForm — шаблон рендеринга «управляемой формы» из FormModule
// (план 37, этап 3). В отличие от tplForm, который автоматически выводит
// все поля Entity подряд, этот шаблон обходит дерево FormModule.Elements
// и отрисовывает каждый элемент по его Kind: ГруппаФормы → fieldset,
// СтраницыФормы → tabs, ПолеВвода → input/select (зависит от типа поля),
// и т.д.
//
// data_path вида "Объект.Контрагент" мапится на поле объекта по имени
// "Контрагент" (отбрасываем префикс "Объект."). Префикс "Список." и другие
// реквизиты формы — пока игнорируются (заглушка), будут добавлены позже.
//
// Опциональность: managed-форма выбирается в handlers.go только если в
// Entity.Forms есть FormModule с IsManaged()==true и подходящим Kind.
// Иначе работает старая авто-форма (tplForm) — backward-compat.
const tplManagedForm = `
{{define "managed-element"}}
{{$el := .El}}{{$ctx := .Ctx}}
{{/* $ro — нередактируемость элемента: собственный readonly (и item_form) ИЛИ
     истинное условие readonly_when по полям записи. И то и другое приходит
     унаследованным от контейнеров-предков: наследование статического считает
     effectiveFormElementReadOnly, условного — карта ElReadOnly, которую строит
     managedFormElementStates. Скрытые контейнеры не отрисовываются; простые
     поля остаются в DOM с disabled fieldset для безопасной отправки. */}}
{{$ro := or (effectiveFormElementReadOnly $ctx.Form $el) (elReadOnly $ctx $el) (adminOnlyLocked $ctx $el)}}
		{{/* $roUnlockable — запрет, который клиент может снять без перезагрузки (readonly_when): такой элемент несёт кнопку подбора и data-ob-fire-change даже в запертом состоянии, иначе после разблокировки работать нечем (#1612). */}}
		{{$roUnlockable := and (not (adminOnlyLocked $ctx $el)) (or (not $ro) (ne $el.ReadOnlyWhen ""))}}
{{$effectiveReq := effectiveFormElementRequired $ctx.Entity $el}}{{$req := nativeFormElementRequired $ctx.Entity $el}}
{{/* Кнопка, скрытая hidden_when при отрисовке, рисуется с display:none, а не пропускается: иначе после события формы, снявшего условие, показать её нечем — «Утвердить» после «ОК» появлялась только при повторном открытии. Остальные виды пока пропускаются (поля — #1914). Защитой hidden_when не служит: событие кнопки сервер принимает и без неё в разметке. */}}
{{if and (elHidden $ctx $el) (ne (str $el.Kind) "Кнопка")}}
{{else if eq (str $el.Kind) "ГруппаФормы"}}
  <fieldset class="form-group-box{{if eq $el.Orientation "horizontal"}} managed-group-horizontal{{end}}{{if $el.ScrollX}} managed-group-scrollx{{end}}{{if $el.UsesEqualColumns}} ob-equal-columns{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="border:1px solid #e2e8f0;border-radius:8px;padding:12px 14px;margin-bottom:14px;{{elBackground $el}}{{elLayout $el}}">
    {{if $el.TitleMap}}<legend style="font-weight:600;color:#475569;padding:0 6px;font-size:13px">{{fieldTitleRU $el.TitleMap $el.Name}}</legend>{{end}}
    <div class="managed-group-body">
      {{range $el.Children}}{{template "managed-element" (dict "El" . "Ctx" $ctx)}}{{end}}
    </div>
  </fieldset>
{{else if eq (str $el.Kind) "СтраницыФормы"}}
  {{/* CSS активной вкладки вынесен в стиль managed-форм (см. в конце шаблона)
       чтобы inline-style не побеждал .active по приоритету. */}}
  {{/* Страницы отбираются заранее: скрытая hidden_when вкладка не даёт ни
       кнопки, ни содержимого, а нумерация оставшихся обязана быть сплошной —
       кнопка и содержимое связаны индексом, и активна всегда нулевая. */}}
  {{$pages := visibleFormPages $ctx $el}}
  {{/* data-ob-tab-path — якорь страницы для пересчёта hidden_when после
       события формы: своего data-ob-el-path у страницы набора нет, её
       представляют кнопка закладки и содержимое (managed.js,
       obManagedSetPageHidden). */}}
  {{/* ПриСменеСтраницы: клиент шлёт событие набору со щелчком по закладке
       и именем открытой страницы (data-tab-page) — только если обработчик
       объявлен, иначе переключение остаётся чисто клиентским. */}}
  <div class="managed-tabs" data-tabs="{{$el.Name}}"{{if hasHandler $el "ПриСменеСтраницы"}} data-ob-fire-pagechange="{{$el.Name}}"{{end}} style="border:1px solid #e2e8f0;border-radius:8px;padding:12px 14px;margin-bottom:14px;{{elBackground $el}}{{elLayout $el}}">
    <div class="managed-tab-headers" style="display:flex;gap:2px;border-bottom:2px solid #e2e8f0;margin-bottom:12px">
      {{range $i, $page := $pages}}
        <button type="button" class="managed-tab-btn{{if eq $i 0}} active{{end}}" data-tab-idx="{{$i}}" data-tab-page="{{$page.Name}}"{{with elPath $ctx $page}} data-ob-tab-path="{{.}}"{{end}}{{with tabTitleStyle $el $page}} style="{{.}}"{{end}} data-ob-readonly-navigation="1">
          {{fieldTitleRU $page.TitleMap $page.Name}}
        </button>
      {{end}}
    </div>
    {{range $i, $page := $pages}}
      <div class="managed-tab-content" data-tab-content="{{$i}}" style="display:{{if eq $i 0}}block{{else}}none{{end}}{{with elLayout $page}};{{.}}{{end}}">
        {{range $page.Children}}{{template "managed-element" (dict "El" . "Ctx" $ctx)}}{{end}}
      </div>
    {{end}}
  </div>
{{else if eq (str $el.Kind) "Страница"}}
  {{/* Отдельная страница вне набора СтраницыФормы (её можно добавить на холсте) —
       рендерим как именованный блок с детьми, а не «рендеринг не реализован». */}}
  <fieldset class="form-group-box" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="border:1px solid #e2e8f0;border-radius:8px;padding:12px 14px;margin-bottom:14px;{{elLayout $el}}">
    {{if $el.TitleMap}}<legend style="font-weight:600;color:#475569;padding:0 6px;font-size:13px">{{fieldTitleRU $el.TitleMap $el.Name}}</legend>{{end}}
    {{range $el.Children}}{{template "managed-element" (dict "El" . "Ctx" $ctx)}}{{end}}
  </fieldset>
{{else if eq (str $el.Kind) "ПолеКода"}}
  {{$fn := dpField $el.DataPath}}
  {{$hChg := hasHandler $el "ПриИзменении"}}
  {{/* textarea — рабочее поле формы: без JS редактирование остаётся возможным
       (прогрессивное улучшение, как у richtext/Quill). Редактор монтируется на
       соседний .code-editor и синхронизирует текст обратно в textarea. После
       монтирования textarea скрыта, поэтому native required здесь не ставим:
       браузер не умеет сфокусировать скрытый invalid-контрол; соответствующая
       серверная проверка обязательности всё равно действует. */}}
  <div class="form-group{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{with elLayout $el}} style="{{.}}"{{end}}>
    <label>{{fieldTitleRU $el.TitleMap $fn}}{{if $effectiveReq}} <span style="color:#dc2626">*</span>{{end}}{{if and $el.Hint (not $el.HintInline)}} <span class="ob-hint" title="{{$el.Hint}}" aria-label="{{$el.Hint}}">ⓘ</span>{{end}}</label>
    <textarea name="{{$fn}}" autocomplete="off" class="code-field" rows="12" spellcheck="false"
      style="width:100%;font-family:ui-monospace,SFMono-Regular,Consolas,monospace;font-size:13px"
      {{if $el.AccessKey}}accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>{{index $ctx.Values $fn}}</textarea>
    {{if not $ro}}<div class="code-editor" data-code-language="{{if $el.Language}}{{$el.Language}}{{else}}plaintext{{end}}" style="height:320px;border:1px solid #e2e8f0;border-radius:8px"></div>{{end}}
    {{if and $el.Hint $el.HintInline}}<small style="color:#94a3b8;font-size:11px">{{$el.Hint}}</small>{{end}}
  </div>
{{else if eq (str $el.Kind) "ПолеВвода"}}
  {{$fn := dpField $el.DataPath}}
  {{$f := fieldByName $ctx.Entity $fn}}
  {{$hChg := hasHandler $el "ПриИзменении"}}
  {{$choiceCtx := managedChoiceContext $ctx $el}}
  {{if $el.HiddenWhen}}<fieldset class="form-group ob-managed-control{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}" data-ob-control-fieldset="1"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{if elHiddenStyle $ctx $el}} disabled{{end}}{{with elLayoutEx $ctx $el}} style="{{.}}"{{end}}>{{else}}<div class="form-group{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{with elLayout $el}} style="{{.}}"{{end}}>{{end}}
    <label{{with fieldLabelStyle $el}} style="{{.}}"{{end}}>{{fieldTitleRU $el.TitleMap $fn}}{{if $effectiveReq}} <span style="color:#dc2626">*</span>{{end}}{{if and $el.Hint (not $el.HintInline)}} <span class="ob-hint" title="{{$el.Hint}}" aria-label="{{$el.Hint}}">ⓘ</span>{{end}}</label>
    {{if $f}}
      {{if isRef (str $f.Type)}}
        <div class="managed-control-row" style="display:flex;gap:6px;align-items:center">
          <select class="managed-fill-control" id="ref-{{$fn}}" name="{{$fn}}" style="flex:1" data-ref-entity="{{$f.RefEntity}}"{{with $el.ReferencePage}} data-ref-page="{{.}}"{{end}}{{if $ctx.RefFilter}}{{with index $ctx.RefFilter $fn}} data-ref-filter="{{.}}"{{end}}{{end}}{{if $choiceCtx}} data-ref-choice-context="{{$choiceCtx}}"{{end}}{{if choiceDropdownCollapsed $el}} data-ref-choice-dropdown="false"{{end}}{{if $el.ChoiceContext}} data-ref-context="{{choiceContextJSON $el}}" data-ref-element="{{$el.Name}}" data-ref-source-entity="{{$ctx.Entity.Name}}"{{end}}{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if and ($f.InlineCreateEnabled false) (refWriteAllowed $ctx.RefWriteAccess $f.RefEntity)}} data-ref-allow-create="1"{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
            <option value="">{{if $ro}}—{{else}}— выбрать —{{end}}</option>
            {{range managedRefOptions $ctx $el $fn}}
            <option value="{{index . "id"}}"{{refOptionStyle .}}{{if index . "_choice_outside_filter"}} data-ob-choice-outside-filter="1"{{end}} {{if eq (index . "id") (index $ctx.Values $fn)}}selected{{end}}>{{index . "_label"}}</option>
            {{end}}
          </select>
          {{/* Нередактируемому полю кнопка подбора не нужна — выбирать нечего, а
               серая «…» рядом заставляет читать значение как незаполненный ввод.
               «Открыть карточку» остаётся и остаётся РАБОЧЕЙ: посмотреть связанный
               объект — не редактирование, и на readonly-поле это как раз то, что
               нужно (открыть звонок, клиента, документ-основание). */}}
          {{/* Кнопки привязаны к select этой копии элемента: общий ref-{{$fn}}
               может сначала встретиться у скрытой по hidden_when копии. */}}
          {{if $roUnlockable}}
          <button type="button" data-ob-ref-picker="closest" style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px">…</button>
          {{end}}
          {{if and (or (not $ro) (index $ctx.Values $fn)) (not (hideRefCard $ctx $el)) (refHasCard $f.RefEntity)}}
          <button type="button" data-ob-ref-current="closest" data-ob-readonly-navigation="1" style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px" title="Открыть карточку">🔍</button>
          {{end}}
          {{if or $ro $el.ReadOnlyWhen}}{{/* план 181C/#1672: disabled select браузер не отправляет — зеркало возит значение записи (см. managed.js) */}}<input type="hidden" name="{{$fn}}" value="{{index $ctx.Values $fn}}" id="ro-mirror-{{$fn}}" data-ob-ro-mirror="1"{{if not $ro}} disabled{{end}}>{{end}}
        </div>
      {{else if isEnum (str $f.Type)}}
        <select name="{{$fn}}"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
          <option value="">{{if $ro}}—{{else}}— выбрать —{{end}}</option>
          {{range index $ctx.EnumOptions $fn}}
          <option value="{{.Value}}" {{if eq .Value (index $ctx.Values $fn)}}selected{{end}}>{{.Label}}</option>
          {{end}}
        </select>
        {{if or $ro $el.ReadOnlyWhen}}<input type="hidden" name="{{$fn}}" value="{{index $ctx.Values $fn}}" id="ro-mirror-{{$fn}}" data-ob-ro-mirror="1"{{if not $ro}} disabled{{end}}>{{end}}
      {{else if eq (str $f.Type) "date"}}
        <input type="datetime-local" step="1" name="{{$fn}}" value="{{index $ctx.Values $fn}}"{{if gt $el.DeadlineWarn 0}} data-ob-deadline="{{$el.DeadlineWarn}}"{{end}}{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
      {{else if eq (str $f.Type) "bool"}}
        <select name="{{$fn}}"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
          <option value="false" {{if eq (index $ctx.Values $fn) "false"}}selected{{end}}>Нет</option>
          <option value="true" {{if eq (index $ctx.Values $fn) "true"}}selected{{end}}>Да</option>
        </select>
        {{if or $ro $el.ReadOnlyWhen}}<input type="hidden" name="{{$fn}}" value="{{index $ctx.Values $fn}}" id="ro-mirror-{{$fn}}" data-ob-ro-mirror="1"{{if not $ro}} disabled{{end}}>{{end}}
      {{else if eq (str $f.Type) "number"}}
        <input type="text" autocomplete="off" inputmode="decimal" pattern="[+-]?([0-9]+([.,][0-9]+)?|[.,][0-9]+)" name="{{$fn}}" value="{{index $ctx.Values $fn}}" title="Введите число; десятичный разделитель — запятая или точка"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
      {{else if isRichText (str $f.Type)}}
        {{/* textarea — скрытое form-backing поле; Quill (этап 2) монтируется на
             .richtext-editor и синхронизирует HTML обратно перед submit. Без JS
             textarea остаётся рабочим (прогрессивное улучшение). Native required
             не ставим: после запуска Quill backing textarea скрыта; соответствующая
             проверка обязательности остаётся на серверной границе записи. */}}
        <textarea name="{{$fn}}" autocomplete="off" class="richtext-field" rows="8" style="width:100%"{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}>{{index $ctx.Values $fn}}</textarea>
        {{if not $ro}}<div class="richtext-editor"></div>{{end}}
      {{else if isImage (str $f.Type)}}
        {{/* Поле-картинка (image): скрытый input хранит ссылку (UUID), превью +
             загрузка/очистка — зеркало автоген-формы (templates.go, ветка isImage).
             Эндпоинт общий: POST /ui/<kind>/<name>/_image, показ — /ui/_image/<uuid>.
             JS (data-ob-image-upload / data-ob-image-clear) уже поддерживает эту
             разметку. Без JS остаётся скрытый input — значение не теряется. */}}
        {{$iv := index $ctx.Values $fn}}
        {{$imageLabel := $f.DisplayName $ctx.Lang}}{{if $el.TitleMap}}{{$imageLabel = fieldTitleRU $el.TitleMap $imageLabel}}{{end}}
        <div class="img-field" data-ob-image-field="{{$fn}}" data-ob-image-label="{{$imageLabel}}">
          <input type="hidden" name="{{$fn}}" value="{{$iv}}">
          <div class="img-preview"{{if not $iv}} style="display:none"{{end}}><button type="button"{{if not (isImageRef $iv)}} disabled{{end}} data-ob-image-view data-ob-readonly-navigation="1" data-ob-image-ref="{{$iv}}" aria-label="{{$imageLabel}}"><img src="{{if $iv}}/ui/_image/{{$iv}}{{end}}" alt="{{$imageLabel}}"></button></div>
          {{if and (not $ro) $ctx.CanWrite}}
          <div class="img-actions">
            <label class="btn btn-sm btn-secondary">{{t $ctx.Lang "Загрузить…"}}<input type="file" accept="image/*" style="display:none" data-ob-image-upload="/ui/{{lower (str $ctx.Entity.Kind)}}/{{lower $ctx.Entity.Name}}/_image"></label>
            <button type="button" class="btn btn-sm img-clear-btn" data-ob-image-clear{{if not $iv}} style="display:none"{{end}}>{{t $ctx.Lang "Очистить"}}</button>
          </div>
          {{end}}
        </div>
      {{else if eq (str $el.Type) "file"}}
        <div class="managed-control-row" style="display:flex;gap:6px;align-items:center">
          <input class="managed-fill-control" type="text" name="{{$fn}}" id="file-path-{{$el.Name}}" placeholder="Путь к файлу или выберите …" style="flex:1"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}>
          {{if not $ro}}
          <textarea name="{{if $ctx.IsProcessor}}{{processorFileContentName $ctx.Processor $fn}}{{else}}_fc_{{$fn}}{{end}}" id="file-content-{{$el.Name}}" data-ob-file-content-for="{{$fn}}" data-ob-file-path="file-path-{{$el.Name}}" style="display:none"></textarea>
          <input type="file" id="file-pick-{{$el.Name}}" style="display:none" data-ob-file-pick-path="file-path-{{$el.Name}}" data-ob-file-pick-content="file-content-{{$el.Name}}">
          <button type="button" data-ob-file-trigger="file-pick-{{$el.Name}}" style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px;white-space:nowrap" title="Выбрать файл">…</button>
          {{end}}
        </div>
      {{else if $el.Multiline}}
        <textarea name="{{$fn}}" autocomplete="off" rows="5" style="width:100%"{{if $el.Conceal}} disabled data-ob-concealed{{end}}{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>{{index $ctx.Values $fn}}</textarea>
      {{else}}
        <input type="text" autocomplete="{{inputAutocomplete $el}}" name="{{$fn}}" value="{{index $ctx.Values $fn}}"{{if and $ctx.ProtectedFields (index $ctx.ProtectedFields $fn)}} data-ob-protected{{end}}{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if $el.Mask}} pattern="{{$el.Mask}}" data-ob-form-mask{{end}}{{if gt $el.DeadlineWarn 0}} data-ob-deadline="{{$el.DeadlineWarn}}"{{end}}{{if $el.Conceal}} disabled data-ob-concealed{{end}}{{if $el.InputMask}} data-ob-input-mask="{{$el.InputMask}}" placeholder="{{inputMaskHint $el.InputMask}}"{{if inputMaskDigitsOnly $el.InputMask}} inputmode="numeric"{{end}}{{end}}{{if $el.Hint}} title="{{$el.Hint}}"{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
      {{end}}
    {{else if eq (str $el.Type) "file"}}
      {{/* Поле не найдено в Entity, но элемент объявлен как file */}}
      <div class="managed-control-row" style="display:flex;gap:6px;align-items:center">
        <input class="managed-fill-control" type="text" name="{{$fn}}" id="file-path-{{$el.Name}}" placeholder="Путь к файлу или выберите …" style="flex:1"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}>
        {{if not $ro}}
        <textarea name="{{if $ctx.IsProcessor}}{{processorFileContentName $ctx.Processor $fn}}{{else}}_fc_{{$fn}}{{end}}" id="file-content-{{$el.Name}}" data-ob-file-content-for="{{$fn}}" data-ob-file-path="file-path-{{$el.Name}}" style="display:none"></textarea>
        <input type="file" id="file-pick-{{$el.Name}}" style="display:none" data-ob-file-pick-path="file-path-{{$el.Name}}" data-ob-file-pick-content="file-content-{{$el.Name}}">
        <button type="button" data-ob-file-trigger="file-pick-{{$el.Name}}" style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px;white-space:nowrap" title="Выбрать файл">…</button>
        {{end}}
      </div>
    {{else}}
      {{$attr := attrByName $ctx.Form $fn}}
      {{if and $attr (attrRefEntity $attr.TypeRef) (or (index $ctx.RefOptions $fn) $choiceCtx)}}
        {{/* Реквизит формы ссылочного типа — рабочий пикер выбора (фикс B): select
             из вариантов справочника (mergeFormLocalRefOptions) + кнопка подбора.
             Условие требует ещё и загруженных опций: mergeFormLocalRefOptions
             загружает save:false с сущностью в реестре. Для обработок опции
             реквизита загружаются только при явном reference_page. Без этой
             проверки поле с незагруженными опциями превращалось в
             пустой select, теряющий текущее значение при записи. Нет опций —
             остаётся прежний текстовый ввод со значением. */}}
        <div class="managed-control-row" style="display:flex;gap:6px;align-items:center">
          <select class="managed-fill-control" id="ref-{{$fn}}" name="{{$fn}}" style="flex:1" data-ref-entity="{{attrRefEntity $attr.TypeRef}}"{{with $el.ReferencePage}} data-ref-page="{{.}}"{{end}}{{if $ctx.RefFilter}}{{with index $ctx.RefFilter $fn}} data-ref-filter="{{.}}"{{end}}{{end}}{{if $choiceCtx}} data-ref-choice-context="{{$choiceCtx}}"{{end}}{{if choiceDropdownCollapsed $el}} data-ref-choice-dropdown="false"{{end}}{{if $el.ChoiceContext}} data-ref-context="{{choiceContextJSON $el}}" data-ref-element="{{$el.Name}}" data-ref-source-entity="{{$ctx.Entity.Name}}"{{end}}{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
            <option value="">{{if $ro}}—{{else}}— выбрать —{{end}}</option>
            {{range managedRefOptions $ctx $el $fn}}
            <option value="{{index . "id"}}"{{refOptionStyle .}}{{if index . "_choice_outside_filter"}} data-ob-choice-outside-filter="1"{{end}} {{if eq (index . "id") (index $ctx.Values $fn)}}selected{{end}}>{{index . "_label"}}</option>
            {{end}}
          </select>
          <button type="button" data-ob-ref-picker="closest"{{if $ro}} disabled{{end}} style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px">…</button>
          {{if and (or (not $ro) (index $ctx.Values $fn)) (not (hideRefCard $ctx $el)) (refHasCard (attrRefEntity $attr.TypeRef))}}
          <button type="button" data-ob-ref-current="closest" data-ob-readonly-navigation="1" style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px" title="Открыть карточку">🔍</button>
          {{end}}
        </div>
      {{else if $attr}}
        {{/* Объявленный скалярный реквизит формы — обычное поле ввода. Жёлтая
             подсветка ниже адресована ОПЕЧАТКЕ в data_path; штатный реквизит
             формы работает полноценно (обработчик читает его голым именем и как
             Объект.<Реквизит>), и предупреждать о нём не о чем. */}}
        <input type="text" autocomplete="{{inputAutocomplete $el}}" name="{{$fn}}" value="{{index $ctx.Values $fn}}"{{if and $ctx.ProtectedFields (index $ctx.ProtectedFields $fn)}} data-ob-protected{{end}}{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if $el.Mask}} pattern="{{$el.Mask}}" data-ob-form-mask{{end}}{{if gt $el.DeadlineWarn 0}} data-ob-deadline="{{$el.DeadlineWarn}}"{{end}}{{if $el.Conceal}} disabled data-ob-concealed{{end}}{{if $el.InputMask}} data-ob-input-mask="{{$el.InputMask}}" placeholder="{{inputMaskHint $el.InputMask}}"{{if inputMaskDigitsOnly $el.InputMask}} inputmode="numeric"{{end}}{{end}}{{if $el.Hint}} title="{{$el.Hint}}"{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
      {{else}}
        {{/* Ни поля сущности, ни реквизита формы с таким именем — почти всегда
             опечатка в data_path: подсвечиваем, чтобы это не осталось незамеченным. */}}
        <input type="text" name="{{$fn}}" value="{{index $ctx.Values $fn}}" placeholder="{{$fn}}" style="background:#fef9c3"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}
          title="Реквизит формы '{{$el.DataPath}}' не найден среди полей сущности"{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
      {{end}}
    {{end}}
    {{if and $el.Hint $el.HintInline}}<small style="color:#94a3b8;font-size:11px">{{$el.Hint}}</small>{{end}}
  {{if $el.HiddenWhen}}</fieldset>{{else}}</div>{{end}}
{{else if eq (str $el.Kind) "ПолеСписка"}}
  {{/* Реквизит со списком значений (аналог 1С СписокВыбора): <select> из
       декларативных choices (ключ контекста — имя элемента). Выбор дёргает
       ПриИзменении тем же путём obFire, что enum/ссылка — обработчик в .form.os
       может подгрузить связанные данные и вернуть их в values. */}}
  {{$fn := dpField $el.DataPath}}
  {{$hChg := hasHandler $el "ПриИзменении"}}
  <div class="form-group{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{with elLayout $el}} style="{{.}}"{{end}}>
    <label>{{fieldTitleRU $el.TitleMap $fn}}{{if $effectiveReq}} <span style="color:#dc2626">*</span>{{end}}{{if and $el.Hint (not $el.HintInline)}} <span class="ob-hint" title="{{$el.Hint}}" aria-label="{{$el.Hint}}">ⓘ</span>{{end}}</label>
    <select name="{{$fn}}"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if and $roUnlockable (hasHandler $el "НачалоВыбора")}} data-el="{{$el.Name}}" data-ob-list-choice="{{$el.Name}}"{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
      <option value="">{{if $ro}}—{{else}}— выбрать —{{end}}</option>
      {{/* Текущее значение, которого нет среди вариантов (список строит
           НачалоВыбора, или вариант убрали), выводится выбранным: иначе форма
           отправляла пустое и запись стирала сохранённое значение. */}}
      {{range choiceOptionsWithCurrent (index $ctx.ChoiceOptions $el.Name) (index $ctx.Values $fn)}}
      <option value="{{.Value}}" {{if eq .Value (str (index $ctx.Values $fn))}}selected{{end}}>{{.Label}}</option>
      {{end}}
    </select>
    {{if and $el.Hint $el.HintInline}}<small style="color:#94a3b8;font-size:11px">{{$el.Hint}}</small>{{end}}
  </div>
{{else if eq (str $el.Kind) "Флажок"}}
  {{$fn := dpField $el.DataPath}}
  {{$hChg := hasHandler $el "ПриИзменении"}}
  <div class="form-group managed-checkbox" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="display:flex;align-items:center;gap:8px;{{if and $el.Hint $el.HintInline}}flex-wrap:wrap;{{end}}{{elLayout $el}}">
    {{/* ПриИзменении у флажка работает так же, как у остальных полей: без
         data-ob-fire-change обработчик «поставил галку → выполнилось действие»
         молча не вызывался. */}}
    <input type="hidden" name="{{if $ctx.IsProcessor}}{{processorParamPresenceName $ctx.Processor $fn}}{{else}}_ob_present_{{$fn}}{{end}}" value="1" data-ob-checkbox-presence="1"{{if $ro}} disabled{{end}}>
    <input type="checkbox" id="cb-{{$fn}}" name="{{$fn}}" value="true"{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}
      {{if eq (index $ctx.Values $fn) "true"}}checked{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
    <label for="cb-{{$fn}}" style="margin-bottom:0;cursor:pointer">{{fieldTitleRU $el.TitleMap $fn}}{{if $effectiveReq}} <span style="color:#dc2626">*</span>{{end}}{{if and $el.Hint (not $el.HintInline)}} <span class="ob-hint" title="{{$el.Hint}}" aria-label="{{$el.Hint}}">ⓘ</span>{{end}}</label>
    {{if and $el.Hint $el.HintInline}}<small style="color:#94a3b8;font-size:11px;flex-basis:100%">{{$el.Hint}}</small>{{end}}
  </div>
{{else if eq (str $el.Kind) "Надпись"}}
  <div class="form-decoration{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="padding:6px 0;color:#475569;font-size:13px;{{elLayout $el}}">
    {{fieldTitleRU $el.TitleMap $el.Name}}
  </div>
{{else if eq (str $el.Kind) "Кнопка"}}
  {{$clickAction := or (hasHandler $el "Нажатие") (and $ctx.IsProcessor (processorExecuteFallbackButton $ctx.Form $el))}}
  {{$hotKey := ""}}{{if and (not $ro) $clickAction}}{{$hotKey = normalizedFormHotkey $el.HotKey}}{{end}}
  {{$buttonLayout := elLayout $el}}
  {{$buttonHidden := elHidden $ctx $el}}
  {{if $buttonLayout}}<div class="managed-btn-layout" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="{{if $buttonHidden}}display:none;{{end}}{{$buttonLayout}}">{{end}}
  <button type="button" class="btn {{if $el.Primary}}btn-primary{{else}}btn-secondary{{end}} managed-btn"{{if and $buttonHidden (not $buttonLayout)}} style="display:none;{{elBackground $el}}"{{else}}{{with elBackground $el}} style="{{.}}"{{end}}{{end}}{{if not $buttonLayout}} data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $hotKey}} data-ob-hotkey="{{$hotKey}}" aria-keyshortcuts="{{$hotKey}}" title="{{$hotKey}}"{{end}}{{if $ro}} disabled{{end}}{{if and (not $ro) $clickAction}} data-ob-fire-click="{{$el.Name}}"{{end}}>
    {{fieldTitleRU $el.TitleMap $el.Name}}
  </button>
  {{if $buttonLayout}}</div>{{end}}
{{else if eq (str $el.Kind) "ПолеКартинки"}}
  {{/* width/height здесь ограничивают САМУ картинку — так было до общего
       контракта раскладки (#1185), и менять смысл ключей значило бы перестроить
       уже написанные формы. Общим остаётся выравнивание: блок-обёртка нужна
       затем, что auto-margin на инлайновой картинке не работает. */}}
  <div class="form-picture"{{with elAlign $el}} style="{{.}}"{{end}}{{if and $el.DataPath (not $el.Picture)}} data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{end}}>
  {{if $el.Picture}}
    {{$pictureWidth := elPictureSize $el.Width}}{{$pictureHeight := elPictureSize $el.Height}}
    <img src="/static/forms/{{$el.Picture}}" alt="{{$el.Name}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="max-width:{{if $pictureWidth}}{{$pictureWidth}}px{{else}}100px{{end}};max-height:{{if $pictureHeight}}{{$pictureHeight}}px{{else}}100px{{end}}">
  {{else if $el.DataPath}}
    {{/* Картинка из вложения: реквизит data_path хранит идентификатор
         вложения (как фото мастера в заявке), щелчок открывает её в полном
         размере в новой вкладке — как «Поле картинки … Нажатие» 1С. Скрытое
         поле несёт значение реквизита как есть: ответ события меняет его, и
         refreshPictureBindings перерисовывает картинку. Если реквизит на
         форме редактирует другой элемент, скрытое поле не отправляется (без
         name) и берёт значение у редактора — одно значение на name. */}}
    {{$fn := dpField $el.DataPath}}{{$raw := pictureRawValue (index $ctx.Values $fn)}}{{$aid := pictureAttachmentID $raw}}
    {{$pictureWidth := elPictureSize $el.Width}}{{$pictureHeight := elPictureSize $el.Height}}
    <input type="hidden"{{if not (formFieldHasEditor $ctx.Form $fn)}} name="{{$fn}}"{{end}} value="{{$raw}}" data-ob-picture-for="{{$el.Name}}" data-ob-picture-field="{{$fn}}">
    <a data-ob-picture-link="{{$el.Name}}" href="{{if $aid}}/ui/attachments/{{$aid}}/download{{end}}" target="_blank" rel="noopener" title="{{t $ctx.Lang "Открыть в полном размере"}}"{{if not $aid}} hidden{{end}}>
      <img src="{{if $aid}}/ui/attachments/{{$aid}}/download{{end}}" alt="{{$el.Name}}" style="max-width:{{if $pictureWidth}}{{$pictureWidth}}px{{else}}100px{{end}};max-height:{{if $pictureHeight}}{{$pictureHeight}}px{{else}}100px{{end}}">
    </a>
    <span data-ob-picture-empty="{{$el.Name}}" style="color:#94a3b8"{{if $aid}} hidden{{end}}>{{t $ctx.Lang "Нет изображения"}}</span>
  {{else}}
    <span data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="color:#cbd5e1">[Картинка: {{$el.Name}}]</span>
  {{end}}
  </div>
{{else if eq (str $el.Kind) "ТабличнаяЧасть"}}
  {{/* Табличная часть в managed-форме (план 37, этап 8). Имена name= совпадают
       с парсером parseTablePartRows: "tp.<TPName>.<idx>.<field>". obFire-JS
       перерисовывает tbody#mtp-body-<TPName> при изменении tableparts.
       Ссылочные колонки — select с TPRefOptions, иначе UUID без имени. */}}
  {{$tpName := canonicalFormTableName $ctx.Form $ctx.Entity (dpField $el.DataPath)}}
  {{$tpMeta := tablePartByName $ctx.Entity $tpName}}
  {{$tpRows := index $ctx.TablePartRows $tpName}}
  {{$tpRef := index $ctx.TPRefOptions $tpName}}
  {{$tpEnum := index $ctx.TPEnumLabels $tpName}}
  {{$tpCmds := tpCommandButtons $el}}
  {{$tpReadOnly := or $ro (not $ctx.CanWrite)}}
  {{/* data-ob-tp — граница табличной части для клиентского пересчёта условий:
       её содержимое (грид, кнопки строк, командные кнопки) applyElementStates
       не трогает. Состояние тут складывается не только из условий, но и из
       права на запись, а его в карте состояний нет — сняв запрет «заодно» с
       родительской группой, клиент включил бы добавление строк там, где сервер
       его запретил. Каскад от группы табличную часть достаёт, но на отрисовке:
       $ro уже содержит условие предка (#1184). */}}
  <div class="managed-tp" data-ob-tp="{{$el.Name}}">
  {{if $tpMeta}}
  <h3 style="margin:18px 0 8px;font-size:14px">{{fieldTitleRU $el.TitleMap (or (tablePartTitle $tpMeta) $tpName)}}</h3>
  {{$tpVirtualCols := managedTPVirtualColumns $tpMeta.Fields $el.VirtualColumns}}
  {{/* Состав и порядок колонок задают дети kind: Колонка (план 154). Реквизит,
       не попавший в выбор, остаётся в плане скрытым: убрать его из полезной
       нагрузки значит затереть его в базе при следующей же записи. */}}
  {{$tpPlan := managedTPColumnsTitled (managedTPColumnPlan $el $tpMeta.Fields) $ctx.Values}}
  {{$tpColEvents := managedTPColumnEventsJSON $tpPlan $tpReadOnly}}
  {{if $tpCmds}}
  <div style="display:flex;gap:6px;flex-wrap:wrap;margin-bottom:6px">
    {{range $tpCmds}}
    {{$cmdRO := or $tpReadOnly (effectiveFormElementReadOnly $ctx.Form .)}}
    {{$clickAction := hasHandler . "Нажатие"}}
    {{$hotKey := ""}}{{if and (not $cmdRO) $clickAction}}{{$hotKey = normalizedFormHotkey .HotKey}}{{end}}
    <button type="button" class="btn btn-sm" style="background:#eef2ff;color:#3730a3;border:1px solid #c7d2fe;{{elLayout .}}"
      {{if .AccessKey}}accesskey="{{.AccessKey}}" {{end}}{{if $hotKey}}data-ob-hotkey="{{$hotKey}}" aria-keyshortcuts="{{$hotKey}}" title="{{$hotKey}}" {{end}}{{if $cmdRO}}disabled{{end}}{{if and (not $cmdRO) $clickAction}} data-ob-fire-click="{{.Name}}" data-ob-fire-tp="{{$tpName}}"{{end}}>
      {{fieldTitleRU .TitleMap .Name}}
    </button>
    {{end}}
  </div>
  {{end}}
  {{if not $el.NoGrid}}
  {{/* Высота сетки по умолчанию считается по числу строк; ключ height (#1185)
       её перебивает — «покажи 15 строк» иначе задать нечем. */}}
  <div id="sg-{{$tpName}}" class="ob-grid{{tableHeaderClass $el}}" style="{{tpGridCSS $el (len $tpRows)}}{{tableHeaderVars $el}}"
       data-sg-tp="{{$tpName}}"
       data-sg-el="{{$el.Name}}"
       data-sg-path="{{elPath $ctx $el}}"
       {{with gridLayoutAttr $ctx $el.Name}}data-sg-layout="{{.}}"{{end}}
       {{with gridOrderAttr $ctx $el.Name}}data-sg-order="{{.}}"{{end}}
       {{if $tpReadOnly}}data-sg-ro="1"{{end}}
       {{if and (not $tpReadOnly) (hasHandler $el "ПриИзменении")}}data-sg-recalc="1"{{end}}
       {{if $el.AutoSum}}data-sg-autosum="1"{{end}}
	   {{if and (not $tpReadOnly) (hasHandler $el "ПриДобавленииСтроки")}}data-sg-rowadd="1"{{end}}
	   {{if and (not $tpReadOnly) (hasHandler $el "ПриУдаленииСтроки")}}data-sg-rowdel="1"{{end}}
	   {{if and (not $tpReadOnly) (hasHandler $el "ПриАктивизацииСтроки")}}data-sg-rowactivate="1"{{end}}
	   {{if and (not $tpReadOnly) (hasHandler $el "ПриИзмененииСтроки")}}data-sg-rowchange="1"{{end}}
	   {{if and (not $tpReadOnly) (hasHandler $el "ПослеДобавленияСтроки")}}data-sg-rowafteradd="1"{{end}}
       {{/* id — имя реквизита (по нему идёт привязка данных и разбор tp.*),
            name — только подпись колонки: синоним реквизита, как в автоформе. */}}
       {{if $tpColEvents}}data-sg-colevents="{{$tpColEvents}}"{{end}}
       data-sg-cols='{{managedTPColumnsJSON $tpPlan $tpVirtualCols (str $ctx.Lang) $ctx.RefWriteAccess $tpName $ctx.RefFilter}}'
       data-sg-choice='{{jsJSON (tpChoiceContexts $ctx $el)}}'
       data-sg-choice-rows='{{jsJSON (tpChoiceRows $ctx $el)}}'
       data-sg-enum='{{jsJSON $tpEnum}}'
       data-sg-rows='{{managedTPRowsJSON $tpMeta.Fields $tpRows}}'
       {{if $tpCmds}}data-sg-cmd="1"{{end}}
       {{if not $tpReadOnly}}title="Insert; F9; Delete; Ctrl+↑/↓" aria-keyshortcuts="Insert F9 Delete Control+ArrowUp Control+ArrowDown"{{end}}></div>
  {{if not $tpReadOnly}}<input type="hidden" name="tp_json.{{$tpName}}" id="tp-json-{{$tpName}}" value="">{{end}}
  <div style="display:flex;gap:6px;margin-top:4px">
    <button type="button" class="btn btn-sm" style="background:#e2e8f0;color:#475569"{{if $tpReadOnly}} disabled{{else}}
      data-ob-grid-add="{{$tpName}}" title="Insert" aria-keyshortcuts="Insert"{{end}}>+ Добавить строку</button>
    <button type="button" class="btn btn-sm" style="background:#fee2e2;color:#991b1b"{{if $tpReadOnly}} disabled{{else}}
      data-ob-grid-del="{{$tpName}}" title="Delete" aria-keyshortcuts="Delete"{{end}}>− Удалить строку</button>
    {{/* display:none, а не hidden: display у .btn перебивает атрибут hidden. */}}
    {{if gridLayoutAttr $ctx $el.Name}}<button type="button" class="btn btn-sm" style="margin-left:auto;background:#f1f5f9;color:#64748b{{if not (gridOrderAttr $ctx $el.Name)}};display:none{{end}}"
      data-ob-grid-order-reset="{{$tpName}}"
      title="{{t $ctx.Lang "Колонки можно переставлять, перетаскивая заголовок"}}">{{t $ctx.Lang "Стандартный порядок колонок"}}</button>{{end}}
  </div>
{{else}}
{{/* Маркер присутствия простой таблицы: строки — это ключи tp.X.<i>.<колонка>,
     и удалив их все, браузер шлёт то же самое, что и форма, где таблицы вовсе
     не было (скрыта hidden_when). Различает эти случаи только маркер. */}}
{{if not $tpReadOnly}}<input type="hidden" name="tp_present.{{$tpName}}" value="1">{{end}}
<table class="tp-table{{tableHeaderClass $el}}" data-tp="{{$tpName}}" data-ob-dom-table="{{$tpName}}" data-ob-readonly="{{if $tpReadOnly}}1{{else}}0{{end}}"{{$thLay := elLayout $el}}{{$thVars := tableHeaderVars $el}}{{if or $thLay $thVars}} style="{{$thLay}}{{$thVars}}"{{end}}
  data-ob-element="{{$el.Name}}"{{if and (not $tpReadOnly) (hasHandler $el "ПриДобавленииСтроки")}} data-ob-rowadd="1"{{end}}{{if and (not $tpReadOnly) (hasHandler $el "ПриУдаленииСтроки")}} data-ob-rowdel="1"{{end}}
  {{if not $tpReadOnly}}title="Insert; F9; Delete; Ctrl+↑/↓" aria-keyshortcuts="Insert F9 Delete Control+ArrowUp Control+ArrowDown"{{end}}>
    <thead>
      <tr>
        {{if $tpCmds}}<th style="width:30px"></th>{{end}}
        {{range $c := $tpPlan}}<th{{if $c.Hidden}} style="display:none"{{else if $c.Width}} style="width:{{$c.Width}}px"{{end}}>{{$c.Field.DisplayName (str $ctx.Lang)}}</th>{{end}}
        {{range $tpVirtualCols}}<th>{{.ColumnTitle (str $ctx.Lang)}}</th>{{end}}
        <th style="width:40px"></th>
      </tr>
    </thead>
    <tbody id="tp-body-{{$tpName}}" {{if $ctx.HideRefCard}}data-tp-hide-ref-card="1" {{end}}{{if $tpCmds}}data-tp-cmd="1" {{end}}{{if $tpReadOnly}}data-ob-table-readonly="1" {{end}}data-tp-choice="{{jsJSON (tpChoiceContexts $ctx $el)}}" data-tp-fields="{{managedTPFieldsAttr $tpPlan}}" data-tp-hidden-cols="{{managedTPHiddenColsJSON $tpPlan}}" data-tp-virtual-cols="{{managedTPVirtualNamesJSON $tpVirtualCols}}">
    {{range $i, $row := $tpRows}}
      <tr{{with formRowClass $row}} class="{{.}}"{{end}} tabindex="-1" aria-selected="false">
        {{if $tpCmds}}<td style="text-align:center"><input type="checkbox" class="_tp-sel"{{if $tpReadOnly}} disabled{{end}}></td>{{end}}
        {{range $c := $tpPlan}}
        {{$f := $c.Field}}
        <td{{with formCellClass $row $f.Name}} class="{{.}}"{{end}}{{if $c.Hidden}} style="display:none"{{end}}>
          {{$v := index $row $f.Name}}
          {{if isRef (str $f.Type)}}
            <div style="display:flex;gap:4px;align-items:center">
              <select name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}" style="flex:1" data-ref-entity="{{$f.RefEntity}}"{{with index (tpChoiceContexts $ctx $el) $f.Name}} data-ref-choice-context="{{.}}" data-ref-row-id="{{$i}}"{{end}}{{if $ctx.RefFilter}}{{with index $ctx.RefFilter (printf "%s.%s" $tpName $f.Name)}} data-ref-filter="{{.}}"{{end}}{{end}}{{if and ($f.InlineCreateEnabled true) (refWriteAllowed $ctx.RefWriteAccess $f.RefEntity)}} data-ref-allow-create="1"{{end}}{{if $tpReadOnly}} disabled{{end}}>
                <option value="">{{if $tpReadOnly}}—{{else}}— выбрать —{{end}}</option>
                {{range tpChoiceOptions $ctx $el $f.Name $i $tpRef}}
                <option value="{{index . "id"}}"{{refOptionStyle .}} {{if eq (str (index . "id")) (refID $v)}}selected{{end}}{{if index . "_choice_outside_filter"}} data-ob-choice-outside-filter="1"{{end}}>{{index . "_label"}}</option>
                {{end}}
              </select>
              <button type="button" data-ob-ref-picker="closest"{{if $tpReadOnly}} disabled{{end}} style="padding:4px 8px;border:1px solid #e2e8f0;border-radius:5px;background:#f8fafc;cursor:pointer;font-size:12px;flex-shrink:0" title="Выбрать из списка">...</button>
              {{if not $ctx.HideRefCard}}<button type="button" data-ob-ref-current="closest" data-ob-readonly-navigation="1" style="padding:4px 7px;border:1px solid #e2e8f0;border-radius:5px;background:#f8fafc;cursor:pointer;font-size:12px;flex-shrink:0" title="Открыть карточку">🔍</button>{{end}}
            </div>
          {{else if eq (str $f.Type) "number"}}
            <input type="number" step="any" name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}" value="{{$v}}" data-tp-num="{{$f.Name}}"{{if $tpReadOnly}} disabled{{else}} data-ob-recalc-tp-row{{end}}>
          {{else if isEnum (str $f.Type)}}
            {{/* Список значений перечисления, как в автоформе (#1010). Перерисовка
                 таблицы после события формы (applyTableParts) рисовала <select>
                 уже давно — а первичный рендер оставался текстовым полем, и
                 набранное руками значение доезжало до записи. */}}
            <select name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}"{{if $tpReadOnly}} disabled{{end}}>
              <option value="">{{if $tpReadOnly}}—{{else}}— выбрать —{{end}}</option>
              {{range tpEnumOptions $ctx.TPEnumLabels $ctx.TPEnumOrder $tpName $f.Name $v}}
              <option value="{{.Value}}"{{if .Selected}} selected{{end}}{{if .Unknown}} style="color:#dc2626"{{end}}>{{if .Unknown}}⚠ {{end}}{{.Label}}</option>
              {{end}}
            </select>
          {{else if eq (str $f.Type) "date"}}
            {{/* Дата: в текстовом поле простая таблица показывала сырое
                 «2026-10-19T09:15:30». Только для чтения — текст, как у даты
                 в сетке и в списке («19.10.2026 09:15:30»: поле даты браузер
                 показал бы с запятой и календарём); иначе — поле даты, как в
                 шапке, шаг в секунду — правка строки не отрежет секунды. */}}
            {{if $tpReadOnly}}<input type="text" name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}" value="{{fmtDate $v}}" disabled data-ob-date-text>{{else}}<input type="datetime-local" step="1" name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}" value="{{tpDateInput $v}}" data-ob-recalc-tp-row>{{end}}
          {{else if eq (str $f.Type) "bool"}}
            <input type="checkbox" name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}" value="true"{{if checked $v}} checked{{end}}{{if $tpReadOnly}} disabled{{end}}>
          {{else}}
            <input type="text" name="tp.{{$tpName}}.{{$i}}.{{$f.Name}}" value="{{$v}}"{{if $tpReadOnly}} disabled{{else}} data-ob-recalc-tp-row{{end}}>
          {{end}}
        </td>
        {{end}}
        {{/* Виртуальная колонка — только текст: значение не хранится, и поля
             ввода у неё быть не должно, иначе правка выглядела бы сохраняемой. */}}
        {{range $vc := $tpVirtualCols}}<td data-ob-virtual-col="{{$vc.Name}}">{{index $row $vc.Name}}</td>{{end}}
        <td><button type="button" class="del-btn"{{if $tpReadOnly}} disabled{{else}} data-ob-remove-row title="Delete" aria-keyshortcuts="Delete"{{end}}>×</button></td>
      </tr>
    {{end}}
    </tbody>
    <tfoot id="tp-foot-{{$tpName}}" class="tp-footer" style="display:none"><tr>
      {{if $tpCmds}}<td></td>{{end}}
      {{range $c := $tpPlan}}{{$f := $c.Field}}{{if $c.Hidden}}<td style="display:none"></td>{{else if eq (str $f.Type) "number"}}<td class="tp-total" data-tp-total="{{$tpName}}.{{$f.Name}}" style="text-align:right;font-variant-numeric:tabular-nums">0</td>{{else}}<td></td>{{end}}{{end}}{{range $tpVirtualCols}}<td></td>{{end}}<td></td>
    </tr></tfoot>
  </table>
  <button type="button" class="btn btn-sm" style="background:#e2e8f0;color:#475569;margin:0 0 12px"{{if $tpReadOnly}} disabled{{else}}
    data-ob-add-tp="{{$tpName}}" data-ob-element="{{$el.Name}}" title="Insert" aria-keyshortcuts="Insert"{{end}}>
    + Добавить строку
  </button>
{{end}}
  {{else}}
  {{/* ValueTable: формовый атрибут-таблица (не документная ТЧ). */}}
  {{$vtCols := formAttrVT $ctx.Form $tpName}}
  {{if $vtCols}}
  {{$vtRows := index $ctx.TablePartRows $tpName}}
  {{$vtCmds := tpCommandButtons $el}}
  {{$vtLayout := elLayout $el}}
  {{/* Заданная высота ограничивает весь блок ValueTable, включая строки и команды. */}}
  {{if $vtLayout}}<div class="managed-vt-layout{{if elFill $el}} managed-vt-scroll{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}} style="{{$vtLayout}}">{{end}}
  <h3 style="margin:18px 0 8px;font-size:14px">{{fieldTitleRU $el.TitleMap (or (tablePartTitle $tpMeta) $tpName)}}</h3>
  {{if $vtCmds}}
  <div style="display:flex;gap:6px;flex-wrap:wrap;margin-bottom:6px">
    {{range $vtCmds}}
    {{$cmdRO := or $tpReadOnly (effectiveFormElementReadOnly $ctx.Form .)}}
    {{$clickAction := hasHandler . "Нажатие"}}
    {{$hotKey := ""}}{{if and (not $cmdRO) $clickAction}}{{$hotKey = normalizedFormHotkey .HotKey}}{{end}}
    <button type="button" class="btn btn-sm" style="background:#eef2ff;color:#3730a3;border:1px solid #c7d2fe;{{elLayout .}}"
      {{if .AccessKey}}accesskey="{{.AccessKey}}" {{end}}{{if $hotKey}}data-ob-hotkey="{{$hotKey}}" aria-keyshortcuts="{{$hotKey}}" title="{{$hotKey}}" {{end}}{{if $cmdRO}}disabled{{else if $clickAction}}data-ob-fire-click="{{.Name}}" data-ob-fire-tp="{{$tpName}}"{{end}}>
      {{fieldTitleRU .TitleMap .Name}}
    </button>
    {{end}}
  </div>
  {{end}}
  <table class="tp-table{{tableHeaderClass $el}}" data-vt="{{$tpName}}"{{with tableHeaderVars $el}} style="{{.}}"{{end}}>
    <thead>
      <tr>
        {{range $vtCols}}<th>{{if .Title}}{{index .Title "ru"}}{{else}}{{.Name}}{{end}}</th>{{end}}
        <th style="width:40px"></th>
      </tr>
    </thead>
    <tbody id="vt-body-{{$tpName}}" {{if $tpReadOnly}}data-ob-table-readonly="1" {{end}}data-vt-fields="{{range $i, $c := $vtCols}}{{if $i}},{{end}}{{$c.Name}}|{{$c.TypeRef}}{{end}}">
    {{range $i, $row := $vtRows}}
      <tr{{with formRowClass $row}} class="{{.}}"{{end}}>
        {{range $c := $vtCols}}
        <td{{with formCellClass $row $c.Name}} class="{{.}}"{{end}}>
          {{$v := index $row $c.Name}}
          {{if eq (lower $c.TypeRef) "number"}}
            <input type="number" step="any" name="vt.{{$tpName}}.{{$i}}.{{$c.Name}}" value="{{$v}}" data-vt-num="{{$c.Name}}"{{if $tpReadOnly}} disabled{{end}}>
          {{else if eq (lower $c.TypeRef) "bool"}}
            <input type="checkbox" name="vt.{{$tpName}}.{{$i}}.{{$c.Name}}" value="true" {{if eq (str $v) "true"}}checked{{end}}{{if $tpReadOnly}} disabled{{end}}>
          {{else}}
            <input type="text" name="vt.{{$tpName}}.{{$i}}.{{$c.Name}}" value="{{$v}}"{{if $tpReadOnly}} disabled{{end}}>
          {{end}}
        </td>
        {{end}}
        <td><button type="button" class="del-btn"{{if $tpReadOnly}} disabled{{else}} data-ob-remove-row{{end}}>×</button></td>
      </tr>
    {{end}}
    </tbody>
  </table>
  <button type="button" class="btn btn-sm" style="background:#e2e8f0;color:#475569;margin:0 0 12px"{{if $tpReadOnly}} disabled{{else}}
    data-ob-add-vt="{{$tpName}}"{{end}}>
    + Добавить строку
  </button>
  {{if $vtLayout}}</div>{{end}}
  {{else}}
  <div style="background:#fef9c3;padding:8px;border-radius:6px;font-size:12px;color:#92400e">
    Табличная часть «{{$tpName}}» не найдена в метаданных сущности.
  </div>
  {{end}}
  {{end}}
  </div>
{{else if eq (str $el.Kind) "ПолеДаты"}}
  {{/* Нативный выбор ДАТЫ без времени (issue #150). Браузер показывает дату
       по локали (в ru — дд.ММ.гггг). Значение круглим до YYYY-MM-DD, что
       корректно парсится при сохранении (formToFields, layout 2006-01-02). */}}
  {{$fn := dpField $el.DataPath}}
  {{$hChg := hasHandler $el "ПриИзменении"}}
  {{$dv := index $ctx.Values $fn}}
  {{if $el.HiddenWhen}}<fieldset class="form-group ob-managed-control{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}" data-ob-control-fieldset="1"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{if elHiddenStyle $ctx $el}} disabled{{end}}{{with elLayoutEx $ctx $el}} style="{{.}}"{{end}}>{{else}}<div class="form-group{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{with elLayout $el}} style="{{.}}"{{end}}>{{end}}
    <label>{{fieldTitleRU $el.TitleMap $fn}}{{if $effectiveReq}} <span style="color:#dc2626">*</span>{{end}}{{if and $el.Hint (not $el.HintInline)}} <span class="ob-hint" title="{{$el.Hint}}" aria-label="{{$el.Hint}}">ⓘ</span>{{end}}</label>
    <input type="date" name="{{$fn}}" value="{{if ge (len $dv) 10}}{{slice $dv 0 10}}{{else}}{{$dv}}{{end}}"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} readonly{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
    {{if and $el.Hint $el.HintInline}}<small style="color:#94a3b8;font-size:11px">{{$el.Hint}}</small>{{end}}
  {{if $el.HiddenWhen}}</fieldset>{{else}}</div>{{end}}
{{else if eq (str $el.Kind) "Переключатель"}}
  {{/* Поле с набором значений: радио-переключатель (по умолчанию) или список
       (view: select). Для enum-поля значения берутся из перечисления
       автоматически; иначе — из el.Options. Submit шлёт обычную пару name=поле,
       значение приводится по типу поля в formToFields (план 71b, C1/C2). */}}
  {{$fn := dpField $el.DataPath}}
  {{$f := fieldByName $ctx.Entity $fn}}
  {{$cur := index $ctx.Values $fn}}
  {{$hChg := hasHandler $el "ПриИзменении"}}
  {{$enum := and $f (isEnum (str $f.Type))}}
  {{/* Радиокнопки с одним name — одна группа на всю форму, и браузер оставляет
       отмеченной последнюю из отмеченных в разметке. Копия, скрытая при
       отрисовке, поэтому кнопку не отмечает: иначе она снимала бы отметку с
       видимой копии того же реквизита. Значение ей приходит из ответа
       события, который её показывает (applyValues, #1759). */}}
  {{$radioMark := not (elHiddenStyle $ctx $el)}}
  {{if $el.HiddenWhen}}<fieldset class="form-group ob-managed-control{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}" data-ob-control-fieldset="1"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{if elHiddenStyle $ctx $el}} disabled{{end}}{{with elLayoutEx $ctx $el}} style="{{.}}"{{end}}>{{else}}<div class="form-group{{if elFill $el}} ob-el-fill{{end}}{{if $el.TextBold}} ob-text-bold{{end}}" data-ob-el="{{$el.Name}}"{{with elPath $ctx $el}} data-ob-el-path="{{.}}"{{end}}{{with elLayout $el}} style="{{.}}"{{end}}>{{end}}
    <label>{{fieldTitleRU $el.TitleMap $fn}}{{if $effectiveReq}} <span style="color:#dc2626">*</span>{{end}}{{if and $el.Hint (not $el.HintInline)}} <span class="ob-hint" title="{{$el.Hint}}" aria-label="{{$el.Hint}}">ⓘ</span>{{end}}</label>
    {{if eq $el.View "select"}}
      <select name="{{$fn}}"{{if and $req (not $ro)}} required{{end}}{{if $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}>
        <option value="">{{if $ro}}—{{else}}— выбрать —{{end}}</option>
        {{if $enum}}
          {{range index $ctx.EnumOptions $fn}}<option value="{{.Value}}" {{if eq .Value $cur}}selected{{end}}>{{.Label}}</option>{{end}}
        {{else}}
          {{range $el.Options}}<option value="{{.ValueStr}}" {{if eq .ValueStr $cur}}selected{{end}}>{{.Label}}</option>{{end}}
        {{end}}
      </select>
    {{else}}
      <div class="switch-options" style="display:flex;flex-wrap:wrap;gap:12px;padding:4px 0">
        {{if $enum}}
          {{range $i, $opt := index $ctx.EnumOptions $fn}}<label style="display:inline-flex;align-items:center;gap:5px;cursor:pointer"><input type="radio" name="{{$fn}}" value="{{$opt.Value}}"{{if and $req (not $ro)}} required{{end}}{{if and (eq $i 0) $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if and $radioMark (eq $opt.Value $cur)}} checked{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}> {{$opt.Label}}</label>{{end}}
        {{else}}
          {{range $i, $opt := $el.Options}}<label style="display:inline-flex;align-items:center;gap:5px;cursor:pointer"><input type="radio" name="{{$fn}}" value="{{$opt.ValueStr}}"{{if and $req (not $ro)}} required{{end}}{{if and (eq $i 0) $el.AccessKey}} accesskey="{{$el.AccessKey}}"{{end}}{{if and $radioMark (eq $opt.ValueStr $cur)}} checked{{end}}{{if $ro}} disabled{{end}}{{if and $roUnlockable $hChg}} data-ob-fire-change="{{$el.Name}}"{{end}}> {{$opt.Label}}</label>{{end}}
        {{end}}
      </div>
    {{end}}
    {{if and $el.Hint $el.HintInline}}<small style="color:#94a3b8;font-size:11px">{{$el.Hint}}</small>{{end}}
  {{if $el.HiddenWhen}}</fieldset>{{else}}</div>{{end}}
{{else if eq (str $el.Kind) "СтраницаКоманднаяПанель"}}
  {{/* пропускаем — отрисовывается через toolbar в обвязке формы */}}
{{else if eq (str $el.Kind) "КоманднаяПанель"}}
  {{/* пропускаем — отрисовывается через toolbar в обвязке формы */}}
{{else}}
  <div class="form-group" style="background:#fef9c3;padding:8px;border-radius:6px;font-size:11px;color:#92400e">
    Элемент «{{$el.Name}}» типа «{{$el.Kind}}»: рендеринг не реализован.
  </div>
{{end}}
{{end}}

{{define "page-managed-form"}}
{{template "head" .}}{{if not .IsPopup}}{{template "nav" .}}{{end}}
{{if .TabTitle}}<meta name="ob-tab-title" content="{{.TabTitle}}">{{end}}
<style>
/* density: compact (form.density) — плотная раскладка ЭТОЙ формы: поле 28px,
   шрифт 13px, подпись 11px, меньшие отступы групп и вкладок. Класс стоит на
   <html> документа формы (каждая вкладка — свой документ), поэтому другие
   страницы системы не меняются. Выравнивание кнопок и флажков в горизонтальной
   группе пересчитано под новую высоту подписи (13+2 вместо 18+5). */
.ob-density-compact .form-group{margin-bottom:6px}
.ob-density-compact label{font-size:11px;line-height:13px;margin-bottom:2px}
.ob-density-compact input[type=text],.ob-density-compact input[type=datetime-local],.ob-density-compact input[type=date],.ob-density-compact input[type=number],.ob-density-compact select{height:28px;padding:3px 8px;font-size:13px;border-radius:5px}
.ob-density-compact textarea{font-size:13px;padding:4px 8px}
.ob-density-compact .btn{padding:4px 10px;font-size:13px}
.ob-density-compact .form-group-box{padding:6px 10px 8px !important;margin-bottom:8px !important}
.ob-density-compact .managed-tabs{padding:8px 10px !important;margin-bottom:8px !important}
.ob-density-compact .managed-tab-headers{margin-bottom:8px !important}
.ob-density-compact .managed-tab-btn{padding:5px 12px;font-size:13px}
.ob-density-compact .managed-group-horizontal>.managed-group-body{gap:8px}
.ob-density-compact .managed-group-horizontal>.managed-group-body>.form-group>label{line-height:13px}
.ob-density-compact .managed-group-horizontal>.managed-group-body:has(>.form-group:not([style*="display:none"]):not([style*="display: none"])>label)>.managed-btn,.ob-density-compact .managed-group-horizontal>.managed-group-body:has(>.form-group:not([style*="display:none"]):not([style*="display: none"])>label)>.managed-btn-layout{margin-top:15px}
.ob-density-compact .managed-group-horizontal>.managed-group-body>.form-group.managed-checkbox{margin-top:20px}
.ob-density-compact .tp-table th{padding:4px 6px;font-size:11px}
.ob-density-compact .tp-table td{padding:2px 4px}
.ob-density-compact .tp-table input{height:24px;padding:2px 6px;font-size:13px}
.ob-density-compact h3{margin:6px 0 4px !important;font-size:13px !important}
.ob-density-compact .ob-form-head{margin-bottom:6px !important}
.ob-density-compact .ob-form-head h2{font-size:17px}
.ob-density-compact .ob-form-actions{margin-bottom:6px !important}
.ob-density-compact main>.card{padding:10px 12px}
.ob-density-compact main{padding:10px 14px}
.ob-density-compact .managed-control-row>button,.ob-density-compact .managed-control-row>a{height:28px;min-width:28px;padding:0 8px;font-size:12px;display:inline-flex;align-items:center;justify-content:center}
/* density: dense — ещё плотнее compact: поле 25px, шрифт 12.5px, подпись
   10.5px. На <html> стоят оба класса, поэтому всё, что dense не задаёт
   (табличные части, вкладки), остаётся как в compact; правила ниже идут
   после compact и перекрывают его при той же специфичности. В горизонтальной
   группе кнопка встаёт вровень с верхом поля (подпись 12+1, у compact — 13+2),
   флажок (13px) — по центру поля 25px: 13 + 6 (замер в браузере). */
.ob-density-dense .form-group{margin-bottom:3px}
.ob-density-dense label{font-size:10.5px;line-height:12px;margin-bottom:1px}
.ob-density-dense input[type=text],.ob-density-dense input[type=datetime-local],.ob-density-dense input[type=date],.ob-density-dense input[type=number],.ob-density-dense select{height:25px;padding:2px 7px;font-size:12.5px}
.ob-density-dense textarea{font-size:12.5px;padding:3px 7px}
.ob-density-dense .btn{padding:3px 9px;font-size:12.5px}
.ob-density-dense .form-group-box{padding:4px 8px 5px !important;margin-bottom:5px !important}
.ob-density-dense .managed-group-horizontal>.managed-group-body{gap:6px}
.ob-density-dense .managed-group-horizontal>.managed-group-body>.form-group>label{line-height:12px}
.ob-density-dense .managed-group-horizontal>.managed-group-body:has(>.form-group:not([style*="display:none"]):not([style*="display: none"])>label)>.managed-btn,.ob-density-dense .managed-group-horizontal>.managed-group-body:has(>.form-group:not([style*="display:none"]):not([style*="display: none"])>label)>.managed-btn-layout{margin-top:13px}
.ob-density-dense .managed-group-horizontal>.managed-group-body>.form-group.managed-checkbox{margin-top:19px}
.ob-density-dense h3{margin:4px 0 2px !important}
.ob-density-dense .ob-form-head{margin-bottom:4px !important}
.ob-density-dense main>.card{padding:6px}
.ob-density-dense main{padding:6px}
.ob-density-dense .managed-control-row>button,.ob-density-dense .managed-control-row>a{height:25px;min-width:25px;padding:0 7px}
.ob-grid[data-ob-choice-error="1"] { outline: 2px solid #dc2626; }
/* deadline_warn: поле-срок подсвечивается по часам браузера (obDeadlineTick). */
input.ob-deadline-soon,.form-group input.ob-deadline-soon[readonly]{background:#fef3c7 !important;border-color:#f59e0b !important;color:#92400e !important}
input.ob-deadline-over,.form-group input.ob-deadline-over[readonly]{background:#fee2e2 !important;border-color:#ef4444 !important;color:#991b1b !important;font-weight:600}
.ob-managed-control{border:0;padding:0;min-width:0}
.managed-group-horizontal>.managed-group-body{display:flex;flex-wrap:wrap;gap:12px;align-items:flex-start}
/* scroll_x: ряд действий не рвётся на вторую строку, а прокручивается. */
.managed-group-scrollx>.managed-group-body{flex-wrap:nowrap;overflow-x:auto}
.managed-group-scrollx>.managed-group-body>*{flex-shrink:0}
/* ValueTable с заданной высотой прокручивается внутри своего блока, шапка
   колонок остаётся на месте. overflow:hidden таблицы (скругление углов)
   сделал бы её саму контейнером прокрутки, и sticky шапка не держалась бы. */
.ob-hint{display:inline-block;margin-left:4px;color:#94a3b8;font-size:12px;font-weight:400;cursor:help}
.managed-vt-scroll{overflow-y:auto}
.managed-vt-scroll>.tp-table{overflow:visible;margin-bottom:0}
.managed-vt-scroll>.tp-table thead th{position:sticky;top:0;z-index:1}
/* Поле в горизонтальной группе не растягивается на всю строку: иначе одинокое
   поле уезжало во всю ширину, а кнопка рядом с ним — к правому краю экрана. */
.managed-group-horizontal>.managed-group-body>.form-group{flex:0 1 260px;min-width:180px;margin-bottom:0}
/* Колонка-группа внутри горизонтальной группы делит ширину строки: растягивается
   вместе с окном и сжимается вместе с ним. min-width:0 — иначе флекс-элемент не
   становится уже своего содержимого и выталкивает соседнюю колонку на следующую
   строку. Без flex-grow колонки занимали ширину по содержимому, и на широком
   экране справа от формы оставалось пустое место в половину окна.
   Явная ширина группы (width, см. FormElement.Width) правило перебивает: там,
   где ширина колонки задана, растягивать её не надо. */
.managed-group-horizontal>.managed-group-body>.form-group-box{min-width:0;flex:1 1 auto}
/* Управляемая форма — рабочий экран, а не статья: карточка занимает всю ширину
   рабочей области, а не 1400px, иначе на широком мониторе половина экрана
   пустует. Списки и прочие страницы ограничение сохраняют. */
main>.card{max-width:none}
.managed-group-horizontal>.managed-group-body>.form-decoration,.managed-group-horizontal>.managed-group-body>button,.managed-group-horizontal>.managed-group-body>.managed-btn-layout,.managed-group-horizontal>.managed-group-body>.form-picture{flex:0 0 auto}
/* Кнопка формы: отступы задаются классом, а не inline-стилем — иначе правило
   выравнивания в горизонтальной группе ниже проигрывало бы по приоритету. */
.managed-btn{margin:6px 4px 6px 0}
/* Кнопка со своим фоном (ключ background): цвет задан inline, поэтому
   наведение стандартной кнопки его не меняет — затемняем фильтром. */
.managed-btn[style*="background"]:hover:not(:disabled){filter:brightness(.94)}
/* У кнопки с layout внешний блок — именно эта обёртка. max-content оставляет
   ей собственную ширину, поэтому auto-margin у center/right действительно
   сдвигает кнопку и вне flex-группы; заданные width/stretch из inline-стиля
   по приоритету перебивают это значение. */
.managed-btn-layout{width:max-content;max-width:100%;margin:6px 4px 6px 0}
.managed-btn-layout>.managed-btn{width:100%;height:100%;margin:0}
/* Картинка, как и кнопка, выравнивается внешней обёрткой. Без собственной
   ширины блочная обёртка занимает всю строку, и auto-margin визуально ничего
   не меняет. */
.form-picture{width:max-content;max-width:100%}
/* Кнопка встаёт вровень с полем, а не с его меткой: метка занимает
   line-height 18px + margin-bottom 5px (см. label в общем стиле), а разницу
   высот кнопки (30px) и поля (39px) добираем до общей средней линии. */
.managed-group-horizontal>.managed-group-body>.form-group>label{line-height:18px}
.managed-group-horizontal>.managed-group-body>.managed-btn,.managed-group-horizontal>.managed-group-body>.managed-btn-layout{align-self:flex-start;margin:0}
/* Отступ под метку — только когда в ряду есть ВИДИМОЕ поле с меткой: ряд из
   одних кнопок (панель действий) иначе получал пустую полосу высотой с метку.
   Скрытое поле (hidden_when: сервер пишет display:none, клиент — display:
   none) выравнивания не требует. */
.managed-group-horizontal>.managed-group-body:has(>.form-group:not([style*="display:none"]):not([style*="display: none"])>label)>.managed-btn,.managed-group-horizontal>.managed-group-body:has(>.form-group:not([style*="display:none"]):not([style*="display: none"])>label)>.managed-btn-layout{margin-top:27px}
/* Флажок без метки сверху выравниваем по той же линии, что и поля рядом. */
/* Флажок в горизонтальной группе занимает ширину СВОЕЙ подписи, а не общую
   колонку 260px: с ней «Причина обращения ☐СПАМ» уже не помещались в строку
   (260+12+260 против 482 доступных) и флажок переносился под поле — ровно там,
   где в 1С он стоит справа от поля. */
.managed-group-horizontal>.managed-group-body>.form-group.managed-checkbox{align-self:flex-start;margin-top:27px;flex:0 0 auto;min-width:0}
/* Нередактируемое поле — это ЗНАЧЕНИЕ, а не ввод: убираем стрелку списка и
   гасим рамку, чтобы результат команды не читался как незаполненное поле.
   Флажок и переключатель исключены: appearance:none стирает сам квадратик,
   и нередактируемая галка превращалась в подпись без индикатора. */
.form-group input[readonly],.form-group input:disabled:not([type=checkbox]):not([type=radio]),.form-group select:disabled,.form-group textarea[readonly]{
  background:#f8fafc;border-color:#eef2f7;color:#334155;cursor:default;opacity:1;-webkit-appearance:none;appearance:none}
/* Раскладка элемента (#1185): height задаёт высоту ВНЕШНЕГО блока, а тянуться
   на остаток должен сам ввод — иначе «высота 200» растянула бы пустое место под
   полем, оставив поле прежним. Подпись сверху сохраняет свою высоту. */
.form-group.ob-el-fill{display:flex;flex-direction:column}
.form-group.ob-el-fill>label{flex:0 0 auto}
.form-group.ob-el-fill>input,.form-group.ob-el-fill>select,.form-group.ob-el-fill>textarea,.form-group.ob-el-fill>div{flex:1 1 auto;min-height:0}
/* У ссылки и file-пути непосредственный flex-item — строка с кнопками. Она уже
   получает остаток высоты правилом выше; это правило доводит его до самого
   select/input, не растягивая соседние кнопки выбора. */
.form-group.ob-el-fill>.managed-control-row>.managed-fill-control{height:100%;min-height:0}
/* Сетевой сбой зависимого подбора виден прямо на поле, но не раскрывает
   локальный полный список: ui.js оставляет прежние варианты и значение. */
select[data-ref-choice-context][data-ob-choice-loading="1"]{cursor:progress}
select[data-ref-choice-context][data-ob-choice-error="1"]{border-color:#dc2626;background:#fef2f2;box-shadow:0 0 0 1px #fecaca}
` + metadata.FormEqualColumnsCSS + `
</style>
{{if hasGridTP .Form}}
<link rel="stylesheet" href="/vendor/slickgrid/slick.grid.css">
<link rel="stylesheet" href="/vendor/slickgrid/slick-default-theme.css">
<style>
.ob-grid{font-size:13px;border:1px solid #cbd5e1;border-radius:6px;overflow:hidden}
.ob-grid .slick-header-columns{background:#eef2f7;border-bottom:2px solid #cbd5e1}
.ob-grid .slick-header-column{font-weight:600;color:#334155;background:#eef2f7;font-size:12px;padding:6px 8px;border-right:1px solid #cbd5e1}
.ob-grid .slick-header-column:hover{background:#e2e8f0}
/* header_background / header_border_color у ТабличнаяЧасть: шапка этой
   таблицы своим цветом — на цветном фоне формы серая шапка сливается со
   строками. SlickGrid, простая таблица и таблица значений. */
.ob-grid.ob-th-bg .slick-header-columns,.ob-grid.ob-th-bg .slick-header-column,.tp-table.ob-th-bg th{background:var(--ob-th-bg)}
.ob-grid.ob-th-border .slick-header-columns,.tp-table.ob-th-border th{border-bottom-color:var(--ob-th-border)}
.ob-grid.ob-th-border .slick-header-column{border-right-color:var(--ob-th-border)}
/* Зебра — на строке; ячейки прозрачны, чтобы фон строки просвечивал. */
.ob-grid .slick-cell{padding:4px 8px;border-right:1px solid #e2e8f0;border-bottom:1px solid #e2e8f0;background:transparent}
.ob-grid .slick-row.odd{background:#f6f8fb}
.ob-grid .slick-row:hover .slick-cell{background:#eef4ff}
.ob-grid .slick-cell.selected{background:#dbeafe}
.ob-grid .slick-cell.active{box-shadow:inset 0 0 0 2px #3b82f6}
/* Текущая строка — как в 1С: фон держится и после ухода мыши и фокуса.
   SlickGrid ставит класс active строке текущей ячейки и не снимает его при
   щелчке мимо таблицы. Условное оформление задаёт фон с !important, поэтому
   и здесь !important, а селектор специфичнее правил условного оформления
   строки и ячейки: текущую строку видно и на окрашенной. Меняется только фон —
   цвет текста условного оформления сохраняется. */
.ob-grid .grid-canvas .slick-row.active .slick-cell{background:#dbeafe!important}
.ob-grid .slick-footerrow{background:#f1f5f9;border-top:2px solid #cbd5e1}
.ob-grid .slick-footerrow-column{padding:4px 8px;border-right:1px solid #e2e8f0;color:#334155}
.ob-grid .ob-num{text-align:right;font-variant-numeric:tabular-nums}
.ob-grid .ob-ref{color:#2563eb;cursor:pointer}
.ob-grid .ob-ref:hover{text-decoration:underline}
</style>
{{end}}
{{if .FormConditionalCSS}}<style>{{.FormConditionalCSS}}</style>{{end}}
<main>
<div class="ob-form-head" style="display:flex;justify-content:space-between;align-items:center;margin-bottom:20px;max-width:1400px">
  <h2 style="margin-bottom:0">
    {{if .IsProcessor}}{{.Processor.DisplayName $.Lang}}{{else}}{{if .IsNew}}{{t $.Lang "Создать"}} — {{.Entity.DisplayName $.Lang}}{{else}}{{if .RecordTitle}}{{.RecordTitle}}{{else}}{{t $.Lang "Редактировать"}} — {{.Entity.DisplayName $.Lang}}{{end}}{{end}}{{end}}
    <span style="font-size:11px;color:#10b981;background:#d1fae5;padding:2px 8px;border-radius:10px;vertical-align:middle;font-weight:500" title="Управляемая форма из forms/{{if .IsProcessor}}{{lower .Processor.Name}}{{else}}{{lower .Entity.Name}}{{end}}/">◇ managed</span>
  </h2>
  {{template "context-help" .}}
  {{if .IsPopup}}
  <a href="#" data-ob-ref-cancel title="Закрыть" style="font-size:22px;line-height:1;color:#94a3b8;text-decoration:none;padding:2px 8px;border-radius:5px;background:#f1f5f9;font-weight:300">×</a>
  {{else}}
  <a href="{{if .IsProcessor}}/ui/{{else}}/ui/{{lower (str .Entity.Kind)}}/{{lower .Entity.Name}}{{end}}" data-ob-close-tab title="Закрыть" style="font-size:22px;line-height:1;color:#94a3b8;text-decoration:none;padding:2px 8px;border-radius:5px;background:#f1f5f9;font-weight:300">×</a>
  {{end}}
</div>
{{if .Error}}<div class="error">{{.Error}}</div>{{end}}
{{if .RunError}}<div class="error">{{.RunError}}</div>{{end}}
{{if .Messages}}{{range .Messages}}<div class="msg-info">{{.}}</div>{{end}}{{end}}
{{if .FormWarnings}}{{range .FormWarnings}}<div class="msg-info">{{.}}</div>{{end}}{{end}}

{{if not .IsProcessor}}{{template "stage-route" .}}{{end}}

{{if not .IsPopup}}
<div class="ob-form-actions" style="display:flex;align-items:center;gap:8px;margin-bottom:16px;flex-wrap:wrap">
  {{if .IsProcessor}}
  {{/* Кнопка «Выполнить» скрыта: managed-форма использует свои кнопки (Предпросмотр, Записать, ЗаписатьИПровести) */}}
  {{else}}
  {{if .Entity.Posting}}
    {{if not .IsNew}}
      {{if eq (index .Values "posted") "true"}}
        <span style="color:#16a34a;font-weight:600;font-size:13px">✓ {{t $.Lang "Проведён"}}</span>
      {{else}}
        <span style="color:#94a3b8;font-size:13px">{{t $.Lang "Не проведён"}}</span>
      {{end}}
    {{end}}
  {{end}}
  {{if .Entity.Posting}}
    {{if ne (index .Values "deletion_mark") "true"}}
      {{if .CanPost}}<button class="btn btn-primary" type="submit" name="_action" value="post" form="main-form">{{if .Entity.PostCaption}}{{.Entity.PostCaption}}{{else}}{{t $.Lang "Провести"}}{{end}}</button>{{end}}
      {{if and .CanPost (not .Entity.PostAndCloseHidden)}}<button class="btn btn-post" type="button" data-ob-form-close="post" data-ob-close-reason="post_and_close" title="Ctrl+Enter" aria-keyshortcuts="Control+Enter">{{if .Entity.PostCaption}}{{.Entity.PostCaption}} и закрыть{{else}}{{t $.Lang "Провести и закрыть"}}{{end}}</button>{{end}}
    {{end}}
    {{if not .IsNew}}
      {{if eq (index .Values "posted") "true"}}
        {{if $.CanUnpost}}<button class="btn btn-sm" style="background:#e2e8f0;color:#374151" form="form-unpost" type="submit">{{t $.Lang "Отменить проведение"}}</button>{{end}}
      {{end}}
    {{end}}
  {{end}}
  {{if and .CanDelete (not .IsNew) (eq (index .Values "deletion_mark") "true")}}
    <form method="POST" action="/ui/{{lower (str .Entity.Kind)}}/{{.Entity.Name}}/{{.ID}}/delete?mark=0" style="display:inline">
      <button class="btn btn-sm btn-secondary" type="submit">{{t $.Lang "Снять пометку на удаление"}}</button>
    </form>
  {{end}}
  {{if not .IsNew}}
    {{/* См. комментарий в автогенерируемой карточке: копия — это форма
         создания, а F9 здесь занята копированием строки ТЧ. */}}
    {{if and .CanCreate (formActionVisible .Form "copy")}}<a href="/ui/{{lower (str .Entity.Kind)}}/{{lower .Entity.Name}}/new?copy={{.ID}}" class="btn btn-sm btn-secondary">{{t $.Lang "Скопировать"}}</a>{{end}}
    <a href="/ui/{{lower (str .Entity.Kind)}}/{{.Entity.Name}}/{{.ID}}/history" class="btn btn-sm btn-secondary">{{t $.Lang "История"}}</a>
    {{if or .AllPrintForms .HasPrintProc}}
    <div style="position:relative">
      <button type="button" class="btn btn-sm btn-secondary" data-ob-toggle-next>{{t $.Lang "Печать"}} ▾</button>
      <div style="display:none;position:absolute;top:100%;left:0;background:#fff;border:1px solid #e2e8f0;border-radius:8px;box-shadow:0 4px 16px rgba(0,0,0,.1);min-width:200px;z-index:50;margin-top:4px">
        {{range .AllPrintForms}}
        <div style="display:flex;align-items:center;border-bottom:1px solid #f1f5f9">
          <a href="/ui/{{lower (str $.Entity.Kind)}}/{{$.Entity.Name}}/{{$.ID}}/print/{{.Name}}" target="_blank"
             style="flex:1;display:block;padding:9px 16px;color:#334155;text-decoration:none;font-size:13px">{{.Name}}{{if .External}} <span style="color:#94a3b8;font-size:11px">({{t $.Lang "внешняя"}})</span>{{end}}</a>
          <a href="/ui/{{lower (str $.Entity.Kind)}}/{{$.Entity.Name}}/{{$.ID}}/print/{{.Name}}/pdf" target="_blank"
             style="padding:9px 14px;color:#16a34a;text-decoration:none;font-size:12px;font-weight:600">PDF</a>
		  {{if .HasXLSX}}<a href="/ui/{{lower (str $.Entity.Kind)}}/{{$.Entity.Name}}/{{$.ID}}/print/{{.Name}}/xlsx"
		     style="padding:9px 14px;color:#15803d;text-decoration:none;font-size:12px;font-weight:600">Excel</a>{{end}}
        </div>
        {{end}}
        {{if .HasPrintProc}}
        <a href="/ui/{{lower (str .Entity.Kind)}}/{{.Entity.Name}}/{{.ID}}/print/_module" target="_blank"
           style="display:block;padding:9px 16px;color:#334155;text-decoration:none;font-size:13px;border-bottom:1px solid #f1f5f9">📋 {{t $.Lang "Печать (модуль)"}}</a>
        {{end}}
      </div>
    </div>
    {{end}}
    {{if .BasedOnActions}}
    <div style="position:relative;display:inline-block">
      <button type="button" class="btn btn-sm btn-secondary" data-ob-toggle-next>{{t $.Lang "Ввести на основании"}} ▾</button>
      <div style="display:none;position:absolute;top:100%;left:0;background:#fff;border:1px solid #e2e8f0;border-radius:8px;box-shadow:0 4px 16px rgba(0,0,0,.1);min-width:200px;z-index:50;margin-top:4px">
        {{range .BasedOnActions}}
        <a href="{{.URL}}&based_on_id={{$.ID}}"
           style="display:block;padding:9px 16px;color:#334155;text-decoration:none;font-size:13px;border-bottom:1px solid #f1f5f9">{{.Label}}</a>
        {{end}}
      </div>
    </div>
    {{end}}
    {{if and .CanDelete (not (deleteHidden .Form))}}
    <form method="POST" action="/ui/{{lower (str .Entity.Kind)}}/{{.Entity.Name}}/{{.ID}}/delete"
          data-ob-confirm="{{if .IsAdmin}}Удалить запись навсегда?{{else}}Пометить запись на удаление?{{end}}" style="margin-left:auto">
      <button class="btn btn-danger btn-sm" type="submit">{{if .IsAdmin}}Удалить{{else}}Пометить на удаление{{end}}</button>
    </form>
    {{end}}
  {{end}}
  {{end}}{{/* end if not .IsProcessor */}}
</div>
{{end}}{{/* end if not .IsPopup */}}
{{if and (not .IsNew) .Entity.Posting}}
{{if eq (index .Values "posted") "true"}}
<form id="form-unpost" method="POST" action="/ui/{{lower (str .Entity.Kind)}}/{{lower .Entity.Name}}/{{.ID}}/unpost"></form>
{{end}}
{{end}}

{{/* Движения регистров: свёрнутые «таблеточки» по каждому регистру с
     количеством строк. Симметрично page-form, чтобы пользователь видел
     результат проведения и в managed-форме. */}}
{{if and (not .IsNew) .DocMovements}}
<div style="margin-bottom:12px;display:flex;gap:6px;flex-wrap:wrap">
  {{range $regName, $rows := .DocMovements}}
  {{$columns := index $.DocMovementColumns $regName}}
  <details style="display:inline">
    <summary style="display:inline;cursor:pointer;font-size:12px;padding:4px 10px;background:#f0f4ff;color:#1a4a80;border-radius:4px;font-weight:600;list-style:none">
      {{$regName}} ({{len $rows}}) ▾
    </summary>
    <div style="position:absolute;z-index:100;background:#fff;border:1px solid #e2e8f0;border-radius:8px;box-shadow:0 4px 16px rgba(0,0,0,.12);margin-top:4px;min-width:300px;max-height:300px;overflow:auto">
      <table class="list-tbl" style="font-size:12px;margin:0">
        <tr>{{if $columns.ShowLineNumber}}<th>№</th>{{end}}{{if $columns.ShowKind}}<th>Вид</th>{{end}}{{$first := index $rows 0}}{{range $k, $v := $first}}{{if and (ne $k "line_number") (ne $k "вид_движения")}}<th>{{$k}}</th>{{end}}{{end}}</tr>
        {{range $i, $row := $rows}}
        <tr>
          {{if $columns.ShowLineNumber}}<td>{{index $row "line_number"}}</td>{{end}}
          {{if $columns.ShowKind}}<td>{{$kind := index $row "вид_движения"}}{{if eq $kind "Приход"}}<span style="color:#16a34a">▲</span>{{else if eq $kind "Расход"}}<span style="color:#dc2626">▼</span>{{else}}{{$kind}}{{end}}</td>{{end}}
          {{range $k, $v := $row}}{{if and (ne $k "line_number") (ne $k "вид_движения")}}<td>{{if eq $k "period"}}{{fmtDate $v}}{{else}}{{$v}}{{end}}</td>{{end}}{{end}}
        </tr>
        {{end}}
      </table>
    </div>
  </details>
  {{end}}
</div>
{{end}}

<div class="card">
<form id="main-form" method="POST" autocomplete="off"{{if .ConcealContext}} data-ob-conceal-context="{{.ConcealContext}}" action="{{.ConcealAction}}"{{end}} data-ob-grid-sync{{if enterSubmitsForm (index . "Form")}} data-ob-enter-submits="1"{{end}} {{if .IsProcessor}}action="/ui/processor/{{lower .Processor.Name}}" enctype="multipart/form-data"{{end}}>
{{if and (not .IsNew) (index .Values "_version")}}<input type="hidden" name="_version" value="{{index .Values "_version"}}">{{end}}
{{if .IsPopup}}<input type="hidden" name="_popup" value="1">{{end}}
{{if .CopySourceID}}<input type="hidden" name="_copy_source_id" value="{{.CopySourceID}}">{{end}}
{{/* Иерархия: автоформа рисует is_folder/parent_id полями, управляемая — нет.
     При создании «📁 Группа» (?is_folder=true) и создании внутри группы (?parent_id)
     переносим признаки скрытыми полями, иначе Upsert пишет is_folder=false и элемент
     улетает в корень — восстанавливать их при создании неоткуда (#618). */}}
{{if .NewIsFolder}}<input type="hidden" name="is_folder" value="true">{{end}}
{{if .NewParentID}}<input type="hidden" name="parent_id" value="{{.NewParentID}}">{{end}}

{{$ctx := .}}
{{$commandBarElement := managedCommandBarElement .Form}}
{{$commandBarHidden := elHidden $ctx $commandBarElement}}
{{$commandBarReadOnly := elReadOnly $ctx $commandBarElement}}
{{if $commandBarElement}}{{$commandBarReadOnly = or $commandBarReadOnly (effectiveFormElementReadOnly .Form $commandBarElement)}}{{end}}
{{if and .FormCommands (not $commandBarHidden)}}
<div class="managed-command-bar"{{if $commandBarElement}} data-ob-el="{{$commandBarElement.Name}}" data-ob-el-path="{{elPath $ctx $commandBarElement}}"{{end}} style="display:flex;gap:6px;flex-wrap:wrap;margin:0 0 16px;padding-bottom:12px;border-bottom:1px solid #e2e8f0">
  {{range .FormCommands}}
  <button type="button" class="btn btn-secondary" style="margin:0" data-ob-fire-click="{{.Name}}"{{if $commandBarReadOnly}} disabled{{end}}>{{fieldTitleRU .Title .Name}}</button>
  {{end}}
</div>
{{end}}
{{range .Form.Elements}}
  {{template "managed-element" (dict "El" . "Ctx" $ctx)}}
{{end}}

<div style="margin-top:16px;display:flex;gap:8px;justify-content:flex-end;align-items:center;flex-wrap:wrap">
  {{if .IsPopup}}
  {{if .CanWrite}}<button class="btn btn-primary" type="button" data-ob-form-close="save_and_select" data-ob-close-reason="ok" title="Ctrl+S" aria-keyshortcuts="Control+S">{{t $.Lang "Записать и выбрать"}}</button>{{end}}
  <a href="#" data-ob-ref-cancel class="btn btn-cancel">Отмена</a>
  {{else if .IsProcessor}}
  {{/* Кнопка «Выполнить» скрыта: managed-форма использует свои кнопки */}}
  <a href="/ui/" data-ob-close-tab data-ob-close-reason="close" class="btn btn-cancel">Отмена</a>
  {{else}}
  {{if and .CanWrite (formActionVisible .Form "save")}}<button class="btn btn-secondary" type="submit" name="_action" value="" form="main-form" title="Ctrl+S" aria-keyshortcuts="Control+S">{{t $.Lang "Записать"}}</button>{{end}}
  {{if and .CanWrite (formActionVisible .Form "ok")}}<button class="btn btn-primary" type="button" data-ob-form-close="{{if and .Entity.Posting .CanPost .Form.OKPosts (ne (index .Values "deletion_mark") "true")}}post{{else}}save{{end}}" data-ob-close-reason="ok" data-ob-close-href="/ui/{{lower (str .Entity.Kind)}}/{{lower .Entity.Name}}">{{t $.Lang "ОК"}}</button>{{end}}
  {{if formActionVisible .Form "close"}}<button class="btn btn-cancel" type="button" data-ob-form-close="" data-ob-close-reason="close" data-ob-close-href="/ui/{{lower (str .Entity.Kind)}}/{{lower .Entity.Name}}">{{t $.Lang "Закрыть"}}</button>{{end}}
  {{end}}
</div>
</form>
</div>

{{/* ── Рантайм событий managed-формы (план 37, этап 8) ──────────────────
     Статический код живёт в /static/managed.js; ниже только JSON bootstrap. */}}
{{/* navigationFormChanged и navigationDirty — сообщения отмены перехода
     ОткрытьФорму (#1557). Текст приходит отсюда, а не лежит строкой в
     managed.js: иначе он оставался бы русским во всех языках интерфейса. */}}
{{$closeMessages := (dict
  "controllerUnavailable" (t $.Lang "Проверка закрытия недоступна. Форма оставлена открытой.")
  "invalidResponse" (t $.Lang "Сервер вернул некорректный ответ при проверке закрытия.")
  "correlationMismatch" (t $.Lang "Ответ закрытия не совпал с запросом. Форма оставлена открытой.")
  "formChanged" (t $.Lang "Форма изменилась во время проверки закрытия. Повторите закрытие.")
  "timeout" (t $.Lang "Превышено время проверки закрытия")
  "network" (t $.Lang "Сетевая ошибка при закрытии")
  "operationPending" (t $.Lang "Команда формы ещё выполняется. Дождитесь её завершения.")
  "navigationFormChanged" (t $.Lang "Форма изменилась во время выполнения команды — переход не выполнен")
  "navigationDirty" (t $.Lang "Форма содержит несохранённые изменения — переход не выполнен")
  "closePending" (t $.Lang "Сначала завершите или восстановите проверку закрытия формы.")
  "reloadRequired" (t $.Lang "Результат уже сохранён. Скопируйте текущие правки и перезагрузите форму перед продолжением.")
  "unknownResult" (t $.Lang "Исход операции неизвестен. Проверьте данные в отдельной вкладке и перезагрузите форму; повторная запись заблокирована.")
  "dirtyTitle" (t $.Lang "Данные были изменены.")
  "dirtyQuestion" (t $.Lang "Сохранить изменения?")
  "processorQuestion" (t $.Lang "Закрыть без сохранения?")
  "processorDiscard" (t $.Lang "Закрыть")
  "yes" (t $.Lang "Да")
  "no" (t $.Lang "Нет")
  "cancel" (t $.Lang "Отмена")
)}}
{{if .IsProcessor}}
<script type="application/json" id="ob-managed-config">{{jsJSON (dict
  "kind" "processor"
  "entity" .Processor.Name
  "url" (printf "/ui/processor/%s/form-event" (lower .Processor.Name))
  "closeUrl" (printf "/ui/processor/%s/form-close-intent" (lower .Processor.Name))
  "closeTimeoutMs" .FormCloseTimeoutMS
  "closeEpoch" .FormCloseEpoch
  "closeClientId" .FormCloseClientID
  "closeSchema" .FormCloseSchema
  "closeServerNowMs" .FormCloseServerNowMS
  "closeMessages" $closeMessages
  "initialDirty" .InitialDirty
  "docId" ""
  "autoOpen" (hasFormHandler .Form "ПриОткрытии")
  "serviceFields" (processorServiceFieldNames .Processor)
)}}</script>
{{else}}
<script type="application/json" id="ob-managed-config">{{jsJSON (dict
  "kind" (lower (str .Entity.Kind))
  "entity" .Entity.Name
  "url" (printf "/ui/%s/%s/form-event" (lower (str .Entity.Kind)) .Entity.Name)
  "closeUrl" (printf "/ui/%s/%s/form-close-intent" (lower (str .Entity.Kind)) .Entity.Name)
  "closeTimeoutMs" .FormCloseTimeoutMS
  "closeEpoch" .FormCloseEpoch
  "closeClientId" .FormCloseClientID
  "closeSchema" .FormCloseSchema
  "closeServerNowMs" .FormCloseServerNowMS
  "closeMessages" $closeMessages
  "initialDirty" .InitialDirty
  "docId" .ID
  "autoOpen" (hasFormHandler .Form "ПриОткрытии")
  "beforePost" (and .Entity.Posting (hasFormHandler .Form "ПередПроведением"))
  "formAttrs" (formAttrNames .Form .Entity)
  "formAttrValues" (formAttrValues .Form .Entity .Values)
  "serviceFields" (entityFormServiceFieldNames .Entity .Form)
)}}</script>
{{end}}
<script type="application/json" id="ob-managed-tp-ref-opts">{{jsJSON .TPRefOptions}}</script>
<script type="application/json" id="ob-managed-tp-enum-labels">{{jsJSON .TPEnumLabels}}</script>
<script type="application/json" id="ob-managed-tp-enum-order">{{jsJSON .TPEnumOrder}}</script>


{{if hasGridTP .Form}}
<script src="/vendor/slickgrid/slick.core.js"></script>
<script src="/vendor/slickgrid/slick.interactions.js"></script>
<script src="/vendor/slickgrid/slick.grid.js"></script>
<script src="/vendor/slickgrid/slick.dataview.js"></script>
<script src="/vendor/slickgrid/slick.editors.js"></script>
<script src="/vendor/slickgrid/slick.formatters.js"></script>
<script src="/static/managed.js"></script>
{{else}}
<script src="/static/managed.js"></script>
{{end}}

{{if hasCodeField .Form}}
{{/* Редактор кода для kind: ПолеКода. Monaco уже встроен в бинарь (его же
     использует конфигуратор), поэтому внешних загрузок нет — важно для
     офлайн-инсталляций и строгих CSP. Воркеру нужен явный baseUrl, иначе
     AMD-загрузчик не найдёт workerMain.js. */}}
<script>
window.MonacoEnvironment = window.MonacoEnvironment || { getWorkerUrl: function () {
  return 'data:text/javascript;charset=utf-8,' + encodeURIComponent(
    "self.MonacoEnvironment={baseUrl:'" + location.origin + "/vendor/monaco/'};" +
    "importScripts('" + location.origin + "/vendor/monaco/vs/base/worker/workerMain.js');");
}};
</script>
<script src="/vendor/monaco/vs/loader.js" onerror="window._monacoLoadErr=1"></script>
{{end}}

{{/* Вложения к записи (issue #152) — тот же UI, что и в авто-форме.
     actions.attachments.visible:false (план 181C, #1621) скрывает блок только
     этой managed-формы; attachment endpoint не меняется. */}}
{{if formActionVisible .Form "attachments"}}{{template "ob-attachments" .}}{{end}}

{{template "form-shared-js" .}}

{{/* Стиль активной вкладки. Inline-style на кнопке управляет базовым
     видом, а .active переопределяет цвет/border (выше по специфичности
     не получается без !important — поэтому используем именно класс). */}}
<style>
.managed-tab-btn{padding:8px 14px;border:none;background:none;cursor:pointer;font-size:13px;color:#64748b;border-bottom:2px solid transparent;margin-bottom:-2px;font-family:inherit}
.managed-tab-btn:hover{color:#1a4a80;background:#f5f8ff}
/* text_bold у поля формы: жирное значение (ввод, список, надпись), подпись обычная. */
.ob-text-bold input,.ob-text-bold textarea,.ob-text-bold select,.form-decoration.ob-text-bold{font-weight:700}
.managed-tab-btn.active{color:var(--ob-tab-color,#1a4a80);border-bottom-color:var(--ob-tab-color,#1a4a80);font-weight:600}
/* Мобильная адаптация управляемых форм (этап 45): заголовки вкладок скроллятся
   по горизонтали, поля в одну колонку. ТЧ по умолчанию рендерятся SlickGrid'ом
   (.ob-grid) — у него собственный горизонтальный скролл; .tp-table (режим
   NoGrid и виртуальные ТЧ) скроллятся общим правилом main table из tplHead. */
@media (max-width:820px){
  .managed-tab-headers{overflow-x:auto;flex-wrap:nowrap;-webkit-overflow-scrolling:touch}
  .managed-tab-btn{white-space:nowrap}
  .form-group-box{padding:10px 12px}
  .ob-grid{max-width:100%}
}
</style>

{{/* Запоминание активной вкладки живёт в /static/managed.js. */}}

</main>
</body></html>
{{end}}
`
