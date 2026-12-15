
(function () {
  'use strict';
  var bootstrap = document.getElementById('report-result-filter-fields');
  var rows = document.getElementById('rs-filter-rows');
  if (!bootstrap || !rows || rows.dataset.typedFilters) return;
  rows.dataset.typedFilters = '1';
  var fields;
  try { fields = JSON.parse(bootstrap.textContent) || []; } catch (_) { fields = []; }
  var labels = {
    eq: 'Равно', ne: 'Не равно', gt: 'Больше', ge: 'Больше или равно',
    lt: 'Меньше', le: 'Меньше или равно', contains: 'Содержит', not_contains: 'Не содержит',
    starts_with: 'Начинается с', not_starts_with: 'Не начинается с',
    in: 'В списке', not_in: 'Не в списке', in_group: 'В группе из списка', not_in_group: 'Не в группе из списка',
    filled: 'Заполнено', unfilled: 'Не заполнено', not_null: 'Заполнено', is_null: 'Не заполнено'
  };

  function descriptor(name) {
    return fields.find(function (field) { return field.name.toLowerCase() === String(name).toLowerCase(); });
  }
  function isList(op) { return ['in', 'not_in', 'in_group', 'not_in_group'].indexOf(op) >= 0; }
  function noValue(op) { return ['filled', 'unfilled', 'is_null', 'not_null'].indexOf(op) >= 0; }
  function groupChoice(op) { return op === 'in_group' || op === 'not_in_group'; }

  function option(value, title) {
    var el = document.createElement('option');
    el.value = value;
    el.textContent = title;
    return el;
  }
  function localDate(raw) {
    if (!raw) return '';
    if (/^\d{2}\.\d{2}\.\d{4}$/.test(raw)) return raw.slice(6) + '-' + raw.slice(3, 5) + '-' + raw.slice(0, 2) + 'T00:00:00';
    if (/^\d{4}-\d{2}-\d{2}$/.test(raw)) return raw + 'T00:00:00';
    if (!/(Z|[+-]\d\d:\d\d)$/.test(raw)) return raw;
    var d = new Date(raw);
    if (!isFinite(d.getTime())) return raw;
    var pad = function (v) { return String(v).padStart(2, '0'); };
    return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + 'T' + pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds());
  }
  window.obReportFilterValue = function (el) {
    if (!el || el.disabled) return {value: ''};
    if (el.multiple) {
      return {values: Array.from(el.selectedOptions).map(function (item) { return item.value; }).filter(Boolean)};
    }
    if (el.dataset.list === 'lines') {
      return {values: el.value.split(/\r?\n/).map(function (value) { return value.trim(); }).filter(Boolean)};
    }
    return {value: el.value};
  };

  function referencePicker(wrap, spec, op, selected) {
    var input = document.createElement('input');
    input.type = 'search';
    input.placeholder = 'Поиск в справочнике';
    input.setAttribute('aria-label', input.placeholder);
    input.addEventListener('keydown', function (e) { if (e.key === 'Enter') e.preventDefault(); });
    var picker = document.createElement('select');
    picker.className = 'rs-f-value';
    picker.multiple = isList(op);
    if (picker.multiple) picker.size = 4;
    picker.required = true;
    picker.setAttribute('aria-label', groupChoice(op) ? 'Группы верхнего уровня' : 'Значение из справочника');
    var next = document.createElement('button');
    next.type = 'button';
    next.className = 'btn btn-sm';
    next.textContent = 'Ещё';
    next.hidden = true;
    wrap.append(input, picker, next);
    var pinned = new Map(selected.map(function (id) { return [id, 'Сохранённое значение']; }));
    var choices = new Map();
    var offset = 0, version = 0, timer;
    function populate() {
      picker.replaceChildren();
      if (!picker.multiple) {
        var empty = option('', '— выберите —');
        empty.selected = pinned.size === 0;
        picker.appendChild(empty);
      }
      var items = new Map(pinned);
      choices.forEach(function (name, id) { items.set(id, name); });
      items.forEach(function (name, id) {
        var el = option(id, name);
        el.selected = pinned.has(id);
        picker.appendChild(el);
      });
    }
    picker.addEventListener('change', function () {
      pinned = new Map(Array.from(picker.selectedOptions).filter(function (el) { return el.value; }).map(function (el) {
        return [el.value, el.textContent];
      }));
    });
    function load(append, selectedIDs) {
      var mine = ++version;
      var params = new URLSearchParams({q: input.value, search: '1', limit: '50', offset: String(append ? offset : 0)});
      if (groupChoice(op)) params.set('report_groups', '1');
      if (selectedIDs) params.set('report_selected', selectedIDs.join(','));
      return fetch('/ui/_ref-options/' + encodeURIComponent(spec.ref_entity) + '?' + params)
        .then(function (response) {
          if (!response.ok) throw new Error('недоступно');
          return response.json();
        }).then(function (response) {
          if (mine !== version || !picker.isConnected) return;
          var items = response.items || [];
          if (selectedIDs) {
            items.forEach(function (item) { pinned.set(item.id, item._label); });
            return load(false);
          }
          if (!append) choices.clear();
          items.forEach(function (item) { choices.set(item.id, item._label); });
          offset = (append ? offset : 0) + items.length;
          next.hidden = offset >= response.total || items.length === 0;
          populate();
        }).catch(function () {
          if (mine !== version) return;
          next.hidden = true;
        });
    }
    input.addEventListener('input', function () {
      clearTimeout(timer);
      timer = setTimeout(function () { load(false); }, 180);
    });
    next.addEventListener('click', function () { load(true); });
    populate();
    load(false, selected.length ? selected : null);
  }

  function sync(row) {
    var field = row.querySelector('.rs-f-field');
    var op = row.querySelector('.rs-f-op');
    var previous = row.querySelector('.rs-f-value');
    if (!field || !op || !previous) return;
    var key = op.value || op.dataset.selected;
    if (!noValue(key) && !previous.disabled && typeof window.obCommitDateInput === 'function' && !window.obCommitDateInput(previous)) {
      if (row.dataset.filterField !== undefined) field.value = row.dataset.filterField;
      if (row.dataset.filterOp !== undefined) op.value = row.dataset.filterOp;
      if (previous.reportValidity) previous.reportValidity();
      return;
    }
    var current = window.obReportFilterValue(previous);
    if (!row.dataset.filterField && previous.dataset.values) {
      try { current.values = JSON.parse(previous.dataset.values) || []; } catch (_) { current.values = []; }
    }
    if (row.dataset.filterField && row.dataset.filterField !== field.value) current = {value: ''};
    var spec = descriptor(field.value);
    var allowed = (spec ? spec.operators : []).filter(function (item) {
      if (item === 'is_null' || item === 'not_null') return item === key;
      return !groupChoice(item) || !!spec.hierarchical;
    });
    op.replaceChildren();
    allowed.forEach(function (item) { op.appendChild(option(item, labels[item] || item)); });
    op.value = allowed.indexOf(key) >= 0 ? key : (allowed[0] || '');
    var previousOp = row.dataset.filterOp;
    if (spec && spec.ref_entity && previousOp &&
        ((previousOp === 'contains') !== (op.value === 'contains') ||
         groupChoice(previousOp) !== groupChoice(op.value))) {
      // Text, reference IDs and folder IDs belong to different controls.
      current = {value: ''};
    }
    var values = (current.values && current.values.length) ? current.values : (current.value ? [current.value] : []);
    var wrap = document.createElement('div');
    wrap.className = 'rs-f-editor';
    wrap.style.cssText = 'display:flex;align-items:center;gap:6px;flex-wrap:wrap';
    (previous.closest('.rs-f-editor') || previous).replaceWith(wrap);
    if (spec && spec.ref_entity && !noValue(op.value) && op.value !== 'contains') {
      if (!isList(op.value)) values = values.slice(0, 1);
      referencePicker(wrap, spec, op.value, values);
    } else {
      var control;
      if (spec && (spec.type === 'bool' || spec.enum_name)) {
        control = document.createElement('select');
        control.multiple = isList(op.value);
        var choices = spec.enum_name ? (spec.values || []) : ['true', 'false'];
        choices.forEach(function (id) {
          var el = option(id, spec.enum_name ? id : (id === 'true' ? 'Да' : 'Нет'));
          el.selected = values.indexOf(id) >= 0;
          control.appendChild(el);
        });
      } else if (isList(op.value)) {
        control = document.createElement('textarea');
        control.rows = 3;
        control.dataset.list = 'lines';
        control.placeholder = 'По одному значению на строку';
        control.value = values.join('\n');
      } else {
        control = document.createElement('input');
        control.type = 'text';
        control.maxLength = 4096;
        if (spec && spec.type === 'number') control.inputMode = 'decimal';
        if (spec && (spec.type === 'date' || spec.type === 'datetime')) {
          control.type = 'datetime-local';
          control.step = '1';
        }
        control.value = control.type === 'datetime-local' ? localDate(values[0]) : (values[0] || '');
      }
      control.className = 'rs-f-value';
      control.setAttribute('aria-label', 'Значение отбора');
      control.disabled = !spec || noValue(op.value);
      control.hidden = control.disabled;
      if (control.disabled) control.value = '';
      control.required = !control.disabled && (!!spec.ref_entity || isList(op.value) || spec.type !== 'string');
      wrap.appendChild(control);
    }
    row.dataset.filterField = field.value;
    row.dataset.filterOp = op.value;
  }
  Array.from(rows.querySelectorAll('.rs-filter-row')).forEach(sync);
  rows.addEventListener('change', function (event) {
    if (event.target.matches('.rs-f-field, .rs-f-op')) sync(event.target.closest('.rs-filter-row'));
  });
  new MutationObserver(function (records) {
    records.forEach(function (record) {
      record.addedNodes.forEach(function (node) { if (node.nodeType === 1 && node.matches('.rs-filter-row')) sync(node); });
    });
  }).observe(rows, { childList: true });
})();
