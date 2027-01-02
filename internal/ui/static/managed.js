// Runtime управляемых форм. Данные страницы приходят через JSON script tags
// в templates_managed.go; здесь не должно быть Go-template интерполяций.
function obManagedReadJSON(id, fallback) {
  if (typeof obReadJSONScript === 'function') return obReadJSONScript(id, fallback);
  var el = document.getElementById(id);
  if (!el) return fallback;
  try { return JSON.parse(el.textContent || ''); } catch (e) { return fallback; }
}

function obManagedConfig() {
  return obManagedReadJSON('ob-managed-config', {}) || {};
}

function obManagedReady(fn) {
  if (typeof obReady === 'function') return obReady(fn);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', fn);
  else fn();
}

// WeakSet не даёт повторному requestSubmit() снова попасть в асинхронное
// ожидание FileReader и защищает от нескольких отправок, пока чтение ещё идёт.
var obManagedFileSubmitPending = new WeakSet();
var obManagedFileSubmitReentry = new WeakSet();

function obManagedTableReadOnly(tbody) {
  return !!tbody && tbody.getAttribute('data-ob-table-readonly') === '1';
}

function obManagedTableBodies(id, metadataAttr) {
  var matches = [];
  var candidates = document.querySelectorAll ? document.querySelectorAll('tbody[' + metadataAttr + ']') : [];
  for (var i = 0; i < candidates.length; i++) {
    var candidateID = candidates[i].id || (candidates[i].getAttribute && candidates[i].getAttribute('id'));
    if (candidateID === id) matches.push(candidates[i]);
  }
  if (!matches.length) {
    var fallback = document.getElementById(id);
    if (fallback) matches.push(fallback);
  }
  return matches;
}

function obManagedWritableTableBody(id, metadataAttr, elementName) {
  var bodies = obManagedTableBodies(id, metadataAttr);
  var legacyFallback = null;
  for (var i = 0; i < bodies.length; i++) {
    if (obManagedTableReadOnly(bodies[i])) continue;
    if (!elementName) return bodies[i];
    var table = bodies[i].closest && bodies[i].closest('table[data-ob-dom-table]');
    var bodyElement = table && table.getAttribute ? table.getAttribute('data-ob-element') : '';
    if (bodyElement === elementName) return bodies[i];
    // Preserve compatibility with custom/old templates that have no element
    // identity at all, while never choosing another explicitly named view.
    if (!bodyElement && !legacyFallback) legacyFallback = bodies[i];
  }
  return legacyFallback;
}

function obManagedIsReservedVirtualColumnName(name) {
  var normalized = String(name == null ? '' : name).trim().toLowerCase();
  return normalized === 'id' || normalized === '_ord' ||
    normalized === '_obrowclass' || normalized === '_obcellclasses' ||
    normalized === '_form_row_class' || normalized === '_form_cell_classes' ||
    normalized === '__proto__';
}

function obManagedEscapeHTML(value) {
  var entities = {'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'};
  return String(value).replace(/[&<>"']/g, function(ch) { return entities[ch]; });
}

function obManagedVirtualColumnNames(tbody) {
  var raw = tbody && tbody.getAttribute ? tbody.getAttribute('data-tp-virtual-cols') : '';
  if (!raw) return [];
  try {
    var parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    var seen = Object.create(null);
    return parsed.filter(function(name) {
      if (typeof name !== 'string' || name.trim() === '' || obManagedIsReservedVirtualColumnName(name)) return false;
      var key = name.trim().toLowerCase();
      if (seen[key]) return false;
      seen[key] = true;
      return true;
    });
  } catch (e) {
    return [];
  }
}

// obManagedHiddenColumnNames — реквизиты, выведенные из состава колонок формы
// (план 154). Ячейка такого реквизита ОСТАЁТСЯ в строке и лишь прячется
// стилем: спрятанный стилем input браузер отправляет как обычный (не шлёт он
// только disabled), а выброшенная ячейка означала бы затирание реквизита при
// следующей записи — convertManagedTablePartRows подставляет пустое значение
// всему, чего нет в присланной строке.
function obManagedHiddenColumnNames(tbody) {
  var raw = tbody && tbody.getAttribute ? tbody.getAttribute('data-tp-hidden-cols') : '';
  if (!raw) return [];
  try {
    var parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(function(name) { return typeof name === 'string' && name.trim() !== ''; });
  } catch (e) {
    return [];
  }
}

// Shared by the managed-form response renderer and the separate SlickGrid
// runtime below. Keep this outside either IIFE: Slick submit/event sync must
// be able to update the authoritative hidden payload in the real browser
// scope, not only in tests that happen to provide a same-named global.
function obManagedSetTablePartJSON(tpName, rows) {
  var fieldName = 'tp_json.' + tpName;
  var inputs = document.getElementsByName ? document.getElementsByName(fieldName) : [];
  if (!inputs || !inputs.length) {
    var fallback = document.getElementById('tp-json-' + tpName);
    inputs = fallback ? [fallback] : [];
  }
  var value = JSON.stringify(rows || []);
  for (var i = 0; i < inputs.length; i++) {
    // Readonly duplicate placements are display-only and must never become
    // successful form controls, even if an older/custom template rendered
    // a disabled mirror with the canonical name.
    if (!inputs[i].disabled) inputs[i].value = value;
  }
}
window.obManagedSetTablePartJSON = obManagedSetTablePartJSON;

// Keeps the object and per-field arrays stable because SlickGrid formatters and
// editors retain them in closures. Replacing either would leave the visible
// grid on the options embedded at initial render.
function obManagedSyncRefOptionMap(target, source) {
  if (!target || typeof target !== 'object') return target;
  source = source && typeof source === 'object' ? source : {};
  Object.keys(target).forEach(function(field) {
    if (Object.prototype.hasOwnProperty.call(source, field)) return;
    if (Array.isArray(target[field])) target[field].splice(0, target[field].length);
    else delete target[field];
  });
  Object.keys(source).forEach(function(field) {
    var rows = Array.isArray(source[field]) ? source[field] : [];
    if (!Array.isArray(target[field])) {
      target[field] = rows.slice();
      return;
    }
    target[field].splice(0, target[field].length);
    for (var i = 0; i < rows.length; i++) target[field].push(rows[i]);
  });
  return target;
}

// The event response contains a complete option map for every returned table
// part. Apply it before rows: formatters must know a newly assigned UUID when
// SlickGrid invalidates and renders the updated DataView.
function obManagedApplyTablePartRefOptions(next) {
  if (!next || typeof next !== 'object') return;
  window._tpRefOpts = window._tpRefOpts || {};
  Object.keys(next).forEach(function(tpName) {
    var current = window._tpRefOpts[tpName];
    if (!current || typeof current !== 'object') {
      current = {};
      window._tpRefOpts[tpName] = current;
    }
    obManagedSyncRefOptionMap(current, next[tpName]);

    // Compatibility with grids initialized by an older/custom host that did
    // not take its option object from window._tpRefOpts.
    var views = window._obGridViews || [];
    for (var i = 0; i < views.length; i++) {
      if (views[i] && views[i].tpName === tpName && views[i].refOpts && views[i].refOpts !== current) {
        obManagedSyncRefOptionMap(views[i].refOpts, next[tpName]);
      }
    }
    var registered = window._obGrids && window._obGrids[tpName];
    if (registered && registered.refOpts && registered.refOpts !== current) {
      obManagedSyncRefOptionMap(registered.refOpts, next[tpName]);
    }
  });
}
window.obManagedApplyTablePartRefOptions = obManagedApplyTablePartRefOptions;

function obEscapeColumnTitle(text) {
  return String(text == null ? "" : text)
    .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;").replace(/'/g, "&#39;");
}

// obManagedApplyColumnTitles — заголовки колонок с title_from после события
// формы: {путь размещения ТЧ: {реквизит: заголовок}}. Меняется и описание колонки
// (его заново рисует setColumns при перестановке), и уже нарисованная шапка.
function obManagedApplyColumnTitles(titles) {
  if (!titles) return;
  // Все экземпляры сетки табличной части (рядом с редактируемой бывает
  // сводка только для чтения), а не только канонический из _obGrids.
  var views = (window._obGridViews || []).slice();
  var grids = window._obGrids || {};
  Object.keys(grids).forEach(function(tp) {
    if (views.indexOf(grids[tp]) < 0) views.push(grids[tp]);
  });
  views.forEach(function(state) {
    if (!state || !state.grid || !state.div) return;
    var byField = titles[state.div.getAttribute("data-sg-path")];
    if (!byField) return;
    (state.columns || []).forEach(function(col) {
      if (!Object.prototype.hasOwnProperty.call(byField, col.id)) return;
      var title = obEscapeColumnTitle(byField[col.id]);
      if (col.name === title) return;
      col.name = title;
      if (state.grid.updateColumnHeader) state.grid.updateColumnHeader(col.id, title);
    });
  });
}
window.obManagedApplyColumnTitles = obManagedApplyColumnTitles;

// Отправляет текущие form-values + имя элемента/события в /ui/.../form-event,
// получает JSON с новыми значениями и сообщениями от Сообщить(), применяет их.
(function(){
  var cfg = obManagedConfig();
  if (!cfg.url) return;
  var URL = String(cfg.url || '');
  var DOC_ID = cfg.docId == null ? '' : String(cfg.docId);
  var SERVICE_FIELDS = cfg.serviceFields && typeof cfg.serviceFields === 'object' ? cfg.serviceFields : {};
  function serviceField(name){
    var mapped = SERVICE_FIELDS[name];
    return typeof mapped === 'string' && mapped ? mapped : name;
  }
  // Реквизиты формы (attributes с save:false) переживают полную перезагрузку.
  // «Записать» уходит POST'ом с редиректом, страница рисуется заново — и всё,
  // что оператор выбрал в реквизите формы, пропадало (в 1С форма живёт в памяти
  // клиента, и реквизиты запись переживают). Значения кладём в sessionStorage
  // ровно на время перезагрузки: пишем перед отправкой, применяем и СРАЗУ
  // удаляем при следующей загрузке — дольше одной навигации они не живут.
  // BEGIN onebase-form-attr-stash
  var FORM_ATTRS = Array.isArray(cfg.formAttrs) ? cfg.formAttrs : [];
  // An attribute without a placed control still lives for the open form.
  // Carry it through the same FormData/applyValues path as visible attributes;
  // values are client input, never an authorization boundary.
  function ensureFormAttrControls(){
    var form = document.getElementById('main-form');
    if (!form) return;
    var initial = cfg.formAttrValues || {};
    for (var i = 0; i < FORM_ATTRS.length; i++) {
      var name = FORM_ATTRS[i];
      if (form.querySelector('[name="' + (window.CSS && CSS.escape ? CSS.escape(name) : name) + '"]')) continue;
      var input = document.createElement('input');
      input.type = 'hidden';
      input.name = name;
      var value = Object.prototype.hasOwnProperty.call(initial, name) ? initial[name] : '';
      input.value = value == null ? '' : String(value);
      form.appendChild(input);
    }
  }
  obManagedReady(ensureFormAttrControls);
  var ATTR_STASH_KEY = 'ob-form-attrs:' + String(cfg.entity || '');
  // Реквизит бывает нарисован несколькими копиями: копия, скрытая по
  // hidden_when, остаётся в DOM внутри disabled fieldset и не отправляется.
  // Первый контрол с этим name — не обязательно тот, который правил оператор:
  // сохранять надо значение отправляемой копии, иначе после перезагрузки
  // возвращалось старое значение скрытой копии, а видимое поле пустело (#1759).
  function formAttrControls(form, name){
    var key = window.CSS && CSS.escape ? CSS.escape(name) : name;
    return Array.prototype.slice.call(form.querySelectorAll('[name="' + key + '"]'));
  }
  // Значение реквизита, которое уйдёт с формой. Флажки не сохраняются (как и
  // раньше). Нет отправляемой копии или копии расходятся — не сохраняем ничего:
  // восстановить наугад хуже, чем не восстановить.
  function formAttrSubmittedValue(controls){
    var value = null;
    for (var i = 0; i < controls.length; i++) {
      var c = controls[i];
      if (c.type === 'checkbox' || c.disabled || (c.closest && c.closest('fieldset[disabled]'))) continue;
      if (c.type === 'radio' && !c.checked) continue;
      var v = String(c.value == null ? '' : c.value);
      if (value === null) value = v;
      else if (value !== v) return '';
    }
    return value || '';
  }
  function stashFormAttrs(){
    if (!FORM_ATTRS.length) return;
    var form = document.getElementById('main-form');
    if (!form) return;
    var data = {};
    for (var i = 0; i < FORM_ATTRS.length; i++) {
      var v = formAttrSubmittedValue(formAttrControls(form, FORM_ATTRS[i]));
      if (v) data[FORM_ATTRS[i]] = v;
    }
    try {
      if (Object.keys(data).length) sessionStorage.setItem(ATTR_STASH_KEY, JSON.stringify(data));
      else sessionStorage.removeItem(ATTR_STASH_KEY);
    } catch (e) { /* приватный режим — просто не восстановим */ }
  }
  // Восстановленное значение получают все пустые копии реквизита — какая из
  // них видима, решает hidden_when уже после загрузки, и копии должны
  // совпадать. Заполненную сервером копию не трогаем.
  function restoreFormAttrs(){
    if (!FORM_ATTRS.length) return;
    var raw = null;
    try { raw = sessionStorage.getItem(ATTR_STASH_KEY); sessionStorage.removeItem(ATTR_STASH_KEY); } catch (e) { return; }
    if (!raw) return;
    var data;
    try { data = JSON.parse(raw); } catch (e) { return; }
    var form = document.getElementById('main-form');
    if (!form || !data) return;
    Object.keys(data).forEach(function(k){
      if (FORM_ATTRS.indexOf(k) < 0) return;
      var controls = formAttrControls(form, k);
      var radios = controls.filter(function(c){ return c.type === 'radio'; });
      if (radios.length && !radios.some(function(r){ return r.checked; })) applyRadioValue(radios, data[k]);
      controls.forEach(function(c){
        if (c.type === 'radio' || c.type === 'checkbox') return;
        if (!c.value) c.value = data[k];
      });
    });
  }
  // END onebase-form-attr-stash

  window._tpRefOpts = obManagedReadJSON('ob-managed-tp-ref-opts', window._tpRefOpts || {}) || {};
  window._tpEnumLabels = obManagedReadJSON('ob-managed-tp-enum-labels', window._tpEnumLabels || {}) || {};
  window._tpEnumOrder = obManagedReadJSON('ob-managed-tp-enum-order', window._tpEnumOrder || {}) || {};

  function ensureBanner(doc){
    let b = doc.getElementById('ob-fmevt-banner');
    if (b) return b;
    b = doc.createElement('div');
    b.id = 'ob-fmevt-banner';
    b.style.cssText = 'position:fixed;top:14px;right:14px;max-width:380px;z-index:9999;display:flex;flex-direction:column;gap:6px;pointer-events:none';
    doc.body.appendChild(b);
    return b;
  }
  function flash(text, kind, messageID){
    let host = window;
    try {
      const top = window.top || window;
      if (top.obMessagesConfig && top.obMessagesConfig().popup) {
        if (messageID && top.obClaimMessage && !top.obClaimMessage(messageID)) return;
        // A form response can arrive after its tab was hidden.
        // Keep both the toast and its lifetime in the visible shell.
        host = top;
      }
    } catch (e) {}
    const doc = host.document;
    const b = ensureBanner(doc);
    const d = doc.createElement('div');
    const palette = kind === 'err'
      ? 'background:#fee2e2;color:#991b1b;border:1px solid #fecaca'
      : 'background:#d1fae5;color:#065f46;border:1px solid #a7f3d0';
    d.style.cssText = palette + ';padding:8px 28px 8px 12px;border-radius:6px;font-size:12px;box-shadow:0 1px 3px rgba(0,0,0,.08);pointer-events:auto;cursor:copy;position:relative;white-space:pre-wrap;word-break:break-word';
    const msg = doc.createElement('span');
    msg.textContent = text;
    d.appendChild(msg);
    // Клик по тосту — скопировать текст в буфер (удобно для ошибок). Тост не
    // закрывается по клику; для закрытия — крестик.
    d.title = 'Клик — скопировать текст';
    d.onclick = function(){
      try {
        if (host.navigator.clipboard && host.navigator.clipboard.writeText) { host.navigator.clipboard.writeText(text); }
        else { const ta=doc.createElement('textarea'); ta.value=text; doc.body.appendChild(ta); ta.select(); doc.execCommand('copy'); ta.remove(); }
        const prev = d.style.boxShadow; d.style.boxShadow='0 0 0 2px #16a34a';
        host.setTimeout(function(){ d.style.boxShadow=prev; }, 600);
      } catch(e){}
    };
    const x = doc.createElement('span');
    x.textContent = '×';
    x.style.cssText = 'position:absolute;top:4px;right:8px;cursor:pointer;font-weight:700;opacity:.55;font-size:14px;line-height:1';
    x.onclick = function(ev){ ev.stopPropagation(); d.remove(); };
    d.appendChild(x);
    b.appendChild(d);
    // Не больше пяти плашек: новая вытесняет самую старую.
    while (b.children.length > 5) b.removeChild(b.firstChild);
    // Ошибки держим до закрытия крестиком (чтобы успеть прочитать/скопировать);
    // info-сообщения сами исчезают через message_seconds (по умолчанию 5 c).
    if (kind !== 'err') host.setTimeout(() => d.remove(), flashSeconds() * 1000);
  }
  function flashSeconds(){
    const m = document.querySelector ? document.querySelector('meta[name="ob-messages"]') : null;
    const secs = m ? parseInt(m.getAttribute('data-seconds'), 10) : 0;
    return secs > 0 ? secs : 5;
  }
  // Доступно другим скриптам (например, грид-IIFE показывает ошибки настройки).
  window.obFlash = flash;
  // managedRefParts распознаёт только две wire-формы ссылки. Произвольный
  // JSON-объект с похожим полем нельзя молча превращать в ссылку.
  function managedRefParts(v){
    if (!v || typeof v !== 'object' || Array.isArray(v)) return null;
    const own = Object.prototype.hasOwnProperty;
    let id, label;
    if (own.call(v, 'UUID') && (own.call(v, 'Name') || own.call(v, 'Наименование'))) {
      id = v.UUID;
      label = own.call(v, 'Name') ? v.Name : (own.call(v, 'Наименование') ? v.Наименование : '');
    } else if (own.call(v, 'id') && own.call(v, '_label')) {
      id = v.id;
      label = v._label;
    } else {
      return null;
    }
    if (id == null || (typeof id !== 'string' && typeof id !== 'number')) return null;
    if (label == null || (typeof label !== 'string' && typeof label !== 'number')) label = '';
    return {id: String(id), label: String(label)};
  }
  // ensureRefOption добавляет в <select> недостающий <option> для значения,
  // присвоенного обработчиком.
  //
  // Без этого inp.value = val на <select> без такого <option> браузер молча
  // отрабатывает как selectedIndex = -1: поле пустеет, и следующая запись
  // затирает ссылку в базе. А <select> ссылочного реквизита рисуется только
  // первой страницей справочника (50 записей), так что промах — не редкость,
  // а норма для любого живого справочника (#615).
  //
  // Подпись берём из refOptions ответа (сервер догрузил её той же дорогой, что
  // и выбранное значение при отрисовке, — с маской ПДн и проверкой доступа).
  // Если её нет, используем представление из объектной ссылки, затем сам
  // идентификатор: сохранность значения важнее отсутствующей подписи.
  function ensureRefOption(sel, val, rows, fallbackLabel){
    if (!val) return;
    for (let i = 0; i < sel.options.length; i++){
      if (String(sel.options[i].value) === String(val)) return;
    }
    let label = (fallbackLabel != null && fallbackLabel !== '') ? fallbackLabel : val;
    if (rows) {
      for (let i = 0; i < rows.length; i++){
        if (rows[i] && String(rows[i].id) === String(val)) {
          if (rows[i]._label != null && rows[i]._label !== '') label = rows[i]._label;
          break;
        }
      }
    }
    const o = document.createElement('option');
    o.value = val;
    o.textContent = label;
    sel.appendChild(o);
  }
  // BEGIN onebase-ro-apply-values
  // Радиокнопки с одним name — одна группа на всю форму: браузер держит
  // отмеченной одну кнопку, даже если реквизит нарисован двумя
  // переключателями. Отмечаем кнопку той копии, которая сейчас отправляется,
  // то есть не внутри disabled fieldset скрытой копии. Ответ события
  // применяет состояния элементов раньше значений, поэтому копию, которую он
  // показал, эта проверка уже видит отправляемой (#1759).
  // Отправится ли контрол с формой: не disabled сам (readonly_when отключает
  // input) и не лежит в disabled fieldset (копия, скрытая по hidden_when).
  function controlSubmittable(c){
    return !c.disabled && !(c.closest && c.closest('fieldset[disabled]'));
  }
  // Отмечается кнопка, которая уйдёт с формой. Видимая, но readonly копия
  // переключателя не отправляется: отметь её — и у реквизита не останется
  // отправляемой отмеченной кнопки, запись потеряет значение (#1759, круг 5).
  // Отправляемой кнопки с этим value нет — отмечается первая, только для показа.
  function applyRadioValue(radios, v){
    var val = (v === null || v === undefined) ? '' : String(v);
    var target = null;
    radios.forEach(function(r){
      if (!target && r.value === val && controlSubmittable(r)) target = r;
    });
    radios.forEach(function(r){
      if (!target && r.value === val) target = r;
    });
    radios.forEach(function(r){ r.checked = (r === target); });
  }
  // Track actual input/change events separately from values repainted by a
  // server response. A hidden copy can already differ from the submitted copy
  // before a request; that difference is not a concurrent edit.
  var controlEditRevisions = new WeakMap();
  function captureFormControlState(form){
    var state = new Map();
    Array.prototype.forEach.call(form.querySelectorAll('[name]'), function(inp){
      state.set(inp, {
        value: inp.value,
        revision: controlEditRevisions.get(inp) || 0,
        editable: controlSubmittable(inp) && !inp.readOnly && inp.type !== 'hidden'
      });
    });
    return state;
  }
  // Preserve a real edit made after this event's snapshot when the server
  // echoes the submitted value. Apply it to every copy, including the copy
  // which applyElementStates has just made visible/submittable.
  function applyValues(values, refOptions, sent, controlState){
    if (!values) return;
    const form = document.getElementById('main-form');
    if (!form) return;
    Object.keys(values).forEach(function(k){
      const v = values[k];
      const key = window.CSS && CSS.escape ? CSS.escape(k) : k;
      // Пропускаем файловые поля: не подставляем содержимое в поле пути
      const fc = form.querySelector('[data-ob-file-content-for="' + key + '"]');
      if (fc) return;
      // Реквизит бывает на форме не один раз: копия, скрытая по hidden_when,
      // остаётся в DOM (disabled fieldset) рядом с видимой, а после смены
      // видимости отправляется уже она. Поэтому, как и у табличных частей
      // (applyTableParts), значение получают ВСЕ представления реквизита:
      // иначе ответ доходил только до первого контрола, и видимая копия
      // отправляла старое значение обратно (#1759).
      const controls = Array.prototype.slice.call(form.querySelectorAll('[name="' + key + '"]'));
      var newerInput = null;
      if (sent && controlState) {
        controls.forEach(function(inp){
          var before = controlState.get(inp);
          var revision = controlEditRevisions.get(inp) || 0;
          if (before && before.editable && inp.type !== 'radio' && inp.type !== 'checkbox' &&
              revision > before.revision && inp.value !== before.value &&
              (!newerInput || revision > newerInput.revision)) {
            newerInput = {value: inp.value, revision: revision};
          }
        });
      }
      const radios = controls.filter(function(c){ return c.type === 'radio'; });
      if (radios.length) applyRadioValue(radios, v);
      controls.forEach(function(inp){
        // value радиокнопки — её вариант, а не значение реквизита: запись в
        // него ломала бы переключатель. Отметку выставил applyRadioValue.
        if (inp.type === 'radio') return;
        if (inp.type === 'checkbox') {
          inp.checked = v === true || v === 'true' || v === 1;
          return;
        }
        var ref = managedRefParts(v);
        var val;
        if (ref) {
          // У select видна подпись option, но value остаётся UUID и именно он
          // отправляется обратно. Обычному текстовому полю нужна подпись; hidden
          // хранит идентификатор и не должен подменять его именем.
          val = (inp.tagName === 'SELECT' || inp.type === 'hidden') ? ref.id : (ref.label || ref.id);
        } else {
          val = (v === null || v === undefined) ? '' : String(v);
        }
        // Сервер сериализует дату как «2026-08-04T00:00:00» (формат datetime-local).
        // Для <input type="date"> это невалидное значение: браузер молча очищает
        // поле — дата на форме пропадала после первого же события, а следующая
        // запись затирала её в базе.
        if (inp.type === 'date' && val.indexOf('T') > 0) val = val.slice(0, val.indexOf('T'));
        if (newerInput && sent.has(k) && sent.get(k) === val) {
          val = newerInput.value;
          if (inp.value === val) return; // Keep the active editor/caret intact.
        }
        if (inp.tagName === 'SELECT') ensureRefOption(inp, val, refOptions && refOptions[k], ref && ref.label);
        // Зеркало значения (план 181C/#1672) — скрытый input с тем же name:
        // у запертого select-поля отправляется оно, и этот же проход держит
        // его синхронным с select при каждом применении значения.
        if (inp.classList && inp.classList.contains('code-field') && inp._obSetCodeValue) {
          inp._obSetCodeValue(val);
        } else {
          inp.value = val;
        }
        if (inp.type === 'hidden' && typeof window.obSetImageField === 'function' && inp.closest('.img-field')) {
          window.obSetImageField(inp.closest('.img-field'), val);
        }
      });
    });
    if (typeof refreshPictureBindings === 'function') refreshPictureBindings(form, values);
    // A form handler may change a choice_filter source without dispatching a
    // native change event. Re-scan fingerprints after the whole response has
    // been applied, so dependants see the final source and selected values.
    if (typeof window.obRefreshChoiceFilters === 'function') {
      window.obRefreshChoiceFilters();
    }
  }
  // END onebase-ro-apply-values
  // BEGIN onebase-picture-bind
  // refreshPictureBindings — ПолеКартинки с data_path: идентификатор вложения в
  // скрытом поле → картинка и ссылка «открыть в полном размере». Подставляется
  // только UUID: чужой адрес или javascript: в src/href не попадает.
  function refreshPictureBindings(form, values){
    if (!form) return;
    var esc = function(s){ return (window.CSS && CSS.escape) ? CSS.escape(s) : s; };
    var bindings = new Map();
    form.querySelectorAll('input[data-ob-picture-for]').forEach(function(inp){
      var name = inp.getAttribute('data-ob-picture-for');
      var field = inp.getAttribute('data-ob-picture-field');
      if (field) {
        var binding = bindings.get(field);
        if (!binding) {
          // Only the checked radio represents the group's value.
          var controls = Array.prototype.filter.call(form.querySelectorAll('[name="' + esc(field) + '"]'), function(c){
            return c.type !== 'radio' || c.checked;
          });
          var editors = controls.filter(function(c){ return c.getAttribute('data-ob-picture-for') === null; });
          var editor = editors.find(controlSubmittable);
          // Disabled editors still receive applyValues, but cannot carry the
          // value on submit. Prefer the successful editor (and its newer typing),
          // then an existing carrier when this is only a partial response.
          var source = editor || editors[0] || controls.find(controlSubmittable) || inp;
          var value = source.value;
          if (!editors.length && values && Object.prototype.hasOwnProperty.call(values, field)) {
            value = values[field] == null ? '' : String(values[field]);
          }
          binding = {value: value, carrier: !!editor};
          bindings.set(field, binding);
        }
        inp.value = binding.value;
        // Re-elect on every response: showing the editor retires the fallback,
        // hiding it promotes exactly one successful preview. Never enable a
        // disabled business control or a preview inside a disabled fieldset.
        inp.removeAttribute('name');
        if (!binding.carrier && controlSubmittable(inp)) {
          inp.setAttribute('name', field);
          binding.carrier = true;
        }
      }
      var id = String(inp.value || '').trim().toLowerCase();
      var ok = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(id) &&
        id !== '00000000-0000-0000-0000-000000000000';
      var url = ok ? '/ui/attachments/' + id + '/download' : '';
      var link = form.querySelector('[data-ob-picture-link="' + esc(name) + '"]');
      var empty = form.querySelector('[data-ob-picture-empty="' + esc(name) + '"]');
      if (link) {
        if (ok) {
          link.setAttribute('href', url);
          var img = link.querySelector('img');
          if (img && img.getAttribute('src') !== url) img.setAttribute('src', url);
        }
        link.hidden = !ok;
      }
      if (empty) empty.hidden = ok;
    });
  }
  // END onebase-picture-bind
  // applyChoiceList — заполняет <select> элемента ПолеСписка динамическим списком
  // значений из ответа НачалоВыбора (choiceList). Текущее значение сохраняется,
  // если присутствует в новом списке.
  function applyChoiceList(elName, list){
    if (!elName || !list) return;
    const sel = document.querySelector('select[data-el="' + (window.CSS && CSS.escape ? CSS.escape(elName) : elName) + '"]');
    if (!sel) return;
    const cur = sel.value;
    const curText = sel.selectedIndex >= 0 && sel.options[sel.selectedIndex] ? sel.options[sel.selectedIndex].textContent : cur;
    while (sel.options.length) sel.remove(0);
    const o0 = document.createElement('option'); o0.value = ''; o0.textContent = '— выбрать —'; sel.appendChild(o0);
    let kept = cur === '';
    for (let i = 0; i < list.length; i++){
      const o = document.createElement('option');
      o.value = list[i].value;
      o.textContent = (list[i].label != null && list[i].label !== '') ? list[i].label : list[i].value;
      if (String(list[i].value) === String(cur)) { o.selected = true; kept = true; }
      sel.appendChild(o);
    }
    // Значения нет в новом списке — оставляем его выбранным, как 1С: иначе
    // открытие списка без выбора молча стирало бы сохранённое значение.
    if (!kept) {
      const o = document.createElement('option');
      o.value = cur; o.textContent = curText || cur; o.selected = true;
      sel.appendChild(o);
    }
  }
  // obStartListChoice — событие НачалоВыбора для ПолеСписка: на фокусе элемента
  // обработчик формы формирует список значений (ДобавитьЗначениеСписка), ответ
  // приходит в choiceList и применяется applyChoiceList. Флаг busy защищает от
  // повторных одновременных запросов по одному элементу.
  window.obStartListChoice = function(elName){
    window._obListChoiceBusy = window._obListChoiceBusy || {};
    if (!elName || window._obListChoiceBusy[elName] || !window.obFire) return;
    window._obListChoiceBusy[elName] = true;
    Promise.resolve(window.obFire(elName, 'НачалоВыбора')).catch(function(){}).then(function(){
      window._obListChoiceBusy[elName] = false;
    });
  };
  function obFormRowClass(row) {
    return row && row._form_row_class ? String(row._form_row_class) : '';
  }
  function obFormCellClass(row, field) {
    var cc = row && row._form_cell_classes;
    if (!cc || !field) return '';
    if (cc[field]) return String(cc[field]);
    var want = String(field).toLowerCase();
    for (var k in cc) {
      if (Object.prototype.hasOwnProperty.call(cc, k) && String(k).toLowerCase() === want) {
        return cc[k] ? String(cc[k]) : '';
      }
    }
    return '';
  }
  function applyFormConditionalCSS(css) {
    var id = 'ob-form-conditional-runtime-css';
    var el = document.getElementById(id);
    if (!el) {
      el = document.createElement('style');
      el.id = id;
      document.head.appendChild(el);
    }
    el.textContent = css || '';
  }
  window.applyFormConditionalCSS = applyFormConditionalCSS;
  // applyElementStates — доступность элементов по условиям readonly_when /
  // hidden_when, пересчитанным сервером ПОСЛЕ обработчика. Без этого запрет,
  // зависящий от состояния объекта, появлялся бы только после перезагрузки:
  // команда «Принять» замораживает реквизиты сразу, а форма продолжала бы
  // показывать их редактируемыми. В картах приходит и false — условие могло
  // перестать выполняться, и запрет нужно снять.
  //
  // Ключ карты — путь размещения элемента в дереве формы, он же атрибут
  // data-ob-el-path рядом с человекомочитаемым data-ob-el. Имя ключом быть
  // не может: оно бывает пустым (Надписи) и повторяющимся (ТЧ размещена
  // дважды), и безымянный потомок условного контейнера попадал в общий ключ,
  // по которому находился первый попавшийся безымянный элемент (#1543).
  //
  // Обратный ход есть не у всего: элемент, скрытый ещё серверной отрисовкой, в
  // DOM отсутствует, якорь data-ob-el-path не находится, и hidden=false для
  // него — пустая операция. Снова показать такой элемент может только
  // перезагрузка страницы; скрыть уже отрисованный — можно.
  //
  // Клиент НИЧЕГО не выводит сам. Условие на контейнере каскадит на потомков,
  // но считает каскад сервер: в карте лежит готовое состояние каждого
  // затронутого элемента, а здесь оно только применяется к контролам этого
  // элемента и никого больше (#1184). Разбирать дерево тут нельзя: клиент не
  // знает ни статического readonly потомка, ни права на запись, и обход
  // потомков скопом отпирал бы при ложном условии поле, которое сервер
  // отрисовал нередактируемым навсегда.
  // BEGIN onebase-ro-apply-states
  function applyElementStates(st) {
    if (!st) return;
    var byPath = function (path) {
      return document.querySelector('[data-ob-el-path="' + (window.CSS && CSS.escape ? CSS.escape(path) : path) + '"]');
    };
    var hidden = st.hidden || {};
    Object.keys(hidden).forEach(function (path) {
      var el = byPath(path);
      if (!el) {
        // Страница набора СтраницыФормы своего якоря не имеет — её якорь
        // стоит на кнопке закладки.
        obManagedSetPageHidden(path, !!hidden[path]);
        return;
      }
      // Some managed elements keep their layout only in an inline display
      // declaration (checkbox and command bar use flex). Remember that value
      // before the first state update instead of erasing it on hidden=false.
      if (!Object.prototype.hasOwnProperty.call(el, '_obDisplay')) {
        var d = el.style.display || '';
        // Элемент с hidden_when рендерится сервером с display:none, но его
        // натуральное состояние — видимый (''). Не запоминаем 'none' как
        // значение для восстановления, иначе поле останется скрытым навсегда.
        el._obDisplay = d === 'none' ? '' : d;
      }
      el.style.display = hidden[path] ? 'none' : el._obDisplay;
      // A hidden control must not be submitted or participate in native
      // required validation. The server renders the same disabled fieldset
      // for the initial state; update it when hidden_when changes.
      if (el.getAttribute('data-ob-control-fieldset') === '1') el.disabled = !!hidden[path];
    });
    var ro = st.readonly || {};
    // Свой ли это редактирующий контрол: ближайший якорь элемента формы — сам
    // el. У контрола вложенного элемента якорь ближе, и его состояние приедет
    // отдельной строкой карты. Навигацию (переход к выбранной ссылке, вкладки)
    // сервер намеренно оставляет доступной при readonly; шаблон помечает её,
    // чтобы обработка события сохранила ту же классификацию. Содержимое
    // табличной части обрабатываем отдельно только по явному разрешению сервера.
    var ownControl = function (el, node) {
      if (node.closest('[data-ob-tp]')) return false;
      if (node.dataset && node.dataset.obReadonlyNavigation === '1') return false;
      return node.closest('[data-ob-el]') === el;
    };
    Object.keys(ro).forEach(function (path) {
      var el = byPath(path);
      if (!el) return;
      var on = !!ro[path];
      // Сервер выдаёт этот якорь только при наличии права записи и
      // отсутствии постоянного запрета. Команды формы имеют свои условия.
      if (el.dataset && el.dataset.obRowLock != null) {
        el.dataset.obRowLock = on ? '1' : '0';
        el.querySelectorAll('tbody[data-ob-row-toggle]').forEach(function (body) {
          body.dataset.obTableReadonly = on ? '1' : '0';
          var table = body.closest('[data-ob-dom-table]');
          if (table) table.dataset.obReadonly = on ? '1' : '0';
        });
        el.querySelectorAll('button[data-ob-row-action], tbody input, tbody select, tbody [data-ob-ref-picker], tbody .del-btn, input[name^="tp_present."], input[name^="tp_json."]').forEach(function (control) {
          control.disabled = on;
        });
        el.querySelectorAll('[data-sg-tp], [data-ob-dom-table], [data-ob-dom-table] [data-ob-remove-row]').forEach(function (node) {
          if (on) {
            node.removeAttribute('title');
            node.removeAttribute('aria-keyshortcuts');
          } else {
            var del = node.hasAttribute('data-ob-remove-row');
            node.title = del ? 'Delete' : 'Insert; F9; Delete; Ctrl+↑/↓';
            node.setAttribute('aria-keyshortcuts', del ? 'Delete' : 'Insert F9 Delete Control+ArrowUp Control+ArrowDown');
          }
        });
        var host = el.querySelector('[data-sg-tp]');
        if (host) {
          host.dataset.sgRo = on ? '1' : '0';
          var view = host._obGridState;
          if (view && view.readOnly !== on) {
            view.readOnly = on;
            if (on && view.cancelRowActivation) view.cancelRowActivation();
            view.grid.setOptions({editable: !on});
            window._obGrids[view.tpName] = window._obGridViews.find(function (v) {
              return v.tpName === view.tpName && !v.readOnly;
            }) || view;
          }
        }
        return;
      }
      // Сам элемент может быть кнопкой (kind: Кнопка) — тогда управляем им же.
      if (el.tagName === 'BUTTON') { el.disabled = on; return; }
      // input/textarea оставляем видимыми и выделяемыми (readonly), select и
      // кнопку подбора гасим (disabled) — как это делает серверный рендер.
      // Зеркало значения (план 181C/#1672): select под запретом браузер не
      // отправляет, поэтому успешным делаем зеркало — и только на время
      // запрета; при разблокировке значение снова возит сам select.
      var roMirror = null;
      el.querySelectorAll('input, textarea').forEach(function (inp) {
        if (!ownControl(el, inp)) return;
        if (inp.dataset && inp.dataset.obRoMirror === '1') {
          inp.disabled = !on;
          roMirror = inp;
          return;
        }
        // Hidden presence-marker distinguishes an unchecked checkbox from a
        // checkbox absent from the submitted form. It must be successful only
        // while the checkbox itself is editable; otherwise marker-without-value
        // would silently clear a checked value on the next submit.
        var checkboxPresence = inp.dataset && inp.dataset.obCheckboxPresence === '1';
        if (inp.type === 'checkbox' || inp.type === 'radio' || checkboxPresence) inp.disabled = on;
        else inp.readOnly = on;
      });
      // Кнопка «Открыть карточку» из гашения исключена: сервер под $ro рисует её
      // БЕЗ disabled намеренно (templates_managed.go:94) — посмотреть связанный
      // объект не значит его править, и на нередактируемом поле переход нужен
      // чаще всего. Гася её скопом, клиент расходился с той же страницей,
      // отрисованной сервером. Предел тот же, что у скрытых элементов выше:
      // при $ro и пустом значении сервер кнопку не рисует вовсе, и показать её
      // клиент не может — вернуть её способна только перезагрузка страницы.
      el.querySelectorAll('select, button:not([data-ob-ref-current])').forEach(function (n) {
        if (!ownControl(el, n)) return;
        n.disabled = on;
        // Пустой пункт подписан по доступности на момент отрисовки — после
        // смены запрета подпись обязана смениться вместе с ним.
        if (n.tagName === 'SELECT' && typeof window.obSyncEmptyOption === 'function') window.obSyncEmptyOption(n);
        if (n.tagName === 'SELECT' && roMirror) roMirror.value = n.value || '';
      });
    });
  }
  window.applyElementStates = applyElementStates;
  // END onebase-ro-apply-states
  // Перерисовка табчастей по ответу сервера. tbody у нас имеет
  // id=mtp-body-<TP> и атрибут data-tp-fields="name|type[:Ref],name|type,..."
  // где field-meta использовалось для определения типа input при первичном рендере;
  // тот же формат используется тут для повторного создания строк.
  // Keep every representation of the same entity table part in sync. A
  // managed form may place one TP more than once (for example, a readonly
  // summary and an editable grid), so getElementById alone is not sufficient.
  function applyTableParts(tps){
    if (!tps) return;
    Object.keys(tps).forEach(function(tpName){
      window.obManagedSetTablePartJSON(tpName, tps[tpName] || []);
      const tableBodies = obManagedTableBodies('tp-body-' + tpName, 'data-tp-fields');
      if (!tableBodies.length) return;
      tableBodies.forEach(function(tbody){
      const fieldsMeta = (tbody.getAttribute('data-tp-fields') || '').split(',').map(function(s){
        const idx = s.indexOf('|');
        if (idx < 0) return { name: s, type: 'string', ref: '' };
        const name = s.slice(0, idx);
        const rest = s.slice(idx + 1);
        const refIdx = rest.indexOf(':');
        if (refIdx >= 0) return { name: name, type: rest.slice(0, refIdx), ref: rest.slice(refIdx + 1) };
        return { name: name, type: rest, ref: '' };
      });
      const virtualNames = obManagedVirtualColumnNames(tbody);
      const hiddenNames = obManagedHiddenColumnNames(tbody);
      const rows = tps[tpName] || [];
      const refOpts = (window._tpRefOpts && window._tpRefOpts[tpName]) || {};
      const refMeta = (obTPRefMeta()[tpName]) || {};
      var choices={};try{choices=JSON.parse(tbody.getAttribute('data-tp-choice')||'{}')||{};}catch(e){}
      const tpEnumLabels = (window._tpEnumLabels && window._tpEnumLabels[tpName]) || {};
      const tpEnumOrder = (window._tpEnumOrder && window._tpEnumOrder[tpName]) || {};
      const hasCmd = tbody.getAttribute('data-tp-cmd') === '1';
      const readOnly = obManagedTableReadOnly(tbody);
      const toggle = tbody.getAttribute('data-ob-row-toggle') === '1';
      const domTable = tbody.closest && tbody.closest('table[data-ob-dom-table]');
      const domWritable = !!(domTable && domTable.getAttribute('data-ob-readonly') === '0');
      const focused = domTable && document.activeElement && domTable.contains(document.activeElement);
      const focusedRow = focused && document.activeElement.closest ? document.activeElement.closest('tr') : null;
      const restoreRow = focusedRow || (domTable && domTable._obCurrentRow && domTable.contains(domTable._obCurrentRow) ? domTable._obCurrentRow : null);
      const restoreIndex = restoreRow ? restoreRow.sectionRowIndex : -1;
      const focusedName = focused && document.activeElement.getAttribute ? (document.activeElement.getAttribute('name') || '') : '';
      const namePrefix = 'tp.' + tpName + '.';
      var restoreField = '';
      if (focusedName.indexOf(namePrefix) === 0) {
        const rest = focusedName.slice(namePrefix.length);
        const dot = rest.indexOf('.');
        if (dot >= 0) restoreField = rest.slice(dot + 1);
      }
      if (domTable) domTable._obCurrentRow = null;
      tbody.innerHTML = '';
      rows.forEach(function(row, idx){
        const tr = document.createElement('tr');
        tr.className = obFormRowClass(row);
        if (hasCmd) {
          const tdSel = document.createElement('td');
          tdSel.style.textAlign = 'center';
          const cbSel = document.createElement('input');
          cbSel.type = 'checkbox'; cbSel.className = '_tp-sel';
          cbSel.disabled = readOnly;
          tdSel.appendChild(cbSel);
          tr.appendChild(tdSel);
        }
        fieldsMeta.forEach(function(f){
          const td = document.createElement('td');
          td.className = obFormCellClass(row, f.name);
          if (hiddenNames.indexOf(f.name) >= 0) td.style.display = 'none';
          const v = row[f.name];
          const isRef = f.type === 'reference' || f.type.indexOf('reference') === 0;
          const isEnum = f.type === 'enum' || f.type.indexOf('enum') === 0;
          if (isRef && (refOpts[f.name] || choices[f.name])) {
            const sel = document.createElement('select');
            sel.name = 'tp.' + tpName + '.' + idx + '.' + f.name;
            var choice=choices[f.name];
            const meta = refMeta[f.name];
            if (meta && meta.filter) sel.setAttribute('data-ref-filter', meta.filter);
            if(choice) {sel.setAttribute('data-ref-choice-context',choice);sel.setAttribute('data-ref-row-id',String(idx));sel.setAttribute('data-ref-entity',f.ref.split(':').pop());}
            const empty = document.createElement('option');
            empty.value = ''; empty.textContent = '— выбрать —';
            sel.appendChild(empty);
            // v приходит сериализованным как UUID-string (serializeTablePartRows),
            // но на всякий случай учитываем и legacy-формат с GetRefUUID-методом.
            const cur = (v && typeof v === 'object' && v.GetRefUUID) ? v.GetRefUUID() : (v == null ? '' : String(v));
            (refOpts[f.name] || []).forEach(function(opt){
              if(choice && String(opt.id)!==cur)return;
              const o = document.createElement('option');
              o.value = opt.id;
              o.textContent = opt._label;
              if (opt['\u0000ref_style']) o.setAttribute('style', opt['\u0000ref_style']);
              if (String(opt.id) === cur) o.selected = true;
              sel.appendChild(o);
            });
            sel.disabled = readOnly;
            const wrapper = document.createElement('div');
            wrapper.style.cssText = 'display:flex;gap:4px;align-items:center';
            sel.setAttribute('data-ref-entity', f.ref.split(':').pop());
            if (meta && meta.allowCreate) sel.setAttribute('data-ref-allow-create', '1');
            wrapper.appendChild(sel);
            const pickBtn = document.createElement('button');
            pickBtn.type = 'button';
            pickBtn.textContent = '...';
            pickBtn.title = 'Выбрать из списка';
            pickBtn.disabled = readOnly;
            pickBtn.setAttribute('data-ob-ref-picker', 'closest');
            pickBtn.style.cssText = 'padding:4px 8px;border:1px solid #e2e8f0;border-radius:5px;background:#f8fafc;cursor:pointer;font-size:12px;flex-shrink:0';
            wrapper.appendChild(pickBtn);
            if (tbody.getAttribute('data-tp-hide-ref-card') !== '1') {
              const openBtn = document.createElement('button');
              openBtn.type = 'button';
              openBtn.textContent = '🔍';
              openBtn.title = 'Открыть карточку';
              openBtn.setAttribute('data-ob-ref-current', 'closest');
              openBtn.setAttribute('data-ob-readonly-navigation', '1');
              openBtn.style.cssText = 'padding:4px 7px;border:1px solid #e2e8f0;border-radius:5px;background:#f8fafc;cursor:pointer;font-size:12px;flex-shrink:0';
              wrapper.appendChild(openBtn);
            }
            td.appendChild(wrapper);
          } else if (isEnum && tpEnumLabels[f.name]) {
            const enumLabMap = tpEnumLabels[f.name];
            const sel = document.createElement('select');
            sel.name = 'tp.' + tpName + '.' + idx + '.' + f.name;
            const cur = (v == null ? '' : String(v));
            // Пустой пункт обязателен: без него у строки с незаполненным
            // перечислением браузер показывал ПЕРВОЕ значение, и следующая
            // запись формы подставляла его вместо пустого (#1010).
            const enumEmpty = document.createElement('option');
            enumEmpty.value = '';
            enumEmpty.textContent = '— выбрать —';
            sel.appendChild(enumEmpty);
            // Используем _tpEnumOrder для правильного порядка значений (порядок
            // объявления values:), а не алфавитный Object.keys(enumLabMap).
            const orderedVals = (tpEnumOrder[f.name] && tpEnumOrder[f.name].length > 0)
              ? tpEnumOrder[f.name] : Object.keys(enumLabMap);
            let curFound = false;
            orderedVals.forEach(function(val){
              const o = document.createElement('option');
              o.value = val;
              o.textContent = enumLabMap[val] !== undefined ? enumLabMap[val] : val;
              if (val === cur) { o.selected = true; curFound = true; }
              sel.appendChild(o);
            });
            // Значение записано, но в перечислении его больше нет: показываем
            // как есть — молча подменять данные списком нельзя.
            if (cur !== '' && !curFound) {
              const stale = document.createElement('option');
              stale.value = cur;
              stale.textContent = '⚠ ' + cur;
              stale.style.color = '#dc2626';
              stale.selected = true;
              sel.appendChild(stale);
            }
            sel.disabled = readOnly;
            td.appendChild(sel);
          } else if (f.type === 'bool') {
            // Флажок, а не текстовое поле: значение из базы приезжает как
            // true/1, а сохранение признаёт истиной только «true» (#1010).
            const cb = document.createElement('input');
            cb.type = 'checkbox';
            cb.value = 'true';
            cb.name = 'tp.' + tpName + '.' + idx + '.' + f.name;
            cb.checked = (v === true || v === 1 || v === '1' || v === 'true');
            cb.disabled = readOnly;
            td.appendChild(cb);
          } else {
            const inp = document.createElement('input');
            inp.name = 'tp.' + tpName + '.' + idx + '.' + f.name;
            if (isRef) {
              inp.type = 'text';
              inp.placeholder = 'UUID';
              inp.value = (v && typeof v === 'object' && v.GetRefUUID) ? v.GetRefUUID() : (v == null ? '' : String(v));
            } else if (f.type === 'number') {
              inp.type = 'number';
              inp.step = 'any';
              inp.value = (v == null ? '' : v);
            } else if (f.type === 'date') {
              // Как при первичной отрисовке: иначе после первого же события
              // формы дата снова становилась сырым текстом. Только для
              // чтения — текст «19.10.2026 09:15:30», иначе поле даты.
              if (readOnly && !toggle) {
                inp.type = 'text';
                inp.value = window.obManagedDateText(v);
                inp.setAttribute('data-ob-date-text', '');
              } else {
                inp.type = 'datetime-local';
                inp.step = '1';
                inp.value = window.obManagedDateInputValue(v);
              }
            } else {
              inp.type = 'text';
              inp.value = (v == null ? '' : v);
            }
            inp.disabled = readOnly;
            td.appendChild(inp);
          }
          tr.appendChild(td);
        });
        virtualNames.forEach(function(name){
          const td = document.createElement('td');
          td.setAttribute('data-ob-virtual-col', name);
          const value = Object.prototype.hasOwnProperty.call(row, name) ? row[name] : '';
          td.textContent = value == null ? '' : String(value);
          tr.appendChild(td);
        });
        if (!readOnly || toggle) {
          const tdDel = document.createElement('td');
          tdDel.setAttribute('data-ob-row-action', '');
          const btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'del-btn';
          btn.textContent = '×';
          btn.disabled = readOnly;
          if (domWritable || toggle) btn.setAttribute('data-ob-remove-row', '');
          if (domWritable) {
            btn.title = 'Delete';
            btn.setAttribute('aria-keyshortcuts', 'Delete');
          }
          tdDel.appendChild(btn);
          tr.appendChild(tdDel);
        }
        tbody.appendChild(tr);
        if (domTable && window.obDOMPrepareRow) window.obDOMPrepareRow(domTable, tr);
      });
      if (domTable && tbody.rows.length) {
        const rowIndex = restoreIndex >= 0 ? Math.min(restoreIndex, tbody.rows.length - 1) : 0;
        const row = tbody.rows[rowIndex];
        if (focused && window.obDOMSetCurrentRow) {
          window.obDOMSetCurrentRow(domTable, row, false);
          var focusTarget = null;
          if (restoreField) {
            const controls = row.querySelectorAll('[name]');
            for (var controlIndex = 0; controlIndex < controls.length; controlIndex++) {
              const name = controls[controlIndex].getAttribute('name') || '';
              const rest = name.indexOf(namePrefix) === 0 ? name.slice(namePrefix.length) : '';
              const dot = rest.indexOf('.');
              if (dot >= 0 && rest.slice(dot + 1) === restoreField) { focusTarget = controls[controlIndex]; break; }
            }
          }
          if (focusTarget && !focusTarget.disabled && focusTarget.focus) focusTarget.focus();
          else if (row.focus) row.focus();
        } else {
          row.setAttribute('tabindex', '0');
        }
      }
      if (domTable && window.obDOMReindex) window.obDOMReindex(domTable);
      });
    });
  }

  // Экспортируем в window, чтобы grid-aware обёртка (план 48) могла
  // переопределить applyTableParts и обновлять SlickGrid после round-trip.
  // obFire ниже зовёт именно window.applyTableParts — так обёртка попадает
  // в цепочку, а не остаётся мёртвым кодом.
  window.applyTableParts = applyTableParts;

  // applyFormTables(vts) — перерисовка ValueTable (формовых атрибутов-таблиц) по
  // ответу сервера (formTables). Зеркалит applyTableParts, но для tbody
  // id=vt-body-<name>: имена инпутов vt.<name>.<idx>.<field>, типы берутся из
  // data-vt-fields ("name|TypeRef,..."). Нужна, чтобы VT обновлялась после
  // round-trip-события (ПриИзменении и т.п.) — раньше сервер слал formTables, но
  // клиент их игнорировал, и таблица «застывала».
  function applyFormTables(vts){
    if (!vts) return;
    Object.keys(vts).forEach(function(vtName){
      var tableBodies = obManagedTableBodies('vt-body-' + vtName, 'data-vt-fields');
      if (!tableBodies.length) return;
      tableBodies.forEach(function(tbody){
      var fieldsMeta = (tbody.getAttribute('data-vt-fields') || '').split(',').map(function(s){
        var idx = s.indexOf('|');
        if (idx < 0) return { name: s, type: 'string' };
        return { name: s.slice(0, idx), type: (s.slice(idx + 1) || 'string').toLowerCase() };
      });
      var rows = vts[vtName] || [];
      var readOnly = obManagedTableReadOnly(tbody);
      var toggle = tbody.getAttribute('data-ob-row-toggle') === '1';
      tbody.innerHTML = '';
      rows.forEach(function(row, idx){
        var tr = document.createElement('tr');
        tr.className = obFormRowClass(row);
        fieldsMeta.forEach(function(f){
          var td = document.createElement('td');
          td.className = obFormCellClass(row, f.name);
          var v = row[f.name];
          var inp = document.createElement('input');
          inp.name = 'vt.' + vtName + '.' + idx + '.' + f.name;
          if (f.type === 'number') {
            inp.type = 'number'; inp.step = 'any';
            inp.setAttribute('data-vt-num', f.name);
            inp.value = (v == null ? '' : v);
          } else if (f.type === 'bool') {
            inp.type = 'checkbox'; inp.value = 'true';
            if (String(v) === 'true') inp.checked = true;
            inp.disabled = readOnly;
          } else {
            inp.type = 'text';
            inp.value = (v == null ? '' : v);
          }
          inp.disabled = readOnly;
          td.appendChild(inp);
          tr.appendChild(td);
        });
        if (!readOnly || toggle) {
          var tdDel = document.createElement('td');
          tdDel.setAttribute('data-ob-row-action', '');
          var btn = document.createElement('button');
          btn.type = 'button'; btn.className = 'del-btn'; btn.textContent = '×';
          btn.disabled = readOnly;
          btn.setAttribute('data-ob-remove-row', '');
          tdDel.appendChild(btn);
          tr.appendChild(tdDel);
        }
        tbody.appendChild(tr);
      });
      });
    });
  }
  window.applyFormTables = applyFormTables;

  function beginFileRead(contentEl) {
    const previous = contentEl._obFileReadState;
    if (previous && typeof previous.settle === 'function') previous.settle();
    let resolvePending;
    let settled = false;
    const state = {
      token: previous ? previous.token + 1 : 1,
      loading: true,
      error: null,
      pending: new Promise(function(resolve){ resolvePending = resolve; }),
      settle: function(){
        if (settled) return;
        settled = true;
        resolvePending();
      }
    };
    contentEl._obFileReadState = state;
    return state;
  }

  function finishFileRead(contentEl, state, error) {
    if (contentEl._obFileReadState === state) {
      state.loading = false;
      state.error = error || null;
    }
    state.settle();
  }

  async function awaitCurrentFileReads(fileHelpers) {
    for (;;) {
      const states = fileHelpers.map(function(el){ return el._obFileReadState || null; });
      await Promise.all(states.map(function(state){ return state ? state.pending : Promise.resolve(); }));
      // A newer selection may have replaced a reader while obFire was waiting.
      // The superseded promise is settled immediately; loop and await only the
      // currently selected file instead of blocking on or sending stale data.
      if (fileHelpers.some(function(el, i){ return (el._obFileReadState || null) !== states[i]; })) continue;
      for (let i = 0; i < states.length; i++) {
        if (states[i] && states[i].error) {
          flash(states[i].error, 'err');
          return false;
        }
      }
      return true;
    }
  }

  // obFilePick — при выборе файла: имя в текстовое поле, содержимое в скрытый
  // textarea. Кодировка: UTF-8 → fallback Windows-1251 (TextDecoder).
  // В webview/Electron — file.path вместо содержимого. Состояние чтения живёт
  // на backing textarea: obFire ждёт актуальный Promise и не отправляет форму
  // после ошибки чтения.
  window.obFilePick = function(input, pathId, contentId) {
    const pathEl = document.getElementById(pathId);
    const contentEl = contentId ? document.getElementById(contentId) : null;
    if (!pathEl) return;
    const file = input.files && input.files[0];
    if (!file) {
      pathEl.value = '';
      if (contentEl) {
        const state = beginFileRead(contentEl);
        contentEl.value = '';
        delete contentEl.dataset.obFileContentReady;
        finishFileRead(contentEl, state, null);
      }
      return;
    }
    if (file.path) {
      pathEl.value = file.path;
      if (contentEl) {
        const state = beginFileRead(contentEl);
        contentEl.value = '';
        delete contentEl.dataset.obFileContentReady;
        finishFileRead(contentEl, state, null);
      }
      return;
    }
    pathEl.value = file.name;
    if (!contentEl) return;
    const state = beginFileRead(contentEl);
    contentEl.value = '';
    delete contentEl.dataset.obFileContentReady;
    try {
      if (typeof window.FileReader !== 'function') throw new Error('FileReader API недоступен');
      const reader = new window.FileReader();
      reader.onload = function() {
        try {
          const bytes = new Uint8Array(reader.result);
          let text;
          try {
            text = new TextDecoder('utf-8', {fatal: true}).decode(bytes);
          } catch(e) {
            text = new TextDecoder('windows-1251').decode(bytes);
          }
          if (contentEl._obFileReadState === state) {
            contentEl.value = text;
            contentEl.dataset.obFileContentReady = '1';
          }
          finishFileRead(contentEl, state, null);
        } catch (e) {
          finishFileRead(contentEl, state, 'Не удалось прочитать файл «' + file.name + '»: ' + (e && e.message ? e.message : e));
        }
      };
      reader.onerror = function() {
        const detail = reader.error && reader.error.message ? ': ' + reader.error.message : '';
        finishFileRead(contentEl, state, 'Не удалось прочитать файл «' + file.name + '»' + detail);
      };
      reader.onabort = function() {
        finishFileRead(contentEl, state, 'Чтение файла «' + file.name + '» отменено');
      };
      reader.readAsArrayBuffer(file);
    } catch (e) {
      finishFileRead(contentEl, state, 'Не удалось прочитать файл «' + file.name + '»: ' + (e && e.message ? e.message : e));
    }
  };

  // obFire(elementName, eventName[, extraParams]) — extraParams (объект)
  // добавляются к телу запроса. Используется подбором (план 46): фаза 2
  // шлёт {_pick_result}, команды ТЧ — {_tp, _tp_selected}.
  // Match file contents to the actual submitted path control, including its
  // position among duplicate names. Do not assign contents to a text input:
  // the browser would strip newlines from a multi-line file.
  function fileEventFormData(form, fileHelpers) {
    if (!fileHelpers.length) return new FormData(form);
    const contents = new Map();
    const slots = new Map();
    fileHelpers.forEach(function(helper){
      const path = document.getElementById(helper.getAttribute('data-ob-file-path'));
      if (controlSubmittable(helper) && path && path.form === form && controlSubmittable(path) &&
          (helper.value || helper.dataset.obFileContentReady === '1')) {
        contents.set(path, helper.value);
        slots.set(path.name, []);
      }
    });
    // Native FormData omits buttons, unchecked controls and disabled options.
    // Keep a slot for every successful value of names containing a file path,
    // so a non-file copy of the same attribute retains its own value too.
    Array.prototype.forEach.call(form.elements || [], function(control){
      if (!slots.has(control.name) || !controlSubmittable(control) ||
          /^(button|submit|reset|image)$/.test(control.type) ||
          (/^(checkbox|radio)$/.test(control.type) && !control.checked)) return;
      const values = control.options ? Array.prototype.filter.call(control.options, function(option){
        return option.selected && !option.disabled && !(option.parentElement.tagName === 'OPTGROUP' && option.parentElement.disabled);
      }) : (control.type === 'file' ? (control.files && control.files.length ? Array.from(control.files) : [null]) : [null]);
      values.forEach(function(){ slots.get(control.name).push(control); });
    });
    const disabled = fileHelpers.map(function(el){ return el.disabled; });
    let fd;
    try {
      fileHelpers.forEach(function(el){ el.disabled = true; });
      fd = new FormData(form);
    } finally {
      fileHelpers.forEach(function(el, i){ el.disabled = disabled[i]; });
    }
    const result = new FormData();
    fd.forEach(function(value, name){
      const controls = slots.get(name);
      const control = controls && controls.shift();
      result.append(name, contents.has(control) ? contents.get(control) : value);
    });
    return result;
  }

  function captureFormEventSelection(extraParams){
	if (!extraParams || !extraParams._tp) return undefined;
	var obg = (window._obGrids || {})[extraParams._tp];
	if (obg && !obg.readOnly) {
	  var selected = [];
	  try { selected = obg.grid.getSelectedRows() || []; } catch (e) { selected = []; }
	  var canonicalItems = obg.dataView.getItems().slice().sort(function(a, b) {
		return (a._ord || 0) - (b._ord || 0);
	  });
	  selected = selected.map(function(displayIndex) {
		var item = obg.dataView.getItem(displayIndex);
		if (!item) return -1;
		for (var i = 0; i < canonicalItems.length; i++) {
		  if (canonicalItems[i] && canonicalItems[i].id === item.id) return i;
		}
		return -1;
	  }).filter(function(index) { return index >= 0; });
	  return selected.join(',');
	}
	var tbody = obManagedWritableTableBody('tp-body-' + extraParams._tp, 'data-tp-fields');
	if (!tbody) return undefined;
	var legacySelected = [];
	Array.prototype.forEach.call(tbody.rows, function(tr, i){
	  var cb = tr.querySelector('._tp-sel');
	  if (cb && cb.checked) legacySelected.push(i);
	});
	return legacySelected.join(',');
  }

  async function snapshotFormEvent(elementName, eventName, extraParams, triggerSelection, pickerRequest){
    // Зафиксировать активную правку и синхронизировать ТЧ. При невалидной
    // ссылке или исключении editor-lock отправлять старое tp_json нельзя.
    if (window.obGridSync && window.obGridSync() === false) return;
    const form = document.getElementById('main-form');
    if (!form) return;
    const fileHelpers = Array.prototype.slice.call(form.querySelectorAll('[data-ob-file-content-for]'));
    if (fileHelpers.length && !await awaitCurrentFileReads(fileHelpers.filter(controlSubmittable))) return;
    // FileReader может работать долго; за это время активная grid-ячейка могла
    // измениться уже после первого snapshot. Непосредственно перед FormData
    // повторяем commit/sync и при любом veto оставляем событие неотправленным.
    if (window.obGridSync && window.obGridSync() === false) return;
    const body = new URLSearchParams();
    const eventFD = fileEventFormData(form, fileHelpers);
    eventFD.set(serviceField('_element'), elementName || '');
    eventFD.set(serviceField('_event'), eventName || '');
    eventFD.set(serviceField('_kind'), 'object');
    if (DOC_ID) eventFD.set(serviceField('_id'), DOC_ID);
    eventFD.forEach((v, k) => {
      if (typeof v !== 'string') { body.append(k, ''); return; }
      body.append(k, v);
    });
    // Команда над ТЧ: подмешать индексы выделенных строк (_tp_selected) по
    // имени ТЧ из extraParams._tp.
    if (triggerSelection !== undefined) body.append(serviceField('_tp_selected'), triggerSelection);
    if (extraParams) {
      Object.keys(extraParams).forEach(k => body.append(serviceField(k), extraParams[k]));
    }
    return {
	  body: body, form: form, controlState: captureFormControlState(form), elementName: elementName,
	  extraParams: extraParams, wasNew: !DOC_ID,
	  editRevision: formEditState.revision,
	  eventName: eventName, pickerRequest: pickerRequest
	};
  }

  function refreshQueuedFormEventIdentity(snapshot){
    if (!snapshot || !snapshot.body) return;
    if (DOC_ID) snapshot.body.set(serviceField('_id'), DOC_ID);
    var form = snapshot.form || document.getElementById('main-form');
    var versionName = serviceField('_version');
    var versionInput = form && form.querySelector('[name="' + versionName + '"]');
    if (versionInput && versionInput.value) snapshot.body.set(versionName, String(versionInput.value));
  }

  async function dispatchFormEvent(snapshot){
    if (!snapshot || reloadRequired || formEventWriteUnknown || manualReconcileRequired) return;
    refreshQueuedFormEventIdentity(snapshot);
    var body = snapshot.body;
    var form = snapshot.form;
    var elementName = snapshot.elementName;
	var extraParams = snapshot.extraParams;
    var responseKnown = false;
	function fenceUnknownResult(){
	  formEventWriteUnknown = true;
	  setManagedFormDirty(true);
	}
	// Окно могли закрыть, пока событие ждало своей очереди или чтения файлов:
	// диалог уже не тот — ответ некуда применять.
	if (snapshot.pickerRequest && snapshot.pickerRequest.search && !window.obPickerRequestCurrent(snapshot.pickerRequest)) return;
    try {
      var closeSource = freshCloseIntentID();
      programmaticCloseSource = {token: closeSource, revision: snapshot.editRevision};
      const res = await fetch(URL, {
        method: 'POST',
        body: body,
        headers: { 'Content-Type': 'application/x-www-form-urlencoded; charset=utf-8', 'X-OneBase-Conceal-Context': form && form.getAttribute ? form.getAttribute('data-ob-conceal-context') || '' : '', 'X-OneBase-Form-Close-Source': closeSource },
        credentials: 'same-origin'
      });
      const data = await res.json();
      if (snapshot.pickerRequest && snapshot.pickerRequest.search && !window.obPickerRequestCurrent(snapshot.pickerRequest)) return;
	  // A JSON proxy/error page is not a trusted application envelope. `ok` is
	  // mandatory in every formEventResponse, including server-side failures.
      if (!data || typeof data !== 'object' || typeof data.ok !== 'boolean') {
		throw new Error('invalid form-event response');
	  }
      responseKnown = true;
      if (res.ok && data.ok && !data.error && !data.cancel && data.csv) {
        var bytes = Uint8Array.from(atob(data.csv.content), function (character) { return character.charCodeAt(0); });
        var objectURL = window.URL.createObjectURL(new Blob([bytes], {type: 'text/csv;charset=utf-8'}));
        var link = document.createElement('a');
        link.href = objectURL;
        link.download = data.csv.name;
        document.body.appendChild(link);
        try { link.click(); }
        finally {
          link.remove();
          setTimeout(function () { window.URL.revokeObjectURL(objectURL); }, 1000);
        }
      }
      if (!res.ok || !data.ok || data.error || data.cancel) data.revealed = [];
      if (window.obApplyConcealed) window.obApplyConcealed(data.revealed, form);
	  // Even parseable JSON on non-2xx may come from an intermediary after the
	  // application committed. No subsequent write is safe on this document.
	  if (!res.ok) fenceUnknownResult();
      // A handler may have durably created this object. Adopt its identity and
      // optimistic version before any renderer, picker or message callback can
      // throw, so a later queued action updates the row instead of inserting it.
      applySavedIdentity(data);
      // Обработчики ожидания: подключение/отключение таймеров из ответа.
      if (data.idle && typeof window.obManagedApplyIdle === 'function') window.obManagedApplyIdle(data.idle);
      var idleSnapshot = !snapshot.elementName && snapshot.eventName === 'ОбработкаОжидания';
      // An active grid editor may not have emitted onCellChange yet. Commit
      // it before checking the edit clock or applying an older tick response.
      // A veto leaves the current editor and its input intact.
      if (idleSnapshot && window.obGridSync && window.obGridSync() === false) {
        setManagedFormDirty(true);
        return;
      }
      // The user can type after FormData was sent. An old response must not
      // navigate away or repaint those newer edits, even when the handler
      // saved the old snapshot and returned dirty=false.
      if (data.navigation && data.navigation.url && formEditState.revision !== snapshot.editRevision) {
        setManagedFormDirty(true);
        var revisionBeforeRead = formEditState.revision;
        var currentBody = null;
        try { currentBody = await closeSnapshotBody('', ''); } catch (_) {}
        if (currentBody && formEditState.revision === revisionBeforeRead) {
          // Reuse the close controller's field/table merge: only unchanged
          // controls may receive values from the older server snapshot.
          applyCloseResponse(data, snapshot.body, currentBody);
        } else {
          (data.messages || []).forEach((message, index) => flash(message, 'ok', (data.messageIDs || [])[index]));
          if (data.error) flash(data.error, 'err');
        }
        setManagedFormDirty(true);
        flash(closeMessage('navigationFormChanged', 'Форма изменилась во время выполнения команды — переход не выполнен'), 'err');
        return;
      }
      // Навигация (#1557): переход только у инициатора, адрес построен
      // сервером. Несохранённая форма остаётся на месте — переход отменяется.
      // Решает состояние формы ПОСЛЕ этого ответа, а не до него. dirty=true
      // значит, что обработчик изменил объект перед ОткрытьФорму, а флаг формы
      // ещё не поднят. dirty=false вместе с savedId/version доказывает запись
      // в этом же ответе — форма чиста, даже если до обработчика её правили.
      // При отмене ответ применяется целиком — пользователь видит изменения,
      // ради которых переход не выполнен, — и сообщение идёт последним.
      var navigationBlocked = false;
      if (data.navigation && data.navigation.url) {
        var savedByResponse = data.dirty === false && !!(data.savedId || data.version);
        if (data.dirty !== true && (!window._obFormDirty || savedByResponse)) {
          window.location.assign(data.navigation.url);
          return;
        }
        navigationBlocked = true;
      }
      // Подбор фазы 1: сервер вернул pickerData — открыть диалог, не трогая
      // ТЧ (её обновит фаза 2 после «Перенести»).
      if (data.pickerData) {
        if (snapshot.pickerRequest && !window.obPickerRequestCurrent(snapshot.pickerRequest)) return;
        // Реквизиты шапки, поставленные обработчиком, который открыл подбор
        // (режим многошагового действия, выбранное на прошлом шаге), нужны
        // событию Выбор: без них оно уходило с прежними значениями, и
        // обработчик выбора не узнавал свой подбор — выбор молча терялся.
        if (data.dirty === true) window.obSetManagedFormDirty(true);
        // controlState — как в обычной ветке: ввод, сделанный пока шёл запрос,
        // эхо отправленного значения не затирает.
        if (data.values) applyValues(data.values, data.refOptions, snapshot.body, snapshot.controlState);
        if (window.obApplyConcealed) window.obApplyConcealed(data.revealed, form, data.values || {});
        (data.messages || []).forEach((message, index) => flash(message, 'ok', (data.messageIDs || [])[index]));
        if (data.error) flash(data.error, 'err');
        openItemPicker(data.pickerData, elementName, extraParams || null, snapshot.pickerRequest);
        return;
      }
      // Поиск в уже открытом диалоге не дал строк: обработчик ограничился
      // сообщением и ПоказатьПодбор не позвал. Прежнюю выдачу оставлять нельзя —
      // её прочитают как ответ на новый запрос.
      if (snapshot.eventName === 'Поиск' && !data.error && typeof window.obPickerSearchEmpty === 'function') {
        window.obPickerSearchEmpty(snapshot.pickerRequest);
      }
      // dirty=true is an authoritative safety signal and must survive a
      // partially failing renderer. Programmatic response application does
      // not emit input/change, so raise it before touching mutable DOM state.
      if (data.dirty === true) setManagedFormDirty(true);
      var responseMerged = (beforePostSnapshot(snapshot) || idleSnapshot) && formEditState.revision !== snapshot.editRevision;
      if (responseMerged) {
        // Before-post and background ticks share the close controller's
        // merge: retain newer input and apply updates to untouched data.
        var mergeRevision = formEditState.revision;
        var mergeBody = await closeSnapshotBody('', '');
        if (!mergeBody || formEditState.revision !== mergeRevision) {
          setManagedFormDirty(true);
          return;
        }
        applyCloseResponse(data, snapshot.body, mergeBody);
        setManagedFormDirty(true);
      } else {
        if (Object.prototype.hasOwnProperty.call(data, 'conditionalCss')) applyFormConditionalCSS(data.conditionalCss);
        applyElementStates(data.elementStates);
        window.obManagedApplyColumnTitles(data.columnTitles);
        window.obManagedApplyTablePartRefOptions(data.tpRefOptions);
        window.applyTableParts(data.tableparts);
        applyValues(data.values, data.refOptions, snapshot.body, snapshot.controlState);
        applyChoiceList(elementName, data.choiceList);
        applyFormTables(data.formTables);
      }
      if (!responseMerged && window.obApplyConcealed) window.obApplyConcealed(data.revealed, form, data.values || {});
	  // Server events repaint controls programmatically and therefore do not
	  // trigger input/change. Raise dirty for unsaved handler mutations; clear
	  // it only when this response proves a successful Object.Write and no
	  // user edits followed the snapshot that was saved.
	  if (!responseMerged && data.dirty === false && (data.savedId || data.version)) {
		setManagedFormDirty(formEditState.revision !== snapshot.editRevision);
	  }
      if (!responseMerged) {
        (data.messages || []).forEach((message, index) => flash(message, 'ok', (data.messageIDs || [])[index]));
        if (data.error) flash(data.error, 'err');
      }
      if (navigationBlocked) flash(closeMessage('navigationDirty', 'Форма содержит несохранённые изменения — переход не выполнен'), 'err');
      // Apply the response, including disclosed values, before opening a
      // question. Dismissing it must leave the same valid form as no question.
      if (data.question && !beforePostSnapshot(snapshot)) {
        if (window.obOpenQuestion) window.obOpenQuestion(data.question, elementName);
        return;
      }
      if (data.question && beforePostSnapshot(snapshot) && beforePostState) {
        // Правки и dirty уже применены. Ответ пойдёт тем же событием с новым
        // снимком формы; закрытие вопроса мимо кнопок отменяет проведение.
        beforePostState.questionOpen = true;
        if (window.obOpenQuestion) window.obOpenQuestion(data.question, '', {
          onAnswer: function(variant, extra){ runBeforePostEvent(extra || {_question_answer: variant}); },
          onDismiss: function(){ settleBeforePost(false); }
        });
        else settleBeforePost(false);
        return;
      }
      // Решение — после того, как событие целиком вышло из очереди (см.
      // runBeforePostEvent): иначе проведение застало бы форму «занятой».
      if (beforePostSnapshot(snapshot) && beforePostState) {
        // Merging protects newer input but cannot authorize posting it: the
        // handler checked another snapshot. A fresh user attempt must check it.
        beforePostState.outcome = !responseMerged && !data.cancel && !data.error && !navigationBlocked;
        beforePostState.approval.revision = snapshot.editRevision;
        if (responseMerged) flash(closeMessage('formChanged', 'Форма изменилась во время проверки закрытия. Повторите закрытие.'), 'err');
      }
    } catch (e) {
      // A lost/unparseable response for /new may hide a committed insert and
      // there is no identity with which to issue another safe write. Fence all
      // write-capable actions for this document; the user can leave the form,
      // but this page must never guess and create a duplicate.
      if (snapshot.pickerRequest && snapshot.pickerRequest.search && !window.obPickerRequestCurrent(snapshot.pickerRequest)) return;
      // Серверный поиск открытого диалога подбора — исключение: его обработчик
      // не пишет документ (фаза 1 того же диалога), а вечный фенс делал бы
      // ошибку поиска фатальной для всей формы.
      if (!responseKnown && snapshot.wasNew && !DOC_ID && !(snapshot.pickerRequest && snapshot.pickerRequest.search)) fenceUnknownResult();
      // A partial renderer must never leave a disclosed control submittable.
      if (window.obApplyConcealed) window.obApplyConcealed([], form, {});
      flash('Сетевая ошибка: ' + (e && e.message ? e.message : e), 'err');
    }
  }

  function fireFormEvent(elementName, eventName, extraParams, pickerRequest, beforePostOwner){
	pickerRequest = pickerRequest || (window.obPickerRequest ? window.obPickerRequest() : null);
	if (formEventWriteUnknown || manualReconcileRequired) {
	  flash(closeMessage('unknownResult', 'Исход операции неизвестен. Проверьте данные в отдельной вкладке и перезагрузите форму; повторная запись заблокирована.'), 'err');
	  return Promise.resolve();
	}
	if (reloadRequired) {
	  flash(closeMessage('reloadRequired', 'Результат уже сохранён. Скопируйте текущие правки и перезагрузите форму перед продолжением.'), 'err');
	  return Promise.resolve();
	}
	if (closePending || retryableClose ||
        (closeHandoffPending && (!beforePostOwner || beforePostOwner !== beforePostState)) ||
        (beforePostState && beforePostOwner !== beforePostState)) {
	  flash(closeMessage('closePending', 'Сначала завершите или восстановите проверку закрытия формы.'), 'err');
	  return Promise.resolve();
	}
	var capturedExtra = null;
	if (extraParams && typeof extraParams === 'object') {
	  capturedExtra = {};
	  Object.keys(extraParams).forEach(function(key){ capturedExtra[key] = extraParams[key]; });
	}
	var capturedElement = String(elementName || '');
	var capturedEvent = String(eventName || '');
	var capturedSelection;
	try { capturedSelection = captureFormEventSelection(capturedExtra); }
	catch (e) {
	  flash('Ошибка формы: ' + (e && e.message ? e.message : e), 'err');
	  return Promise.resolve();
	}
	// The leading event snapshots synchronously (until a possible FileReader
	// wait). A queued event keeps its immutable trigger context but snapshots the
	// form only after the previous response was applied. Otherwise a fresh
	// optimistic version combined with pre-response fields could undo handler A.
	var snapshotPromise = null;
	var deferSnapshot = formEventPendingCount > 0;
	if (!deferSnapshot) {
	  try { snapshotPromise = snapshotFormEvent(capturedElement, capturedEvent, capturedExtra, capturedSelection, pickerRequest); }
	  catch (e) {
		flash('Ошибка формы: ' + (e && e.message ? e.message : e), 'err');
		return Promise.resolve();
	  }
	}
	var runEvent = async function(){
	  var snapshot;
	  if (reloadRequired || formEventWriteUnknown || manualReconcileRequired) return;
	  try {
		snapshot = snapshotPromise
		  ? await snapshotPromise
		  : await snapshotFormEvent(capturedElement, capturedEvent, capturedExtra, capturedSelection, pickerRequest);
	  }
	  catch (e) {
		flash('Ошибка формы: ' + (e && e.message ? e.message : e), 'err');
		return;
	  }
	  if (!snapshot || reloadRequired || formEventWriteUnknown || manualReconcileRequired) return;
	  return dispatchFormEvent(snapshot);
	};
	// Серверный поиск диалога не пишет документ: гоняем его вне общей очереди
	// записи, чтобы он не ждал обычные события формы и не блокировал их.
	var standaloneSearch = !!(pickerRequest && pickerRequest.search);
	var queued;
	if (standaloneSearch) {
	  queued = runEvent();
	} else {
	  formEventPendingCount++;
	  formEventPending = true;
	  queued = formEventQueue.catch(function(){}).then(runEvent);
	  formEventQueue = queued.catch(function(){});
	}
	if (standaloneSearch && typeof window.obPickerSearchFinished === 'function') {
	  queued = queued.finally(function(){ window.obPickerSearchFinished(pickerRequest); });
	}
	return queued.finally(function(){
	  if (standaloneSearch) return;
	  formEventPendingCount = Math.max(0, formEventPendingCount - 1);
	  formEventPending = formEventPendingCount > 0;
	});
  }
  window.obFire = function(elementName, eventName, extraParams, pickerRequest){
    return fireFormEvent(elementName, eventName, extraParams, pickerRequest);
  };

  // One close controller for every managed-form adapter. It snapshots the
  // current form exactly like obFire, calls the dedicated lifecycle endpoint,
  // applies returned state/messages first and only then returns a decision.
  // Shell/popup/standalone code decides how to destroy its own UI.
  var CLOSE_URL = String(cfg.closeUrl || '');
  // ПередПроведением (событие уровня формы): стандартные «Провести» и «Провести
  // и закрыть» сначала спрашивают обработчик. Он вправе отказать (Отказ) или
  // задать вопрос — ответ возвращается тем же событием; проведение идёт, только
  // когда обработчик ответил без отказа, без ошибки и без нового вопроса.
  var BEFORE_POST = !!cfg.beforePost;
  var beforePostState = null;
  function beforePostSnapshot(snapshot){
    return !!(snapshot && !snapshot.elementName && snapshot.eventName === 'ПередПроведением');
  }
  function settleBeforePost(ok){
    var state = beforePostState;
    beforePostState = null;
    if (state) state.resolve(!!ok && state.approval.revision === formEditState.revision);
  }
  function runBeforePostEvent(extra){
    if (!beforePostState) return;
    beforePostState.questionOpen = false;
    beforePostState.outcome = false;
    // Только событие владельца может пройти через embedded handoff. Общие
    // команды и native submit остаются заперты, в том числе пока открыт вопрос.
    Promise.resolve(fireFormEvent('', 'ПередПроведением', extra || null, null, beforePostState)).then(function(){
      // Ответ разобран и событие вышло из очереди. Открыт вопрос — ждём ответа;
      // не дошло до разбора (отказ очереди, сеть) — outcome остался false.
      if (beforePostState && !beforePostState.questionOpen) settleBeforePost(beforePostState.outcome === true);
    });
  }
  function managedBeforePost(allowHandoff, approval){
    if (!BEFORE_POST) return Promise.resolve(true);
    if (beforePostState || formEventPending || closePending || retryableClose ||
        (closeHandoffPending && !allowHandoff)) return Promise.resolve(false);
    return new Promise(function(resolve){
      beforePostState = {resolve: resolve, questionOpen: false, approval: approval || {}};
      runBeforePostEvent(null);
    });
  }
  window.obManagedBeforePost = function(){ return managedBeforePost(false); };
  var CLOSE_TIMEOUT_MS = Number(cfg.closeTimeoutMs || 30000);
  var CLOSE_MESSAGES = cfg.closeMessages || {};
  // Declared with the close controller because browser behavior tests extract
  // this whole concurrency domain. obFire is defined above but only invoked
  // after this IIFE has initialized every shared state variable.
  var formEventQueue = Promise.resolve();
  var programmaticCloseSource = null;
  // SSE can arrive before its form-event response. Wait only for our exact
  // snapshot. The controller rechecks and consumes it in the child document.
  window.obPrepareProgrammaticClose = function(source){
    var snapshot = programmaticCloseSource;
    if (!source || !snapshot || snapshot.token !== source) return Promise.resolve('');
    return formEventQueue;
  };
  var formEventPendingCount = 0;
  var formEventPending = false;
  var formEventWriteUnknown = false;
	var manualReconcileRequired = false;
  var formEditState = {revision: 0};
  var closePending = null;
  // Embedded OK/post first crosses a postMessage boundary before the parent
  // asks this child for its close decision. Keep native submit fail-closed in
  // that handoff window as well as while the actual controller is running.
  var closeHandoffPending = false;
  window.obBeginManagedCloseHandoff = function(){ closeHandoffPending = true; };
  window.obCancelManagedCloseHandoff = function(){ closeHandoffPending = false; };
  // Reuse an intent only while its terminal result is unknown. Once a
  // correlated terminal response arrives, the server has recorded it in the
  // replay ledger and another explicit close attempt needs a fresh UUID.
  var retryableClose = null;
	var reloadRequired = false;
  // A successful native POST replaces this document only after its response.
  // During that wait the old /new snapshot must never be sent by an idle tick.
  var nativeSubmitPending = false;
  var nativeSubmitEvents = [];
  window.obManagedNativeSubmitStarted = function(){ nativeSubmitPending = true; };
  document.addEventListener('submit', function(e){
    if (!e.target || e.target.id !== 'main-form') return;
    // Read the live cancellation state until the next task: a microtask may
    // run between native listeners, before a later confirm/grid/file veto.
    // Keep every event until then, including synchronous submit reentry.
    nativeSubmitEvents.push(e);
    setTimeout(function(){
      if (!e.defaultPrevented) nativeSubmitPending = true;
      nativeSubmitEvents.splice(nativeSubmitEvents.indexOf(e), 1);
    }, 0);
  }, true);
  // Тик обработчика ожидания не встаёт в очередь за событием пользователя и не
  // мешает закрытию: пока форма занята, тик пропускается молча.
  window.obManagedIdleBusy = function(){
    var form = document.getElementById('main-form');
    var fileSubmitPending = form && typeof obManagedFileSubmitPending !== 'undefined' && obManagedFileSubmitPending.has(form);
    return nativeSubmitPending || nativeSubmitEvents.some(function(e){ return !e.defaultPrevented; }) ||
      fileSubmitPending || formEventPendingCount > 0 || !!closePending || !!retryableClose || closeHandoffPending ||
      !!beforePostState || reloadRequired || formEventWriteUnknown || manualReconcileRequired;
  };
	var CLOSE_EPOCH = cfg.closeEpoch == null ? '' : String(cfg.closeEpoch);
	var closeClockServerBase = Number(cfg.closeServerNowMs);
	if (!Number.isFinite(closeClockServerBase)) closeClockServerBase = Date.now();
	var closeClockUsesPerformance = !!(window.performance && typeof window.performance.now === 'function');
	var closeClockClientBase = closeClockUsesPerformance ? window.performance.now() : Date.now();
	function closeIssuedAtNow(){
	  var now = closeClockUsesPerformance ? window.performance.now() : Date.now();
	  return Math.round(closeClockServerBase + Math.max(0, now - closeClockClientBase));
	}

  function closeMessage(name, fallback){
    var value = CLOSE_MESSAGES && CLOSE_MESSAGES[name];
    return value == null || value === '' ? fallback : String(value);
  }
  window.obManagedCloseMessage = closeMessage;

  function freshCloseIntentID(){
    try { if (window.crypto && typeof window.crypto.randomUUID === 'function') return window.crypto.randomUUID(); } catch (_) {}
    return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, function(ch){
      var n = Math.floor(Math.random() * 16);
      return (ch === 'x' ? n : ((n & 3) | 8)).toString(16);
    });
  }

  function closeFormKind(){
    return cfg.kind === 'processor' ? 'processor' : 'object';
  }

  async function closeSnapshotBody(reason, mode){
    if (window.obGridSync && window.obGridSync() === false) return null;
    var form = document.getElementById('main-form');
    if (!form) return new URLSearchParams();
    var fileHelpers = Array.prototype.slice.call(form.querySelectorAll('[data-ob-file-content-for]'));
    if (!await awaitCurrentFileReads(fileHelpers.filter(controlSubmittable))) return null;
    if (window.obGridSync && window.obGridSync() === false) return null;
    var fd = fileEventFormData(form, fileHelpers);
    fd.set(serviceField('_kind'), closeFormKind());
    if (DOC_ID) fd.set(serviceField('_id'), DOC_ID);
    var body = new URLSearchParams();
    fd.forEach(function(v, k){
      if (typeof v !== 'string') { body.append(k, ''); return; }
      body.append(k, v);
    });
    return body;
  }

  function closeChoice(){
    if (!window._obFormDirty) return Promise.resolve('discard');
    var existing = document.getElementById('ob-managed-close-confirm');
    if (existing && existing._obChoicePromise) return existing._obChoicePromise;
    var overlay = document.createElement('div');
    overlay.id = 'ob-managed-close-confirm';
    overlay.setAttribute('role', 'dialog');
    overlay.setAttribute('aria-modal', 'true');
    overlay.setAttribute('aria-labelledby', 'ob-managed-close-confirm-title');
    overlay.style.cssText = 'position:fixed;inset:0;background:rgba(15,23,42,.42);z-index:12000;display:flex;align-items:center;justify-content:center;padding:16px';
    var box = document.createElement('div');
    box.style.cssText = 'width:min(420px,100%);background:#fff;border-radius:12px;box-shadow:0 18px 50px rgba(15,23,42,.28);padding:22px';
    var title = document.createElement('div');
    title.id = 'ob-managed-close-confirm-title';
    title.textContent = closeMessage('dirtyTitle', 'Данные были изменены.');
    title.style.cssText = 'font-size:16px;font-weight:650;color:#0f172a;margin-bottom:6px';
    var question = document.createElement('div');
    var processorForm = cfg.kind === 'processor';
    question.textContent = processorForm
      ? closeMessage('processorQuestion', 'Закрыть без сохранения?')
      : closeMessage('dirtyQuestion', 'Сохранить изменения?');
    question.style.cssText = 'font-size:14px;color:#475569;margin-bottom:20px';
    var row = document.createElement('div');
    row.style.cssText = 'display:flex;gap:8px;justify-content:flex-end;flex-wrap:wrap';
    function button(label, value, primary){
      var btn = document.createElement('button');
      btn.type = 'button';
      btn.textContent = label;
      btn.setAttribute('data-ob-close-choice', value);
      btn.style.cssText = primary
        ? 'border:1px solid #2563eb;background:#2563eb;color:#fff;border-radius:7px;padding:7px 16px;cursor:pointer'
        : 'border:1px solid #cbd5e1;background:#fff;color:#334155;border-radius:7px;padding:7px 16px;cursor:pointer';
      return btn;
    }
	var yes = processorForm ? null : button(closeMessage('yes', 'Да'), 'save', true);
    var no = button(processorForm ? closeMessage('processorDiscard', 'Закрыть') : closeMessage('no', 'Нет'), 'discard', processorForm);
    var cancel = button(closeMessage('cancel', 'Отмена'), 'cancel', false);
	if (yes) row.appendChild(yes);
	row.appendChild(no); row.appendChild(cancel);
    box.appendChild(title); box.appendChild(question); box.appendChild(row);
    overlay.appendChild(box); document.body.appendChild(overlay);
    overlay._obChoicePromise = new Promise(function(resolve){
      var done = false;
      function finish(value){
        if (done) return;
        done = true;
        overlay.remove();
        resolve(value);
      }
      // The document-level Escape handler runs in capture phase, before this
      // dialog can see the key itself. Expose the same cancel operation so a
      // single Escape only dismisses the prompt and never starts another
      // close request.
      overlay._obClose = function(){ finish('cancel'); };
      row.addEventListener('click', function(e){
        var target = e.target && e.target.closest ? e.target.closest('[data-ob-close-choice]') : null;
        if (target) finish(target.getAttribute('data-ob-close-choice') || 'cancel');
      });
      overlay.addEventListener('keydown', function(e){
        if (e.key !== 'Escape' && e.keyCode !== 27) return;
        e.preventDefault(); e.stopPropagation(); finish('cancel');
      });
      cancel.focus();
    });
    return overlay._obChoicePromise;
  }
  window.obManagedCloseChoice = closeChoice;

  function closeSnapshotKey(body){
    var keyBody = new URLSearchParams(body.toString());
    if (keyBody.sort) keyBody.sort();
    return keyBody.toString();
  }

  function closeBodyEntries(body, predicate){
    var values = [];
    if (!body || typeof body.forEach !== 'function') return values;
    body.forEach(function(value, key){
      if (predicate(String(key).toLowerCase())) values.push(String(key).toLowerCase() + '=' + String(value));
    });
    values.sort();
    return values.join('\n');
  }

  function closeFieldUnchanged(before, current, name){
    var want = String(name || '').toLowerCase();
    return closeBodyEntries(before, function(key){ return key === want; }) ===
      closeBodyEntries(current, function(key){ return key === want; });
  }

  function closeTableUnchanged(before, current, kind, name){
    var prefix = String(kind || '').toLowerCase() + '.' + String(name || '').toLowerCase();
    var rowPrefix = prefix + '.';
    var jsonName = kind === 'tp' ? 'tp_json.' + String(name || '').toLowerCase() : '';
    var matches = function(key){ return key === jsonName || key.indexOf(rowPrefix) === 0; };
    return closeBodyEntries(before, matches) === closeBodyEntries(current, matches);
  }

  function filterCloseMap(values, keep){
    if (!values || typeof values !== 'object') return values;
    var filtered = {};
    Object.keys(values).forEach(function(name){ if (keep(name)) filtered[name] = values[name]; });
    return filtered;
  }

  function setManagedFormDirty(dirty){
    dirty = !!dirty;
    window._obFormDirty = dirty;
    if (typeof _obBaseTitle === 'string' && _obBaseTitle) {
      document.title = dirty ? ('● ' + _obBaseTitle) : _obBaseTitle;
    }
    if (typeof window.obSetEmbeddedDirty === 'function') {
      window.obSetEmbeddedDirty(dirty);
      return;
    }
    try {
      if (window.__obEmbedded && window.parent && window.parent !== window) {
        window.parent.postMessage({source: 'obDirty', dirty: dirty}, window.location.origin);
      }
    } catch (_) {}
  }
  // Grid operations and native inputs share the same edit clock. Count every
  // user mutation, even when the form was already dirty. Applying a server
  // response uses the private setter and does not count as new user input.
  window.obSetManagedFormDirty = function(dirty){
    if (dirty) formEditState.revision++;
    setManagedFormDirty(dirty);
  };

  function applySavedIdentity(data){
    if (!data || typeof data !== 'object') return;
    var form = document.getElementById('main-form');
	var savedURL = '';
    if (data.savedId && !DOC_ID) {
      DOC_ID = String(data.savedId);
	  var idName = serviceField('_id');
	  var idInput = form && form.querySelector('[name="' + idName + '"]');
      if (idInput) idInput.value = DOC_ID;
	  savedURL = location.pathname.replace(/\/new$/, '/' + DOC_ID);
	  // A denied/failed save-and-select keeps the iframe open. Preserve its
	  // popup identity so a refresh still renders the specialized
	  // Save-and-select/Cancel controls instead of turning it into a normal card.
	  if (location.search && new URLSearchParams(location.search).get('_popup') === '1') {
		savedURL += '?_popup=1';
	  }
    }
    if (data.version && form) {
	  var versionName = serviceField('_version');
	  var verInput = form.querySelector('[name="' + versionName + '"]');
      if (!verInput) {
        verInput = document.createElement('input');
        verInput.type = 'hidden';
		verInput.name = versionName;
        form.appendChild(verInput);
      }
      verInput.value = String(data.version);
    }
	// URL/shell synchronization is deliberately last and guarded: even a host
	// history shim that throws cannot prevent adoption of the durable id/version.
	if (savedURL) {
	  try {
		if (window.history && history.replaceState) history.replaceState(null, '', savedURL);
	  } catch (_) {}
	  try {
		if (window.parent && window.parent !== window) {
		  window.parent.postMessage({source: 'obFrameURLChanged', url: savedURL, documentToken: obManagedFrameDocumentToken}, location.origin);
		}
	  } catch (_) {}
	}
  }

  function applyCloseResponse(data, before, current){
    if (!data || typeof data !== 'object') return;
    var form = window.obApplyConcealed ? document.getElementById('main-form') : null;
    if (data.ok === false || data.error || data.cancel) data.revealed = [];
    try {
	var merging = !!(before && current);
    if (window.obApplyConcealed) window.obApplyConcealed(data.revealed, document.getElementById('main-form'));
	var values = merging ? filterCloseMap(data.values, function(name){
	  return closeFieldUnchanged(before, current, name);
	}) : data.values;
	var tableparts = merging ? filterCloseMap(data.tableparts, function(name){
	  return closeTableUnchanged(before, current, 'tp', name);
	}) : data.tableparts;
	var formTables = merging ? filterCloseMap(data.formTables, function(name){
	  return closeTableUnchanged(before, current, 'vt', name);
	}) : data.formTables;
	var refOptions = merging ? filterCloseMap(data.refOptions, function(name){
	  return closeFieldUnchanged(before, current, name);
	}) : data.refOptions;
	var tpRefOptions = merging ? filterCloseMap(data.tpRefOptions, function(name){
	  return closeTableUnchanged(before, current, 'tp', name);
	}) : data.tpRefOptions;
	// Derived visibility/readonly/CSS was calculated for the old snapshot and
	// cannot be merged safely after concurrent input. Data and reference
	// options are merged per unchanged field/table below; derived state waits
	// for the retry based on the current snapshot.
	if (!merging && Object.prototype.hasOwnProperty.call(data, 'conditionalCss')) applyFormConditionalCSS(data.conditionalCss);
	if (!merging) applyElementStates(data.elementStates);
	if (!merging) window.obManagedApplyColumnTitles(data.columnTitles);
	window.obManagedApplyTablePartRefOptions(tpRefOptions);
	window.applyTableParts(tableparts);
	applyValues(values, refOptions);
	applyFormTables(formTables);
    if (window.obApplyConcealed) window.obApplyConcealed(data.revealed, document.getElementById('main-form'), values || {}, data.values || {});
    (data.messages || []).forEach((message, index) => flash(message, 'ok', (data.messageIDs || [])[index]));
    if (data.error) flash(data.error, 'err');
    } catch (e) {
      if (window.obApplyConcealed) window.obApplyConcealed([], form, {});
      throw e;
    }
  }

  window.obRequestFormClose = function(options){
    options = options || {};
    if (beforePostState) return Promise.resolve({allowed: false, intentId: '', error: 'form-event-pending'});
	if (formEventPending && !options.__awaitedFormEvent) {
	  // Закрытие ждёт текущее событие формы вместо немедленного отказа. Отказ
	  // был ложным в двух частых сценариях: обработчик закрывает форму своей
	  // же командой ui.закрытьФорму (уведомление приходит по SSE, пока его
	  // собственный запрос ещё в полёте — и повторить закрытие некому, форма
	  // не закрывалась никогда), и «Закрыть» сразу после правки поля — уход
	  // фокуса запускает ПриИзменении, и пользователь жал второй раз.
	  //
	  // Ждём ровно один круг очереди: если к её концу подоспело новое событие,
	  // отказываем как прежде — иначе поток событий откладывал бы закрытие
	  // навсегда. Ожидание ограничено таймаутом самого закрытия. Нативный
	  // submit по-прежнему не проходит, пока событие в очереди.
	  var awaited = new Promise(function(resolve){
	    var done = false, timer = null;
	    var finish = function(){
	      if (done) return;
	      done = true;
	      if (timer) clearTimeout(timer);
	      resolve();
	    };
	    timer = setTimeout(finish, CLOSE_TIMEOUT_MS);
	    formEventQueue.catch(function(){}).then(finish);
	  });
	  return awaited.then(function(){
	    var next = {};
	    Object.keys(options).forEach(function(key){ next[key] = options[key]; });
	    next.__awaitedFormEvent = true;
	    return window.obRequestFormClose(next);
	  });
	}
    // An unknown result belongs to an already checked operation. Recover its
    // exact payload/UUID before starting any new BeforePost handler.
    if (!formEventPending && BEFORE_POST && options.mode === 'post' && !options.__beforePostDone && !retryableClose && !closePending) {
      var nextOptions = {};
      Object.keys(options).forEach(function(key){ nextOptions[key] = options[key]; });
      nextOptions.__beforePostDone = true;
      var approval = {};
      return managedBeforePost(true, approval).then(function(ok){
        if (!ok || approval.revision !== formEditState.revision) {
          closeHandoffPending = false;
          return {allowed: false, intentId: '', error: 'before-post-cancelled'};
        }
        nextOptions.__beforePostRevision = approval.revision;
        return window.obRequestFormClose(nextOptions);
      });
    }
	if (formEventPending) {
	  // An embedded adapter may already have raised the handoff flag before its
	  // parent asks for this decision. This refusal completes that handoff;
	  // leaving it set would permanently block later form events and submits.
	  closeHandoffPending = false;
	  flash(closeMessage('operationPending', 'Команда формы ещё выполняется. Дождитесь её завершения и повторите закрытие.'), 'err');
	  return Promise.resolve({allowed: false, intentId: '', error: 'form-event-pending'});
	}
	if (formEventWriteUnknown) {
	  closeHandoffPending = false;
	  flash(closeMessage('unknownResult', 'Исход операции неизвестен. Проверьте данные в отдельной вкладке и перезагрузите форму; повторная запись заблокирована.'), 'err');
	  return Promise.resolve({allowed: false, intentId: '', reload: true, error: 'form-event-unknown'});
	}
	if (manualReconcileRequired) {
	  closeHandoffPending = false;
	  flash(closeMessage('unknownResult', 'Исход операции неизвестен. Проверьте данные в отдельной вкладке и перезагрузите форму; повторная запись заблокирована.'), 'err');
	  return Promise.resolve({allowed: false, intentId: '', reconcile: true, error: 'manual-reconciliation-required'});
	}
	if (reloadRequired) {
	  closeHandoffPending = false;
	  flash(closeMessage('reloadRequired', 'Результат уже сохранён. Скопируйте текущие правки и перезагрузите форму перед продолжением.'), 'err');
	  return Promise.resolve({allowed: false, intentId: '', reload: true, error: 'reload-required'});
	}
    if (closePending) {
      closeHandoffPending = false;
      return closePending;
    }
    var reason = String(options.reason || 'close');
    closePending = (async function(){
      if (!CLOSE_URL) {
        flash(closeMessage('controllerUnavailable', 'Проверка закрытия недоступна. Форма оставлена открытой.'), 'err');
        return {allowed: false, intentId: '', error: 'controller-not-ready'};
      }
      // Recheck after the asynchronous shell bridge: input may have changed
      // since preparation, and another copy has its own independent token.
      var sourceSnapshot = programmaticCloseSource;
      var ownSource = reason === 'programmatic' && options.closeSource && sourceSnapshot &&
        sourceSnapshot.token === options.closeSource;
      if (ownSource) programmaticCloseSource = null;
      var automaticDiscard = !options.mode && ownSource && sourceSnapshot.revision === formEditState.revision;
      var mode = options.mode
        ? String(options.mode)
        : (automaticDiscard ? 'discard' : await closeChoice());
      if (mode === 'cancel') return {allowed: false, intentId: '', error: 'user-cancelled'};
      var body = await closeSnapshotBody(reason, mode);
      if (!body) return {allowed: false, intentId: '', error: 'form-state'};
      if (automaticDiscard && sourceSnapshot.revision !== formEditState.revision) {
        return {allowed: false, intentId: '', error: 'form-changed'};
      }
      // File reads and grid synchronization may yield or commit fresh edits
      // after BeforePost completed. Never open a new intent under old approval.
      if (BEFORE_POST && mode === 'post' && !retryableClose &&
          options.__beforePostRevision !== formEditState.revision) {
        setManagedFormDirty(true);
        flash(closeMessage('formChanged', 'Форма изменилась во время проверки закрытия. Повторите закрытие.'), 'err');
        return {allowed: false, intentId: '', error: 'form-changed'};
      }
      var snapshotKey = closeSnapshotKey(body);
	  var requestedReason = reason;
	  var requestedMode = mode;
	  var requestedSnapshotKey = snapshotKey;
      // A transport-unknown save may already have committed. Recover that
      // exact old payload/UUID before processing a newer edited snapshot;
      // otherwise a new-form retry could insert a duplicate.
      var pendingRetry = retryableClose;
	  var replayingPrior = !!(pendingRetry && pendingRetry.body &&
		(pendingRetry.key !== requestedSnapshotKey || pendingRetry.mode !== requestedMode ||
		  pendingRetry.reason !== requestedReason));
	  var envelope;
      if (pendingRetry && pendingRetry.body) {
        body = new URLSearchParams(pendingRetry.body);
        snapshotKey = pendingRetry.key;
		envelope = Object.assign({}, pendingRetry.envelope);
		// Повтор неизвестного исхода не вправе претендовать на «первую
		// попытку»: после перезапуска сервера он обязан остаться под фенсом
		// (reconcile), как и раньше (#1685).
		envelope.first = '';
      } else {
		envelope = {
		  intentId: freshCloseIntentID(),
		  epoch: CLOSE_EPOCH,
		  issuedAt: String(closeIssuedAtNow()),
		  first: '1',
		  reason: reason,
		  mode: mode,
		  formKind: closeFormKind(),
		  recordId: DOC_ID == null ? '' : String(DOC_ID),
		  clientId: cfg.closeClientId == null ? '' : String(cfg.closeClientId),
		  schema: cfg.closeSchema == null ? '' : String(cfg.closeSchema)
		};
      }
	  var intentID = String(envelope.intentId || '');
	  mode = String(envelope.mode || 'discard');
	  reason = String(envelope.reason || 'close');
	  function rememberRetry(){
		retryableClose = {
		  key: snapshotKey, intentId: intentID, body: body.toString(),
		  mode: mode, reason: reason, envelope: Object.assign({}, envelope)
		};
	  }

      var controller = typeof AbortController === 'function' ? new AbortController() : null;
      var timer = setTimeout(function(){ if (controller) controller.abort(); }, Math.max(1000, CLOSE_TIMEOUT_MS));
      var retryIntentAfterFailure = true;
      try {
        var response = await fetch(CLOSE_URL, {
          method: 'POST', body: body,
		  // Lifecycle metadata never enters the form body: `_close_*` are legal
		  // user field names. Fixed headers form a collision-free recovery envelope
		  // and the exact envelope is retained with an unknown intent for replay.
          headers: {
			'Content-Type': 'application/x-www-form-urlencoded; charset=utf-8',
			'X-OneBase-Conceal-Context': (document.getElementById('main-form') || {}).getAttribute ? document.getElementById('main-form').getAttribute('data-ob-conceal-context') || '' : '',
			'X-OneBase-Close-Intent': intentID,
			'X-OneBase-Close-Epoch': String(envelope.epoch || ''),
			'X-OneBase-Close-Issued-At': String(envelope.issuedAt || ''),
			'X-OneBase-Close-First-Attempt': String(envelope.first || ''),
			'X-OneBase-Close-Reason': reason,
			'X-OneBase-Close-Mode': mode,
			'X-OneBase-Form-Kind': String(envelope.formKind || ''),
			'X-OneBase-Record-ID': String(envelope.recordId || ''),
			'X-OneBase-Close-Client': String(envelope.clientId || ''),
			'X-OneBase-Close-Schema': String(envelope.schema || '')
		  },
          credentials: 'same-origin', signal: controller ? controller.signal : undefined
        });
        var data;
        try { data = await response.json(); }
        catch (parseErr) {
		  // Without a valid correlated JSON envelope the client cannot know
		  // whether a save committed. Preserve the UUID for exact replay even
		  // when a proxy returned truncated HTML/SyntaxError.
		  retryIntentAfterFailure = true;
          throw new Error(closeMessage('invalidResponse', 'Сервер вернул некорректный ответ при проверке закрытия.'));
        }
        if (!data || typeof data !== 'object' || !data.close || String(data.close.intentId || '') !== intentID) {
		  rememberRetry();
          flash(closeMessage('correlationMismatch', 'Ответ закрытия не совпал с запросом. Форма оставлена открытой.'), 'err');
          return {allowed: false, intentId: intentID, error: 'stale-correlation'};
        }
		if (data.close.reconcile === true && data.close.terminal !== true) {
		  // The server restarted or expired its ledger while this exact result was
		  // unknown. Retain the old UUID/body for diagnostics and permanently fence
		  // every write-capable action in this document; a fresh UUID could repeat a
		  // save whose durable outcome cannot be established automatically.
		  rememberRetry();
		  manualReconcileRequired = true;
		  setManagedFormDirty(true);
		  flash(data.error || closeMessage('unknownResult', 'Исход операции неизвестен. Проверьте данные в отдельной вкладке и перезагрузите форму; повторная запись заблокирована.'), 'err');
		  return {
			allowed: false, intentId: intentID, mode: mode, reconcile: true,
			error: data.error || 'manual-reconciliation-required', saved: false,
			savedId: '', savedLabel: '', formUrl: ''
		  };
		}
		if (data.close.terminal === true) {
		  // The durable row is no longer readable by this caller. There is no
		  // safe retry or merge target, so this explicit server decision wins over
		  // an in-flight local edit and lets the owning shell destroy the form.
		  retryIntentAfterFailure = false;
		  retryableClose = null;
		  setManagedFormDirty(false);
		  return {
			allowed: true, intentId: intentID, mode: mode, terminal: true,
			error: '', saved: false, savedId: '', savedLabel: '', formUrl: ''
		  };
		}
		if (data.close.reload === true) {
		  // A transport retry recovered a durable result whose full merge state
		  // was intentionally not retained in the bounded replay ledger. Preserve
		  // edits made while the first response was lost, but block every further
		  // write until the user has copied them and reloaded explicitly.
		  retryIntentAfterFailure = false;
		  retryableClose = null;
		  applySavedIdentity(data);
		  setManagedFormDirty(true);
		  reloadRequired = true;
		  var reloadURL = String(data.close.formUrl || '');
		  flash(closeMessage('reloadRequired', 'Результат уже сохранён. Скопируйте текущие правки и перезагрузите форму перед продолжением.'), 'err');
		  return {
			allowed: false, intentId: intentID, mode: mode, reload: true,
			error: data.error || 'reload-required', saved: true,
			savedId: data.savedId || '', savedLabel: data.savedLabel || '', formUrl: reloadURL
		  };
		}
        // Preserve the server's fail-safe dirty signal even if re-snapshot or
        // a later response renderer throws. Clearing dirty is deferred until a
        // confirmed save response has been applied completely.
        if (data.dirty === true) setManagedFormDirty(true);
        retryIntentAfterFailure = response.status === 408;
		if (retryIntentAfterFailure) rememberRetry();
		else retryableClose = null;
        // The user may keep editing while the server executes BeforeClose.
        // Re-snapshot before applying returned values: an answer for an older
        // form must neither overwrite newer input nor authorize its removal.
        var currentBody;
		try {
		  currentBody = await closeSnapshotBody(requestedReason, requestedMode);
		} catch (snapshotErr) {
		  // A terminal save result is already durable even if the live form can
		  // no longer be serialized. Adopt it before leaving the form open so a
		  // later action cannot insert the same new record again.
		  if (data.close.saved === true) {
			applySavedIdentity(data);
			setManagedFormDirty(true);
		  }
		  throw snapshotErr;
		}
		if (data.close.saved === true) {
		  // Snapshot comparison above must use the pre-request id/version. After
		  // it is captured, adopt durable identity before any renderer can throw.
		  // Dirty stays fail-safe until every mutable response part is applied.
		  applySavedIdentity(data);
		  setManagedFormDirty(true);
		}
        if (replayingPrior || !currentBody || closeSnapshotKey(currentBody) !== snapshotKey) {
		  if (!retryIntentAfterFailure) retryableClose = null;
          // The save may already have committed before the user typed again.
          // Retain the new input, but adopt the canonical identity/version so
          // the retry updates that record instead of creating a duplicate.
		  if (data.close && data.close.saved === true) {
			if (currentBody) applyCloseResponse(data, body, currentBody);
			else {
			  (data.messages || []).forEach((message, index) => flash(message, 'ok', (data.messageIDs || [])[index]));
			  if (data.error) flash(data.error, 'err');
			}
          }
		  // A mismatched/currently-unserializable form necessarily contains
		  // state newer than the request, regardless of whether BeforeClose
		  // also saved a durable object.
		  setManagedFormDirty(true);
          flash(closeMessage('formChanged', 'Форма изменилась во время проверки закрытия. Повторите закрытие.'), 'err');
          return {allowed: false, intentId: intentID, error: 'form-changed'};
        }
        applyCloseResponse(data);
		if (data.close && data.close.saved === true) {
		  // A canonical save gives the server an authoritative baseline and may
		  // therefore clear dirty. Missing dirty is fail-safe for mixed versions.
		  setManagedFormDirty(data.dirty === false ? false : true);
		} else if (data.dirty === true) {
		  // An unsaved response can prove that BeforeClose introduced more
		  // changes, but dirty=false cannot prove that pre-existing form-only
		  // state was clean relative to the originally opened document.
		  setManagedFormDirty(true);
		}
        // A 408 is produced when this duplicate stopped waiting for an older
        // still-running request. It is not stored as this intent's terminal
        // replay result, so retry the same UUID. Every other correlated reply,
        // including data.ok=false, is terminal and releases the UUID.
        var requiresSavedResult = mode === 'save' || mode === 'post' || mode === 'save_and_select';
        return {
          allowed: response.ok && data.ok === true && data.close.allowed === true &&
            (!requiresSavedResult || data.close.saved === true),
          intentId: intentID,
		  mode: mode,
          error: data.error || '',
          saved: data.close.saved === true,
          savedId: data.savedId || '',
          savedLabel: data.savedLabel || '',
          formUrl: data.close.formUrl || ''
        };
      } catch (err) {
		if (retryIntentAfterFailure) rememberRetry();
		else retryableClose = null;
        var timeout = err && err.name === 'AbortError';
        flash((timeout
          ? closeMessage('timeout', 'Превышено время проверки закрытия')
          : closeMessage('network', 'Сетевая ошибка при закрытии')) +
          ': ' + (err && err.message ? err.message : err), 'err');
        return {allowed: false, intentId: intentID, error: timeout ? 'timeout' : 'network'};
      } finally {
        clearTimeout(timer);
      }
    })();
    closeHandoffPending = false;
    closePending = closePending.finally(function(){ closePending = null; });
    return closePending;
  };

  window.obFinalizeFormClose = function(){
	setManagedFormDirty(false);
    return true;
  };

  // «Провести»: до отправки формы — ПередПроведением. Перехват в фазе захвата,
  // раньше остальных обработчиков отправки; после согласия форма отправляется
  // заново той же кнопкой и проходит их как обычно.
  // Файловое поле откладывает отправку: его обработчик отменяет наш повторный
  // submit, ждёт FileReader и отправляет форму сам (флаг reentry). Разрешение
  // проверенного снимка поэтому живёт дольше синхронного requestSubmit — до
  // этого повторного submit — и годится только для той же ревизии формы:
  // правка во время чтения требует новой проверки, а не отправки по старой.
  function obFileSubmitReentry(form){
    return typeof obManagedFileSubmitReentry !== 'undefined' && obManagedFileSubmitReentry.has(form);
  }
  document.addEventListener('submit', function(e){
    var form = e.target;
    if (!BEFORE_POST || !form || form.id !== 'main-form' || form.__obBeforePostApproved) return;
    var submitter = e.submitter || null;
    if (!submitter || submitter.name !== '_action' || submitter.value !== 'post') return;
    var granted = form.__obBeforePostApproval || null;
    form.__obBeforePostApproval = null;
    // Повтор файлового обработчика для того же снимка — без второй проверки
    // (разрешение одноразовое).
    if (granted && obFileSubmitReentry(form) && granted.revision === formEditState.revision) return;
    // Let the native-submit controller recover an existing close intent.
    // BeforePost is only for a new operation, never for replay of an old one.
    // The native-submit controller also explains why a busy form cannot post.
    if (formEventPending || closePending || retryableClose) return;
    e.preventDefault();
    if (e.stopImmediatePropagation) e.stopImmediatePropagation();
    else if (e.stopPropagation) e.stopPropagation();
    var approval = {};
    managedBeforePost(false, approval).then(function(ok){
      if (!ok || approval.revision !== formEditState.revision) return;
      form.__obBeforePostApproval = {revision: approval.revision};
      form.__obBeforePostApproved = true;
      try {
        if (typeof form.requestSubmit === 'function') form.requestSubmit(submitter);
        else submitter.click();
      } finally {
        form.__obBeforePostApproved = false;
      }
    });
  }, true);

  // A native submit must not race an unfinished close request. A lost close
  // response is also an unknown commit outcome: BeforeClose may call
  // Object.Write even for discard. Until the exact UUID/body is replayed, a
  // native Save against /new could insert a duplicate outside the close-intent
  // ledger. Reconcile identity first and require a separate submit afterward.
  document.addEventListener('submit', function(e){
    var form = e.target;
    var requestInFlight = closePending;
    var pending = retryableClose;
    var recoveryMode = pending && String(pending.mode || '');
    if (!form || form.id !== 'main-form') return;
	if (beforePostState || formEventPending || formEventWriteUnknown || manualReconcileRequired) {
	  e.preventDefault();
	  if (e.stopImmediatePropagation) e.stopImmediatePropagation();
	  else if (e.stopPropagation) e.stopPropagation();
	  flash((formEventWriteUnknown || manualReconcileRequired)
		? closeMessage('unknownResult', 'Исход операции неизвестен. Проверьте данные в отдельной вкладке и перезагрузите форму; повторная запись заблокирована.')
		: closeMessage('operationPending', 'Команда формы ещё выполняется. Дождитесь её завершения.'), 'err');
	  return;
	}
	if (reloadRequired) {
	  e.preventDefault();
	  if (e.stopImmediatePropagation) e.stopImmediatePropagation();
	  else if (e.stopPropagation) e.stopPropagation();
	  flash(closeMessage('reloadRequired', 'Результат уже сохранён. Скопируйте текущие правки и перезагрузите форму перед продолжением.'), 'err');
	  return;
	}
    var popupSubmit = false;
    try {
      popupSubmit = !!(form.querySelector && form.querySelector('[name="_popup"]')) ||
        !!(location.search && new URLSearchParams(location.search).get('_popup') === '1');
    } catch (_) {}
    if (!requestInFlight && !closeHandoffPending && !pending && !popupSubmit) return;
    e.preventDefault();
    if (e.stopImmediatePropagation) e.stopImmediatePropagation();
    else if (e.stopPropagation) e.stopPropagation();
    // The active controller already owns this snapshot and will adopt any
    // durable identity when it completes. Starting another request is unsafe.
    if (requestInFlight || closeHandoffPending) return;
    if (pending) {
      Promise.resolve(window.obRequestFormClose({reason: pending.reason, mode: recoveryMode})).then(function(decision){
        // An implicit popup submit is itself the save-and-select adapter. If
        // this exact retry recovers a lost terminal result, publish it now;
        // requiring a third Enter would start a fresh intent unnecessarily.
        if (popupSubmit && recoveryMode === 'save_and_select' && decision && decision.allowed) {
		  if (decision.terminal && typeof window.obManagedPostRefCancel === 'function') window.obManagedPostRefCancel(decision);
		  else if (typeof window.obManagedPostRefSaved === 'function') window.obManagedPostRefSaved(decision);
        }
      });
      return;
    }
    // Implicit Enter/requestSubmit in a managed picker must use the same exact
    // save-and-select close intent as its explicit button. A native popup POST
    // would bypass BeforeClose and return the legacy uncorrelated result page.
    Promise.resolve(window.obRequestFormClose({reason: 'ok', mode: 'save_and_select'})).then(function(decision){
      if (!decision || !decision.allowed) return;
		  if (decision.terminal && typeof window.obManagedPostRefCancel === 'function') window.obManagedPostRefCancel(decision);
		  else if (typeof window.obManagedPostRefSaved === 'function') window.obManagedPostRefSaved(decision);
    });
  }, true);

  // Standalone managed form: shell/popup adapters handle their own final step.
  // Here the allowed decision permits a same-origin navigation back to the list.
  document.addEventListener('click', function(e){
    if (e.defaultPrevented || window.__obEmbedded || !e.target || !e.target.closest) return;
    var link = e.target.closest('[data-ob-close-tab]');
    if (!link) return;
    e.preventDefault();
    var reason = (link.dataset && link.dataset.obCloseReason) || 'cross';
    Promise.resolve(window.obRequestFormClose({reason: reason})).then(function(decision){
      if (!decision || !decision.allowed) return;
      window.obFinalizeFormClose();
      var href = link.getAttribute('href') || '/ui/';
      window.location.assign(href);
    });
  });

  // Отслеживание «грязной» формы — чтобы Esc/закрытие спрашивало подтверждение
  // только при наличии несохранённых изменений. Плюс пометка несохранённого
  // документа звёздочкой в заголовке вкладки браузера (аналог «*» в 1С) и
  // предупреждение при ЛЮБОМ уходе со страницы — крестик, клик по ссылке,
  // закрытие/обновление вкладки.
  // Сохранить реквизиты формы перед полной отправкой и вернуть после перезагрузки.
  obManagedReady(restoreFormAttrs);
  document.addEventListener('submit', function(e){
    const form = e.target;
    if (!form || !form.querySelectorAll) return;
    if (form.id === 'main-form') stashFormAttrs();

    const fileHelpers = Array.prototype.slice.call(form.querySelectorAll('[data-ob-file-content-for]'));
    if (!fileHelpers.length || obManagedFileSubmitReentry.has(form)) return;

    // В том числе implicit submit по Enter должен быть остановлен до первого
    // await: иначе браузер успеет отправить пустой backing textarea.
    e.preventDefault();
    e.stopPropagation();
    if (obManagedFileSubmitPending.has(form)) return;
    if (!obManagedSubmitAllowed(form)) return;
    obManagedFileSubmitPending.add(form);

    const submitter = e.submitter || null;
    Promise.resolve(awaitCurrentFileReads(fileHelpers)).then(function(ok){
      if (!ok) return;
      // Пока FileReader работал, пользователь мог закончить другую ячейку
      // SlickGrid. Повторно коммитим/sync-им grid state непосредственно перед
      // native submit; confirm второй раз не показываем.
      try {
        if (!obManagedGridSubmitAllowed(form)) return;
      } catch (err) {
        flash('Не удалось синхронизировать таблицу: ' + (err && err.message ? err.message : err), 'err');
        return;
      }

      const proto = window.HTMLFormElement && window.HTMLFormElement.prototype;
      const requestSubmit = proto && typeof proto.requestSubmit === 'function'
        ? proto.requestSubmit
        : (typeof form.requestSubmit === 'function' ? form.requestSubmit : null);
      const nativeSubmit = proto && typeof proto.submit === 'function'
        ? proto.submit
        : (typeof form.submit === 'function' ? form.submit : null);

      obManagedFileSubmitReentry.add(form);
      try {
        if (requestSubmit) {
          // submitter мог исчезнуть из DOM за время чтения; тогда безопаснее
          // повторить implicit submit без него, чем получить NotFoundError.
          if (submitter && (!('form' in submitter) || submitter.form === form) && !submitter.disabled) {
            requestSubmit.call(form, submitter);
          } else {
            requestSubmit.call(form);
          }
          return;
        }
        if (!nativeSubmit) throw new Error('браузер не поддерживает отправку формы');

        // Старый браузер без requestSubmit(): validation/confirm уже выполнены
        // выше. Временное поле сохраняет name/value нажатой submit-кнопки.
        let submitterInput = null;
        if (submitter && submitter.name && !submitter.disabled) {
          submitterInput = document.createElement('input');
          submitterInput.type = 'hidden';
          submitterInput.name = submitter.name;
          submitterInput.value = submitter.value || '';
          form.appendChild(submitterInput);
        }
        try {
		  if (form.id === 'main-form') window.obSetManagedFormDirty(false);
          nativeSubmit.call(form);
          if (form.id === 'main-form') window.obManagedNativeSubmitStarted();
        } finally {
          if (submitterInput) submitterInput.remove();
        }
      } catch (err) {
        flash('Не удалось отправить форму: ' + (err && err.message ? err.message : err), 'err');
      } finally {
        obManagedFileSubmitReentry.delete(form);
      }
    }).catch(function(err){
      flash('Не удалось дождаться чтения файла: ' + (err && err.message ? err.message : err), 'err');
    }).finally(function(){
      obManagedFileSubmitPending.delete(form);
    });
  }, true);

  window._obFormDirty = false;
  var _obBaseTitle = document.title;
  setManagedFormDirty(cfg.initialDirty === true);
  function _obMarkDirty(e){
	window.obSetManagedFormDirty(true);
    if (e && e.target && controlSubmittable(e.target) && !e.target.readOnly && e.target.type !== 'hidden') {
      controlEditRevisions.set(e.target, formEditState.revision);
    }
  }
  document.addEventListener('input',  function(e){ if (e.target && e.target.closest && e.target.closest('#main-form')) _obMarkDirty(e); }, true);
  document.addEventListener('change', function(e){ if (e.target && e.target.closest && e.target.closest('#main-form')) _obMarkDirty(e); }, true);
  // «Грязный» флаг сбрасывает финальный submit-handler только после всех
  // проверок. Сбрасывать его здесь нельзя: obGridSync ниже ещё может запретить
  // отправку из-за незавершённой/невалидной правки ячейки.
  window.addEventListener('beforeunload', function(e){
    if (window._obFormDirty) { e.preventDefault(); e.returnValue = ''; return ''; }
  });

  // Esc — отмена незаконченного ввода / закрытие формы (как в 1С). Порядок:
  //   1) открыт модальный диалог (подбор/выбор ссылки) → закрыть его;
  //   2) открыт выпадающий список ячейки-ссылки → закрыть только список;
  //   3) активен редактор ячейки грида → отменить правку ячейки (форму НЕ
  //      закрываем);
  //   4) фокус в поле ввода → снять фокус (отменить ввод);
  //   5) иначе → закрыть форму (с подтверждением, если были изменения).
  //
  // ВАЖНО: слушатель в ФАЗЕ ПЕРЕХВАТА (capture=true). В фазе всплытия SlickGrid
  // успевал отменить правку РАНЬШЕ нас, editor-lock становился неактивным, и мы
  // ошибочно закрывали документ прямо из редактирования ячейки.
  function consumeManagedEscape(e){
    e.preventDefault();
    if (typeof e.stopImmediatePropagation === 'function') e.stopImmediatePropagation();
    else e.stopPropagation();
  }
  document.addEventListener('keydown', function(e){
    if (e.key !== 'Escape' && e.keyCode !== 27) return;
    if (window.obImageViewerIsOpen && window.obImageViewerIsOpen()) {
      window.obImageViewerClose(); consumeManagedEscape(e); return;
    }
    var modal = document.getElementById('ob-managed-close-confirm') || document.getElementById('_ref-create-modal') || document.getElementById('_item-picker-modal') || document.getElementById('_ref-picker-modal');
    if (modal) {
      if (typeof modal._obClose === 'function') modal._obClose();
      else modal.remove();
      consumeManagedEscape(e); return;
    }
    // Выпадающий список ячейки-ссылки закрываем ДО проверки editor-lock: этот
    // слушатель в фазе перехвата, и без отдельной ветки Esc из подбора отменял
    // бы всю правку ячейки, а не только список.
    if (window._obRefDropdown && window._obRefDropdown.close) {
      window._obRefDropdown.close(); consumeManagedEscape(e); return;
    }
    var grids = window._obGrids || {};
    for (var tp in grids) {
      var lock = grids[tp].grid && grids[tp].grid.getEditorLock && grids[tp].grid.getEditorLock();
      if (lock && lock.isActive()) { lock.cancelCurrentEdit(); consumeManagedEscape(e); return; }
    }
    var ae = document.activeElement;
    if (ae && /^(INPUT|SELECT|TEXTAREA)$/.test(ae.tagName) && !ae.readOnly && ae.type !== 'submit' && ae.type !== 'button') {
      ae.blur(); consumeManagedEscape(e); return;
    }
    // The canonical object-form Close control is a button. Keep legacy
    // anchors as fallbacks for older/custom templates, but always route Esc
    // through the same close controller as an explicit Close click.
    var cancel = document.querySelector('button[data-ob-form-close=""], [data-ob-close-tab], a.btn-cancel');
    if (cancel) {
      if (cancel.dataset) cancel.dataset.obCloseReason = 'escape';
      consumeManagedEscape(e); cancel.click();
      if (cancel.dataset) delete cancel.dataset.obCloseReason;
    }
  }, true);
})();

// addVtRow — JS для добавления строки в ValueTable (формовый атрибут-таблица).
function addVtRow(vtName, fields, tbodyOverride) {
  var tbody = tbodyOverride || document.getElementById("vt-body-" + vtName);
  if (!tbody || tbody.getAttribute('data-ob-table-readonly') === '1') return;
  var idx = tbody.rows.length;
  var tr = document.createElement("tr");
  var fieldTypes = (tbody.getAttribute("data-vt-fields") || "").split(",");
  fields.forEach(function(fn, i) {
    var td = document.createElement("td");
    var inp = document.createElement("input");
    inp.name = "vt." + vtName + "." + idx + "." + fn;
    var ft = (fieldTypes[i] || "").split("|")[1] || "";
    if (ft === "number") {
      inp.type = "number"; inp.step = "any";
      inp.setAttribute("data-vt-num", fn);
    } else if (ft === "bool") {
      inp.type = "checkbox"; inp.value = "true";
    } else {
      inp.type = "text";
    }
    td.appendChild(inp);
    tr.appendChild(td);
  });
  var tdDel = document.createElement("td");
  tdDel.setAttribute("data-ob-row-action", "");
  var btn = document.createElement("button");
  btn.type = "button"; btn.className = "del-btn"; btn.textContent = "×";
  btn.setAttribute("data-ob-remove-row", "");
  tdDel.appendChild(btn);
  tr.appendChild(tdDel);
  tbody.appendChild(tr);
}

function obManagedClosestSelect(btn) {
  var target = btn.getAttribute('data-ob-ref-picker') || btn.getAttribute('data-ob-ref-current') || '';
  if (target && target !== 'closest') return document.getElementById(target);
  var root = btn.parentElement || (btn.closest && btn.closest('td')) || document;
  return root && root.querySelector ? root.querySelector('select') : null;
}

function obManagedParseFieldMeta(raw) {
  return String(raw || '').split(',').filter(Boolean).map(function (s) {
    var idx = s.indexOf('|');
    if (idx < 0) return { name: s, type: 'string' };
    var rest = s.slice(idx + 1);
    var refIdx = rest.indexOf(':');
    return { name: s.slice(0, idx), type: refIdx >= 0 ? rest.slice(0, refIdx) : rest };
  }).filter(function (f) { return f.name !== ''; });
}

function obManagedAdjacentTableBody(btn, tpName, metadataAttr) {
  var table = btn && btn.previousElementSibling;
  if (!table || !table.getAttribute || !table.querySelector ||
      table.getAttribute('data-ob-dom-table') !== tpName) return null;
  var tbody = table.querySelector('tbody[' + metadataAttr + ']');
  return tbody && !obManagedTableReadOnly(tbody) ? tbody : null;
}

// obManagedHideRowColumns прячет ячейки скрытых колонок в одной строке.
// offset — сколько служебных ячеек идёт перед колонками реквизитов (галочка
// выделения у ТЧ с командами).
function obManagedHideRowColumns(tr, fields, hiddenNames, offset) {
  if (!tr || !tr.cells || !hiddenNames || !hiddenNames.length) return;
  for (var i = 0; i < fields.length; i++) {
    if (hiddenNames.indexOf(fields[i]) < 0) continue;
    var cell = tr.cells[(offset || 0) + i];
    if (cell) cell.style.display = 'none';
  }
}

function obManagedAddTpRow(btn) {
  var tpName = btn.getAttribute('data-ob-add-tp') || '';
  var elementName = btn.getAttribute('data-ob-element') || '';
  var tbody = obManagedAdjacentTableBody(btn, tpName, 'data-tp-fields') ||
    obManagedWritableTableBody('tp-body-' + tpName, 'data-tp-fields', elementName);
  if (!tpName || !tbody || typeof addTpRow !== 'function') return;
  var meta = obManagedParseFieldMeta(tbody.getAttribute('data-tp-fields') || '');
  var fields = meta.map(function (f) { return f.name; });
  var nums = meta.filter(function (f) { return f.type === 'number'; }).map(function (f) { return f.name; });
  var bools = meta.filter(function (f) { return f.type === 'bool'; }).map(function (f) { return f.name; });
  var dates = meta.filter(function (f) { return f.type === 'date'; }).map(function (f) { return f.name; });
  addTpRow(tpName, fields, nums, tbody.rows.length, tbody, obManagedVirtualColumnNames(tbody), bools, dates);
  // Новая строка строится по data-tp-fields, где скрытые колонки перечислены
  // наравне с показываемыми (без них значения не уехали бы на сервер). Прячем
  // их ячейки так же, как это делают первичный рендер и applyTableParts.
  obManagedHideRowColumns(tbody.rows[tbody.rows.length - 1], fields,
    obManagedHiddenColumnNames(tbody), tbody.getAttribute('data-tp-cmd') === '1' ? 1 : 0);
  var table = tbody.closest && tbody.closest('table[data-ob-dom-table]');
  if (table && window.obDOMNotifyMutation) window.obDOMNotifyMutation(table, 'add');
}

function obManagedAddVtRow(btn) {
  var vtName = btn.getAttribute('data-ob-add-vt') || '';
  var tbody = obManagedWritableTableBody('vt-body-' + vtName, 'data-vt-fields');
  if (!vtName || !tbody || typeof addVtRow !== 'function') return;
  var fields = obManagedParseFieldMeta(tbody.getAttribute('data-vt-fields') || '').map(function (f) { return f.name; });
  addVtRow(vtName, fields, tbody);
  if (window.obSetManagedFormDirty) window.obSetManagedFormDirty(true);
}

function obManagedRemoveRow(btn) {
  var tr = btn && btn.closest && btn.closest('tr');
  if (!tr) return false;
  var table = tr.closest && tr.closest('table[data-ob-dom-table]');
  var body = tr.parentElement;
  var index = tr.sectionRowIndex;
  tr.remove();
  if (window.obSetManagedFormDirty) window.obSetManagedFormDirty(true);
  if (table && body && window.obDOMFinishMutation) {
    var next = body.rows.length ? body.rows[Math.min(Math.max(index, 0), body.rows.length - 1)] : null;
    window.obDOMFinishMutation(table, next, false);
    if (window.obDOMNotifyMutation) window.obDOMNotifyMutation(table, 'delete');
  }
  return true;
}

function obManagedSubmitAllowed(form) {
  var msg = form.getAttribute('data-ob-confirm');
  if (msg && !confirm(msg)) return false;
  return obManagedGridSubmitAllowed(form);
}

function obManagedGridSubmitAllowed(form) {
  if (form.hasAttribute('data-ob-grid-sync') && window.obGridSync) {
    // Незавершённая правка ячейки не даёт записать документ: причину показал
    // обработчик onValidationError, пользователю есть что исправить (или Esc).
    if (window.obGridSync() === false) return false;
  }
  return true;
}

var obManagedFrameDocumentToken = typeof window.obFrameCloseDocumentToken === 'string'
  ? window.obFrameCloseDocumentToken : '';

function obManagedPostRefCancel(decision) {
	if (!decision || decision.allowed !== true || !decision.intentId ||
		(decision.mode === 'save_and_select' && decision.terminal !== true)) return false;
  try {
    parent.postMessage({
      source: 'obRefCancel',
      allowed: true,
      intentId: String(decision.intentId),
      documentToken: obManagedFrameDocumentToken,
      error: decision.error ? String(decision.error) : ''
    }, window.location.origin);
    return true;
  } catch (_) {
    return false;
  }
}

function obManagedPostRefSaved(decision) {
	if (!decision || decision.allowed !== true || !decision.intentId || !decision.savedId || decision.mode !== 'save_and_select') return false;
  try {
    parent.postMessage({
      source: 'obRefCreate',
      id: String(decision.savedId),
      label: decision.savedLabel ? String(decision.savedLabel) : String(decision.savedId),
      allowed: true,
      intentId: String(decision.intentId),
      documentToken: obManagedFrameDocumentToken,
      error: decision.error ? String(decision.error) : ''
    }, window.location.origin);
    return true;
  } catch (_) {
    return false;
  }
}
window.obManagedPostRefSaved = obManagedPostRefSaved;

function obManagedInitDelegates() {
  document.addEventListener('click', function (e) {
    // data-ob-toggle-next НЕ обрабатываем здесь: managed-форма всегда грузит и
    // ui.js (из шаблона "head"), где этот же делегат уже висит на document.
    // Дублирование переключало бы display дважды (none→block→none) за один клик
    // и dropdown «Печать ▾»/«Ввести на основании» не открывался бы — issue #309.
    var btn = e.target && e.target.closest ? e.target.closest('[data-ob-ref-picker],[data-ob-ref-current],[data-ob-file-trigger],[data-ob-fire-click],[data-ob-grid-add],[data-ob-grid-del],[data-ob-add-tp],[data-ob-add-vt],[data-ob-remove-row],[data-ob-ref-cancel],[data-ob-form-close]') : null;
    if (!btn) return;
    if (btn.disabled || btn.getAttribute('aria-disabled') === 'true') return;

    if (btn.hasAttribute('data-ob-form-close')) {
      e.preventDefault();
      var mode = btn.getAttribute('data-ob-form-close') || '';
      var reason = btn.getAttribute('data-ob-close-reason') || (mode === 'save' ? 'ok' : (mode === 'post' ? 'post_and_close' : 'close'));
      if (window.__obEmbedded && mode !== 'save_and_select' && window.parent && window.parent !== window) {
        if (typeof window.obBeginManagedCloseHandoff === 'function') window.obBeginManagedCloseHandoff();
        try {
          window.parent.postMessage({source: 'obCloseTab', reason: reason, mode: mode}, window.location.origin);
        } catch (_) {
          if (typeof window.obCancelManagedCloseHandoff === 'function') window.obCancelManagedCloseHandoff();
        }
        return;
      }
      var request = window.obRequestFormClose;
      if (typeof request !== 'function') return;
      btn.disabled = true;
      Promise.resolve(request({reason: reason, mode: mode || undefined})).then(function(decision){
        if (!decision || !decision.allowed) return;
        if (mode === 'save_and_select') {
		  if (decision.terminal) obManagedPostRefCancel(decision);
		  else obManagedPostRefSaved(decision);
          return;
        }
        window.obFinalizeFormClose();
        var href = btn.getAttribute('data-ob-close-href') || btn.getAttribute('href') || '/ui/';
        window.location.assign(href);
      }).finally(function(){ btn.disabled = false; });
      return;
    }

    if (btn.hasAttribute('data-ob-ref-cancel')) {
      e.preventDefault();
      var requestClose = window.obRequestFormClose;
      if (typeof requestClose !== 'function') {
        if (window.obFlash) {
          var unavailable = window.obManagedCloseMessage
            ? window.obManagedCloseMessage('controllerUnavailable', 'Проверка закрытия недоступна. Форма оставлена открытой.')
            : 'Проверка закрытия недоступна. Форма оставлена открытой.';
          window.obFlash(unavailable, 'err');
        }
        return;
      }
      Promise.resolve(requestClose({reason: 'popup_cancel'})).then(function(decision){
        if (!decision || !decision.allowed) return;
        if (!obManagedPostRefCancel(decision) && window.obFlash) {
          var notConfirmed = window.obManagedCloseMessage
            ? window.obManagedCloseMessage('controllerUnavailable', 'Проверка закрытия недоступна. Форма оставлена открытой.')
            : 'Проверка закрытия недоступна. Форма оставлена открытой.';
          window.obFlash(notConfirmed, 'err');
        }
      });
      return;
    }
    if (btn.hasAttribute('data-ob-ref-picker')) {
      e.preventDefault();
      var pickSel = obManagedClosestSelect(btn);
      // Тот же щелчок ловит и делегат формы в ui.js: окно — один раз.
      if (pickSel && typeof window.obOpenRefPickerOnce === 'function') window.obOpenRefPickerOnce(e, pickSel);
      else if (pickSel && typeof openRefPicker === 'function') openRefPicker(pickSel);
      return;
    }
    if (btn.hasAttribute('data-ob-ref-current')) {
      e.preventDefault();
      var curSel = obManagedClosestSelect(btn);
      if (curSel && typeof openRefCurrent === 'function') openRefCurrent(curSel);
      return;
    }
    if (btn.hasAttribute('data-ob-file-trigger')) {
      e.preventDefault();
      var file = document.getElementById(btn.getAttribute('data-ob-file-trigger') || '');
      if (file) file.click();
      return;
    }
    if (btn.hasAttribute('data-ob-fire-click')) {
      e.preventDefault();
      var params = {};
      var tp = btn.getAttribute('data-ob-fire-tp') || '';
      if (tp) params._tp = tp;
      if (window.obFire) window.obFire(btn.getAttribute('data-ob-fire-click') || '', 'Нажатие', params);
      return;
    }
    if (btn.hasAttribute('data-ob-grid-add')) {
      e.preventDefault();
      if (window.obGridAddRow) window.obGridAddRow(btn.getAttribute('data-ob-grid-add') || '');
      return;
    }
    if (btn.hasAttribute('data-ob-grid-del')) {
      e.preventDefault();
      if (window.obGridDelRow) window.obGridDelRow(btn.getAttribute('data-ob-grid-del') || '');
      return;
    }
    if (btn.hasAttribute('data-ob-add-tp')) {
      e.preventDefault();
      obManagedAddTpRow(btn);
      return;
    }
    if (btn.hasAttribute('data-ob-add-vt')) {
      e.preventDefault();
      obManagedAddVtRow(btn);
      return;
    }
    if (btn.hasAttribute('data-ob-remove-row')) {
      e.preventDefault();
      obManagedRemoveRow(btn);
    }
  });

  function obManagedNormalizeHotkey(value) {
    if (typeof window.obNormalizeFormHotkey === 'function') return window.obNormalizeFormHotkey(value);
    return '';
  }

  function obManagedEventHotkey(e) {
    if (!e || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return '';
    return obManagedNormalizeHotkey(e.key || e.code || '');
  }

  document.addEventListener('keydown', function (e) {
    var hotkey = obManagedEventHotkey(e);
    if (!hotkey) return;
    if ((typeof obHasBlockingModal === 'function' && obHasBlockingModal()) ||
        document.getElementById('_ref-picker-modal') || document.getElementById('_item-picker-modal') ||
        document.getElementById('_ref-create-modal')) return;
    var form = document.getElementById('main-form');
    if (!form || !document.contains(form)) return;
    var target = e.target;
    if (target && target !== document.body && !form.contains(target)) return;
    var btn = typeof window.obResolveActionableFormHotkey === 'function'
      ? window.obResolveActionableFormHotkey(hotkey) : null;
    if (!btn) return;
    e.preventDefault();
    btn.click();
  });

  document.addEventListener('change', function (e) {
    var el = e.target;
    if (!el || !el.getAttribute) return;
    if (el.hasAttribute('data-ob-file-pick-path') && window.obFilePick) {
      window.obFilePick(el, el.getAttribute('data-ob-file-pick-path') || '', el.getAttribute('data-ob-file-pick-content') || '');
      return;
    }
    var fire = el.getAttribute('data-ob-fire-change');
    if (fire && window.obFire) window.obFire(fire, 'ПриИзменении');
  });

  // BEGIN onebase-free-choice
  // choice_free_input (ПолеСписка): строка ввода со своим списком вариантов.
  // Выбор варианта записывает его в строку и шлёт change — тот же путь, что
  // ручной ввод (ПриИзменении через data-ob-fire-change). Список открывают
  // кнопка ▾, Alt+↓ или ↓; при открытом списке ввод фильтрует варианты,
  // ↑/↓ — выбор строки, Enter — взять, Esc — закрыть, Tab — уйти со своим текстом.
  function obFreeChoiceParts(node) {
    var box = node && node.closest ? node.closest('[data-ob-free-choice]') : null;
    if (!box) return null;
    return { box: box, input: box.querySelector('[data-ob-free-choice-input]'),
      list: box.querySelector('.ob-free-choice-list') };
  }
  function obFreeChoiceOpts(p) {
    return Array.prototype.slice.call(p.list.querySelectorAll('.ob-free-choice-opt')).filter(function (o) { return !o.hidden; });
  }
  function obFreeChoiceClose(p) {
    if (!p || p.list.hidden) return;
    p.list.hidden = true;
    p.list.querySelectorAll('.ob-free-choice-opt.active').forEach(function (o) { o.classList.remove('active'); });
  }
  function obFreeChoiceOpen(p, filter) {
    if (!p.input || p.input.readOnly || p.input.disabled) {
      obFreeChoiceClose(p);
      return;
    }
    var q = (filter || '').toLowerCase();
    p.list.querySelectorAll('.ob-free-choice-opt').forEach(function (o) {
      o.hidden = !!q && o.textContent.toLowerCase().indexOf(q) < 0 && (o.getAttribute('data-value') || '').toLowerCase().indexOf(q) < 0;
      if (o.hidden) o.classList.remove('active');
    });
    p.list.hidden = obFreeChoiceOpts(p).length === 0;
  }
  function obFreeChoicePick(p, opt) {
    if (!p.input || p.input.readOnly || p.input.disabled || opt.hidden) {
      obFreeChoiceClose(p);
      return;
    }
    var v = opt.getAttribute('data-value') || '';
    obFreeChoiceClose(p);
    p.input.focus();
    if (p.input.value === v) return;
    p.input.value = v;
    p.input.dispatchEvent(new Event('input', { bubbles: true }));
    p.input.dispatchEvent(new Event('change', { bubbles: true }));
  }
  function obFreeChoiceMove(p, step) {
    var opts = obFreeChoiceOpts(p);
    if (!opts.length) return;
    var cur = opts.findIndex(function (o) { return o.classList.contains('active'); });
    if (cur >= 0) opts[cur].classList.remove('active');
    var next = cur < 0 ? (step > 0 ? 0 : opts.length - 1) : (cur + step + opts.length) % opts.length;
    opts[next].classList.add('active');
    opts[next].scrollIntoView({ block: 'nearest' });
  }
  document.addEventListener('mousedown', function (e) {
    var t = e.target;
    var opt = t && t.closest ? t.closest('.ob-free-choice-opt') : null;
    if (opt) {
      e.preventDefault(); // фокус остаётся в строке ввода
      obFreeChoicePick(obFreeChoiceParts(opt), opt);
      return;
    }
    var btn = t && t.closest ? t.closest('.ob-free-choice-btn') : null;
    if (btn) {
      e.preventDefault();
      var p = obFreeChoiceParts(btn);
      if (p.list.hidden) { obFreeChoiceOpen(p, ''); p.input.focus(); } else obFreeChoiceClose(p);
      return;
    }
    document.querySelectorAll('[data-ob-free-choice] .ob-free-choice-list:not([hidden])').forEach(function (l) {
      if (!l.parentNode.contains(t)) obFreeChoiceClose(obFreeChoiceParts(l));
    });
  });
  document.addEventListener('keydown', function (e) {
    var t = e.target;
    if (!t || !t.hasAttribute || !t.hasAttribute('data-ob-free-choice-input')) return;
    var p = obFreeChoiceParts(t);
    var open = !p.list.hidden;
    if (e.key === 'ArrowDown' || e.key === 'Down') {
      e.preventDefault();
      if (!open) { obFreeChoiceOpen(p, ''); return; }
      obFreeChoiceMove(p, 1);
    } else if (e.key === 'ArrowUp' || e.key === 'Up') {
      if (!open) return;
      e.preventDefault();
      obFreeChoiceMove(p, -1);
    } else if (e.key === 'Enter') {
      if (!open) return;
      var act = p.list.querySelector('.ob-free-choice-opt.active');
      e.preventDefault(); e.stopPropagation(); // Enter со списком не отправляет форму
      if (act) obFreeChoicePick(p, act); else obFreeChoiceClose(p);
    } else if (e.key === 'Escape' || e.key === 'Esc') {
      if (!open) return;
      e.preventDefault(); e.stopPropagation(); // Esc закрывает список, а не форму
      obFreeChoiceClose(p);
    } else if (e.key === 'Tab') {
      obFreeChoiceClose(p);
    }
  }, true);
  document.addEventListener('input', function (e) {
    var t = e.target;
    if (!t || !t.hasAttribute || !t.hasAttribute('data-ob-free-choice-input') || !e.isTrusted) return;
    var p = obFreeChoiceParts(t);
    if (!p.list.hidden) obFreeChoiceOpen(p, t.value);
  });
  document.addEventListener('focusout', function (e) {
    var t = e.target;
    if (!t || !t.hasAttribute || !t.hasAttribute('data-ob-free-choice-input')) return;
    obFreeChoiceClose(obFreeChoiceParts(t));
  });
  // END onebase-free-choice

  // Маска ввода (#763). `mask` — это регулярное выражение проверки, оно ничего
  // не подставляет; настоящий шаблон объявляется ключом input_mask и работает
  // здесь: заполнители 0 (цифра), X (буква), * (цифра или буква), остальные
  // символы литеральные и ставятся сами.
  //
  // Формат «набрал 123456 → в поле 12.34.56» — это ровно то, чего ждут от
  // «маски», и без него настройка выглядела бы работающей наполовину.
  //
  // Висячий разделитель не дописываем: после «12» в поле остаётся «12», а точка
  // появится вместе со следующей цифрой. Иначе пользователь, набравший половину
  // и ушедший с поля, сохранил бы «12.» — значение с мусорным хвостом, которое
  // ещё и не пройдёт pattern.
  function obApplyInputMask(mask, raw) {
    var out = '';
    var i = 0;
    for (var m = 0; m < mask.length && i < raw.length; m++) {
      var slot = mask.charAt(m);
      if (slot !== '0' && slot !== 'X' && slot !== '*') {
        // Литерал: если пользователь набрал его сам — съедаем, иначе ставим за
        // него. Иначе повторный ввод «12.» давал бы «12..».
        out += slot;
        if (raw.charAt(i) === slot) i++;
        continue;
      }
      // Пропускаем символы, не подходящие под заполнитель: вставка из буфера с
      // разделителями не должна ломать раскладку.
      while (i < raw.length && !obInputMaskFits(slot, raw.charAt(i))) i++;
      if (i >= raw.length) break;
      out += raw.charAt(i++);
    }
    return out;
  }

  function obInputMaskFits(slot, ch) {
    var digit = ch >= '0' && ch <= '9';
    if (slot === '0') return digit;
    var letter = ch.toLowerCase() !== ch.toUpperCase();
    if (slot === 'X') return letter;
    return digit || letter;
  }

  // obInputMaskCaret — куда поставить каретку после форматирования.
  //
  // Присваивание el.value само по себе отправляет каретку в конец, поэтому
  // «ничего не делать» — не значит «сохранить позицию»: правка в середине поля
  // выбрасывала бы курсор в хвост на каждом нажатии. Считаем позицию честно:
  // прогоняем через маску ту часть ввода, что была ДО каретки, — её длина и
  // есть новое положение.
  function obInputMaskCaret(mask, raw, caret) {
    if (caret === null || caret === undefined) return null;
    return obApplyInputMask(mask, raw.slice(0, caret)).length;
  }

  function obHandleInputMask(el) {
    var mask = el.getAttribute('data-ob-input-mask');
    if (!mask) return;
    var caret = obInputMaskCaret(mask, el.value, el.selectionStart);
    var next = obApplyInputMask(mask, el.value);
    if (next === el.value) return;
    el.value = next;
    if (caret !== null && el.setSelectionRange) el.setSelectionRange(caret, caret);
  }

  document.addEventListener('input', function (e) {
    var el = e.target;
    if (el && el.getAttribute && el.getAttribute('data-ob-input-mask')) obHandleInputMask(el);
    if (el && el.hasAttribute && el.hasAttribute('data-ob-recalc-tp-row') && typeof recalcTpRow === 'function') recalcTpRow(el);
  });

  document.addEventListener('focusin', function (e) {
    var el = e.target;
    var name = el && el.getAttribute ? el.getAttribute('data-ob-list-choice') : '';
    if (name && window.obStartListChoice) window.obStartListChoice(name);
  });

  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form || !form.getAttribute) return;
    // Первый submit с файловым helper уже синхронно остановил capture-handler;
    // повторный requestSubmit проходит сюда после успешного чтения и не должен
    // второй раз показывать confirm или синхронизировать грид.
    if (!obManagedFileSubmitReentry.has(form) && !obManagedSubmitAllowed(form)) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    // Все синхронные veto пройдены: штатная навигация после submit не должна
    // показывать предупреждение о несохранённых данных.
	if (form.id === 'main-form' && !e.defaultPrevented) window.obSetManagedFormDirty(false);
  });
}

obManagedReady(obManagedInitDelegates);

// SlickGrid initializer for managed-form table parts (plan 48).
// Порядок колонок таблицы формы за пользователем (как в 1С): сервер отдаёт
// сохранённый порядок в data-sg-order, перетаскивание заголовка его меняет.
// Перестановка идёт НА МЕСТЕ массива columns: обработчики грида берут
// колонку как columns[args.cell], и копия массива разошлась бы с показом.
function obGridParseOrder(raw) {
  var order;
  try { order = JSON.parse(raw || "null"); } catch (e) { return []; }
  if (!Array.isArray(order)) return [];
  return order.filter(function(id) { return typeof id === "string" && id !== ""; });
}
function obGridApplyOrder(columns, order) {
  if (!columns || !order || !order.length) return false;
  var byId = Object.create(null), used = Object.create(null), out = [], i;
  for (i = 0; i < columns.length; i++) byId[columns[i].id] = columns[i];
  for (i = 0; i < order.length; i++) {
    var id = order[i];
    if (Object.prototype.hasOwnProperty.call(byId, id) && !used[id]) { out.push(byId[id]); used[id] = true; }
  }
  // Колонки, которых нет в сохранённом порядке (добавили в форму позже), —
  // после переставленных, в своём порядке.
  for (i = 0; i < columns.length; i++) if (!used[columns[i].id]) out.push(columns[i]);
  var changed = false;
  for (i = 0; i < out.length; i++) if (out[i] !== columns[i]) { changed = true; break; }
  columns.length = 0;
  Array.prototype.push.apply(columns, out);
  return changed;
}
function obGridMoveColumn(columns, from, to) {
  if (!columns || from === to || from < 0 || to < 0 || from >= columns.length || to >= columns.length) return false;
  var col = columns.splice(from, 1)[0];
  columns.splice(to, 0, col);
  return true;
}
// obGridKeepDeclaredWidths — у таблицы с объявленными ширинами (`width`
// колонки), которая в видимую область не помещается, ширины сохраняются, а
// таблица прокручивается по горизонтали. autosizeColumns подгоняет сумму
// ширин под контейнер: при сотне колонок табеля каждая ужималась до минимума
// и подписи превращались в «1…». Таблица без объявленных ширин или
// помещающаяся — false: её по-прежнему растягивает autosizeColumns.
function obGridKeepDeclaredWidths(grid, available) {
  var cols = grid.getColumns();
  var declared = false, total = 0;
  for (var i = 0; i < cols.length; i++) {
    if (cols[i].obWidth) declared = true;
    total += cols[i].obWidth || 120;
  }
  if (!declared || !(available > 0) || total <= available) return false;
  var changed = false;
  for (var j = 0; j < cols.length; j++) {
    var want = cols[j].obWidth || 120;
    if (cols[j].width !== want) { cols[j].width = want; changed = true; }
  }
  if (changed) grid.setColumns(cols);
  return true;
}

// obGridAutosize — подгонка помещающейся таблицы под контейнер. Свободное
// место получают колонки без объявленной ширины: legacy-autosize SlickGrid
// растягивает пропорционально все resizable-колонки, и `width: 130` у «Даты»
// превращался бы в 200 с лишним. На время подгонки объявленные колонки
// исключаются из неё (resizable=false), затем перетаскивание им возвращается.
function obGridAutosize(grid) {
  var cols = grid.getColumns(), locked = [];
  for (var i = 0; i < cols.length; i++) {
    if (!cols[i].obWidth || cols[i].resizable === false) continue;
    cols[i].width = cols[i].obWidth;
    cols[i].resizable = false;
    locked.push(cols[i]);
  }
  try {
    grid.autosizeColumns();
  } finally {
    for (var j = 0; j < locked.length; j++) locked[j].resizable = true;
  }
}

function obGridColumnIds(columns) {
  return (columns || []).map(function(c) { return c.id; });
}

// Grids are stored in window._obGrids = {tpName: {grid, dataView, columns}}.
(function(){
  window._obGrids = window._obGrids || {};
  window._obGridViews = window._obGridViews || [];

  // resizeGrid — пересчитывает геометрию грида и растягивает колонки на всю
  // ширину контейнера. Критично для ТЧ на вкладках/в свёрнутых группах: при
  // инициализации в скрытом (display:none) контейнере SlickGrid меряет ширину
  // 0 и autosizeColumns схлопывает колонки в узкую полоску. Поэтому ресайзим
  // только видимый грид (offsetParent != null) — и повторяем при показе вкладки.
  function resizeGrid(g) {
    if (!g || !g.div || g.div.offsetParent === null) return;
    g.grid.resizeCanvas();
    if (!obGridKeepDeclaredWidths(g.grid, g.div.clientWidth)) obGridAutosize(g.grid);
    updateTotals(g); // footer-ячейки пересоздаются при re-render — обновляем суммы
  }

  // enableColumnReorder — перетаскивание заголовков колонок (HTML5 drag and
  // drop: vendored SlickGrid без Sortable.js свой reorder не включает) и
  // сохранение порядка за пользователем; «Стандартный порядок колонок»
  // возвращает порядок формы.
  // Очередь общая для одного ключа, включая повторные представления таблицы.
  var gridOrderSaves = Object.create(null);
  function enableColumnReorder(state, defaultIds) {
    var div = state.div, grid = state.grid;
    var key = div.getAttribute("data-sg-layout");
    if (!key) return;
    var host = div.parentNode;
    var resetBtn = host && host.querySelector ? host.querySelector('[data-ob-grid-order-reset]') : null;
    var dragFrom = -1;
    function headerCells() {
      return Array.prototype.slice.call(div.querySelectorAll(".slick-header-columns .slick-header-column"));
    }
    function headerOf(target) {
      var h = target && target.closest ? target.closest(".slick-header-column") : null;
      return h && div.contains(h) ? h : null;
    }
    function markDraggable() {
      headerCells().forEach(function(h) { h.setAttribute("draggable", "true"); });
    }
    function save(order) {
      if (!window.fetch) return;
      var queue = gridOrderSaves[key] || (gridOrderSaves[key] = {running: false, pending: null});
      queue.pending = order; // Пустая строка — сброс, null — нет ожидающей записи.
      if (queue.running) return;
      function sendNext() {
        if (queue.pending === null) {
          queue.running = false;
          delete gridOrderSaves[key];
          return;
        }
        var body = "grid=" + encodeURIComponent(key) + "&order=" + encodeURIComponent(queue.pending);
        queue.pending = null;
        queue.running = true;
        // Пока сервер не закончил старую запись, новую не отправляем.
        // Ошибка не должна блокировать более позднее действие пользователя.
        try {
          window.fetch("/ui/_grid-order", {
            method: "POST", credentials: "same-origin",
            headers: {"Content-Type": "application/x-www-form-urlencoded"}, body: body
          }).then(sendNext, sendNext);
        } catch (e) { sendNext(); }
      }
      sendNext();
    }
    function applyColumns() {
      grid.setColumns(state.columns);
      markDraggable();
      try { updateTotals(state); } catch (e) {}
      var isDefault = obGridColumnIds(state.columns).join("\u0001") === defaultIds.join("\u0001");
      if (resetBtn) resetBtn.style.display = isDefault ? "none" : "";
      return isDefault;
    }
    markDraggable();
    if (grid.onHeaderCellRendered) {
      grid.onHeaderCellRendered.subscribe(function(e, args) {
        if (args && args.node) args.node.setAttribute("draggable", "true");
      });
    }
    div.addEventListener("dragstart", function(e) {
      var h = headerOf(e.target);
      if (!h) return;
      // Ручка изменения ширины — своё перетаскивание SlickGrid.
      if (e.target.closest && e.target.closest(".slick-resizable-handle")) { e.preventDefault(); return; }
      dragFrom = headerCells().indexOf(h);
      try { e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", ""); } catch (er) {}
    });
    div.addEventListener("dragover", function(e) {
      if (dragFrom >= 0 && headerOf(e.target)) e.preventDefault();
    });
    div.addEventListener("drop", function(e) {
      if (dragFrom < 0) return;
      var h = headerOf(e.target);
      var from = dragFrom;
      dragFrom = -1;
      if (!h) return;
      e.preventDefault();
      // setColumns уничтожает редактор: сначала сохранить ввод или оставить
      // таблицу без изменений, если валидация редактора отклонила значение.
      if (!grid.getEditorLock().commitCurrentEdit()) return;
      if (!obGridMoveColumn(state.columns, from, headerCells().indexOf(h))) return;
      var isDefault = applyColumns();
      save(isDefault ? "" : JSON.stringify(obGridColumnIds(state.columns)));
    });
    div.addEventListener("dragend", function() { dragFrom = -1; });
    if (resetBtn) {
      resetBtn.addEventListener("click", function() {
        if (!grid.getEditorLock().commitCurrentEdit()) return;
        obGridApplyOrder(state.columns, defaultIds);
        applyColumns();
        save("");
      });
    }
  }

  // updateTotals — строка итогов (footer row SlickGrid). Для каждой числовой
  // колонки считает сумму по всем строкам модели и выводит в footer-ячейку,
  // выровненную по колонке. В первой колонке — подпись «Итого».
  function updateTotals(g) {
    // Полностью defensive: итоги — вторичны и НИКОГДА не должны ломать
    // перерисовку грида (этот код вызывается из подписчиков onRowCountChanged).
    try {
      if (!g || !g.grid || typeof g.grid.getOptions !== "function" || !g.grid.getOptions().showFooterRow) return;
      if (typeof g.grid.getFooterRowColumn !== "function") return;
      var items = g.dataView.getItems();
      var cols = g.columnsMeta || [];
      for (var i = 0; i < cols.length; i++) {
        var c = cols[i];
        var node = g.grid.getFooterRowColumn(c.id);
        if (!node) continue;
        if (c.type === "number") {
          var sum = 0;
          for (var r = 0; r < items.length; r++) {
            var n = Number(String(items[r][c.id] == null ? "" : items[r][c.id]).replace(",", "."));
            if (!isNaN(n)) sum += n;
          }
          node.innerHTML = '<span style="display:block;text-align:right;font-weight:600;font-variant-numeric:tabular-nums">' +
            sum.toLocaleString("ru-RU", {minimumFractionDigits: 0, maximumFractionDigits: 2}) + "</span>";
        } else {
          node.innerHTML = (i === 0) ? '<span style="color:#64748b">Итого</span>' : "";
        }
      }
    } catch (e) { if (window.console) console.warn("updateTotals:", e); }
  }
  // _obResizeGrids — пройтись по всем гридам и пересчитать видимые. Вызывается
  // при переключении вкладок managed-формы и при ресайзе окна.
  window._obResizeGrids = function() {
    var views = window._obGridViews || [];
    if (views.length) {
      for (var i = 0; i < views.length; i++) resizeGrid(views[i]);
      return;
    }
    // Compatibility for callers/tests which seed only the historical map.
    var grids = window._obGrids || {};
    for (var tp in grids) resizeGrid(grids[tp]);
  };

  // Serialize ref value: extract id from {id,_label} object or return raw value
  function refId(v) {
    if (v && typeof v === "object") {
      if (v.id !== undefined) return v.id;
      if (v.UUID !== undefined) return v.UUID; // сериализованный *interpreter.Ref
    }
    return (v == null) ? "" : String(v);
  }

  // Редактор ячейки-ссылки: ввод по строке + форма выбора (план 48, фаза 4).
  //
  // Клавиатура — как в 1С: печатаем часть наименования → список фильтруется,
  // ↑/↓ двигают подсветку, Enter подставляет подсвеченный вариант, Tab
  // подставляет и уходит в следующую колонку, F4 / Alt+↓ открывают форму
  // выбора, Esc закрывает список (правку ячейки не отменяет).
  //
  // ВАЖНО, почему это не «улучшение», а починка: выбор пункта раньше висел
  // ТОЛЬКО на mousedown, а isValueChanged() смотрел лишь на selectedId.
  // Набранный текст selectedId не менял → SlickGrid считал ячейку неизменённой
  // и не звал ни validate(), ни serializeValue() (см. commitCurrentEdit в
  // slick.grid.js), то есть введённое молча пропадало. Набрать документ с
  // клавиатуры было невозможно в принципе.
  //
  // Список = предзагруженные опции (первые 50 из общего блока формы)
  // ПЛЮС результаты серверного поиска /ui/_ref-options/<entity>?q= — без него
  // позицию за пределами предзагруженных в ячейке было не найти вообще.
  function ObRefEditor(refField, refOptsList, args) {
    var wrapper, input, dropBtn, list;
    var isOpen = false, selectedId = '', defaultValue = '';
    var refEntity = (args.column && args.column.refEntity) || '';
    var refFilter = (args.column && args.column.refFilter) || '';
    var choiceContext = (args.column && args.column.choiceContext) || '';
    function choiceCarrier() { return window.obTPChoiceCarrier(choiceContext, args.item, args.row, args.container.closest('form'), args.column.field, refEntity, refFilter); }
    function requestParam() { return choiceContext ? window.obRefChoiceSnapshot(choiceCarrier()).query : filterParam(); }
    var initialFilter = '';
    try {
      if (refFilter) {
        var spec = JSON.parse(refFilter), initial = {};
        Object.keys(spec).forEach(function(key) { initial[key] = (spec[key] && spec[key].value) || ''; });
        initialFilter = '&flt=' + encodeURIComponent(JSON.stringify(initial));
      }
    } catch (e) {}
    function filterParam() {
      if (!refFilter || typeof window.obRefFilterParam !== 'function') return '';
      var carrier = document.createElement('select');
      carrier.setAttribute('data-ref-filter', refFilter);
      return window.obRefFilterParam(carrier);
    }
    var serverRows = [];   // последний ответ серверного поиска
    var serverFilter = '';
    var shown = [];        // что сейчас отрисовано в списке (для ↑/↓ и Enter)
    var activeIdx = -1;    // подсвеченный пункт списка, -1 — нет подсветки
    var searchTimer = null, searchSeq = 0, lastChoiceRequest = "";
    function choiceSourceChanged(){if(!choiceContext || !input || lastChoiceRequest===requestParam())return;serverRows=[];buildList(input.value);searchServer(input.value);}
    if(choiceContext){document.addEventListener("change",choiceSourceChanged);window._obTPChoiceEditorRefresh=choiceSourceChanged;}

    function label(id) {
      for (var k = 0; k < refOptsList.length; k++) {
        if (String(refOptsList[k].id) === String(id)) return refOptsList[k]._label;
      }
      return '';
    }

    // remember — кладёт найденную сервером позицию в refOptsList. Тот же массив
    // держит в замыкании ФОРМАТТЕР колонки, поэтому без этого выбранный «не из
    // первых 50» элемент рисовался бы в ячейке голым UUID.
    function remember(opt) {
      if (!opt || opt.id === undefined || opt.id === null || opt.id === '') return;
      for (var k = 0; k < refOptsList.length; k++) {
        if (String(refOptsList[k].id) === String(opt.id)) return;
      }
      refOptsList.push({id: opt.id, _label: opt._label, '\u0000ref_style': opt['\u0000ref_style'], '\u0000ref_style_bg': opt['\u0000ref_style_bg'], _ownerFilter: filterParam()});
    }

    // candidates — предзагруженные опции + серверные результаты, отфильтрованные
    // подстрокой (регистронезависимо), без дублей по id.
    function candidates(filter) {
      var f = String(filter == null ? '' : filter).trim().toLowerCase();
      var out = [], seen = {};
      function push(o) {
        if (!o || o.id === undefined || o.id === null || o.id === '') return;
        var key = String(o.id);
        if (seen[key]) return;
        var lbl = String(o._label == null ? '' : o._label);
        if (f && lbl.toLowerCase().indexOf(f) < 0) return;
        seen[key] = true;
        // choice_row_style: оформление варианта доезжает до списка ячейки и до
        // окна подбора — проекция не должна его терять.
        out.push({id: o.id, _label: lbl, '\u0000ref_style': o['\u0000ref_style'] || '', '\u0000ref_style_bg': o['\u0000ref_style_bg'] || ''});
      }
      var currentFilter = requestParam();
      if(choiceContext && args.column.choiceSeeds) {
        var seed=args.column.choiceSeeds.get(args.item);
        var snapshot=window.obRefChoiceSnapshot(choiceCarrier());
        if(seed && seed.fingerprint===snapshot.fingerprint)seed.items.forEach(function(o){if(!o._choice_outside_filter)push(o);});
      }
      for (var i = 0; !choiceContext && i < refOptsList.length; i++) {
        if ((refOptsList[i]._ownerFilter || initialFilter) === currentFilter) push(refOptsList[i]);
      }
      if (currentFilter === serverFilter) {
        for (var j = 0; j < serverRows.length; j++) push(serverRows[j]);
      }
      return out;
    }

    function paintActive() {
      var nodes = list.querySelectorAll('[data-idx]');
      for (var k = 0; k < nodes.length; k++) {
        nodes[k].style.background = (k === activeIdx) ? '#eef2ff' : (nodes[k].getAttribute('data-ob-bg') || '');
      }
      if (activeIdx >= 0 && nodes[activeIdx] && nodes[activeIdx].scrollIntoView) {
        nodes[activeIdx].scrollIntoView({block: 'nearest'});
      }
    }

    function renderList() {
      list.innerHTML = '';
      if (!shown.length) {
        var empty = document.createElement('div');
        empty.textContent = 'Ничего не найдено (F4 — форма выбора)';
        empty.style.cssText = 'padding:8px 10px;color:#94a3b8;font-style:italic';
        list.appendChild(empty);
        return;
      }
      for (var k = 0; k < shown.length; k++) {
        var item = document.createElement('div');
        item.textContent = shown[k]._label;
        item.setAttribute('data-id', shown[k].id);
        item.setAttribute('data-idx', k);
        item.style.cssText = 'padding:6px 10px;cursor:pointer;border-bottom:1px solid #f1f5f9' + (shown[k]['\u0000ref_style'] ? ';' + shown[k]['\u0000ref_style'] : '');
        if (shown[k]['\u0000ref_style_bg']) item.setAttribute('data-ob-bg', shown[k]['\u0000ref_style_bg']);
        (function(o, idx) {
          item.addEventListener('mouseenter', function() { activeIdx = idx; paintActive(); });
          // mousedown, а не click: blur поля ввода закрыл бы список раньше click.
          item.addEventListener('mousedown', function(e) {
            e.preventDefault();
            pick(o);
            args.commitChanges();
          });
        })(shown[k], k);
        list.appendChild(item);
      }
      paintActive();
    }

    // keepId — сохранить подсветку на конкретной позиции. Нужен, когда список
    // перестраивается не по действию пользователя: ответ серверного поиска
    // приходит асинхронно и иначе сбрасывал бы на первую строку выбор, только
    // что сделанный стрелками.
    function buildList(filter, keepId) {
      shown = candidates(filter);
      activeIdx = -1;
      if (keepId) {
        for (var k = 0; k < shown.length; k++) {
          if (String(shown[k].id) === String(keepId)) { activeIdx = k; break; }
        }
      }
      // Когда что-то набрано — подсвечиваем первый вариант: Enter сразу его
      // подставит (ввод по строке). При пустом фильтре подсветки нет, и Enter
      // уходит в SlickGrid — просто коммитит ячейку.
      if (activeIdx < 0) activeIdx = (String(filter == null ? '' : filter).trim() !== '' && shown.length) ? 0 : -1;
      renderList();
    }

    function positionList() {
      var rect = input.getBoundingClientRect();
      // position:fixed — getBoundingClientRect отсчитывается от окна; при
      // absolute список уезжал мимо ячейки на прокрученной форме.
      list.style.left = rect.left + 'px';
      list.style.top = rect.bottom + 'px';
      list.style.width = Math.max(rect.width, 220) + 'px';
    }

    function openList() {
      if (isOpen) return;
      isOpen = true;
      buildList(input.value);
      positionList();
      document.body.appendChild(list);
      // Глобальному обработчику Esc (он в фазе перехвата и иначе отменил бы всю
      // правку ячейки) нужно знать, что открыт именно наш выпадающий список.
      window._obRefDropdown = {close: closeList};
    }

    function closeList() {
      if (!isOpen) return;
      isOpen = false;
      activeIdx = -1;
      if (list && list.parentElement) list.remove();
      if (window._obRefDropdown && window._obRefDropdown.close === closeList) window._obRefDropdown = null;
    }

    // Серверный поиск. Эндпойнт уважает права на чтение, RLS и маскирование
    // полей, поэтому в ячейке видно ровно то же, что в форме выбора.
    function searchServer(q) {
      if (!refEntity || !window.fetch) return;
      var seq = ++searchSeq;
      var requestFilter = requestParam();
      lastChoiceRequest=requestFilter;
      var url = '/ui/_ref-options/' + encodeURIComponent(refEntity) +
                '?limit=50&q=' + encodeURIComponent(q || '') + requestFilter;
      fetch(url, {credentials: 'same-origin', headers: {'Accept': 'application/json'}})
        .then(function(resp) { if (!resp.ok) throw new Error('HTTP ' + resp.status); return resp.json(); })
        .then(function(data) {
          if (seq !== searchSeq || requestFilter !== requestParam()) return; // ответ устарел
          var keep = (activeIdx >= 0 && shown[activeIdx]) ? shown[activeIdx].id : '';
          serverRows = ((data && data.items) || []).map(function(row) {
            return {id: row && row.id != null ? String(row.id) : '', _label: String((row && row._label) || ''), '\u0000ref_style': (row && row['\u0000ref_style']) || '', '\u0000ref_style_bg': (row && row['\u0000ref_style_bg']) || ''};
          }).filter(function(o) { return o.id !== ''; });
          serverFilter = requestFilter;
          if (isOpen) buildList(input.value, keep);
        })
        .catch(function() { /* сеть/ошибка — остаются предзагруженные опции */ });
    }

    function scheduleSearch(q) {
      if (searchTimer) clearTimeout(searchTimer);
      searchTimer = setTimeout(function() { searchServer(q); }, 180);
    }

    function pick(opt) {
      selectedId = opt.id;
      input.value = opt._label;
      remember(opt);
      closeList();
    }

    // resolveTyped — «ввод по строке»: превращает набранный текст в ссылку.
    // Возвращает true, если значение определено (в том числе очищено).
    function resolveTyped() {
      var text = String(input.value == null ? '' : input.value).trim();
      if (text === '') { selectedId = ''; return true; }
      if (text === String(label(selectedId) || '').trim()) return true; // поверх не набирали
      var low = text.toLowerCase();
      var found = candidates(text);
      for (var k = 0; k < found.length; k++) { // точное совпадение подписи важнее частичного
        if (String(found[k]._label).trim().toLowerCase() === low) { pick(found[k]); return true; }
      }
      if (found.length === 1) { pick(found[0]); return true; }
      if (activeIdx >= 0 && shown[activeIdx]) { pick(shown[activeIdx]); return true; } // Tab с открытым списком
      return false;
    }

    // openPicker — общая форма выбора (ui.js). Ей нужен <select> как носитель
    // значения: отдаём временный и слушаем его change, который шлёт selectItem.
    function openPicker() {
      if (typeof window.openRefPicker !== 'function') return;
      var selEl = document.createElement('select');
      // Сам select вне DOM. Его время жизни задаёт конкретный редактор ячейки.
      selEl._obGridEditor = wrapper;
      selEl.setAttribute('data-ref-entity', refEntity);
      if(choiceContext) { selEl.setAttribute('data-ref-choice-context',choiceContext); selEl.setAttribute('data-ref-row-id',String(args.row)); selEl._obChoiceRow=args.item; selEl._obChoiceForm=args.container.closest('form'); }
      if (refFilter) selEl.setAttribute('data-ref-filter', refFilter);
      // «+ Создать» в форме подбора включается тем же признаком колонки, что и
      // в автоформе (allow_inline_create у поля ТЧ). Без переноса на временный
      // select подбор из ячейки не давал создать элемент НИКОГДА, даже когда
      // конфигурация это разрешила.
      if (args.column && args.column.allowCreate) selEl.setAttribute('data-ref-allow-create', '1');
      var opts = candidates('');
      for (var k = 0; k < opts.length; k++) {
        var o = document.createElement('option');
        o.value = opts[k].id;
        o.textContent = opts[k]._label;
        if (opts[k]['\u0000ref_style']) o.setAttribute('style', opts[k]['\u0000ref_style']);
        if (opts[k]['\u0000ref_style_bg']) o.setAttribute('data-ob-bg', opts[k]['\u0000ref_style_bg']);
        selEl.appendChild(o);
      }
      if(choiceContext && selectedId && !opts.some(function(o){return String(o.id)===String(selectedId);})) {
        var current=document.createElement('option');current.value=selectedId;current.textContent=label(selectedId)||selectedId;current.setAttribute('data-ob-choice-outside-filter','1');selEl.appendChild(current);
      }
      selEl.value = selectedId;
      selEl.addEventListener('change', function() {
        var id = selEl.value;
        if (!id) return;
        var chosen = selEl.options[selEl.selectedIndex];
        pick({id: id, _label: chosen ? chosen.textContent : '',
          '\u0000ref_style': chosen ? chosen.getAttribute('style') || '' : '',
          '\u0000ref_style_bg': chosen ? chosen.getAttribute('data-ob-bg') || (chosen.style && chosen.style.background) || '' : ''});
        args.commitChanges();
      });
      closeList();
      window.openRefPicker(selEl);
    }

    function ownsEnter(target) {
      return target === input && isOpen && activeIdx >= 0 && !!shown[activeIdx];
    }
    // Document-capture навигации должен дать редактору выбрать подсказку
    // раньше, чем коммитить ячейку. Состояние принадлежит этому редактору.
    this.ownsEnter = ownsEnter;

    function onKeyDown(e) {
      var key = e.key || '';
      if (key === 'ArrowDown' && e.altKey) { e.preventDefault(); e.stopPropagation(); openPicker(); return; }
      if (key === 'ArrowDown' || key === 'ArrowUp') {
        // stopPropagation обязателен: иначе SlickGrid уведёт курсор на соседнюю
        // строку прямо из открытого списка.
        e.preventDefault();
        e.stopPropagation();
        if (!isOpen) { openList(); if (activeIdx < 0 && shown.length) { activeIdx = 0; paintActive(); } return; }
        if (!shown.length) return;
        var next = activeIdx + (key === 'ArrowDown' ? 1 : -1);
        if (next < 0) next = shown.length - 1;
        if (next >= shown.length) next = 0;
        activeIdx = next;
        paintActive();
        return;
      }
      if (key === 'Enter') {
        if (ownsEnter(e.target)) {
          // Подставляем значение и ОСТАЁМСЯ в ячейке (ввод по строке в 1С);
          // следующий Enter/Tab уже коммитит правку средствами SlickGrid.
          e.preventDefault();
          e.stopPropagation();
          pick(shown[activeIdx]);
          input.select();
        }
        return; // список закрыт — Enter уходит в грид и коммитит ячейку
      }
      if (key === 'Escape' || e.keyCode === 27) {
        if (isOpen) { e.preventDefault(); e.stopPropagation(); closeList(); }
        return; // список закрыт — Esc отменяет правку ячейки (как раньше)
      }
      if (key === 'F4') { e.preventDefault(); e.stopPropagation(); openPicker(); }
    }

    this.init = function() {
      wrapper = document.createElement('div');
      wrapper.style.cssText = 'display:flex;align-items:center;width:100%;height:100%;gap:2px';

      input = document.createElement('input');
      input.type = 'text';
      input.autocomplete = 'off';
      input.style.cssText = 'flex:1;border:none;outline:none;padding:2px 4px;font-size:13px;min-width:0';
      var cur = args.item[args.column.field];
      defaultValue = cur;
      selectedId = refId(cur);
      input.value = label(selectedId) || String(selectedId);

      dropBtn = document.createElement('button');
      dropBtn.type = 'button';
      dropBtn.textContent = '…';
      dropBtn.title = 'Выбрать из списка (F4)';
      dropBtn.style.cssText = 'border:none;background:none;cursor:pointer;font-size:12px;padding:0 4px;color:#2563eb;flex-shrink:0';

      wrapper.appendChild(input);
      wrapper.appendChild(dropBtn);
      args.container.appendChild(wrapper);

      list = document.createElement('div');
      list.setAttribute('data-ob-ref-list', refField);
      list.style.cssText = 'position:fixed;z-index:9999;background:#fff;border:1px solid #e2e8f0;border-radius:6px;box-shadow:0 4px 12px rgba(0,0,0,.12);max-height:200px;overflow-y:auto;min-width:160px;font-size:13px';

      input.addEventListener('keydown', onKeyDown);
      input.addEventListener('focus', openList);
      input.addEventListener('input', function() {
        if (isOpen) buildList(input.value); else openList();
        scheduleSearch(input.value);
      });
      input.addEventListener('blur', function() { setTimeout(closeList, 150); });

      dropBtn.addEventListener('mousedown', function(e) { e.preventDefault(); }); // не терять фокус до click
      dropBtn.addEventListener('click', function(e) {
        e.preventDefault();
        e.stopPropagation();
        openPicker();
      });

      input.focus();
      input.select();
    };

    this.destroy = function() {
      if (wrapper && window._rpTarget && window._rpTarget._obGridEditor === wrapper) {
        var picker = document.getElementById('_ref-picker-modal');
        if (picker && picker._obClose) picker._obClose();
      }
      // Гасим таймер и ответы «в полёте»: иначе поздний ответ поиска дорисовал бы
      // список уже уничтоженного редактора.
      if (searchTimer) { clearTimeout(searchTimer); searchTimer = null; }
      searchSeq++;
      if(choiceContext){document.removeEventListener("change",choiceSourceChanged);if(window._obTPChoiceEditorRefresh===choiceSourceChanged)window._obTPChoiceEditorRefresh=null;}
      closeList();
      isOpen = false;
      if (list && list.parentElement) list.remove();
      if (wrapper && wrapper.parentElement) wrapper.remove();
    };
    this.focus = function() { if (input) input.focus(); };
    this.getValue = function() { return selectedId; };
    this.setValue = function(val) { selectedId = refId(val); input.value = label(selectedId); };
    this.loadValue = function(item) {
      var v = item[args.column.field];
      defaultValue = v;
      selectedId = refId(v);
      input.value = label(selectedId);
      if(choiceContext) searchServer('');
    };
    this.serializeValue = function() { resolveTyped(); return selectedId; };
    this.applyValue = function(item, state) { item[args.column.field] = state; };
    // isValueChanged должен быть true и когда изменился ТОЛЬКО набранный текст:
    // при false SlickGrid не зовёт validate()/serializeValue() и правка теряется.
    this.isValueChanged = function() {
      var text = String(input.value == null ? '' : input.value).trim();
      if (text !== String(label(selectedId) || '').trim()) return true;
      return String(selectedId) !== String(refId(defaultValue));
    };
    this.validate = function() {
      if (resolveTyped()) return {valid: true, msg: null};
      return {valid: false, msg: 'Не найдено: «' + String(input.value).trim() + '». ↑/↓ и Enter — выбрать, F4 — форма выбора'};
    };
    this.init();
  }

  // Редактор ячейки-перечисления: список значений вместо свободного текста
  // (#1010). Раньше здесь стоял Slick.Editors.Text — в ячейку набиралась
  // произвольная строка, форматтер показывал её как есть, а прикладные
  // сравнения («Стр.Вид = "Телефон"») молча переставали срабатывать из-за
  // опечатки. Допустимые значения при этом нигде не были видны.
  //
  // labels — карта значение→подпись (data-sg-enum), order — порядок объявления
  // values: перечисления (window._tpEnumOrder): у JSON-карты порядок ключей
  // алфавитный, а в списке пользователь ждёт порядок из конфигурации.
  function ObEnumEditor(enumField, labels, order, args) {
    var select, staleOption = null, defaultValue = '';
    var labelMap = labels || {};
    var values = (order && order.length) ? order.slice() : Object.keys(labelMap);

    function known(val) {
      for (var i = 0; i < values.length; i++) {
        if (String(values[i]) === String(val)) return true;
      }
      return false;
    }

    function onKeyDown(e) {
      var key = e.key || '';
      // Без stopPropagation стрелки уводят курсор грида на соседнюю строку, а
      // список так и не раскрывается: обработчик грида зовёт preventDefault и
      // штатное поведение <select> не срабатывает.
      if (key === 'ArrowDown' || key === 'ArrowUp') e.stopPropagation();
    }

    this.init = function() {
      select = document.createElement('select');
      select.className = 'editor-enum';
      select.style.cssText = 'width:100%;height:100%;border:none;outline:none;font-size:13px;background:#fff';
      var empty = document.createElement('option');
      empty.value = '';
      empty.textContent = '';
      select.appendChild(empty);
      for (var i = 0; i < values.length; i++) {
        var o = document.createElement('option');
        o.value = values[i];
        o.textContent = (labelMap[values[i]] !== undefined) ? labelMap[values[i]] : values[i];
        select.appendChild(o);
      }
      args.container.appendChild(select);
      select.addEventListener('keydown', onKeyDown);
      this.loadValue(args.item);
      select.focus();
    };
    this.destroy = function() {
      if (select) {
        select.removeEventListener('keydown', onKeyDown);
        select.remove();
      }
    };
    this.focus = function() { if (select) select.focus(); };
    this.getValue = function() { return select.value; };
    this.setValue = function(val) { select.value = (val == null) ? '' : String(val); };
    this.loadValue = function(item) {
      var v = item[args.column.field];
      defaultValue = (v == null) ? '' : String(v);
      // Значение записано, но в перечислении его больше нет: добавляем
      // отдельным пунктом. Без него <select> показал бы пустоту, и коммит
      // ячейки молча стёр бы данные вместо того, чтобы их показать.
      // Пункт ровно один: loadValue зовёт и init, и сам SlickGrid.
      if (staleOption) { staleOption.remove(); staleOption = null; }
      if (defaultValue !== '' && !known(defaultValue)) {
        staleOption = document.createElement('option');
        staleOption.value = defaultValue;
        staleOption.textContent = '⚠ ' + defaultValue;
        staleOption.style.color = '#dc2626';
        select.appendChild(staleOption);
      }
      select.value = defaultValue;
    };
    this.serializeValue = function() { return select.value; };
    this.applyValue = function(item, state) { item[args.column.field] = state; };
    this.isValueChanged = function() { return String(select.value) !== String(defaultValue); };
    this.validate = function() {
      var val = select.value;
      if (val === '' || known(val)) return {valid: true, msg: null};
      return {valid: false, msg: 'Недопустимое значение «' + val + '»: выберите из списка'};
    };
    this.init();
  }

  // obManagedSplitDate разбирает значение даты, пришедшее с сервера, ТЕКСТОМ.
  //
  // Сервер присылает «2006-01-02T15:04» уже в местной зоне (managedTPRowsJSON
  // и serializeValue), поэтому здесь нужны стенные часы, а не момент времени.
  // new Date(...) тут был бы ошибкой: он превратил бы строку в момент и снова
  // пересчитал бы её по зоне браузера, вернув ровно тот съезд календарного дня,
  // ради которого #1077 и заводился.
  //
  // Разбирается и «YYYY-MM-DD», и полная метка с зоной: старые значения,
  // сохранённые до #1077, могут прийти в любом из этих видов.
  function obManagedSplitDate(value) {
    if (value == null || value === '') return null;
    var s = String(value);
    var m = /^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2}))?)?/.exec(s);
    if (!m) return null;
    return {
      date: m[1] + '-' + m[2] + '-' + m[3],
      day: m[3] + '.' + m[2] + '.' + m[1],
      time: (m[4] !== undefined) ? (m[4] + ':' + m[5]) : '',
      // Секунды нужны редактору: без них правка строки отрезала бы их от даты.
      seconds: (m[6] !== undefined) ? m[6] : ''
    };
  }

  // obManagedDateInputValue — значение для <input type="datetime-local">:
  // «ГГГГ-ММ-ДДTчч:мм[:сс]». Сервер отдаёт дату уже стенными часами без зоны;
  // строку с зоной (Z или ±чч:мм) переводим в местное время браузера, а не
  // отрезаем зону — иначе время сдвинулось бы на смещение.
  function obManagedDateInputValue(value) {
    if (value == null || value === '') return '';
    var s = String(value);
    if (/(Z|[+-]\d{2}:?\d{2})$/.test(s)) {
      var d = new Date(s);
      if (!isNaN(d.getTime())) {
        var p = function(n) { return (n < 10 ? '0' : '') + n; };
        return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + 'T' +
          p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
      }
    }
    var parts = obManagedSplitDate(s);
    if (!parts) return '';
    return parts.date + 'T' + (parts.time || '00:00') + (parts.seconds ? ':' + parts.seconds : '');
  }
  window.obManagedDateInputValue = obManagedDateInputValue;

  // obManagedDateText — дата текстом, как fmtDate на сервере: «19.10.2026»,
  // со временем «19.10.2026 09:15:30», только когда оно ненулевое.
  function obManagedDateText(value) {
    var parts = obManagedSplitDate(obManagedDateInputValue(value));
    if (!parts) return value == null ? '' : String(value);
    var time = parts.time ? parts.time + ':' + (parts.seconds || '00') : '';
    return (time && time !== '00:00:00') ? parts.day + ' ' + time : parts.day;
  }
  window.obManagedDateText = obManagedDateText;

  // obManagedFormatDate — вид даты в ячейке: «14.03.1985», со временем только
  // когда оно ненулевое. Тот же принцип, что у fmtDate на сервере.
  function obManagedFormatDate(value) {
    var parts = obManagedSplitDate(value);
    if (!parts) {
      if (value == null || value === '') return '';
      // Значение есть, но датой не является. Показываем красным, а не как
      // обычный текст: иначе испорченные данные выглядят нормальными — тот же
      // приём, что у перечисления с неизвестным значением.
      return "<span style='color:#dc2626' title='Значение не является датой'>"
        + obManagedEscapeHTML(String(value)) + "</span>";
    }
    if (parts.time && parts.time !== '00:00') {
      return '<span>' + parts.day + ' ' + parts.time + '</span>';
    }
    return '<span>' + parts.day + '</span>';
  }

  // Редактор даты. Тип поля — datetime-local, как у даты в шапке управляемой
  // формы: реквизит date в этой платформе может нести время, и редактор,
  // умеющий только день, молча обнулял бы его при каждой правке строки.
  function ObDateEditor(args) {
    var input, defaultValue = '';
    this.init = function() {
      input = document.createElement('input');
      input.type = 'datetime-local';
      // Шаг в секунду, как у поля даты в шапке: иначе значение с секундами
      // не проходит проверку поля, а без секунд правка строки отрезала бы их.
      input.step = '1';
      input.className = 'editor-text';
      input.style.cssText = 'width:100%;height:100%;border:none;outline:none;padding:2px 4px;font-size:13px';
      args.container.appendChild(input);
      this.loadValue(args.item);
      input.focus();
    };
    this.destroy = function() { if (input) input.remove(); };
    this.focus = function() { if (input) input.focus(); };
    this.getValue = function() { return input.value; };
    this.setValue = function(val) { input.value = (val == null) ? '' : String(val); };
    this.loadValue = function(item) {
      var parts = obManagedSplitDate(item[args.column.field]);
      input.value = parts
        ? (parts.date + 'T' + (parts.time || '00:00') + (parts.seconds ? ':' + parts.seconds : ''))
        : '';
      // Браузер нормализует значение (нулевые секунды опускает), поэтому
      // «не изменено» сверяется с тем, что поле показало, а не с исходной строкой.
      defaultValue = input.value;
    };
    // Пустая ячейка отдаётся пустой строкой: сервер понимает её как «значения
    // нет» и пишет NULL. Отдавать сюда «0001-01-01» нельзя — это уже значение.
    this.serializeValue = function() { return input.value || ''; };
    this.applyValue = function(item, state) { item[args.column.field] = state; };
    this.isValueChanged = function() { return String(input.value) !== String(defaultValue); };
    this.validate = function() {
      // Браузер сам не пускает в datetime-local произвольный текст, но
      // значение может прийти вставкой. Пустое допустимо — это очистка.
      if (input.value === '' || obManagedSplitDate(input.value)) return {valid: true, msg: null};
      return {valid: false, msg: 'Недопустимая дата «' + input.value + '»'};
    };
    this.init();
  }

  // Custom number editor with locale-aware parsing (plan 48, phase 3).
  function ObNumberEditor(args) {
    var input, defaultValue;
    this.init = function() {
      input = document.createElement('input');
      input.type = 'text';
      input.className = 'editor-text';
      input.style.cssText = 'width:100%;height:100%;border:none;outline:none;padding:2px 4px;text-align:right;font-variant-numeric:tabular-nums;font-size:13px';
      args.container.appendChild(input);
      input.focus();
      var val = args.item[args.column.field];
      defaultValue = val;
      if (val != null && val !== '') input.value = String(val).replace('.', ',');
      input.select();
    };
    this.destroy = function() { input.remove(); };
    this.focus = function() { input.focus(); };
    this.getValue = function() { return input.value; };
    this.setValue = function(val) { input.value = val; };
    this.loadValue = function(item) {
      var v = item[args.column.field];
      defaultValue = v;
      input.value = (v != null && v !== '') ? String(v).replace('.', ',') : '';
    };
    this.serializeValue = function() {
      var v = input.value.replace(/\s/g, '').replace(',', '.');
      return v === '' ? '' : v;
    };
    this.applyValue = function(item, state) { item[args.column.field] = state; };
    this.isValueChanged = function() {
      return input.value !== ((defaultValue != null) ? String(defaultValue).replace('.', ',') : '');
    };
    this.validate = function() {
      var v = input.value.replace(/\s/g, '').replace(',', '.');
      if (v !== '' && isNaN(Number(v))) return {valid: false, msg: 'Введите число'};
      return {valid: true, msg: null};
    };
    this.init();
  }

  // Build SlickGrid columns from metadata with editors (plan 48, phase 3).
  function buildColumns(colsMeta, refOpts, enumLabels, enumOrder) {
    var columns = [];
    for (var i = 0; i < colsMeta.length; i++) {
      var c = colsMeta[i];
      // Скрытая колонка (план 154) не рисуется, но остаётся в colsMeta —
      // значит и в columnsMeta, по которому obGridSync собирает tp_json.
      // Выкинуть её отсюда И оттуда значило бы стирать реквизит при записи:
      // сервер подставляет пустое значение всему, чего нет в строке.
      if (c && c.hidden) continue;
      // Заголовок из реквизита формы (title_from) — текст, а шапка SlickGrid
      // рисует подпись как HTML: экранируем.
      var col = {id: c.id, name: c.titleFrom ? obEscapeColumnTitle(c.name) : c.name, field: c.id, width: 120, resizable: true, sortable: true,
                 metaIndex: (c && typeof c.index === "number") ? c.index : -1};
      // Ширина из `width` элемента Колонка (или виртуальной колонки).
      // obWidth — объявленная ширина: autosizeColumns перезаписывает width, а
      // широкой таблице её надо вернуть (obGridKeepDeclaredWidths).
      if (c.width) { col.width = c.width; col.obWidth = c.width; }
      if (c.virtual) {
        // Виртуальная колонка (#845): значение приехало с сервера по ссылке из
        // строки и в базе не хранится. Без редактора и в сером — иначе правка
        // выглядела бы сохраняемой, а сохранять нечего.
        col.virtual = true;
        col.focusable = false;
        col.cssClass = "ob-virtual";
        col.formatter = function(row, cell, value) {
          if (value == null || value === "") return "";
          return "<span style='color:#64748b'>" + obManagedEscapeHTML(value) + "</span>";
        };
        columns.push(col);
        continue;
      }
      if (c.type === "number") {
        col.cssClass = "ob-num";
        col.editor = ObNumberEditor;
        // Подсветка значений: отрицательные — красным (недостачи, возвраты,
        // отклонения); колонка «дефицит» при положительном значении — оранжевым.
        var warnPos = /дефицит/i.test(c.id || "");
        col.formatter = (function(warn){ return function(row, cell, value) {
          if (value == null || value === "") return "";
          var n = Number(String(value).replace(',', '.'));
          if (isNaN(n)) return "<span>" + value + "</span>";
          var s = n.toLocaleString("ru-RU", {minimumFractionDigits:0, maximumFractionDigits:2});
          if (n < 0) return "<span style='color:#dc2626;font-weight:600'>" + s + "</span>";
          if (warn && n > 0) return "<span style='color:#ea580c;font-weight:600'>" + s + "</span>";
          return "<span>" + s + "</span>";
        }; })(warnPos);
      } else if (c.ref) {
        col.cssClass = "ob-ref";
        // refEntity нужен редактору для серверного поиска и форме выбора: без
        // него в ячейке были видны только предзагруженные опции, а модалка
        // подбора уходила в локальный фильтр вместо /ui/_ref-options.
        col.refEntity = c.ref;
        col.refFilter = c.refFilter || '';
        // allowCreate приходит из allow_inline_create поля ТЧ (сервер кладёт
        // его в data-sg-cols только когда создание разрешено).
        col.allowCreate = !!c.allowCreate;
        var refOptsList = refOpts[c.id];
        if (!Array.isArray(refOptsList)) {
          refOptsList = [];
          refOpts[c.id] = refOptsList;
        }
        col.editor = (function(refField, refOptsList) {
          return ObRefEditor.bind(null, refField, refOptsList);
        })(c.id, refOptsList);
        col.formatter = (function(refField) {
          return function(row, cell, value, colDef, dataCtx) {
            if (!value) return "";
            // Ссылка может прийти объектом: {id,_label} (клиентский формат) или
            // {UUID,Name} (сериализованный *interpreter.Ref, если просочился мимо
            // serializeValue). Извлекаем подпись/идентификатор — иначе String(obj)
            // дал бы «[object Object]».
            if (typeof value === "object") {
              if (value._label) return "<span>" + value._label + "</span>";
              if (value.Name)   return "<span>" + value.Name + "</span>";
              value = (value.id !== undefined) ? value.id : (value.UUID !== undefined ? value.UUID : "");
            }
            var opts = (refOpts && refOpts[refField]) || [];
            for (var k = 0; k < opts.length; k++) {
              if (String(opts[k].id) === String(value)) return "<span>" + opts[k]._label + "</span>";
            }
            return "<span>" + String(value) + "</span>";
          };
        })(c.id);
      } else if (c.enum) {
        col.cssClass = "ob-enum";
        col.editor = (function(enumField) {
          return ObEnumEditor.bind(null, enumField, (enumLabels && enumLabels[enumField]) || {},
            (enumOrder && enumOrder[enumField]) || []);
        })(c.id);
        col.formatter = (function(enumField) {
          return function(row, cell, value) {
            if (value == null || value === "") return "";
            var labels = (enumLabels && enumLabels[enumField]) || {};
            var lbl = labels[value];
            // Значения нет в перечислении — показываем красным, а не как
            // обычную подпись: иначе испорченные данные выглядят нормальными.
            if (lbl == null) {
              return "<span style='color:#dc2626' title='Значения нет в перечислении'>" + obManagedEscapeHTML(String(value)) + "</span>";
            }
            return "<span>" + lbl + "</span>";
          };
        })(c.id);
      } else if (c.type === "bool") {
        col.cssClass = "ob-bool";
        col.editor = Slick.Editors.Checkbox;
        col.formatter = function(row, cell, value) {
          var on = (value === true || value === "true" || value === 1 || value === "1");
          return on ? '<span style="color:#16a34a;font-weight:700">✓</span>'
                    : '<span style="color:#cbd5e1">—</span>';
        };
      } else if (c.type === "date") {
        // До #1077 ветки для даты здесь не было вовсе: колонка падала в else,
        // редактировалась свободным текстом и рисовалась defaultFormatter-ом
        // SlickGrid — то есть сырой меткой вида «1985-03-13T21:00:00Z».
        col.cssClass = "ob-date";
        col.editor = ObDateEditor;
        col.formatter = function(row, cell, value) {
          return obManagedFormatDate(value);
        };
      } else {
        col.editor = Slick.Editors.Text;
      }
      columns.push(col);
    }
    return columns;
  }

  // Serialize ref value
  function refId(v) {
    if (v && typeof v === "object") {
      if (v.id !== undefined) return v.id;
      if (v.UUID !== undefined) return v.UUID; // сериализованный *interpreter.Ref
    }
    return (v == null) ? "" : String(v);
  }

  function copyFormGridStyleKeys(source, item) {
    item._obRowClass = source && source._form_row_class ? String(source._form_row_class) : "";
    item._obCellClasses = source && source._form_cell_classes ? source._form_cell_classes : {};
    return item;
  }

  function formGridItemMetadata(row) {
    var item = this.getItem(row);
    if (!item) return null;
    var meta = null;
    if (item._obRowClass) {
      meta = meta || {};
      meta.cssClasses = item._obRowClass;
    }
    var cc = item._obCellClasses || {};
    var columns = {};
    Object.keys(cc).forEach(function(field) {
      if (cc[field]) columns[field] = {cssClass: String(cc[field])};
    });
    if (Object.keys(columns).length) {
      meta = meta || {};
      meta.columns = columns;
    }
    return meta;
  }

  // Serialize all grid data into hidden inputs (for form submit / obFire)
  // obGridSync — переносит строки гридов в скрытые tp_json перед отправкой формы.
  // Возвращает false, если незаконченную правку ячейки не удалось закоммитить
  // (например, в колонке-ссылке набрано ненайденное) — записывать в таком виде
  // нельзя: на форме пользователь видит одно, в tp_json ушло бы другое.
  window.obGridSync = function() {
    var grids = window._obGrids || {};
    var ok = true;
    for (var tpName in grids) {
      var g = grids[tpName];
      // Открытый редактор ячейки: без коммита значение, набранное прямо перед
      // «Записать», в dataView не попадает и молча теряется при сохранении.
      // Тот же приём применяется перед отправкой события формы (см. obFire).
      try {
        var lock = g.grid && g.grid.getEditorLock && g.grid.getEditorLock();
        if (lock && lock.isActive() && !lock.commitCurrentEdit()) ok = false;
      } catch (e) {
        // Исключение editor-lock не означает успех: dataView может содержать
        // старое значение. Останавливаем submit/obFire вместо тихой потери.
        ok = false;
        if (window.obFlash) window.obFlash('Не удалось завершить правку ячейки: ' + (e && e.message ? e.message : e), 'err');
      }
      // Сериализуем в исходном порядке (_ord), а не в порядке текущей
      // сортировки отображения — чтобы сортировка «для просмотра» не меняла
      // порядок строк в сохраняемом документе.
      var items = g.dataView.getItems().slice().sort(function(a, b) {
        return (a._ord || 0) - (b._ord || 0);
      });
      var rows = items.map(function(item) {
        var row = {};
        var cols = g.columnsMeta || [];
        for (var i = 0; i < cols.length; i++) {
          // Виртуальная колонка не отправляется вовсе. Сервер её и так не примет
          // (неизвестные ключи tp_json отбрасываются), но значение чужого
          // объекта незачем возить обратно на запись (#845).
          if (cols[i].virtual) continue;
          row[cols[i].id] = refId(item[cols[i].id]);
        }
        return row;
      });
      window.obManagedSetTablePartJSON(tpName, rows);
    }
    return ok;
  };

  function gridCellEventParams(tpName, args, columns, dataView) {
    var rowIndex = -1;
    if (args && args.item && dataView && typeof dataView.getItems === "function") {
      var items = dataView.getItems().slice().sort(function(a, b) {
        return (a._ord || 0) - (b._ord || 0);
      });
      for (var i = 0; i < items.length; i++) {
        if (items[i] && items[i].id === args.item.id) { rowIndex = i; break; }
      }
    }
    if (rowIndex < 0 && args && typeof args.row === "number") rowIndex = args.row;
    var cellIndex = (args && typeof args.cell === "number") ? args.cell : -1;
    var colName = "";
    // Индекс колонки сервер сверяет с порядком реквизитов в МЕТАДАННЫХ
    // (canonicalTPColumn), а не с порядком показа. Пока состав колонок был
    // жёстко равен метаданным, номер ячейки годился как индекс; с выбором
    // состава (план 154) порядки разошлись, и индекс приезжает с сервера
    // вместе с колонкой.
    var metaIndex = -1;
    if (cellIndex >= 0 && columns && columns[cellIndex]) {
      colName = columns[cellIndex].field || columns[cellIndex].id || "";
      if (typeof columns[cellIndex].metaIndex === "number") metaIndex = columns[cellIndex].metaIndex;
    }
    return {
      _tp: tpName,
      _tp_row: rowIndex >= 0 ? String(rowIndex) : "",
      _tp_row_number: rowIndex >= 0 ? String(rowIndex + 1) : "",
      _tp_col: colName,
      _tp_col_index: metaIndex >= 0 ? String(metaIndex) : ""
    };
  }

  // Add empty row to grid
  // obFireRowEvent — серверное событие строки ТЧ (ПриДобавленииСтроки/
  // ПриУдаленииСтроки). Дёргается после добавления/удаления строки, но только
  // если у элемента ТЧ объявлен обработчик (флаг data-sg-rowadd/data-sg-rowdel),
  // — иначе впустую гоняли бы сеть. Путь тот же, что у ПриИзменении: obFire
  // синхронизирует ТЧ (obGridSync) и применяет values/tableparts из ответа.
  window.obFireRowEvent = function(tpName, attr, eventName) {
    // A form may show the same TP in a readonly summary and an editable grid.
    // Resolve the exact canonical writable host instead of the first duplicate
    // id in DOM order.
    var state = (window._obGrids || {})[tpName];
    var div = state && !state.readOnly ? state.div : null;
    if (!div || div.getAttribute(attr) !== "1") return;
    var elName = div.getAttribute("data-sg-el") || tpName;
    if (window.obFire) return window.obFire(elName, eventName, {_tp: tpName});
  };

  // obFireRowEventChain — «При…», затем «После…» ПОСЛЕДОВАТЕЛЬНО. Параллельно
  // их пускать нельзя: оба ответа применяют значения к форме, и второй затёр бы
  // первый, а порядок зависел бы от сети. События независимы — объявить можно
  // любое одно.
  window.obFireRowEventChain = function(tpName, pairs) {
    var run = function(i) {
      if (i >= pairs.length) return;
      var res = window.obFireRowEvent(tpName, pairs[i][0], pairs[i][1]);
      if (res && typeof res.then === "function") {
        res.then(function() { run(i + 1); }, function() { run(i + 1); });
      } else {
        run(i + 1);
      }
    };
    run(0);
  };

  window.obGridAddRow = function(tpName) {
    var g = (window._obGrids || {})[tpName];
    if (!g || g.readOnly || (g.div && g.div.getAttribute("data-sg-ro") === "1") || !commitGridEdit(g)) return;
    rememberActiveGrid(tpName);
    var nextId = 0, nextOrd = 0;
    g.dataView.getItems().forEach(function(it) {
      if (it.id >= nextId) nextId = it.id + 1;
      if ((it._ord || 0) >= nextOrd) nextOrd = (it._ord || 0) + 1;
    });
    var item = {id: nextId, _ord: nextOrd};
    var cols = g.columnsMeta || [];
    for (var i = 0; i < cols.length; i++) item[cols[i].id] = "";
    g.dataView.addItem(item);
	window.obSetManagedFormDirty(true);
    g.grid.invalidate();
    // scrollRowIntoView ждёт ИНДЕКС отображаемой строки, не id записи —
    // после удалений они расходятся. Берём индекс из getRowById.
    var rowIdx = g.dataView.getRowById(nextId);
    if (rowIdx !== undefined && g.columns.length > 0) {
      g.grid.scrollRowIntoView(rowIdx);
      g.grid.setActiveCell(rowIdx, 0);
      g.grid.editActiveCell();
    }
    window.obFireRowEventChain(tpName, [
      ["data-sg-rowadd", "ПриДобавленииСтроки"],
      ["data-sg-rowafteradd", "ПослеДобавленияСтроки"],
    ]);
  };

  function gridRowsForDelete(g) {
    var rows = [];
    var selectionModel = null;
    try {
      selectionModel = g.grid.getSelectionModel && g.grid.getSelectionModel();
      if (selectionModel && g.grid.getSelectedRows) rows = g.grid.getSelectedRows() || [];
    } catch (e) { rows = []; }
    if (!rows.length) {
      var ac = g.grid.getActiveCell();
      if (ac) rows = [ac.row];
    }
    var unique = [];
    var seen = {};
    for (var i = 0; i < rows.length; i++) {
      var row = Number(rows[i]);
      if (!Number.isInteger(row) || row < 0 || seen[row]) continue;
      seen[row] = true;
      unique.push(row);
    }
    return unique;
  }

  // В поставке нет RowSelectionModel: обычный SlickGrid честно удаляет только
  // активную строку. Если приложение позднее установит selection model,
  // используем все реально выбранные строки и сохраняем multi-select семантику.
  window.obGridDelRow = function(tpName) {
    var g = (window._obGrids || {})[tpName];
    if (!g || g.readOnly || (g.div && g.div.getAttribute("data-sg-ro") === "1") || !commitGridEdit(g)) return false;
    rememberActiveGrid(tpName);
    var rows = gridRowsForDelete(g);
    if (!rows.length) return false;
    var toRemove = [];
    var ids = Object.create(null);
    for (var i = 0; i < rows.length; i++) {
      var item = g.dataView.getItem(rows[i]);
      if (item && !ids[item.id]) {
        ids[item.id] = true;
        toRemove.push(item);
      }
    }
    if (!toRemove.length) return false;
    for (var j = 0; j < toRemove.length; j++) g.dataView.deleteItem(toRemove[j].id);
	window.obSetManagedFormDirty(true);
    try { g.grid.invalidate(); } catch (e) {
      if (window.console) window.console.error("SlickGrid delete refresh error [" + tpName + "]:", e);
    }
    try {
      if (g.grid.getSelectionModel && g.grid.getSelectionModel() && g.grid.setSelectedRows) g.grid.setSelectedRows([]);
    } catch (e) {}
    try { window.obFireRowEvent(tpName, "data-sg-rowdel", "ПриУдаленииСтроки"); } catch (e) {
      if (window.console) window.console.error("SlickGrid row-delete event error [" + tpName + "]:", e);
    }
    return true;
  };

  // reindexOrd — переписывает _ord подряд (0..n-1) по текущему порядку массива.
  // Порядок строк документа значим и хранится именно в _ord (см. obGridSync),
  // поэтому после вставки/перемещения его надо нормализовать.
  function reindexOrd(items) {
    for (var i = 0; i < items.length; i++) items[i]._ord = i;
    return items;
  }

  function byOrd(g) {
    return g.dataView.getItems().slice().sort(function(a, b) { return (a._ord || 0) - (b._ord || 0); });
  }

  // commitGridEdit — закрыть открытый редактор перед структурной операцией.
  // false — правку не приняли (например, в ячейке-ссылке набрано ненайденное);
  // добавлять/двигать строки в этот момент нельзя.
  function commitGridEdit(g) {
    var lock = g.grid && g.grid.getEditorLock && g.grid.getEditorLock();
    if (lock && lock.isActive()) return lock.commitCurrentEdit();
    return true;
  }

  // obGridCopyRow — копия текущей строки сразу под ней (F9, как в 1С).
  window.obGridCopyRow = function(tpName) {
    var g = (window._obGrids || {})[tpName];
    if (!g || g.readOnly || !commitGridEdit(g)) return;
    rememberActiveGrid(tpName);
    var ac = g.grid.getActiveCell();
    if (!ac) return;
    var src = g.dataView.getItem(ac.row);
    if (!src) return;
    var nextId = 0;
    g.dataView.getItems().forEach(function(it) { if (it.id >= nextId) nextId = it.id + 1; });
    var copy = {id: nextId, _ord: (src._ord || 0) + 0.5};
    var cols = g.columnsMeta || [];
    for (var i = 0; i < cols.length; i++) copy[cols[i].id] = src[cols[i].id];
    copy._obRowClass = src._obRowClass || "";
    copy._obCellClasses = Object.assign({}, src._obCellClasses || {});
    g.dataView.addItem(copy);
    g.dataView.setItems(reindexOrd(byOrd(g)));
	window.obSetManagedFormDirty(true);
    g.grid.invalidate();
    var rowIdx = g.dataView.getRowById(nextId);
    if (rowIdx !== undefined) {
      g.grid.scrollRowIntoView(rowIdx);
      g.grid.setActiveCell(rowIdx, 0);
      g.grid.editActiveCell();
    }
    updateTotals(g);
    window.obFireRowEventChain(tpName, [
      ["data-sg-rowadd", "ПриДобавленииСтроки"],
      ["data-sg-rowafteradd", "ПослеДобавленияСтроки"],
    ]);
  };

  // obGridMoveRow — переместить текущую строку на delta позиций (Ctrl+↑/↓).
  // Работаем в порядке _ord, а не отображения: под клиентской сортировкой
  // «переместить вверх» иначе давало бы непредсказуемый результат. После
  // перемещения список показывается в порядке документа.
  window.obGridMoveRow = function(tpName, delta) {
    var g = (window._obGrids || {})[tpName];
    if (!g || g.readOnly || !commitGridEdit(g)) return;
    rememberActiveGrid(tpName);
    var ac = g.grid.getActiveCell();
    if (!ac) return;
    var cur = g.dataView.getItem(ac.row);
    if (!cur) return;
    var items = byOrd(g);
    var pos = -1;
    for (var i = 0; i < items.length; i++) { if (items[i].id === cur.id) { pos = i; break; } }
    var to = pos + delta;
    if (pos < 0 || to < 0 || to >= items.length) return;
    items.splice(to, 0, items.splice(pos, 1)[0]);
    g.dataView.setItems(reindexOrd(items));
	window.obSetManagedFormDirty(true);
    g.grid.invalidate();
    var rowIdx = g.dataView.getRowById(cur.id);
    if (rowIdx !== undefined) {
      g.grid.scrollRowIntoView(rowIdx);
      g.grid.setActiveCell(rowIdx, ac.cell);
    }
    updateTotals(g);
  };

  // gridFirstEditableCell — первая колонка строки, в которую можно встать.
  // Служебные колонки (маркер выбора, номер) редактировать нельзя, и вставать
  // на них оператору незачем.
  function gridFirstEditableCell(g, row) {
    var cols = g.grid.getColumns() || [];
    for (var i = 0; i < cols.length; i++) {
      if (g.grid.isCellEditable && !g.grid.isCellEditable(row, i)) continue;
      return i;
    }
    return 0;
  }

  // gridEnterNavigate — коммит текущей ячейки и переход к следующей.
  function gridEnterNavigate(g) {
    if (!g || !g.grid) return false;
    var grid = g.grid;
    var lock = grid.getEditorLock && grid.getEditorLock();
    if (lock && lock.isActive() && !lock.commitCurrentEdit()) {
      // Значение не принято редактором — остаёмся в ячейке, чтобы человек
      // увидел отказ там же, где ввёл.
      return true;
    }
    var active = grid.getActiveCell();
    var rows = (g.dataView && g.dataView.getLength) ? g.dataView.getLength() : 0;
    if (!active) {
      if (rows > 0) grid.setActiveCell(0, gridFirstEditableCell(g, 0));
      return true;
    }
    var cols = (grid.getColumns() || []).length;
    if (active.row >= rows - 1 && active.cell >= cols - 1) {
      // Конец таблицы: ни новой строки, ни записи.
      return true;
    }
    if (grid.navigateNext) grid.navigateNext();
    return true;
  }

  // obGridFocusFirstCell — вход в табличную часть из шапки формы: фокус
  // становится в первую доступную ячейку. Зовёт ui.js, когда следующей
  // остановкой маршрута Enter оказывается грид.
  window.obGridFocusFirstCell = function(host) {
    var tpName = host && host.getAttribute ? (host.getAttribute("data-sg-tp") || "") : "";
    // Одна ТЧ может иметь readonly и writable представления. Проверяем именно
    // host маршрута, а не канонический writable grid с тем же именем.
    var g = host && host._obGridState;
    if (!g || !g.grid || g.div !== host || g.readOnly ||
        !document.contains(host) || !managedElementVisible(host)) return false;
    var rows = (g.dataView && g.dataView.getLength) ? g.dataView.getLength() : 0;
    if (rows <= 0) return false;
    var lock = g.grid.getEditorLock && g.grid.getEditorLock();
    if (lock && lock.isActive() && !lock.commitCurrentEdit()) {
      // setActiveCell уничтожает редактор без коммита. При отказе валидации
      // редактор сохраняет ввод и фокус; нажатие обработано, маршрут не продолжаем.
      return true;
    }
    var cell = gridFirstEditableCell(g, 0);
    g.grid.setActiveCell(0, cell);
    if (g.grid.focus) g.grid.focus();
    var active = g.grid.getActiveCell();
    if (!active || active.row !== 0 || active.cell !== cell || !host.contains(document.activeElement)) return false;
    rememberActiveGrid(tpName);
    return true;
  };

  function gridNameFromTarget(el) {
    var host = el && el.closest ? el.closest(".ob-grid[data-sg-tp]") : null;
    return host ? (host.getAttribute("data-sg-tp") || "") : "";
  }

  function rememberActiveGrid(tpName) {
    if (tpName && (window._obGrids || {})[tpName]) {
      window._obActiveGridName = tpName;
      window._obActiveDOMTable = null;
    }
  }

  function managedElementVisible(el) {
    if (!el) return false;
    if (typeof window.obElementVisible === "function") return window.obElementVisible(el);
    for (var cur = el; cur && cur.nodeType === 1; cur = cur.parentElement) {
      var inlineStyle = cur.style || {};
      if (cur.hidden || (cur.getAttribute && cur.getAttribute("aria-hidden") === "true") || inlineStyle.display === "none" || inlineStyle.visibility === "hidden") return false;
      if (window.getComputedStyle) {
        var style = window.getComputedStyle(cur);
        if (style && (style.display === "none" || style.visibility === "hidden")) return false;
      }
    }
    return true;
  }

  // activeGridName — грид, к которому относится нажатие. Фокус внутри грида
  // имеет приоритет; после ухода на служебный focus-sink используем ПОСЛЕДНИЙ
  // грид, с которым реально взаимодействовал пользователь. Перебирать первый
  // грид с activeCell нельзя: на форме их может быть несколько, и activeCell
  // сохраняется у каждого.
  function activeGridName(target) {
    var grids = window._obGrids || {};
    var source = target || document.activeElement;
    var directHost = source && source.closest ? source.closest(".ob-grid[data-sg-tp]") : null;
    var direct = directHost ? (directHost.getAttribute("data-sg-tp") || "") : "";
    // Прямой контекст всегда окончательный. Неизвестный/ещё не
    // зарегистрированный host не имеет права откатываться к старому гриду.
    if (directHost) {
      window._obActiveDOMTable = null;
      if (!direct || !grids[direct] || grids[direct].div !== directHost ||
          !document.contains(directHost) || !managedElementVisible(directHost)) {
        if (direct && window._obActiveGridName === direct) window._obActiveGridName = "";
        return "";
      }
      rememberActiveGrid(direct);
      return direct;
    }
    // A concrete no-grid table target is authoritative too: never fall back
    // to a SlickGrid that happened to be active before focus moved here.
    if (source && source.closest && source.closest('table[data-ob-dom-table]')) {
      window._obActiveGridName = "";
      return "";
    }
    var remembered = window._obActiveGridName || "";
    var g = remembered && grids[remembered];
    if (g && g.div && document.contains(g.div) && managedElementVisible(g.div)) return remembered;
    if (remembered) window._obActiveGridName = "";
    return "";
  }

  function gridInteractiveTarget(el) {
    if (!el || !el.closest) return false;
    return !!el.closest('a[href],button,input,textarea,select,option,summary,[contenteditable]:not([contenteditable="false"]),[role="button"],[role="link"],[role="menuitem"]');
  }

  function managedHasBlockingModal() {
    if (typeof obHasBlockingModal === 'function') return obHasBlockingModal();
    return !!(document.getElementById('_ref-picker-modal') ||
      document.getElementById('_item-picker-modal') ||
      document.getElementById('_ref-create-modal'));
  }

  function hasActionableFormHotkey(key) {
    return typeof window.obResolveActionableFormHotkey === 'function' &&
      !!window.obResolveActionableFormHotkey(key);
  }

  // Клавиши работы со строками — как в 1С. Delete живёт на самом гриде
  // (grid.onKeyDown), потому что зависит от editor-lock; остальные ловим на
  // документе: Ins должен работать и когда фокус ушёл с грида.
  //
  // ВАЖНО: слушатель в ФАЗЕ ПЕРЕХВАТА. Свой обработчик SlickGrid вешает на
  // канву грида, то есть ГЛУБЖЕ документа, и в фазе всплытия успевает разобрать
  // клавишу первым: Ctrl+↓ у него — «перейти к последней строке», и перемещение
  // строки не срабатывало вовсе. Отсюда же stopPropagation — чтобы после нашей
  // обработки грид не выполнил ещё и свою.
  if (!window._obGridKeysHook) {
    window._obGridKeysHook = true;
    document.addEventListener("keydown", function(e) {
      if (e.defaultPrevented || e.altKey || e.metaKey || e.shiftKey) return;
      if (managedHasBlockingModal()) return;
      var direct = gridNameFromTarget(e.target);
      // Resolve concrete table ownership before interactive-target guards.
      // A readonly editor still has to retire a stale marker from another TP.
      var tp = activeGridName(e.target);
      // Редактор ячейки находится внутри .ob-grid: там структурная клавиша
      // сначала коммитит значение. Обычное поле формы вне грида нельзя
      // перехватывать из-за когда-то активной табличной части.
      if (!direct && gridInteractiveTarget(e.target)) return;
      if (direct && e.target && e.target.closest && e.target.closest('a[href],button,summary,[contenteditable]:not([contenteditable="false"])')) return;
      if (!tp) return;
      var active = (window._obGrids || {})[tp];
      if (!active || active.readOnly) return;
      function take() { e.preventDefault(); e.stopPropagation(); }
      if (e.key === "Insert" && !e.ctrlKey) {
        take();
        if (window.obGridAddRow) window.obGridAddRow(tp);
        return;
      }
      // Enter в табличной части — переход к следующей колонке, а из последней
      // колонки к первой колонке следующей строки (#1486). На конце таблицы
      // фокус остаётся на месте: строку не создаём и форму не записываем.
      // Штатный Enter грида коммитит ячейку и остаётся в ней, поэтому берём
      // клавишу себе в фазе перехвата и делаем оба шага явно.
      if (e.key === "Enter" && !e.ctrlKey && direct) {
        if (e.isComposing === true || e.keyCode === 229) {
          // Оставляем браузеру подтверждение IME, но не передаём Enter
          // SlickGrid: при keyCode=13 он тоже завершил бы редактор.
          e.stopPropagation();
          return;
        }
        var form = active.div && active.div.closest('form');
        if (form && form.getAttribute('data-ob-enter-submits') === '1') return;
        var editor = active.grid.getCellEditor();
        if (editor && editor.ownsEnter && editor.ownsEnter(e.target)) return;
        take();
        gridEnterNavigate(active);
        return;
      }
      // Явный hotkey кнопки формы важнее встроенного значения клавиши.
      if (e.key === "F9" && !e.ctrlKey && !hasActionableFormHotkey("F9")) {
        take();
        if (window.obGridCopyRow) window.obGridCopyRow(tp);
        return;
      }
      if (e.ctrlKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
        take();
        if (window.obGridMoveRow) window.obGridMoveRow(tp, e.key === "ArrowDown" ? 1 : -1);
      }
    }, true);
  }

  // SlickGrid-aware applyTableParts. Оборачивает window.applyTableParts (DOM-
  // версию из obFire-IIFE): для ТЧ с гридом обновляет модель грида, для
  // остальных вызывает origApplyTP. Активную ячейку сохраняем, чтобы серверный
  // пересчёт сумм (Р2) не сбивал курсор при быстром вводе с клавиатуры.
  var origApplyTP = window.applyTableParts;
  window.applyTableParts = function(tps) {
    if (!tps) return;
    var grids = window._obGrids || {};
    var views = window._obGridViews || [];
    Object.keys(tps).forEach(function(tpName) {
      var matches = views.filter(function(view) { return view.tpName === tpName; });
      if (!matches.length && grids[tpName]) matches = [grids[tpName]];
      matches.forEach(function(g) {
        var active = g.grid.getActiveCell();
        var rows = tps[tpName] || [];
        var cols = g.columnsMeta || [];
        var items = rows.map(function(r, idx) {
          var item = {id: idx, _ord: idx};
          // == null (не || "") — иначе число 0 / false терялись бы как пустая строка.
          for (var i = 0; i < cols.length; i++) item[cols[i].id] = (r[cols[i].id] == null ? "" : r[cols[i].id]);
          copyFormGridStyleKeys(r, item);
          return item;
        });
        g.dataView.setItems(items);
        g.grid.invalidate();
        if (active && active.row < items.length) {
          g.grid.setActiveCell(active.row, active.cell);
        }
        updateTotals(g);
      });
    });
    if (origApplyTP) origApplyTP(tps);
    if(window.obAttachTPChoiceContexts)window.obAttachTPChoiceContexts(document);
    if(window.obRefreshChoiceFilters)window.obRefreshChoiceFilters();
    if(window.obRefreshTPChoiceFilters)window.obRefreshTPChoiceFilters();
  };

  // BEGIN onebase-tp-choice-refresh
  var tpChoiceStates = new WeakMap();
  function updateTPChoiceErrors(g, rowStates) {
    var failed=g.dataView.getItems().some(function(row){
      var states=rowStates.get(row);
      return states && g.columns.some(function(col){
        return col.choiceContext && states[col.field] && states[col.field].error;
      });
    });
    if(failed)g.div.setAttribute('data-ob-choice-error','1');
    else g.div.removeAttribute('data-ob-choice-error');
  }
  window.obRefreshTPChoiceFilters = function() {
    if(window._obTPChoiceEditorRefresh)window._obTPChoiceEditorRefresh();
    var jobs=[];
    (window._obGridViews || []).forEach(function(g){
      if(g.readOnly || !window.fetch || !window.obTPChoiceCarrier)return;
      var rowStates=tpChoiceStates.get(g);
      if(!rowStates){rowStates=new WeakMap();tpChoiceStates.set(g,rowStates);}
      var items=g.dataView.getItems();
      updateTPChoiceErrors(g,rowStates);
      items.forEach(function(row,index){
        var states=rowStates.get(row);
        if(!states){states={};rowStates.set(row,states);}
        g.columns.forEach(function(col){
          if(!col.choiceContext)return;
          var carrier=window.obTPChoiceCarrier(col.choiceContext,row,index,g.div.closest('form'),col.field,col.refEntity,col.refFilter);
          var snapshot=window.obRefChoiceSnapshot(carrier);
          var state=states[col.field] || (states[col.field]={seq:0});
          var key=snapshot.fingerprint+'|'+snapshot.selected;
          if(state.pending===key || (state.applied===key && !state.error))return;
          var seq=++state.seq;state.pending=key;
          var picker=document.getElementById('_ref-picker-modal');
          if(picker && window._rpTarget && window._rpTarget._obChoiceRow===row && typeof picker._obChoiceReload==='function')picker._obChoiceReload();
          var job=window.fetch('/ui/_ref-options/'+encodeURIComponent(col.refEntity)+'?limit=50'+snapshot.query,{credentials:'same-origin',headers:{Accept:'application/json'}})
            .then(function(resp){if(!resp.ok)throw new Error('HTTP '+resp.status);return resp.json();})
            .then(function(data){
              if(state.seq!==seq || g.dataView.getItems().indexOf(row)<0)return;
              var current=window.obRefChoiceSnapshot(carrier);
              if(current.fingerprint!==snapshot.fingerprint || current.selected!==snapshot.selected){state.pending='';return window.obRefreshTPChoiceFilters();}
              if(snapshot.selected && typeof data.selected_allowed!=='boolean')throw new Error('missing selected_allowed');
              state.pending='';state.applied=key;state.error=false;
              updateTPChoiceErrors(g,rowStates);
              if(snapshot.selected && data.selected_allowed===false){
                row[col.field]='';g.grid.invalidate();g.grid.render();
                if(window.obSetManagedFormDirty)window.obSetManagedFormDirty(true);
                return window.obRefreshTPChoiceFilters();
              }
            }).catch(function(){
              if(state.seq!==seq)return;
              state.pending='';
              if(g.dataView.getItems().indexOf(row)<0){updateTPChoiceErrors(g,rowStates);return;}
              var current=window.obRefChoiceSnapshot(carrier);
              if(current.fingerprint!==snapshot.fingerprint || current.selected!==snapshot.selected)return window.obRefreshTPChoiceFilters();
              state.error=true;updateTPChoiceErrors(g,rowStates);
            });
          jobs.push(job);
        });
      });
    });
    return Promise.all(jobs);
  };
  // END onebase-tp-choice-refresh

  // setupGrid инициализирует один грид. Вынесено из цикла в отдельную функцию,
  // чтобы каждый грид замыкал свои grid/dataView/tpName (иначе при нескольких
  // ТЧ на форме все подписки замыкали бы последний грид — классический баг var
  // в цикле).
  function setupGrid(div) {
    if (div._obGridState) return;
    var tpName = div.getAttribute("data-sg-tp");

    // ВАЖНО: jsJSON от nil-слайса даёт литерал "null", а не "[]". Без защиты
    // от null для пустой табличной части (новый документ) JSON.parse("null")
    // вернёт null и rowsRaw.map бросит TypeError ДО создания грида — грид не
    // создавался и не регистрировался, из-за чего add/удаление/подбор тихо не
    // работали именно в новых документах.
    var colsRaw = JSON.parse(div.getAttribute("data-sg-cols") || "[]") || [];
    colsRaw = colsRaw.filter(function(c) {
      return !(c && c.virtual && obManagedIsReservedVirtualColumnName(c.id));
    });
    window._tpRefOpts = window._tpRefOpts || {};
    var refOpts = window._tpRefOpts[tpName];
    if (!refOpts || typeof refOpts !== "object" || Array.isArray(refOpts)) {
      // Нестандартный host может передать варианты без общего блока формы.
      var embedded = div.getAttribute("data-sg-ref");
      refOpts = embedded ? JSON.parse(embedded) : null;
      if (!refOpts || typeof refOpts !== "object" || Array.isArray(refOpts)) refOpts = {};
      window._tpRefOpts[tpName] = refOpts;
    }
    var enumLabels = JSON.parse(div.getAttribute("data-sg-enum") || "null") || {};
    var rowsRaw = JSON.parse(div.getAttribute("data-sg-rows") || "[]") || [];

    // Порядок значений перечислений живёт в общем глобале (его же читает
    // applyTableParts для DOM-таблиц): в data-sg-enum порядок ключей JSON
    // алфавитный, а список должен идти в порядке объявления values:.
    var enumOrder = (window._tpEnumOrder && window._tpEnumOrder[tpName]) || {};
    var columns = buildColumns(colsRaw, refOpts, enumLabels, enumOrder);
    var choiceContexts={};
    try { choiceContexts=JSON.parse(div.getAttribute('data-sg-choice') || '{}') || {}; } catch(e) {}
    columns.forEach(function(col){col.choiceContext=choiceContexts[col.field] || '';});
    var defaultColumnIds = obGridColumnIds(columns);
    obGridApplyOrder(columns, obGridParseOrder(div.getAttribute("data-sg-order")));
    // _ord — исходный порядок строки. Клиентская сортировка меняет ПОРЯДОК
    // ОТОБРАЖЕНИЯ (dataView.sort), но при сохранении (obGridSync) строки
    // сериализуются по _ord — чтобы сортировка «для просмотра» не переставляла
    // строки документа (у табличной части порядок значим).
    var items = rowsRaw.map(function(r, idx) {
      var item = {id: idx, _ord: idx};
      // == null (не || "") — иначе сохранённое числовое 0 грузилось бы пустым.
      for (var i = 0; i < colsRaw.length; i++) item[colsRaw[i].id] = (r[colsRaw[i].id] == null ? "" : r[colsRaw[i].id]);
      copyFormGridStyleKeys(r, item);
      return item;
    });

    var dataView = new Slick.Data.DataView();
    dataView.getItemMetadata = formGridItemMetadata;
    dataView.setItems(items);

    var readOnly = div.getAttribute("data-sg-ro") === "1";
    var options = {
      enableCellNavigation: true,
      enableColumnReorder: false,
      editable: !readOnly,
      // autoEdit:false — как в 1С: клик выделяет ячейку, в редактирование входим
      // по Enter / двойному клику / началу ввода (а не сразу по одиночному клику).
      autoEdit: false,
      autoHeight: false,
      rowHeight: 28,
      headerRowHeight: 30,
      syncColumnCellResize: true,
      enableTextSelectionOnCells: true,
      enableAddRow: false,
      // RowSelectionModel не поставляется с vendored SlickGrid. Не обещаем
      // множественное выделение, пока реальная selection model не установлена.
      multiSelect: false,
      // ВАЖНО: footer-строке нужны ОБЕ опции — createFooterRow создаёт DOM,
      // showFooterRow показывает его. Только showFooterRow без createFooterRow
      // роняет рендер (обращение к несуществующему _footerRowScroller[0]).
      createFooterRow: true,
      showFooterRow: true,
      footerRowHeight: 28
    };

    var grid = new Slick.Grid(div, dataView, columns, options);
    // Ширину, которую пользователь задал мышью, следующий resizeGrid не
    // сбрасывает к объявленной: она и становится объявленной.
    if (grid.onColumnsResized) grid.onColumnsResized.subscribe(function() {
      var cols = grid.getColumns(), declared = false;
      for (var i = 0; i < cols.length; i++) if (cols[i].obWidth) declared = true;
      if (!declared) return;
      for (var j = 0; j < cols.length; j++) cols[j].obWidth = cols[j].width;
    });

    // Каждый DOM-host инициализируется отдельно: readonly summary должна
    // оставаться видимой рядом с writable placement той же табличной части.
    // Канонический реестр, однако, всегда указывает на writable grid независимо
    // от DOM-порядка; только он участвует в изменениях и сериализации.
    var gridState = {
      grid: grid, dataView: dataView, columns: columns,
      columnsMeta: colsRaw, refOpts: refOpts, div: div, readOnly: readOnly,
      tpName: tpName
    };
    var choiceRows={};try{choiceRows=JSON.parse(div.getAttribute('data-sg-choice-rows')||'{}')||{};}catch(e){}
    columns.forEach(function(col){
      if(!col.choiceContext || !window.obTPChoiceCarrier)return;
      col.choiceSeeds=new WeakMap();
      dataView.getItems().forEach(function(row,index){
        var carrier=window.obTPChoiceCarrier(col.choiceContext,row,index,div.closest('form'),col.field,col.refEntity,col.refFilter);
        col.choiceSeeds.set(row,{fingerprint:window.obRefChoiceSnapshot(carrier).fingerprint,items:(choiceRows[col.field]||[])[index]||[]});
      });
    });
    div._obGridState = gridState;
    window._obGridViews.push(gridState);
    if(Object.keys(choiceContexts).length)Promise.resolve().then(function(){window.obRefreshTPChoiceFilters();});
    enableColumnReorder(gridState, defaultColumnIds);
    var registered = window._obGrids[tpName];
    if (!registered || (!readOnly && registered.readOnly)) {
      window._obGrids[tpName] = gridState;
    }
    // activeCell остаётся у нескольких SlickGrid одновременно. Запоминаем
    // именно пользовательский контакт с конкретным DOM-хостом.
    if (!readOnly || (div.closest && div.closest("[data-ob-row-lock]"))) {
      div.addEventListener("mousedown", function() { rememberActiveGrid(tpName); }, true);
      div.addEventListener("focusin", function() { rememberActiveGrid(tpName); });
    }

   try {
    dataView.onRowCountChanged.subscribe(function() { grid.updateRowCount(); grid.render(); updateTotals(gridState); if(window.obRefreshTPChoiceFilters)window.obRefreshTPChoiceFilters(); });
    dataView.onRowsChanged.subscribe(function(e, args) { grid.invalidateRows(args.rows); grid.render(); });

    // Сортировка по клику на заголовок (колонки sortable). Порядок ОТОБРАЖЕНИЯ;
    // на сохранение не влияет (см. _ord и obGridSync). Числа сортируются как
    // числа, ссылки — по наименованию (_label), остальное — по строке.
    grid.onSort.subscribe(function(e, args) {
      var field = args.sortCol.field;
      var sign = args.sortAsc ? 1 : -1;
      var meta = null;
      for (var i = 0; i < colsRaw.length; i++) { if (colsRaw[i].id === field) { meta = colsRaw[i]; break; } }
      var isNum = meta && meta.type === "number";
      var isRef = meta && meta.ref;
      function keyOf(it) {
        var v = it[field];
        if (isNum) { var n = Number(String(v == null ? "" : v).replace(",", ".")); return isNaN(n) ? -Infinity : n; }
        if (isRef) {
          var id = (v && typeof v === "object") ? (v.id || "") : (v == null ? "" : v);
          var opts = refOpts[field] || [];
          for (var k = 0; k < opts.length; k++) { if (String(opts[k].id) === String(id)) return String(opts[k]._label).toLowerCase(); }
          return String(id).toLowerCase();
        }
        return String(v == null ? "" : v).toLowerCase();
      }
      dataView.sort(function(a, b) { var ka = keyOf(a), kb = keyOf(b); return ka > kb ? sign : (ka < kb ? -sign : 0); });
      grid.invalidate(); grid.render();
    });

    // Клиентский авторасчёт Сумма = Количество × Цена — ТОЛЬКО при явном opt-in
    // (data-sg-autosum ← auto_sum: true у ТЧ в форме). Без флага обычная ТЧ с
    // колонками Цена/Количество/Сумма больше НЕ связывается автоматически (#215.1).
    // Колонки определяем ПО ИМЕНИ (а не «ровно 3 числовые»), чтобы работало и
    // когда есть доп. числовые колонки (НДС и т.п.). Это мгновенная подсказка;
    // точный пересчёт (НДС, итоги — decimal) делает сервер при записи/проведении.
    function num(v) { var n = Number(String(v == null ? "" : v).replace(/\s/g, "").replace(",", ".")); return isNaN(n) ? 0 : n; }
    function findColId(variants) {
      for (var i = 0; i < colsRaw.length; i++) {
        var nm = String(colsRaw[i].name || colsRaw[i].id).toLowerCase();
        for (var j = 0; j < variants.length; j++) { if (nm === variants[j]) return colsRaw[i].id; }
      }
      return null;
    }
    var autoSum = div.getAttribute("data-sg-autosum") === "1";
    var colQty = autoSum ? findColId(["количество", "кол-во", "колво", "кол", "quantity", "qty"]) : null;
    var colPrice = autoSum ? findColId(["цена", "price"]) : null;
    var colSum = autoSum ? findColId(["сумма", "amount", "sum"]) : null;
    grid.onCellChange.subscribe(function(e, args) {
	  window.obSetManagedFormDirty(true);
      if (colQty && colPrice && colSum && args && args.item && args.cell != null) {
        var changed = columns[args.cell] && columns[args.cell].field;
        // Пересчитываем сумму при правке количества/цены; саму сумму не трогаем,
        // если её правят вручную.
        if (changed === colQty || changed === colPrice) {
          args.item[colSum] = num(args.item[colQty]) * num(args.item[colPrice]);
          grid.invalidateRow(args.row); grid.render();
        }
      }
      updateTotals(gridState);
      if(window.obRefreshTPChoiceFilters)window.obRefreshTPChoiceFilters();
    });

    // Ячейка не прошла проверку (например, в колонке-ссылке набрано то, чего нет
    // в справочнике). SlickGrid сам только подсвечивает ячейку классом invalid и
    // держит курсор в ней — без текста причины это выглядит как «залипание».
    grid.onValidationError.subscribe(function(e, args) {
      var msg = args && args.validationResults && args.validationResults.msg;
      if (msg && window.obFlash) window.obFlash(msg, "err");
    });

    // Delete uses the same mutation path as the toolbar. This keeps the
    // no-SelectionModel fallback and row event ordering identical.
    grid.onKeyDown.subscribe(function(e) {
      var modalOpen = managedHasBlockingModal();
      if (!gridState.readOnly && !modalOpen && !e.defaultPrevented && !e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey &&
          e.key === 'Delete' && !grid.getEditorLock().isActive()) {
        if (window.obGridDelRow(tpName)) {
          e.preventDefault();
          e.stopImmediatePropagation();
        }
      }
    });

    // План 48 (Р2): серверный пересчёт зависимых колонок (Сумма = Кол × Цена)
    // через round-trip. Дёргаем obFire('ПриИзменении') только если у элемента
    // ТЧ есть такой обработчик (data-sg-recalc) — иначе впустую гоняли бы сеть
    // на каждый ввод. Debounce 250 мс коалесцирует быстрые правки (вопрос O3).
    // Деньги считаются на сервере (decimal), клиент лишь отображает результат.
    // Обработчики отдельных колонок (план 154): «реквизит → имя элемента
    // kind: Колонка». Имя элемента, а не процедуры — резолвинг обработчика
    // остаётся серверным и fail-closed (resolveBrowserFormEvent).
    var colEvents = {};
    try {
      colEvents = JSON.parse(div.getAttribute("data-sg-colevents") || "null") || {};
    } catch (er) {
      colEvents = {};
    }
    var hasColEvents = Object.keys(colEvents).length > 0;
    if (div.getAttribute("data-sg-recalc") === "1" || div.getAttribute("data-sg-rowchange") === "1" || hasColEvents) {
      var elName = div.getAttribute("data-sg-el") || tpName;
      var recalcTimer = null;
      var wantChange = div.getAttribute("data-sg-recalc") === "1";
      var wantRowChange = div.getAttribute("data-sg-rowchange") === "1";
      grid.onCellChange.subscribe(function(e, args) {
        var params = gridCellEventParams(tpName, args, columns, dataView);
        if (recalcTimer) clearTimeout(recalcTimer);
        recalcTimer = setTimeout(function() {
          if (!window.obFire) return;
          // Строго последовательно: каждый ответ применяет значения к форме, и
          // параллельный запуск дал бы гонку «кто последний записал».
          var steps = [];
          // Обработчик колонки идёт первым и обработчик таблицы НЕ отменяет:
          // иначе событие, добавленное на колонку, молча гасило бы уже
          // работающий обработчик ТЧ — а в диффе этого не видно.
          var colElName = colEvents[params._tp_col];
          if (colElName) steps.push([colElName, "ПриИзменении"]);
          if (wantChange) steps.push([elName, "ПриИзменении"]);
          if (wantRowChange) steps.push([elName, "ПриИзмененииСтроки"]);
          var run = function(i) {
            if (i >= steps.length) return;
            var res = window.obFire(steps[i][0], steps[i][1], params);
            var next = function() { run(i + 1); };
            if (res && typeof res.then === "function") {
              res.then(next, next);
            } else {
              next();
            }
          };
          run(0);
        }, 250);
      });
    }

    // ПриАктивизацииСтроки: серверное событие при переходе на другую строку ТЧ.
    // Событие было объявлено в метаданных, но НИКОГДА не вызывалось — форма
    // могла объявить обработчик, а сработать он не мог. Обход у прикладного
    // разработчика тут отсутствует: пересчитать зависимую надпись «по текущей
    // строке» было нечем.
    //
    // Три условия, без которых это стало бы хуже, чем ничего:
    //   * подписка только при объявленном обработчике (data-sg-rowactivate) —
    //     иначе гоняли бы сеть на каждое движение курсора у всех форм;
    //   * реакция на смену СТРОКИ, а не ячейки: переход по колонкам внутри
    //     строки — не активизация строки (так же в 1С);
    //   * дебаунс: прокрутка стрелкой вниз через 50 строк — это одна активация
    //     конечной строки, а не 50 запросов подряд.
    if (div.getAttribute("data-sg-rowactivate") === "1") {
      var actElName = div.getAttribute("data-sg-el") || tpName;
      var actTimer = null;
      var actLastRow = -1;
      gridState.cancelRowActivation = function() {
        clearTimeout(actTimer);
        actTimer = null;
        actLastRow = -1;
      };
      var fireRowActivated = function(args) {
        if (gridState.readOnly) return;
        var row = (args && typeof args.row === "number") ? args.row : -1;
        if (row < 0 || row === actLastRow) return;
        actLastRow = row;
        var item = null;
        try { item = dataView.getItem(row); } catch (er) { item = null; }
        var params = gridCellEventParams(tpName, {row: row, cell: (args && args.cell), item: item}, columns, dataView);
        if (actTimer) clearTimeout(actTimer);
        actTimer = setTimeout(function() {
          actTimer = null;
          if (gridState.readOnly) return;
          if (window.obFire) window.obFire(actElName, "ПриАктивизацииСтроки", params);
        }, 250);
      };
      grid.onActiveCellChanged.subscribe(function(e, args) { fireRowActivated(args); });
      // Клик по строке при включённом выделении строк не всегда меняет активную
      // ячейку (например, повторный клик по уже активной строке после
      // перерисовки), поэтому слушаем и выделение.
      if (grid.onSelectedRowsChanged) {
        grid.onSelectedRowsChanged.subscribe(function(e, args) {
          var rows = (args && args.rows) || [];
          if (rows.length) fireRowActivated({row: rows[0]});
        });
      }
    }

   } catch (err) {
     // Подписки/настройка дали сбой. Грид уже зарегистрирован выше, поэтому
     // базовые операции работают. Показываем причину, чтобы не гадать вслепую.
     if (window.console) console.error("SlickGrid setup error [" + tpName + "]:", err);
     if (window.obFlash) window.obFlash("Грид «" + tpName + "»: " + (err && err.message ? err.message : err), "err");
   }

    // Растягиваем колонки на ширину контейнера, если грид уже виден. Для ТЧ на
    // скрытой вкладке ресайз отложится до её показа (см. хук на .managed-tab-btn).
    resizeGrid(gridState);
  }

  // Initialize all grids
  function initGrids() {
    var divs = document.querySelectorAll(".ob-grid[data-sg-tp]");
    for (var d = 0; d < divs.length; d++) setupGrid(divs[d]);
  }

  // При переключении вкладки managed-формы её содержимое становится видимым —
  // пересчитываем гриды (inline-onclick кнопки уже переключил display, наш
  // делегированный слушатель на document отработает после него в фазе всплытия).
  if (!window._obTabHook) {
    window._obTabHook = true;
    document.addEventListener("click", function(e) {
      var btn = e.target && e.target.closest ? e.target.closest(".managed-tab-btn") : null;
      if (btn) setTimeout(window._obResizeGrids, 0);
    });
    var _rt = null;
    window.addEventListener("resize", function() {
      if (_rt) clearTimeout(_rt);
      _rt = setTimeout(window._obResizeGrids, 100);
    });
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", initGrids);
  } else {
    initGrids();
  }
})();

// Авто-вызов ПриОткрытииФормы при загрузке страницы. Без этого
// серверный handler на event="ПриОткрытии" не запускается сам по себе.
obManagedReady(function () {
  var cfg = obManagedConfig();
  if (!cfg.autoOpen) return;
  setTimeout(function () { if (window.obFire) obFire('', 'ПриОткрытии'); }, 0);
});

// BEGIN onebase-form-idle
// Обработчик ожидания (ПодключитьОбработчикОжидания 1С). Таймеры живут здесь,
// в браузере: тик — обычное событие формы ОбработкаОжидания с текущими
// значениями и подписью подключения; ответ применяется как ответ события.
// Следующий тик ставится только после ответа предыдущего. Пока форма занята
// другим событием, закрытием или открыто окно (вопрос, подбор) — тик
// откладывается на секунду. На скрытой вкладке — не чаще раза в 5 интервалов
// (и не чаще раза в 10 с); вернулись на вкладку — просроченный тик сразу.
function obManagedIdleManager(env) {
  // Без прототипа: имя процедуры — ключ, и «__proto__» или «constructor» в
  // обычном объекте попали бы в унаследованные свойства — таймер нельзя было
  // бы ни найти, ни удалить, и отключение не останавливало бы тики.
  var timers = Object.create(null);
  function key(p) { return String(p || '').toLowerCase(); }
  function periodMs(t) {
    var ms = t.interval * 1000;
    return env.hidden() ? Math.max(ms * 5, 10000) : ms;
  }
  function stop(proc) {
    var t = timers[key(proc)];
    if (!t) return;
    if (t.handle) env.clearTimeout(t.handle);
    delete timers[key(proc)];
  }
  function schedule(t, ms) {
    if (t.handle) env.clearTimeout(t.handle);
    // Browsers accept signed 32-bit delays. tick() checks the remaining time
    // against the full interval when a long wait reaches the end of this chunk.
    t.handle = env.setTimeout(function () { tick(t); }, Math.min(2147483647, Math.max(0, ms)));
  }
  function tick(t) {
    t.handle = null;
    if (timers[key(t.proc)] !== t) return;
    if (env.busy() || env.modal()) { schedule(t, 1000); return; }
    var wait = periodMs(t) - (env.now() - t.last);
    if (wait > 0) { schedule(t, wait); return; }
    t.last = env.now();
    if (t.once) delete timers[key(t.proc)];
    var after = function () {
      if (timers[key(t.proc)] === t) schedule(t, periodMs(t));
    };
    var p;
    try { p = env.fire(t.proc, t.token); } catch (e) { p = null; }
    Promise.resolve(p).then(after, after);
  }
  return {
    apply: function (cmds) {
      if (!cmds || !cmds.length) return;
      cmds.forEach(function (c) {
        if (!c || !c.proc) return;
        stop(c.proc);
        if (c.off) return;
        var interval = Number(c.interval);
        if (!(interval >= 1)) interval = 1;
        var t = { proc: String(c.proc), interval: interval, once: !!c.once, token: String(c.token || ''), last: env.now(), handle: null };
        timers[key(t.proc)] = t;
        schedule(t, periodMs(t));
      });
    },
    visibility: function () {
      Object.keys(timers).forEach(function (k) {
        var t = timers[k];
        if (t.handle) schedule(t, periodMs(t) - (env.now() - t.last));
      });
    },
    active: function () { return Object.keys(timers).map(function (k) { return timers[k].proc; }); }
  };
}
// END onebase-form-idle
obManagedReady(function () {
  var cfg = obManagedConfig();
  if (!cfg.url) return;
  var mgr = obManagedIdleManager({
    fire: function (proc, token) {
      return window.obFire ? window.obFire('', 'ОбработкаОжидания', {_idle_proc: proc, _idle_token: token}) : null;
    },
    busy: function () { return typeof window.obManagedIdleBusy === 'function' && window.obManagedIdleBusy(); },
    modal: function () {
      return !!(document.getElementById('_question-modal') || document.getElementById('_ref-picker-modal') ||
        document.getElementById('_item-picker-modal') || document.getElementById('_ref-create-modal') ||
        document.getElementById('ob-managed-close-confirm'));
    },
    hidden: function () { return !!document.hidden; },
    now: function () { return Date.now(); },
    setTimeout: function (fn, ms) { return window.setTimeout(fn, ms); },
    clearTimeout: function (h) { window.clearTimeout(h); }
  });
  window.obManagedApplyIdle = mgr.apply;
  document.addEventListener('visibilitychange', mgr.visibility);
});

function obManagedTabKey(tabs) {
  return 'obtab:' + location.pathname + ':' + (tabs.getAttribute('data-tabs') || '');
}

// obManagedOwnTabParts — кнопки или страницы именно этого набора. Выборка
// внутри набора захватывает и вложенные наборы СтраницыФормы; трогать их
// нельзя: переключение внешней закладки снимало выбор и прятало страницы
// вложенного набора — открытая внешняя страница показывала одни заголовки.
function obManagedOwnTabParts(tabs, selector) {
  var own = [];
  tabs.querySelectorAll(selector).forEach(function (el) {
    if (el.closest && el.closest('.managed-tabs') === tabs) own.push(el);
  });
  return own;
}

function obManagedSwitchTab(btn) {
  var tabs = btn && btn.closest ? btn.closest('.managed-tabs') : null;
  if (!tabs || btn.style.display === 'none') return;
  var idx = btn.getAttribute('data-tab-idx') || '0';
  obManagedOwnTabParts(tabs, '.managed-tab-btn').forEach(function (b) { b.classList.remove('active'); });
  btn.classList.add('active');
  obManagedOwnTabParts(tabs, '.managed-tab-content').forEach(function (c) { c.style.display = 'none'; });
  var content = obManagedOwnTabParts(tabs, '.managed-tab-content[data-tab-content="' + idx + '"]')[0];
  if (content) content.style.display = 'block';
  try { sessionStorage.setItem(obManagedTabKey(tabs), idx); } catch (_) {}
  if (window._obResizeGrids) setTimeout(window._obResizeGrids, 0);
}

// obManagedSetPageHidden применяет пересчитанное событием формы условие
// hidden_when к странице набора СтраницыФормы. Страница представлена двумя
// узлами — кнопкой закладки и содержимым, — поэтому общий путь
// applyElementStates (display у якоря) ей не подходит: спрятанное содержимое
// оставило бы кнопку, а спрятанная кнопка — открытое содержимое. Прячется
// кнопка; если она была открытой, открывается первая видимая закладка того же
// набора, а когда видимых не осталось, гаснет и содержимое. hidden=false
// возвращает кнопку, не переключая открытую закладку; если открытых больше
// нет, открывает возвращённую. Это не зависит от порядка ключей hidden.
// Страницу, скрытую уже при отрисовке, сервер не выводит, и показать её до
// перезагрузки нечем.
function obManagedSetPageHidden(path, hide) {
  var btn = document.querySelector('.managed-tab-btn[data-ob-tab-path="' + (window.CSS && CSS.escape ? CSS.escape(path) : path) + '"]');
  if (!btn) return;
  btn.style.display = hide ? 'none' : '';
  obManagedSyncPageRequired();
  var tabs = btn.closest ? btn.closest('.managed-tabs') : null;
  if (!tabs) return;
  var siblings = obManagedOwnTabParts(tabs, '.managed-tab-btn');
  if (!hide) {
    for (var i = 0; i < siblings.length; i++) {
      if (siblings[i].style.display !== 'none' && siblings[i].classList.contains('active')) return;
    }
    obManagedSwitchTab(btn);
    return;
  }
  if (!btn.classList.contains('active')) return;
  for (var i = 0; i < siblings.length; i++) {
    if (siblings[i] !== btn && siblings[i].style.display !== 'none') {
      obManagedSwitchTab(siblings[i]);
      return;
    }
  }
  btn.classList.remove('active');
  var content = obManagedOwnTabParts(tabs, '.managed-tab-content[data-tab-content="' + (btn.getAttribute('data-tab-idx') || '0') + '"]')[0];
  if (content) content.style.display = 'none';
}

// A conditionally hidden page cannot be filled. Suspend only its form-local
// native required and string mask (pattern) rules. Keep controls enabled so
// their unchanged values still post. Ordinary inactive pages keep both rules.
// Restore the exact attributes only after every ancestor page is available;
// Field.required and type validation remain enforced by the server.
function obManagedSyncPageRequired() {
  document.querySelectorAll('input[required], select[required], textarea[required], input[data-ob-form-mask][pattern], [data-ob-page-required], [data-ob-page-pattern]').forEach(function (control) {
    var hidden = false;
    var content = control.closest('.managed-tab-content');
    while (content) {
      var tabs = content.closest('.managed-tabs');
      var idx = content.getAttribute('data-tab-content');
      var btn = tabs && obManagedOwnTabParts(tabs, '.managed-tab-btn[data-tab-idx="' + idx + '"]')[0];
      if (btn && btn.style.display === 'none') {
        hidden = true;
        break;
      }
      var parent = content.parentElement;
      content = parent && parent.closest ? parent.closest('.managed-tab-content') : null;
    }
    ['required', 'pattern'].forEach(function (rule) {
      if (rule === 'pattern' && !control.hasAttribute('data-ob-form-mask')) return;
      var saved = 'data-ob-page-' + rule;
      if (hidden && control.hasAttribute(rule)) {
        // Remember once: another hide (or a still-hidden ancestor) must not
        // overwrite the original value with the suspended state.
        if (!control.hasAttribute(saved)) control.setAttribute(saved, control.getAttribute(rule));
        control.removeAttribute(rule);
      } else if (!hidden && control.hasAttribute(saved)) {
        control.setAttribute(rule, control.getAttribute(saved));
        control.removeAttribute(saved);
      }
    });
  });
}

obManagedReady(function () {
  // Native constraint validation fires `invalid` before it tries to focus the
  // first bad control. Open that control's managed tab synchronously; otherwise
  // a required field on an inactive (display:none) page cannot be focused and
  // the browser leaves the user with no visible explanation. Only the first
  // invalid event in one validation pass may switch a tab: later invalid fields
  // on other pages must not hide the first field again before focus is applied.
  var validationPassStarted = false;
  document.addEventListener('invalid', function (e) {
    if (validationPassStarted) return;
    var control = e.target;
    if (!control || !control.closest) return;
    var pages = [];
    var content = control.closest('.managed-tab-content');
    while (content) {
      pages.push(content);
      var parent = content.parentElement;
      content = parent && parent.closest ? parent.closest('.managed-tab-content') : null;
    }
    // Inspect every ancestor before switching anything. A hidden_when page
    // cannot be opened and must not consume the first-invalid slot: the next
    // invalid control on an available page still needs to become visible.
    var buttons = [];
    for (var i = 0; i < pages.length; i++) {
      var page = pages[i];
      var tabs = page.closest('.managed-tabs');
      if (!tabs) continue;
      var idx = page.getAttribute('data-tab-content');
      var btn = obManagedOwnTabParts(tabs, '.managed-tab-btn[data-tab-idx="' + idx + '"]')[0];
      if (btn && btn.style.display === 'none') {
        e.preventDefault();
        return;
      }
      if (btn) buttons.push(btn);
    }
    validationPassStarted = true;
    setTimeout(function () { validationPassStarted = false; }, 0);
    // Open available ancestors outer-to-inner. Each button only changes its
    // own group, preserving selections in all other nested tab groups.
    for (var i = buttons.length - 1; i >= 0; i--) {
      obManagedSwitchTab(buttons[i]);
    }
  }, true);

  document.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('.managed-tab-btn') : null;
    if (!btn) return;
    var wasActive = btn.classList.contains('active');
    obManagedSwitchTab(btn);
    // ПриСменеСтраницы — только когда пользователь действительно открыл другую
    // страницу: щелчок по уже открытой закладке страницу не меняет, а
    // восстановление запомненной закладки и переход к невалидному полю
    // пользовательской сменой не являются.
    var tabs = btn.closest ? btn.closest('.managed-tabs') : null;
    var owner = tabs ? tabs.getAttribute('data-ob-fire-pagechange') : '';
    if (!wasActive && owner && window.obFire) {
      obFire(owner, 'ПриСменеСтраницы', { _page: btn.getAttribute('data-tab-page') || '' });
    }
  });
  var groups = document.querySelectorAll('.managed-tabs');
  for (var i = 0; i < groups.length; i++) {
    var tabs = groups[i];
    var idx;
    try { idx = sessionStorage.getItem(obManagedTabKey(tabs)); } catch (_) { idx = null; }
    if (idx == null || idx === '0') continue;
    var btn = obManagedOwnTabParts(tabs, '.managed-tab-btn[data-tab-idx="' + idx + '"]')[0];
    if (btn) obManagedSwitchTab(btn);
  }
});

// ─── ПолеКода: редактор с подсветкой ────────────────────────────────────────
//
// Монтируется на .code-editor рядом со скрываемой textarea.code-field.
// textarea остаётся источником истины для формы: редактор пишет в неё при
// каждом изменении, поэтому обычный submit работает и без всякой синхронизации
// по кнопке. Без JS (или если Monaco не загрузился) textarea просто остаётся
// видимой и редактируемой — прогрессивное улучшение, как у richtext.
obManagedReady(function () {
  var holders = document.querySelectorAll('.code-editor');
  if (!holders.length) return;
  if (typeof require === 'undefined' || window._monacoLoadErr) return; // textarea уже рабочая

  require.config({ paths: { vs: '/vendor/monaco/vs' } });
  require(['vs/editor/editor.main'], function () {
    for (var i = 0; i < holders.length; i++) {
      (function (holder) {
        if (holder.getAttribute('data-code-ready') === '1') return;
        var ta = holder.previousElementSibling;
        if (!ta || ta.tagName !== 'TEXTAREA' || !ta.classList.contains('code-field')) return;
        holder.setAttribute('data-code-ready', '1');

        var lang = holder.getAttribute('data-code-language') || 'plaintext';
        var ed = monaco.editor.create(holder, {
          value: ta.value,
          language: lang,
          automaticLayout: true,
          minimap: { enabled: false },
          scrollBeyondLastLine: false,
          fontSize: 13,
          tabSize: 4,
          renderWhitespace: 'selection'
        });
        ta.style.display = 'none';

        // Ответ обработчика формы может обновить значение поля. textarea уже
        // получила бы новый текст, но Monaco продолжал показывать старый и при
        // следующем вводе затирал ответ сервера. Держим оба представления
        // синхронными и не выдаём программное обновление за правку пользователя.
        var syncing = false;
        ta._obSetCodeValue = function (value) {
          value = String(value == null ? '' : value);
          ta.value = value;
          if (ed.getValue() === value) return;
          syncing = true;
          try {
            ed.setValue(value);
          } finally {
            syncing = false;
          }
        };
        ed.onDidChangeModelContent(function () {
          ta.value = ed.getValue();
          if (!syncing) ta.dispatchEvent(new Event('input', { bubbles: true }));
        });
        ed.onDidBlurEditorWidget(function () {
          if (!syncing) ta.dispatchEvent(new Event('change', { bubbles: true }));
        });
      })(holders[i]);
    }
  });
});

// Revoke immediately. Enabling requires values from the same response after
// its renderer has completed; an absent key is not an empty disclosed value.
function obApplyConcealed(revealed, form, appliedValues, retainedValues) {
  if (!form) return;
  var open = {};
  (revealed || []).forEach(function (n) { open[String(n).toLowerCase()] = true; });
  var applied = {};
  Object.keys(appliedValues || {}).forEach(function (n) { applied[n.toLowerCase()] = true; });
  var retained = {};
  Object.keys(retainedValues || {}).forEach(function (n) { retained[n.toLowerCase()] = true; });
  form.querySelectorAll("[data-ob-concealed]").forEach(function (el) {
    var name = String(el.getAttribute("name") || "").toLowerCase();
    if (open[name] && (applied[name] || (!el.disabled && retained[name]))) {
      el.disabled = false;
    } else if (!open[name] || appliedValues !== undefined) {
      el.disabled = true;
      el.value = "";
    }
  });
}
window.obApplyConcealed = obApplyConcealed;

// A reload carries the old server instance so the next GET revokes it.
document.addEventListener('DOMContentLoaded', function () {
  var form = document.getElementById('main-form');
  var token = form && form.getAttribute('data-ob-conceal-context');
  if (token && window.history && window.history.replaceState) {
    var url = new URL(window.location.href);
    url.searchParams.set('_ob_conceal', token);
    window.history.replaceState(window.history.state, '', url.toString());
  }
});

// ─── deadline_warn: поле-срок ───────────────────────────────────────────────
//
// Значение поля — срок: «ЧЧ:ММ» (сегодня) или дата со временем. До срока меньше
// N минут (data-ob-deadline) — класс ob-deadline-soon, срок прошёл —
// ob-deadline-over. Считается по часам браузера и пересчитывается каждые 15
// секунд: форма открыта долго, а «время вышло» должно стать видно без
// перезагрузки. Значение, которое не читается как срок, подсветки не даёт.
function obDeadlineParse(raw, now) {
  var v = String(raw || "").trim();
  if (!v) return null;
  function validTime(h, min, sec) {
    return h <= 23 && min <= 59 && sec <= 59;
  }
  function dateTime(y, month, day, h, min, sec, ms, zone) {
    if (!validTime(h, min, sec)) return null;
    // Validate calendar components before Date can normalize an invalid day.
    // setUTCFullYear also avoids the constructor's special handling of 0–99.
    var utc = new Date(0);
    utc.setUTCFullYear(y, month - 1, day);
    utc.setUTCHours(h, min, sec, ms);
    if (utc.getUTCFullYear() !== y || utc.getUTCMonth() !== month - 1 || utc.getUTCDate() !== day) return null;
    if (zone) {
      var offset = 0;
      if (zone !== "Z") {
        var parts = /^([+-])(\d{2}):(\d{2})$/.exec(zone);
        if (!parts || !validTime(+parts[2], +parts[3], 0)) return null;
        offset = (+parts[2] * 60 + +parts[3]) * (parts[1] === "+" ? 1 : -1);
      }
      return new Date(utc.getTime() - offset * 60000);
    }
    var local = new Date(0);
    local.setFullYear(y, month - 1, day);
    local.setHours(h, min, sec, ms);
    if (local.getFullYear() !== y || local.getMonth() !== month - 1 || local.getDate() !== day ||
        local.getHours() !== h || local.getMinutes() !== min || local.getSeconds() !== sec) return null;
    return local;
  }
  var m = /^(\d{1,2}):(\d{2})(?::(\d{2}))?$/.exec(v);
  if (m) return dateTime(now.getFullYear(), now.getMonth() + 1, now.getDate(), +m[1], +m[2], +(m[3] || 0), 0, "");
  m = /^(\d{4})-(\d{2})-(\d{2})[T ](\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:\d{2})?$/.exec(v);
  if (m) return dateTime(+m[1], +m[2], +m[3], +m[4], +m[5], +(m[6] || 0), +(m[7] || "").slice(0, 3).padEnd(3, "0"), m[8]);
  m = /^(\d{2})\.(\d{2})\.(\d{4})\s+(\d{1,2}):(\d{2})(?::(\d{2}))?$/.exec(v);
  if (m) return dateTime(+m[3], +m[2], +m[1], +m[4], +m[5], +(m[6] || 0), 0, "");
  return null;
}
function obDeadlineState(raw, warnMinutes, now) {
  var due = obDeadlineParse(raw, now);
  if (!due) return "";
  var left = due.getTime() - now.getTime();
  if (left <= 0) return "over";
  if (left <= warnMinutes * 60000) return "soon";
  return "";
}
function obDeadlineTick() {
  var now = new Date();
  document.querySelectorAll("input[data-ob-deadline]").forEach(function (inp) {
    var state = obDeadlineState(inp.value, parseFloat(inp.getAttribute("data-ob-deadline")) || 0, now);
    inp.classList.toggle("ob-deadline-soon", state === "soon");
    inp.classList.toggle("ob-deadline-over", state === "over");
  });
}
window.obDeadlineTick = obDeadlineTick;
obManagedReady(function () {
  obDeadlineTick();
  setInterval(obDeadlineTick, 15000);
  document.addEventListener("input", function (e) {
    if (e.target && e.target.hasAttribute && e.target.hasAttribute("data-ob-deadline")) obDeadlineTick();
  });
});
