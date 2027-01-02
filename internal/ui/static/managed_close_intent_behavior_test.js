'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');
const vm = require('node:vm');

const managed = fs.readFileSync('static/managed.js', 'utf8');
const start = managed.indexOf('  // One close controller for every managed-form adapter.');
const end = managed.indexOf('  // Отслеживание «грязной» формы', start);
assert.ok(start >= 0 && end > start, 'managed close-controller slice not found');
const eventStart = managed.indexOf('  // obFire(elementName');
assert.ok(eventStart >= 0 && eventStart < start, 'managed form-event slice not found');
const eventController = managed.slice(eventStart, start);
const controller = managed.slice(start, end);
const escapeComment = managed.indexOf('// Esc — отмена незаконченного ввода');
const escapeStart = managed.indexOf('  function consumeManagedEscape', escapeComment);
const escapeEnd = managed.indexOf('  }, true);', escapeStart);
assert.ok(escapeComment >= 0 && escapeStart >= 0 && escapeEnd > escapeStart, 'managed Escape slice not found');
const escapeHandler = managed.slice(escapeStart, escapeEnd + '  }, true);'.length);
const valuesStart = managed.indexOf('  function managedRefParts(');
const valuesEnd = managed.indexOf('  // END onebase-ro-apply-values', valuesStart);
assert.ok(valuesStart >= 0 && valuesEnd > valuesStart, 'managed value renderer not found');
const valueRenderer = managed.slice(valuesStart, valuesEnd);
const controlStateRenderer = managed.slice(managed.indexOf('  function controlSubmittable('), managed.indexOf('  function applyValues('));
const dirtyStart = managed.indexOf('  function _obMarkDirty(');
const dirtyEnd = managed.indexOf('  // «Грязный» флаг', dirtyStart);
assert.ok(dirtyStart >= 0 && dirtyEnd > dirtyStart, 'managed input listeners not found');
const dirtyListeners = managed.slice(dirtyStart, dirtyEnd);
// Производственный обработчик отправки формы с файловым полем: отменяет
// submit, ждёт FileReader и отправляет форму повторно (reentry).
const fileSubmitStart = managed.indexOf('  obManagedReady(restoreFormAttrs);');
const fileSubmitEnd = managed.indexOf('  window._obFormDirty = false;', fileSubmitStart);
assert.ok(fileSubmitStart >= 0 && fileSubmitEnd > fileSubmitStart, 'managed file-submit slice not found');
const fileSubmitHandler = managed.slice(fileSubmitStart, fileSubmitEnd);
const fileWaitStart = managed.indexOf('  async function awaitCurrentFileReads(');
const fileWaitEnd = managed.indexOf('  // obFilePick', fileWaitStart);
assert.ok(fileWaitStart >= 0 && fileWaitEnd > fileWaitStart, 'managed file-read wait not found');
const fileReadWaiter = managed.slice(fileWaitStart, fileWaitEnd);

class FakeFormData {
  constructor(form) {
    this.values = new Map(form ? form.values : []);
  }
  set(name, value) { this.values.set(String(name), String(value)); }
  append(name, value) {
    name = String(name);
    value = String(value);
    if (!this.values.has(name)) this.values.set(name, value);
    else this.values.set(name, this.values.get(name) + ',' + value);
  }
  forEach(fn) { for (const [key, value] of this.values) fn(value, key); }
}

function runtime(fetchImpl, cfgOverride = {}, productionValues = false, productionFileReads = false) {
  const applied = [];
  const assigned = [];
	const dirtyReports = [];
	let embeddedDirty = false;
  const listeners = new Map();
  let uuid = 0;
	let monotonicNow = 100;
  const idInput = {value: ''};
  const versionInput = {value: ''};
  const form = {
    id: 'main-form',
    values: new Map([['Наименование', 'Черновик']]),
    // Настоящему applyValues поля нужны постоянными объектами: он ищет их
    // через querySelectorAll и сверяет снимок controlState по ссылке.
    controls: new Map(),
    control(name) {
      if (!this.controls.has(name)) {
        this.controls.set(name, {
          name, form, tagName: 'INPUT', type: 'text', classList: {contains() { return false; }},
          get value() { return form.values.get(name); },
          set value(value) { form.values.set(name, value); },
          closest(selector) { return selector === '#main-form' ? form : null; },
        });
      }
      return this.controls.get(name);
    },
    querySelectorAll(selector) {
      if (!productionValues) return [];
      if (selector === '[name]') return Array.from(this.values.keys()).map((name) => this.control(name));
      const match = String(selector).match(/^\[name="([^"]+)"\]$/);
      return match && this.values.has(match[1]) ? [this.control(match[1])] : [];
    },
    querySelector(selector) {
      if (selector === '[name="_id"]') return idInput;
      if (selector === '[name="_version"]') return versionInput;
      const match = selector.match(/^\[name="([^"]+)"\]$/);
      if (productionValues && match && this.values.has(match[1])) return this.control(match[1]);
      return null;
    },
    appendChild() {},
  };
  const closeButton = {
    tagName: 'BUTTON',
    dataset: {obCloseReason: 'close'},
    getAttribute(name) {
      if (name === 'data-ob-form-close') return '';
      if (name === 'data-ob-close-href') return '/ui/catalog/Тест';
      return null;
    },
    hasAttribute(name) { return name === 'data-ob-form-close'; },
    closest(selector) { return selector.indexOf('[data-ob-form-close]') >= 0 ? this : null; },
    click() {
      Promise.resolve(context.obRequestFormClose({reason: this.dataset.obCloseReason || 'close'})).then((decision) => {
        if (!decision || !decision.allowed) return;
        context.obFinalizeFormClose();
        context.location.assign(this.getAttribute('data-ob-close-href'));
      });
    },
  };
  function fakeElement(tag) {
    const attrs = new Map();
    const elementListeners = new Map();
    return {
      tagName: String(tag || '').toUpperCase(), id: '', type: '', textContent: '', style: {}, children: [], parentElement: null,
      setAttribute(name, value) { attrs.set(String(name), String(value)); if (name === 'id') this.id = String(value); },
      getAttribute(name) { return attrs.has(String(name)) ? attrs.get(String(name)) : null; },
      appendChild(child) { this.children.push(child); child.parentElement = this; return child; },
      addEventListener(type, fn) { if (!elementListeners.has(type)) elementListeners.set(type, []); elementListeners.get(type).push(fn); },
      dispatch(type, event) { for (const fn of elementListeners.get(type) || []) fn(event); },
      closest(selector) { return selector === '[data-ob-close-choice]' && attrs.has('data-ob-close-choice') ? this : null; },
      focus() { document.activeElement = this; },
      remove() { if (this.parentElement) this.parentElement.children = this.parentElement.children.filter((child) => child !== this); this.parentElement = null; },
    };
  }
  const body = fakeElement('body');
  function findById(root, id) {
    if (!root) return null;
    if (root.id === id) return root;
    for (const child of root.children || []) { const found = findById(child, id); if (found) return found; }
    return null;
  }
  const document = {
    body,
    getElementById(id) { return id === 'main-form' ? form : findById(body, id); },
    createElement(tag) { return fakeElement(tag); },
    querySelector(selector) {
      return selector === 'button[data-ob-form-close=""], [data-ob-close-tab], a.btn-cancel' ? closeButton : null;
    },
    activeElement: null,
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    dispatch(type, event) {
      for (const fn of listeners.get(type) || []) {
        fn(event);
        if (event.immediatePropagationStopped) break;
      }
    },
  };
  const context = {
    __cfg: Object.assign({
      kind: 'catalog',
	  url: '/ui/catalog/Тест/form-event',
      closeUrl: '/ui/catalog/Тест/form-close-intent',
      closeTimeoutMs: 5000,
	  closeEpoch: 'epoch-test',
	  closeClientId: 'client-test',
	  closeSchema: 'schema-test',
	  closeServerNowMs: 1700000000000,
      closeMessages: {
        controllerUnavailable: 'Close check is unavailable. The form remains open.',
        invalidResponse: 'The server returned an invalid close response.',
        correlationMismatch: 'The close response did not match the request.',
        formChanged: 'The form changed during the close check.',
        timeout: 'Close check timed out',
        network: 'Network error while closing',
      },
    }, cfgOverride),
    __form: form,
    __applied: applied,
    document,
    FormData: FakeFormData,
    URLSearchParams,
    AbortController,
    Promise,
    Math,
    setTimeout,
    clearTimeout,
	performance: {now() { return monotonicNow; }},
    fetch: fetchImpl,
    location: {
      pathname: '/ui/catalog/Тест/new', origin: 'http://onebase.test',
      assign(href) { assigned.push(href); },
    },
    parent: null,
	obSetEmbeddedDirty(value) {
	  value = !!value;
	  if (value === embeddedDirty) return;
	  embeddedDirty = value;
	  dirtyReports.push(value);
	},
  };
  context.window = context;
  context.parent = context;
  context.crypto = {randomUUID() { uuid++; return `00000000-0000-4000-8000-${String(uuid).padStart(12, '0')}`; }};
  context.obManagedApplyTablePartRefOptions = (value) => applied.push(['refs', value]);
  context.obManagedApplyColumnTitles = () => {};
  context.applyTableParts = (value) => applied.push(['parts', value]);
  context.confirm = () => true;
  context.__obEmbedded = true;
  context._obGrids = {};

  const prefix = `
    (function(){
      var cfg = globalThis.__cfg;
	  var URL = String(cfg.url || '');
      var DOC_ID = cfg.docId == null ? '' : String(cfg.docId);
	  var SERVICE_FIELDS = cfg.serviceFields && typeof cfg.serviceFields === 'object' ? cfg.serviceFields : {};
	  function serviceField(name){
		var mapped = SERVICE_FIELDS[name];
		return typeof mapped === 'string' && mapped ? mapped : name;
	  }
      ${productionFileReads ? fileReadWaiter : 'async function awaitCurrentFileReads(){ return true; }'}
	  function obManagedWritableTableBody(){ return null; }
      function applyFormConditionalCSS(value){ globalThis.__applied.push(['css', value]); }
      function applyElementStates(value){ globalThis.__applied.push(['states', value]); }
      function applyValues(value){
		globalThis.__applied.push(['values', value]);
		if (value && typeof value === 'object') {
		  Object.keys(value).forEach(function(name){ globalThis.__form.values.set(name, String(value[name])); });
		}
	  }
	  function applyChoiceList(name, value){ globalThis.__applied.push(['choice', name, value]); }
      function applyFormTables(value){ globalThis.__applied.push(['tables', value]); }
	  function openItemPicker(value, name, extra){ globalThis.__applied.push(['picker', value, name, extra]); }
      function flash(value, kind){ globalThis.__applied.push(['flash', value, kind]); }
  `;
  vm.runInNewContext(prefix + (productionValues ? valueRenderer + dirtyListeners : controlStateRenderer) + eventController + controller + '\n})();', context, {filename: 'managed-close-controller.js'});
  vm.runInNewContext(escapeHandler, context, {filename: 'managed-close-escape.js'});
	return {
	  context, form, idInput, versionInput, applied, listeners, document, closeButton, assigned, dirtyReports,
	  advanceClock(ms) { monotonicNow += ms; },
	};
}

function response(data, ok = true, status = ok ? 200 : 500) {
  return {ok, status, async json() { return data; }};
}

function closeIntent(options) { return options.headers['X-OneBase-Close-Intent']; }
function closeMode(options) { return options.headers['X-OneBase-Close-Mode']; }
function closeReason(options) { return options.headers['X-OneBase-Close-Reason']; }
function capturedCloseBody(options) {
  const body = new URLSearchParams(options.body.toString());
  body.closeIntent = closeIntent(options);
  body.closeMode = closeMode(options);
  body.closeReason = closeReason(options);
  return body;
}

function dispatchSubmit(app, submitter) {
  const event = {
    submitter,
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() { this.propagationStopped = true; },
    stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  };
  app.document.dispatch('submit', event);
  return event;
}

function idleProbe(app) {
  const begin = managed.indexOf('// BEGIN onebase-form-idle');
  const end = managed.indexOf('// END onebase-form-idle');
  vm.runInNewContext(managed.slice(begin, end), app.context);
  let tick;
  let now = 0;
  let calls = 0;
  const manager = app.context.obManagedIdleManager({
    now: () => now, hidden: () => false, modal: () => false,
    busy: () => app.context.obManagedIdleBusy(),
    fire: () => { calls++; return app.context.obFire('', 'ОбработкаОжидания', {_idle_proc: 'АвтоЗапись', _idle_token: 'signed'}); },
    setTimeout(fn) { tick = fn; return 1; }, clearTimeout() {},
  });
  manager.apply([{proc: 'АвтоЗапись', interval: 1, token: 'signed'}]);
  return {async advance() { await Promise.resolve(); now += 1000; tick(); await new Promise(setImmediate); }, calls: () => calls};
}

test('idle does not autosave the old new-form snapshot during an accepted native save', async () => {
  const app = runtime(async () => response({ok: true}));
  const idle = idleProbe(app);
  assert.equal(dispatchSubmit(app).defaultPrevented, false);
  await idle.advance();
  assert.equal(idle.calls(), 0, 'idle autosave raced the pending native POST /new');
});

test('idle remains available after a cancelled submit or native validation failure', async () => {
  const app = runtime(async () => response({ok: true}));
  const idle = idleProbe(app);
  // Failed native constraint validation does not dispatch submit at all.
  await idle.advance();
  assert.equal(idle.calls(), 1);
  app.document.addEventListener('submit', event => event.preventDefault());
  assert.equal(dispatchSubmit(app).defaultPrevented, true);
  await idle.advance();
  assert.equal(idle.calls(), 2, 'cancelled submit permanently stopped idle');
});

test('idle observes a later submit veto after a microtask checkpoint', async () => {
  const app = runtime(async () => response({ok: true}));
  const idle = idleProbe(app);
  const event = {target: app.form, defaultPrevented: false};
  // Native dispatch can checkpoint between callbacks, unlike script-driven
  // requestSubmit. Run the production capture listener before the late veto.
  app.listeners.get('submit')[0](event);
  await Promise.resolve();
  event.defaultPrevented = true;
  await new Promise(resolve => setTimeout(resolve, 10));
  await idle.advance();
  assert.equal(idle.calls(), 1, 'microtask latched a subsequently cancelled submit');
});

test('idle waits for pending file reads and remains stopped after native resubmission', async () => {
  const app = runtime(async () => response({ok: true}));
  const file = withFileSubmit(app);
  const idle = idleProbe(app);
  assert.equal(file.submit(file.submitter).defaultPrevented, true);
  await waitFor(() => file.readPending());
  await idle.advance();
  assert.equal(idle.calls(), 0, 'idle raced the snapshot waiting for FileReader');
  file.finishRead();
  await waitFor(() => file.posts.length === 1);
  await idle.advance();
  assert.equal(idle.calls(), 0, 'file reentry failed to fence the native POST');
});

test('idle resumes when a file read fails without a native POST', async () => {
  const app = runtime(async () => response({ok: true}));
  const file = withFileSubmit(app);
  const idle = idleProbe(app);
  file.submit(file.submitter);
  await waitFor(() => file.readPending());
  file.finishRead(false);
  await waitFor(() => !app.context.obManagedIdleBusy());
  await idle.advance();
  assert.equal(file.posts.length, 0);
  assert.equal(idle.calls(), 1);
});

test('idle stays stopped after the legacy native file-submit fallback', async () => {
  const app = runtime(async () => response({ok: true}));
  const file = withFileSubmit(app);
  delete app.form.requestSubmit;
  let nativePosts = 0;
  app.form.submit = () => { nativePosts++; };
  const idle = idleProbe(app);
  file.submit(file.submitter);
  await waitFor(() => file.readPending());
  file.finishRead();
  await waitFor(() => nativePosts === 1);
  await idle.advance();
  assert.equal(idle.calls(), 0);
});

function concealedControl(app, enabled = false) {
  const field = app.form.control('Секрет');
  app.form.values.set('Секрет', enabled ? '12-34' : '');
  field.disabled = !enabled;
  field.getAttribute = (name) => name === 'name' ? 'Секрет' : null;
  const query = app.form.querySelectorAll.bind(app.form);
  app.form.querySelectorAll = (selector) => selector === '[data-ob-concealed]' ? [field] : query(selector);
  const first = managed.indexOf('function obApplyConcealed(');
  const last = managed.indexOf('window.obApplyConcealed = obApplyConcealed;', first);
  vm.runInNewContext(managed.slice(first, last) + '\nwindow.obApplyConcealed = obApplyConcealed;', app.context);
  return field;
}

test('conceal never enables an absent value or a partially rendered response', async () => {
  for (const brokenRenderer of [false, true]) {
    const app = runtime(async () => response({ok: true, revealed: ['секрет'], values: brokenRenderer ? {'Секрет': '12-34'} : {}}), {}, true);
    const field = concealedControl(app);
    if (brokenRenderer) app.context.applyTableParts = () => { throw Error('renderer failed'); };
    await app.context.obFire('Показать', 'Нажатие');
    assert.equal(field.disabled, true);
    assert.equal(field.value, '');
  }
});

test('conceal revokes before a throwing renderer and preserves readonly', async () => {
  const app = runtime(async () => response({ok: true, revealed: [], values: {}}), {}, true);
  const field = concealedControl(app, true);
  field.readOnly = true;
  app.context.applyTableParts = () => {
    assert.equal(field.disabled, true);
    assert.equal(field.value, '');
    throw Error('renderer failed');
  };
  await app.context.obFire('Отозвать', 'Нажатие');
  assert.equal(field.disabled, true);
  assert.equal(field.readOnly, true);
});

test('before-post merges preserve newer disclosed input without approving its old snapshot', async () => {
  let complete;
  const app = runtime(() => new Promise((resolve) => { complete = resolve; }), {kind: 'document', docId: 'doc-1', beforePost: true}, true);
  const field = concealedControl(app, true);
  const pending = app.context.obRequestFormClose({mode: 'post'});
  while (!complete) await new Promise((resolve) => setImmediate(resolve));
  field.value = '56-78';
  app.document.dispatch('input', {target: field});
  complete(response({ok: true, values: {'Секрет': '12-34'}, revealed: ['секрет']}));
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(field.disabled, false);
  assert.equal(field.value, '56-78');
  assert.equal((await pending).allowed, false);
});

test('close controller is single-flight and returns only its exact decision', async () => {
  let complete;
  const calls = [];
  const app = runtime((url, options) => {
    calls.push({url, options});
    return new Promise((resolve) => { complete = resolve; });
  });
	app.advanceClock(250);

  const first = app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
  const second = app.context.obRequestFormClose({reason: 'escape'});
  assert.equal(first, second);
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/ui/catalog/Тест/form-close-intent');
  const intent = closeIntent(calls[0].options);
  assert.equal(calls[0].options.body.get('_close_intent_id'), null);
  assert.equal(calls[0].options.body.get('_close_reason'), null);
  assert.equal(calls[0].options.body.get('_close_epoch'), null);
	assert.equal(calls[0].options.body.get('_close_issued_at'), null);
	assert.equal(calls[0].options.body.get('_close_schema'), null);
	assert.equal(calls[0].options.headers['X-OneBase-Close-Intent'], intent);
	assert.equal(calls[0].options.headers['X-OneBase-Close-Epoch'], 'epoch-test');
	assert.equal(calls[0].options.headers['X-OneBase-Close-Issued-At'], '1700000000250');
	assert.equal(calls[0].options.headers['X-OneBase-Close-Reason'], 'cross');
	assert.equal(calls[0].options.headers['X-OneBase-Close-Mode'], 'discard');
	assert.equal(calls[0].options.headers['X-OneBase-Form-Kind'], 'object');
	assert.equal(calls[0].options.headers['X-OneBase-Record-ID'], '');
	assert.equal(calls[0].options.headers['X-OneBase-Close-Client'], 'client-test');
	assert.equal(calls[0].options.headers['X-OneBase-Close-Schema'], 'schema-test');
  assert.equal(calls[0].options.body.get('Наименование'), 'Черновик');

  complete(response({ok: true, values: {Наименование: 'Проверено'}, messages: ['готово'], close: {
    intentId: intent, allowed: true, saved: false,
  }}));
  const decision = await first;
  assert.equal(decision.allowed, true);
  assert.equal(decision.intentId, intent);
  assert.equal(decision.error, '');
  assert.ok(app.applied.some((entry) => entry[0] === 'values'));
  assert.ok(app.applied.some((entry) => entry[0] === 'flash' && entry[1] === 'готово'));
});

test('fixed recovery headers survive collision mappings without overwriting user close fields', async () => {
  let captured;
  const fields = {
    _close_intent_id: '__svc_intent',
    _close_epoch: '__svc_epoch',
    _close_issued_at: '__svc_issued',
    _close_reason: '__svc_reason',
    _close_mode: '__svc_mode',
  };
  const app = runtime(async (url, options) => {
    captured = options;
    return response({
      ok: true,
      close: {intentId: options.headers['X-OneBase-Close-Intent'], allowed: true, saved: false},
    });
  }, {kind: 'document', docId: 'record-42', serviceFields: fields});
  app.form.values.set('_close_intent_id', 'editable-intent-value');
  app.form.values.set('_close_mode', 'editable-mode-value');
  app.advanceClock(75);

  assert.equal((await app.context.obRequestFormClose({reason: 'escape', mode: 'discard'})).allowed, true);
  assert.equal(captured.body.get('_close_intent_id'), 'editable-intent-value');
  assert.equal(captured.body.get('_close_mode'), 'editable-mode-value');
  for (const mappedName of Object.values(fields)) assert.equal(captured.body.get(mappedName), null);
  assert.match(captured.headers['X-OneBase-Close-Intent'], /^[0-9a-f-]{36}$/);
  assert.equal(captured.headers['X-OneBase-Close-Epoch'], 'epoch-test');
  assert.equal(captured.headers['X-OneBase-Close-Issued-At'], '1700000000075');
  assert.equal(captured.headers['X-OneBase-Close-Reason'], 'escape');
  assert.equal(captured.headers['X-OneBase-Close-Mode'], 'discard');
  assert.equal(captured.headers['X-OneBase-Form-Kind'], 'object');
  assert.equal(captured.headers['X-OneBase-Record-ID'], 'record-42');
  assert.equal(captured.headers['X-OneBase-Close-Client'], 'client-test');
  assert.equal(captured.headers['X-OneBase-Close-Schema'], 'schema-test');
});

test('dirty close modal maps Cancel/No/Yes to zero HTTP, discard and save', async () => {
  const modes = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    modes.push(closeMode(options));
    return response({ok: true, close: {intentId, allowed: true, saved: modes.at(-1) === 'save'}});
  });
  app.context._obFormDirty = true;

  const escaped = app.context.obRequestFormClose({reason: 'cross'});
  await Promise.resolve();
  app.document.dispatch('keydown', {
    key: 'Escape', keyCode: 27,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() { this.propagationStopped = true; },
    stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  });
  assert.equal((await escaped).error, 'user-cancelled');
  assert.deepEqual(modes, []);

  const cancelled = app.context.obRequestFormClose({reason: 'cross'});
  await Promise.resolve();
  let modal = app.document.getElementById('ob-managed-close-confirm');
  assert.ok(modal);
  let row = modal.children[0].children[2];
  const buttons = row.children;
  row.dispatch('click', {target: buttons[2]});
  assert.equal((await cancelled).error, 'user-cancelled');
  assert.deepEqual(modes, []);

  const discarded = app.context.obRequestFormClose({reason: 'close'});
  await Promise.resolve();
  modal = app.document.getElementById('ob-managed-close-confirm');
  row = modal.children[0].children[2];
  row.dispatch('click', {target: row.children[1]});
  assert.equal((await discarded).allowed, true);

  app.context._obFormDirty = true;
  const saved = app.context.obRequestFormClose({reason: 'close'});
  await Promise.resolve();
  modal = app.document.getElementById('ob-managed-close-confirm');
  row = modal.children[0].children[2];
  row.dispatch('click', {target: row.children[0]});
  assert.equal((await saved).allowed, true);
  assert.deepEqual(modes, ['discard', 'save']);
});

test('dirty processor offers an explicit close-without-saving choice and never sends save', async () => {
	const modes = [];
	const app = runtime(async (url, options) => {
	  assert.equal(options.headers['X-OneBase-Form-Kind'], 'processor');
	  const intentId = closeIntent(options);
	  modes.push(closeMode(options));
	  return response({ok: true, close: {intentId, allowed: true, saved: false}});
	}, {kind: 'processor', closeMessages: {
	  processorQuestion: 'Close without saving?',
	  processorDiscard: 'Close',
	  cancel: 'Cancel',
	}});
	app.context._obFormDirty = true;
	const pending = app.context.obRequestFormClose({reason: 'close'});
	await Promise.resolve();
	const modal = app.document.getElementById('ob-managed-close-confirm');
	assert.equal(modal.children[0].children[1].textContent, 'Close without saving?');
	const row = modal.children[0].children[2];
	assert.equal(row.children.length, 2, 'processor prompt exposed a save button');
	assert.deepEqual(row.children.map((button) => button.textContent), ['Close', 'Cancel']);
	row.dispatch('click', {target: row.children[0]});
	assert.equal((await pending).allowed, true);
	assert.deepEqual(modes, ['discard']);
});

test('unbound programmatic close preserves dirty confirmation', async () => {
  const modes = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    modes.push(closeMode(options));
    return response({ok: true, close: {intentId, allowed: true, saved: false}});
  }, {kind: 'processor'});
  app.context._obFormDirty = true;

  const pending = app.context.obRequestFormClose({reason: 'programmatic'});
  await Promise.resolve();
  const modal = app.document.getElementById('ob-managed-close-confirm');
  assert.ok(modal, 'an unbound URL command discarded a dirty form');
  const row = modal.children[0].children[2];
  row.dispatch('click', {target: row.children[1]});
  assert.equal((await pending).allowed, false);
  assert.deepEqual(modes, []);
});

test('clean discard becomes dirty when denied BeforeClose returns unsaved state', async () => {
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    return response({
      ok: true,
      values: {Наименование: 'Изменено обработчиком'},
      dirty: true,
      close: {intentId, allowed: false, saved: false},
    });
  });
  assert.equal(app.context._obFormDirty, undefined);
  const decision = await app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  assert.equal(decision.allowed, false);
  assert.equal(app.context._obFormDirty, true);
  assert.deepEqual(app.dirtyReports, [true]);

  const choice = app.context.obManagedCloseChoice();
  await Promise.resolve();
  assert.ok(app.document.getElementById('ob-managed-close-confirm'), 'next close did not protect handler state');
  const modal = app.document.getElementById('ob-managed-close-confirm');
  const row = modal.children[0].children[2];
  row.dispatch('click', {target: row.children[2]});
  assert.equal(await choice, 'cancel');
});

test('unsaved dirty=false response cannot clear pre-existing dirty state', async () => {
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    return response({ok: true, dirty: false, close: {intentId, allowed: false, saved: false}});
  });
  app.context._obFormDirty = true;
  const pending = app.context.obRequestFormClose({reason: 'close'});
  await Promise.resolve();
  const modal = app.document.getElementById('ob-managed-close-confirm');
  const row = modal.children[0].children[2];
  row.dispatch('click', {target: row.children[1]});
  await pending;
  assert.equal(app.context._obFormDirty, true);
});

test('stale response fails closed and identical retry reuses the intent id', async () => {
  const calls = [];
  const answers = [
    (intent) => response({ok: true, close: {intentId: '00000000-0000-4000-8000-999999999999', allowed: true}}),
    (intent) => response({ok: true, close: {intentId: intent, allowed: true}}),
  ];
  const app = runtime(async (url, options) => {
    const intent = closeIntent(options);
    calls.push(intent);
    return answers.shift()(intent);
  });

  const denied = await app.context.obRequestFormClose({reason: 'cross'});
  assert.equal(denied.allowed, false);
  const allowed = await app.context.obRequestFormClose({reason: 'cross'});
  assert.equal(allowed.allowed, true);
  assert.equal(calls.length, 2);
  assert.equal(calls[1], calls[0], 'retry changed the exactly-once intent id');
});

test('network failure is fail-closed and its unknown result keeps the intent id', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
	calls.push({
	  body: new URLSearchParams(options.body.toString()),
	  headers: Object.assign({}, options.headers),
	});
    if (calls.length === 1) throw new Error('offline');
    return response({ok: true, close: {intentId, allowed: true}});
  }, {kind: 'catalog', docId: 'record-before-retry'});

  const result = await app.context.obRequestFormClose({reason: 'close'});
  assert.equal(result.allowed, false);
  assert.equal(result.error, 'network');
  assert.ok(app.applied.some((entry) => entry[0] === 'flash' && /Network error while closing/.test(entry[1])));
	app.advanceClock(5000);
  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, true);
	assert.equal(calls[1].headers['X-OneBase-Close-Intent'], calls[0].headers['X-OneBase-Close-Intent']);
	assert.equal(calls[1].body.toString(), calls[0].body.toString(), 'exact retry changed epoch/issued-at/body');
	assert.equal(calls[0].headers['X-OneBase-Form-Kind'], 'object');
	assert.equal(calls[0].headers['X-OneBase-Record-ID'], 'record-before-retry');
	for (const name of [
	  'X-OneBase-Close-Intent', 'X-OneBase-Close-Epoch', 'X-OneBase-Close-Issued-At',
	  'X-OneBase-Close-Reason', 'X-OneBase-Close-Mode', 'X-OneBase-Form-Kind',
	  'X-OneBase-Record-ID', 'X-OneBase-Close-Client', 'X-OneBase-Close-Schema',
	]) {
	  assert.equal(calls[1].headers[name], calls[0].headers[name], `exact retry changed ${name}`);
	}
});

test('first attempt carries the mark and its unknown-outcome retry is stripped of it (#1685)', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    calls.push({
      intent: options.headers['X-OneBase-Close-Intent'],
      first: options.headers['X-OneBase-Close-First-Attempt'],
    });
    if (calls.length === 1) throw new Error('response lost');
    return response({ok: true, close: {intentId: calls[calls.length - 1].intent, allowed: true}});
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, false);
  app.advanceClock(5000);
  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, true);
  assert.equal(calls.length, 2);
  assert.equal(calls[0].first, '1', 'fresh attempt must carry the first-attempt mark');
  assert.equal(calls[1].first, '', 'unknown-outcome retry must not carry the first-attempt mark');
  assert.equal(calls[1].intent, calls[0].intent, 'retry must reuse the exactly-once intent id');
});

test('unknown discard cannot authorize a later explicit save request', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    if (calls.length === 1) throw new Error('response lost');
    return response({ok: true, close: {intentId: body.closeIntent, allowed: true, saved: body.closeMode === 'save'}});
  });
  assert.equal((await app.context.obRequestFormClose({reason: 'close', mode: 'discard'})).allowed, false);
  const recovered = await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(recovered.allowed, false, 'old discard decision authorized the new save adapter');
  assert.equal(recovered.error, 'form-changed');
  assert.deepEqual(calls.slice(0, 2).map((body) => body.closeMode), ['discard', 'discard']);
  assert.equal(calls[1].closeIntent, calls[0].closeIntent);
  await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(calls[2].closeMode, 'save');
  assert.notEqual(calls[2].closeIntent, calls[1].closeIntent);
});

test('unknown new close-save blocks native submit until exact replay adopts identity', async () => {
  const calls = [];
  const savedId = '11111111-1111-4111-8111-111111111111';
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    if (calls.length === 1) throw new Error('response lost after commit');
    return response({
      ok: true, savedId, version: 1, dirty: false,
      close: {intentId: body.closeIntent, allowed: true, saved: true},
    });
  });
  assert.equal((await app.context.obRequestFormClose({reason: 'ok', mode: 'save'})).allowed, false);

  const submit = {
    target: app.form, defaultPrevented: false, immediatePropagationStopped: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() { this.propagationStopped = true; },
    stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  };
  app.document.dispatch('submit', submit);
  assert.equal(submit.defaultPrevented, true, 'native /new submit was not blocked');
  for (let i = 0; i < 8 && calls.length < 2; i++) await Promise.resolve();
  assert.equal(calls.length, 2, 'unknown close intent was not replayed');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls[1].closeIntent, calls[0].closeIntent);
  assert.equal(app.idInput.value, savedId);
  assert.equal(app.versionInput.value, '1');

  const nextSubmit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', nextSubmit);
  assert.equal(nextSubmit.defaultPrevented, false, 'submit stayed blocked after terminal identity recovery');
});

test('unknown discard blocks native submit until handler-written identity is recovered', async () => {
  const calls = [];
  const savedId = '22222222-2222-4222-8222-222222222222';
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    if (calls.length === 1) throw new Error('discard response lost after BeforeClose write');
    return response({
      ok: true, savedId, version: 1, dirty: false,
      close: {intentId: body.closeIntent, allowed: false, saved: true},
    });
  });
  assert.equal((await app.context.obRequestFormClose({reason: 'close', mode: 'discard'})).allowed, false);

  const submit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', submit);
  assert.equal(submit.defaultPrevented, true, 'native /new submit bypassed unknown discard outcome');
  for (let i = 0; i < 8 && calls.length < 2; i++) await Promise.resolve();
  assert.equal(calls.length, 2, 'unknown discard intent was not replayed');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls[1].closeMode, 'discard');
  assert.equal(calls[1].closeIntent, calls[0].closeIntent);
  assert.equal(calls[1].toString(), calls[0].toString(), 'discard replay body changed');
  assert.equal(app.idInput.value, savedId);
  assert.equal(app.versionInput.value, '1');

  const nextSubmit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', nextSubmit);
  assert.equal(nextSubmit.defaultPrevented, false, 'submit stayed blocked after discard identity recovery');
});

test('native submit cannot race an in-flight close save', async () => {
  let finishRequest;
  let closeBody;
  const savedId = '33333333-3333-4333-8333-333333333333';
  const app = runtime(async (url, options) => {
    closeBody = capturedCloseBody(options);
    return new Promise((resolve) => {
      finishRequest = () => resolve(response({
        ok: true, savedId, version: 1, dirty: false,
        close: {intentId: closeBody.closeIntent, allowed: false, saved: true},
      }));
    });
  });
  const closeRequest = app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  for (let i = 0; i < 8 && !finishRequest; i++) await Promise.resolve();
  assert.equal(typeof finishRequest, 'function', 'close request did not enter fetch');

  const racingSubmit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', racingSubmit);
  assert.equal(racingSubmit.defaultPrevented, true, 'parallel native submit raced the close intent');

  finishRequest();
  const decision = await closeRequest;
  assert.equal(decision.allowed, false);
  assert.equal(app.idInput.value, savedId);
  assert.equal(app.versionInput.value, '1');

  const nextSubmit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', nextSubmit);
  assert.equal(nextSubmit.defaultPrevented, false, 'native submit stayed blocked after terminal close response');
});

test('native submit cannot race the embedded parent handoff window', async () => {
  let resolveFetch;
  let body;
  const app = runtime(async (_url, options) => {
    body = capturedCloseBody(options);
    return new Promise((resolve) => { resolveFetch = resolve; });
  });
  app.context.obBeginManagedCloseHandoff();
  const racingSubmit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', racingSubmit);
  assert.equal(racingSubmit.defaultPrevented, true, 'native submit escaped before parent close request arrived');

  const request = app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  for (let i = 0; i < 8 && !resolveFetch; i++) await Promise.resolve();
  assert.equal(typeof resolveFetch, 'function');
  resolveFetch(response({
    ok: true, dirty: false, savedId: 'handoff-saved', version: 1,
    close: {intentId: body.closeIntent, allowed: false, saved: true},
  }));
  await request;

  const nextSubmit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() {},
  };
  app.document.dispatch('submit', nextSubmit);
  assert.equal(nextSubmit.defaultPrevented, false, 'handoff flag survived the terminal controller response');
});

test('managed popup implicit submit uses the exact save-and-select controller', async () => {
  const calls = [];
  const posted = [];
  const app = runtime(async (_url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    return response({
      ok: true, savedId: 'popup-created', savedLabel: 'Created', version: 1, dirty: false,
      close: {intentId: body.closeIntent, allowed: true, saved: true},
    });
  });
  app.context.location.search = '?_popup=1';
  app.context.obManagedPostRefSaved = decision => { posted.push(decision); return true; };
  const submit = {
    target: app.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  };
  app.document.dispatch('submit', submit);
  assert.equal(submit.defaultPrevented, true, 'popup Enter fell through to legacy HTML POST');
  for (let i = 0; i < 8 && !posted.length; i++) await Promise.resolve();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 1);
  assert.equal(calls[0].closeMode, 'save_and_select');
  assert.equal(calls[0].closeReason, 'ok');
  assert.equal(posted.length, 1);
  assert.equal(posted[0].intentId, calls[0].closeIntent);
  assert.equal(posted[0].savedId, 'popup-created');

  const deniedPosts = [];
  const denied = runtime(async (_url, options) => response({
    ok: true, dirty: true,
    close: {intentId: closeIntent(options), allowed: false, saved: false},
  }));
  denied.context.location.search = '?_popup=1';
  denied.context.obManagedPostRefSaved = decision => { deniedPosts.push(decision); return true; };
  const deniedSubmit = {
    target: denied.form, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  };
  denied.document.dispatch('submit', deniedSubmit);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(deniedSubmit.defaultPrevented, true);
  assert.equal(deniedPosts.length, 0, 'denied popup save published a selection result');
});

test('popup implicit submit publishes an exact recovered save-and-select result', async () => {
  const calls = [];
  const posted = [];
  const app = runtime(async (_url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    if (calls.length === 1) throw new Error('popup response lost after commit');
    return response({
      ok: true, savedId: 'popup-recovered', savedLabel: 'Recovered', version: 1, dirty: false,
      close: {intentId: body.closeIntent, allowed: true, saved: true},
    });
  });
  app.context.location.search = '?_popup=1';
  app.context.obManagedPostRefSaved = decision => { posted.push(decision); return true; };
  function submit() {
    const event = {
      target: app.form, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {}, stopImmediatePropagation() { this.immediatePropagationStopped = true; },
    };
    app.document.dispatch('submit', event);
    return event;
  }

  assert.equal(submit().defaultPrevented, true);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 1);
  assert.equal(posted.length, 0);
  assert.equal(submit().defaultPrevented, true);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 2);
  assert.equal(calls[1].toString(), calls[0].toString(), 'popup replay changed UUID/body');
  assert.equal(posted.length, 1);
  assert.equal(posted[0].savedId, 'popup-recovered');
});

test('save modes require a confirmed saved result before allowing destruction', async () => {
  for (const mode of ['save', 'post', 'save_and_select']) {
    const app = runtime(async (url, options) => response({
      ok: true,
      close: {intentId: closeIntent(options), allowed: true, saved: false},
    }));
    const decision = await app.context.obRequestFormClose({reason: 'ok', mode});
    assert.equal(decision.allowed, false, `${mode} accepted allowed=true without saved=true`);
  }
  const discard = runtime(async (url, options) => response({
    ok: true,
    close: {intentId: closeIntent(options), allowed: true, saved: false},
  }));
  assert.equal((await discard.context.obRequestFormClose({reason: 'close', mode: 'discard'})).allowed, true);
});

test('unknown new save is recovered before edited snapshot and retry updates its identity', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    if (calls.length === 1) throw new Error('response lost after commit');
    return response({
      ok: true, dirty: false, savedId: 'saved-after-loss', version: calls.length,
      close: {intentId: body.closeIntent, allowed: true, saved: true}
    });
  });
  assert.equal((await app.context.obRequestFormClose({reason: 'ok', mode: 'save'})).allowed, false);
  app.form.values.set('Наименование', 'edited after unknown');
  const recovered = await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(recovered.allowed, false);
  assert.equal(calls[1].closeIntent, calls[0].closeIntent);
  await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(calls[2].get('_id'), 'saved-after-loss');
  assert.notEqual(calls[2].closeIntent, calls[1].closeIntent);
});

test('client timeout keeps the intent id because the result is unknown', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    calls.push(intentId);
    if (calls.length === 1) {
      const err = new Error('aborted');
      err.name = 'AbortError';
      throw err;
    }
    return response({ok: true, close: {intentId, allowed: true}});
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).error, 'timeout');
  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, true);
  assert.equal(calls[1], calls[0]);
});

test('received invalid JSON keeps the unknown intent id', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    calls.push(intentId);
    if (calls.length === 1) {
      return {ok: false, status: 500, async json() { throw new SyntaxError('invalid JSON'); }};
    }
    return response({ok: true, close: {intentId, allowed: true}});
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, false);
  assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, true);
  assert.equal(calls[1], calls[0], 'unparseable response lost the exactly-once intent id');
});

test('missing close endpoint is fail-closed', async () => {
  const app = runtime(async () => { throw new Error('must not fetch'); }, {closeUrl: ''});
  const result = await app.context.obRequestFormClose({reason: 'close'});
  assert.equal(result.allowed, false);
  assert.equal(result.error, 'controller-not-ready');
  assert.ok(app.applied.some((entry) => entry[0] === 'flash' && /Close check is unavailable/.test(entry[1])));
});

test('editing after fetch starts rejects the stale decision without applying server state', async () => {
  let complete;
  const app = runtime(() => new Promise((resolve) => { complete = resolve; }));
  const pending = app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
  await Promise.resolve();
  await Promise.resolve();
  app.form.values.set('Наименование', 'Новый ввод');
  const intent = '00000000-0000-4000-8000-000000000001';
  complete(response({
    ok: true,
    values: {Наименование: 'Старый ответ'},
    messages: ['не применять'],
    close: {intentId: intent, allowed: true, saved: false},
  }));
  const decision = await pending;
  assert.equal(decision.allowed, false);
  assert.equal(decision.error, 'form-changed');
  assert.equal(app.form.values.get('Наименование'), 'Новый ввод');
  assert.equal(app.applied.some((entry) => entry[0] === 'values'), false);
  assert.equal(app.applied.some((entry) => entry[0] === 'flash' && entry[1] === 'не применять'), false);
  assert.ok(app.applied.some((entry) => entry[0] === 'flash' && /form changed/i.test(entry[1])));
});

test('editing during save keeps the edited field, merges untouched server fields and adopts identity', async () => {
  let complete;
  const calls = [];
  const app = runtime((url, options) => {
    calls.push(capturedCloseBody(options));
    if (calls.length === 1) return new Promise((resolve) => { complete = resolve; });
    const intentId = closeIntent(options);
    return Promise.resolve(response({ok: true, close: {intentId, allowed: true, saved: true}, savedId: 'saved-42', version: 2}));
  });
	app.form.values.set('Статус', 'Исходный');
	app.form.values.set('tp_json.ЛокальноИзменённая', '[{"Значение":"до"}]');
  const pending = app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  await Promise.resolve(); await Promise.resolve();
  app.form.values.set('Наименование', 'Ввод после клика');
	app.form.values.set('tp_json.ЛокальноИзменённая', '[{"Значение":"после"}]');
  const firstIntent = calls[0].closeIntent;
  complete(response({
	ok: true,
	values: {Наименование: 'Сохранённый снимок', Статус: 'Изменён сервером'},
	refOptions: {Наименование: [{id: 'stale'}], Статус: [{id: 'fresh'}]},
	tpRefOptions: {ЛокальноИзменённая: {Ссылка: [{id: 'stale'}]}},
	elementStates: {readonly: {Наименование: true}}, conditionalCss: '.stale{display:none}',
	savedId: 'saved-42', version: 1,
    close: {intentId: firstIntent, allowed: true, saved: true, formUrl: '/ui/catalog/Тест/saved-42'},
  }));
  const decision = await pending;
  assert.equal(decision.allowed, false);
  assert.equal(decision.error, 'form-changed');
  assert.equal(app.form.values.get('Наименование'), 'Ввод после клика');
	const merged = app.applied.find((entry) => entry[0] === 'values');
	assert.equal(JSON.stringify(merged && merged[1]), JSON.stringify({Статус: 'Изменён сервером'}));
	assert.equal(app.applied.some((entry) => entry[0] === 'css' || entry[0] === 'states'), false, 'stale derived state was applied after concurrent edit');
	const refs = app.applied.find((entry) => entry[0] === 'refs');
	assert.equal(JSON.stringify(refs && refs[1]), '{}', 'stale table-part ref options were applied after concurrent grid edit');

  await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(calls[1].get('_id'), 'saved-42', 'retry would create a duplicate instead of updating saved record');
});

test('saved denied close clears shell dirty only for durable state and next edit reports dirty again', async () => {
	const app = runtime(async (url, options) => {
	  const intentId = closeIntent(options);
	  return response({ok: true, dirty: false, close: {intentId, allowed: false, saved: true}, savedId: 'saved-1', version: 1});
	});
	app.context._obFormDirty = true;
	app.context.obSetEmbeddedDirty(true);
	const decision = await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
	assert.equal(decision.allowed, false);
	assert.equal(app.context._obFormDirty, false);
	app.context.obSetManagedFormDirty(true);
	assert.deepEqual(app.dirtyReports, [true, false, true]);
});

test('saved close keeps returned unsaved BeforeClose mutations dirty', async () => {
	const app = runtime(async (url, options) => {
	  const intentId = closeIntent(options);
	  return response({ok: false, dirty: true, values: {Статус: 'Не записан'}, error: 'boom', close: {intentId, allowed: false, saved: true}, savedId: 'saved-1', version: 1}, false, 500);
	});
	app.context._obFormDirty = true;
	await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
	assert.equal(app.context._obFormDirty, true);
	assert.ok(app.applied.some((entry) => entry[0] === 'values' && entry[1].Статус === 'Не записан'));
});

test('denied popup save keeps popup marker when adopting the created identity', async () => {
  let replaced = '';
  const bodies = [];
  const app = runtime(async (_url, options) => {
    bodies.push(capturedCloseBody(options));
    const intentId = closeIntent(options);
    return response({
      ok: true, dirty: false, savedId: 'saved-popup', version: 1,
      close: {intentId, allowed: false, saved: true},
    });
  });
  app.context.location.search = '?_popup=1';
  app.context.history = {replaceState(_state, _title, url) { replaced = url; }};

  const decision = await app.context.obRequestFormClose({reason: 'ok', mode: 'save_and_select'});
  assert.equal(decision.allowed, false);
  assert.equal(replaced, '/ui/catalog/Тест/saved-popup?_popup=1');
  assert.equal(app.idInput.value, 'saved-popup');
  assert.equal(app.versionInput.value, '1');

  await app.context.obRequestFormClose({reason: 'ok', mode: 'save_and_select'});
  assert.equal(bodies[1].closeMode, 'save_and_select');
  assert.equal(bodies[1].get('_id'), 'saved-popup');
});

test('terminal saved identity survives a throwing response renderer', async () => {
  const bodies = [];
  let replaced = '';
  const app = runtime(async (_url, options) => {
    bodies.push(capturedCloseBody(options));
    const intentId = closeIntent(options);
    return response({
      ok: true, tableparts: {Rows: []}, dirty: false,
      savedId: 'saved-before-render', version: 7,
      close: {intentId, allowed: false, saved: true},
    });
  });
  app.context.history = {replaceState(_state, _title, url) { replaced = url; }};
  app.context.applyTableParts = () => { throw new Error('renderer failed'); };

  const first = await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(first.allowed, false);
  assert.equal(first.error, 'network');
  assert.equal(app.idInput.value, 'saved-before-render');
  assert.equal(app.versionInput.value, '7');
  assert.equal(replaced, '/ui/catalog/Тест/saved-before-render');
  assert.equal(app.dirtyReports.at(-1), true, 'render failure did not leave the saved form fail-safe dirty');

  await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(bodies[1].get('_id'), 'saved-before-render');
});

test('authoritative dirty survives a throwing close response renderer', async () => {
  const app = runtime(async (_url, options) => response({
    ok: false, dirty: true, tableparts: {Rows: []}, error: 'denied',
    close: {intentId: closeIntent(options), allowed: false, saved: false},
  }, false, 500));
  app.context._obFormDirty = false;
  app.context.applyTableParts = () => { throw new Error('renderer failed after unsaved mutation'); };

  const decision = await app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  assert.equal(decision.allowed, false);
  assert.equal(decision.error, 'network');
  assert.equal(app.context._obFormDirty, true);
  assert.equal(app.dirtyReports.at(-1), true, 'renderer exception erased authoritative dirty state');
});

test('known terminal failure releases the intent under real replay semantics', async () => {
  const calls = [];
  const replay = new Map();
  let executions = 0;
  const app = runtime(async (url, options) => {
    const intent = closeIntent(options);
    calls.push(intent);
    if (!replay.has(intent)) {
      executions++;
      replay.set(intent, executions === 1
        ? {ok: false, error: 'handler failed', close: {intentId: intent, allowed: false}}
        : {ok: true, close: {intentId: intent, allowed: true}});
    }
    return response(replay.get(intent));
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'cross'})).allowed, false);
  assert.equal((await app.context.obRequestFormClose({reason: 'cross'})).allowed, true);
  assert.notEqual(calls[1], calls[0], 'new click reused a terminal replay UUID');
  assert.equal(executions, 2, 'new click did not execute a fresh close intent');
});

test('correlated terminal HTTP error releases the intent id', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    calls.push(intentId);
    if (calls.length === 1) {
      return response({ok: false, error: 'handler failed', close: {intentId, allowed: false}}, false, 500);
    }
    return response({ok: true, close: {intentId, allowed: true}});
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'cross'})).allowed, false);
  assert.equal((await app.context.obRequestFormClose({reason: 'cross'})).allowed, true);
  assert.notEqual(calls[1], calls[0]);
});

test('pending-leader timeout keeps the intent because no terminal replay exists yet', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    calls.push(intentId);
    if (calls.length === 1) {
      return response({
        ok: false,
        error: 'waiting for the original close request was cancelled',
        close: {intentId, allowed: false},
      }, false, 408);
    }
    return response({ok: true, close: {intentId, allowed: true}});
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'cross'})).allowed, false);
  assert.equal((await app.context.obRequestFormClose({reason: 'cross'})).allowed, true);
  assert.equal(calls[1], calls[0], 'pending replay wait changed the close intent id');
});

test('408 plus concurrent edit retains the original intent until terminal replay', async () => {
  const calls = [];
  let complete;
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    calls.push(body);
    if (calls.length === 1) return new Promise((resolve) => { complete = resolve; });
    return response({ok: true, close: {intentId: body.closeIntent, allowed: true, saved: false}});
  });
  const first = app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
  await Promise.resolve(); await Promise.resolve();
  app.form.values.set('Наименование', 'edited while waiting');
  const intent = calls[0].closeIntent;
  complete(response({ok: false, error: 'still pending', close: {intentId: intent, allowed: false, saved: false}}, false, 408));
  assert.equal((await first).allowed, false);
  const recovered = await app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
  assert.equal(recovered.allowed, false, 'terminal replay authorized a changed snapshot');
  assert.equal(calls[1].closeIntent, intent, '408 lost the original UUID after edit');
  await app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
  assert.notEqual(calls[2].closeIntent, intent, 'terminal replay did not release the UUID');
});

test('failed current re-snapshot adopts saved identity without applying stale mutable state', async () => {
  let complete;
  const app = runtime(() => new Promise((resolve) => { complete = resolve; }));
  const pending = app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  await Promise.resolve(); await Promise.resolve();
  app.context.obGridSync = () => false;
  complete(response({
    ok: true, values: {Наименование: 'stale'}, tableparts: {Lines: [{Value: 'stale'}]},
    elementStates: {readonly: {Наименование: true}}, conditionalCss: '.stale{display:none}',
    savedId: 'saved-null-snapshot', version: 1,
    close: {intentId: '00000000-0000-4000-8000-000000000001', allowed: true, saved: true}
  }));
  const decision = await pending;
  assert.equal(decision.allowed, false);
  assert.equal(decision.error, 'form-changed');
  assert.equal(app.applied.some((entry) => ['values', 'parts', 'states', 'css'].includes(entry[0])), false);
  assert.equal(app.context._obFormDirty, true);
});

test('form events retain trigger context, execute in order, close waits for the queue and native submit is fenced', async () => {
  const eventCalls = [];
  const closeCalls = [];
  let completeFirst;
  const app = runtime((url, options) => {
    if (url === '/ui/catalog/Тест/form-close-intent') {
      closeCalls.push(options);
      return Promise.resolve(response({ok: true, close: {intentId: options.headers['X-OneBase-Close-Intent'], allowed: true, saved: options.headers['X-OneBase-Close-Mode'] === 'save'}}));
    }
    assert.equal(url, '/ui/catalog/Тест/form-event');
    const body = new URLSearchParams(options.body.toString());
    eventCalls.push(body);
    if (eventCalls.length === 1) return new Promise((resolve) => { completeFirst = resolve; });
    return Promise.resolve(response({ok: true}));
  });

  app.form.values.set('Value', 'first snapshot');
  const first = app.context.obFire('First', 'Click', {_tp: 'Rows'});
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(eventCalls.length, 1);

  app.form.values.set('Value', 'second snapshot');
  const second = app.context.obFire('Second', 'Change');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(eventCalls.length, 1, 'second form event raced the first HTTP request');

  // Закрытие, запрошенное во время события, ждёт очередь, а не отказывает
  // сразу; нативный submit по-прежнему не проходит.
  let closeSettled = false;
  const awaitedClose = app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  awaitedClose.then(() => { closeSettled = true; });
  assert.equal(dispatchSubmit(app).defaultPrevented, true, 'native submit raced a form event');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(closeSettled, false, 'close decided before the queued events finished');
  assert.equal(closeCalls.length, 0, 'close request raced queued form events');

  completeFirst(response({ok: true, savedId: 'queued-saved', version: 2}));
  await first;
  await second;
  const decision = await awaitedClose;
  assert.equal(decision.allowed, true, 'close after the queue drained must go to the controller');
  assert.equal(closeCalls.length, 1);
  assert.equal(eventCalls.length, 2);
  assert.equal(eventCalls[0].get('Value'), 'first snapshot');
  assert.equal(eventCalls[1].get('Value'), 'second snapshot');
	assert.equal(eventCalls[1].get('_id'), 'queued-saved', 'queued /new event was not rebased onto the created row');
	assert.equal(eventCalls[1].get('_version'), '2', 'queued event kept the pre-save optimistic version');
  assert.deepEqual(eventCalls.map((body) => body.get('_event')), ['Click', 'Change']);

});

test('close refuses when a new form event arrives while it waits', async () => {
  const eventCalls = [];
  const completions = [];
  const app = runtime((url) => {
    assert.equal(url, '/ui/catalog/Тест/form-event', 'refused close must not reach the controller');
    eventCalls.push(url);
    return new Promise((resolve) => { completions.push(resolve); });
  });

  const first = app.context.obFire('First', 'Change');
  await new Promise((resolve) => setImmediate(resolve));
  const close = app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  // Новое событие пришло, пока закрытие ждёт: один круг очереди, затем отказ.
  const second = app.context.obFire('Second', 'Change');
  completions[0](response({ok: true}));
  await first;
  const refused = await close;
  assert.equal(refused.error, 'form-event-pending');
  completions[1](response({ok: true}));
  await second;
  assert.equal(eventCalls.length, 2);
});

test('close waiting for a stuck form event gives up after the close timeout and clears the embedded handoff', async () => {
  const completions = [];
  const app = runtime(() => new Promise((resolve) => { completions.push(resolve); }), {closeTimeoutMs: 30});
  const first = app.context.obFire('First', 'Change');
  await new Promise((resolve) => setImmediate(resolve));
  app.context.obBeginManagedCloseHandoff();
  const refused = await app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  assert.equal(refused.error, 'form-event-pending');
  completions[0](response({ok: true}));
  await first;

  const third = app.context.obFire('Third', 'Click');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(completions.length, 2, 'refused embedded close left closeHandoffPending stuck');
  completions[1](response({ok: true}));
  await third;
});

test('queued event snapshots form after the previous handler response is applied', async () => {
  const bodies = [];
  let completeFirst;
  const app = runtime((url, options) => {
    const body = new URLSearchParams(options.body.toString());
    bodies.push(body);
    if (bodies.length === 1) return new Promise((resolve) => { completeFirst = resolve; });
    return Promise.resolve(response({ok: true}));
  }, {docId: 'existing-row'});
  app.form.values.set('Status', 'Draft');
  app.versionInput.value = '1';

  const first = app.context.obFire('Approve', 'Click');
  await new Promise((resolve) => setImmediate(resolve));
  const second = app.context.obFire('Continue', 'Click');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(bodies.length, 1);

  completeFirst(response({ok: true, version: 2, values: {Status: 'Approved'}}));
  await first;
  await second;
  assert.equal(bodies.length, 2);
  assert.equal(bodies[1].get('Status'), 'Approved', 'queued event resent the pre-handler Draft value');
  assert.equal(bodies[1].get('_version'), '2', 'queued event did not use the handler write version');
  assert.equal(bodies[1].get('_id'), 'existing-row');
});

test('queued picker event preserves its cloned table-part context', async () => {
  let completeFirst;
  const bodies = [];
  const app = runtime((url, options) => {
    const body = new URLSearchParams(options.body.toString());
    bodies.push(body);
    if (bodies.length === 1) return new Promise((resolve) => { completeFirst = resolve; });
    return Promise.resolve(response({ok: true, pickerData: {items: []}}));
  });
  const first = app.context.obFire('First', 'Click');
  await new Promise((resolve) => setImmediate(resolve));
  const extra = {_tp: 'Lines', marker: 'original'};
  const second = app.context.obFire('Picker', 'StartChoice', extra);
  extra._tp = 'mutated';
  extra.marker = 'mutated';
  completeFirst(response({ok: true}));
  await first;
  await second;

  const picker = app.applied.find((entry) => entry[0] === 'picker');
  assert.ok(picker, 'pickerData did not reach openItemPicker');
  assert.equal(picker[2], 'Picker');
  assert.equal(picker[3]._tp, 'Lines');
  assert.equal(picker[3].marker, 'original');
  assert.equal(bodies[1].get('_tp'), 'Lines');
});

test('picker-opening response applies header values before the choice event', async () => {
  const bodies = [];
  const app = runtime((url, options) => {
    const body = new URLSearchParams(options.body.toString());
    bodies.push(body);
    if (bodies.length === 1) {
      return Promise.resolve(response({ok: true, values: {Mode: 'Master'}, pickerData: {items: []}}));
    }
    return Promise.resolve(response({ok: true}));
  }, {docId: 'existing-row'});
  app.form.values.set('Mode', 'WhichMasters');

  await app.context.obFire('Distribute', 'Answer');
  const valuesAt = app.applied.findIndex((entry) => entry[0] === 'values');
  const pickerAt = app.applied.findIndex((entry) => entry[0] === 'picker');
  assert.ok(pickerAt >= 0, 'pickerData did not reach openItemPicker');
  assert.ok(valuesAt >= 0 && valuesAt < pickerAt, 'handler values were not applied before the picker opened');
  assert.ok(!app.applied.some((entry) => entry[0] === 'parts'), 'picker phase 1 must not touch table parts');

  await app.context.obFire('Distribute', 'Choice', {_pick_result: '[]'});
  assert.equal(bodies[1].get('Mode'), 'Master', 'choice event resent the pre-handler mode');
});

// Ревью #2173: ответ, открывающий подбор, применяет значения тем же
// настоящим applyValues, что и обычная ветка, — с controlState. Набранное за
// время запроса не стирается эхом отправленного, а значение, изменённое
// обработчиком, применяется.
test('picker-opening response keeps late typing and applies handler values', async () => {
  let complete;
  const app = runtime((url) => {
    if (url.endsWith('/form-event')) return new Promise((resolve) => { complete = resolve; });
    return Promise.resolve(response({ok: true}));
  }, {docId: 'existing-row'}, true);
  app.form.values.set('Телефон', '123');
  app.form.values.set('Режим', 'WhichMasters');
  const phone = app.form.querySelector('[name="Телефон"]');
  const event = app.context.obFire('Distribute', 'Answer');
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(typeof complete, 'function');
  phone.value += '4';
  app.document.dispatch('input', {target: phone});
  complete(response({ok: true, values: {Телефон: '123', Режим: 'Master'}, pickerData: {items: []}}));
  await event;

  assert.equal(phone.value, '1234', 'picker branch lost late input');
  assert.equal(app.form.querySelector('[name="Режим"]').value, 'Master', 'handler value was not applied');
});

test('queued table-part event keeps trigger-time canonical selection', async () => {
  let completeFirst;
  let selectedRows = [0];
  const items = [{id: 'x', _ord: 0}, {id: 'y', _ord: 1}];
  const bodies = [];
  const app = runtime((url, options) => {
    bodies.push(new URLSearchParams(options.body.toString()));
    if (bodies.length === 1) return new Promise((resolve) => { completeFirst = resolve; });
    return Promise.resolve(response({ok: true}));
  });
  app.context._obGrids.Lines = {
    readOnly: false,
    grid: {getSelectedRows() { return selectedRows.slice(); }},
    dataView: {
      getItems() { return items.slice(); },
      getItem(index) { return items[index]; },
    },
  };

  const first = app.context.obFire('First', 'Click');
  await new Promise((resolve) => setImmediate(resolve));
  const second = app.context.obFire('RowsCommand', 'Click', {_tp: 'Lines'});
  selectedRows = [1];
  completeFirst(response({ok: true}));
  await first;
  await second;

  assert.equal(bodies[1].get('_tp_selected'), '0', 'queued event used the later Y selection instead of trigger-time X');
});

test('unknown ordinary new-form event permanently fences every later write path', async (t) => {
  const cases = [
    ['lost fetch', async () => { throw new Error('response lost after commit'); }],
    ['invalid JSON', async () => ({ok: true, status: 200, async json() { throw new SyntaxError('truncated'); }})],
	['JSON 502', async () => response({ok: false, error: 'proxy failure'}, false, 502)],
	['untrusted 200 JSON', async () => response({message: 'proxy envelope'}, true, 200)],
  ];
  for (const [name, firstAnswer] of cases) {
    await t.test(name, async () => {
      let calls = 0;
      const app = runtime(async () => {
        calls++;
        if (calls === 1) return firstAnswer();
        return response({ok: true});
      });
      await app.context.obFire('Create', 'Click');
      assert.equal(app.context._obFormDirty, true);

      await app.context.obFire('CreateAgain', 'Click');
      assert.equal(calls, 1, 'a second form event retried an unknown insert');
      assert.equal(dispatchSubmit(app).defaultPrevented, true, 'native submit bypassed the unknown-insert fence');
      const close = await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
      assert.equal(close.error, 'form-event-unknown');
      assert.equal(calls, 1, 'close controller bypassed the unknown-insert fence');
    });
  }
});

test('ordinary form event adopts saved identity before a throwing renderer', async () => {
  const bodies = [];
  const app = runtime(async (url, options) => {
    bodies.push(new URLSearchParams(options.body.toString()));
    if (bodies.length === 1) {
      return response({ok: true, savedId: 'event-saved', version: 7, tableparts: {Rows: []}});
    }
    return response({ok: true});
  });
  app.context.applyTableParts = () => { throw new Error('renderer failed'); };
  await app.context.obFire('SaveInsideHandler', 'Click');
  assert.equal(app.idInput.value, 'event-saved');
  assert.equal(app.versionInput.value, '7');

  app.context.applyTableParts = (value) => app.applied.push(['parts-after', value]);
  await app.context.obFire('Next', 'Click');
  assert.equal(bodies.length, 2, 'renderer failure incorrectly activated the unknown-result fence');
  assert.equal(bodies[1].get('_id'), 'event-saved');
  assert.equal(bodies[1].get('_version'), '7');
});

test('ordinary saved form event keeps late typing dirty until close is confirmed', async (t) => {
  const savedResponse = process.env.ONEBASE_SAVED_EVENT_RESPONSE
    ? JSON.parse(fs.readFileSync(process.env.ONEBASE_SAVED_EVENT_RESPONSE, 'utf8'))
    : {ok: true, values: {Телефон: '(937)637-32-7'}, version: 2, dirty: false};
  assert.equal(savedResponse.dirty, false);
  assert.ok(savedResponse.savedId || savedResponse.version);
  for (const initiallyDirty of [false, true]) {
    await t.test(`late input, initially dirty=${initiallyDirty}`, async () => {
      let complete;
      const closeBodies = [];
      const app = runtime((url, options) => {
        if (url.endsWith('/form-event')) {
          assert.equal(options.body.get('Телефон'), '(937)637-32-7');
          return new Promise((resolve) => { complete = resolve; });
        }
        closeBodies.push(capturedCloseBody(options));
        return Promise.resolve(response({ok: true, close: {
          intentId: closeIntent(options), allowed: true, saved: closeMode(options) === 'save',
        }}));
      }, {docId: 'existing-card'}, true);
      app.form.values.set('Телефон', '(937)637-32-7');
      const phone = app.form.querySelector('[name="Телефон"]');
      if (initiallyDirty) app.document.dispatch('input', {target: phone});
      const event = app.context.obFire('SaveInsideHandler', 'Click');
      await new Promise((resolve) => setImmediate(resolve));
      assert.equal(typeof complete, 'function');
      phone.value += '1';
      app.document.dispatch('input', {target: phone});
      complete(response(savedResponse));
      await event;

      assert.equal(phone.value, '(937)637-32-71', 'the real renderer lost late input');
      assert.equal(app.versionInput.value, String(savedResponse.version));
      assert.equal(app.context._obFormDirty, true, 'saved old snapshot cleared late edits');
      const close = app.context.obRequestFormClose({reason: 'close'});
      await new Promise((resolve) => setImmediate(resolve));
      const modal = app.document.getElementById('ob-managed-close-confirm');
      assert.ok(modal, 'closing silently discarded the late digit');
      assert.equal(closeBodies.length, 0, 'close was sent before confirmation');
      const row = modal.children[0].children[2];
      row.dispatch('click', {target: row.children[0]});
      assert.equal((await close).allowed, true);
      assert.equal(closeBodies[0].closeMode, 'save');
      assert.equal(closeBodies[0].get('Телефон'), '(937)637-32-71');
    });
  }
  await t.test('without late input a saved event clears earlier dirty state', async () => {
    const modes = [];
    const app = runtime(async (url, options) => {
      if (url.endsWith('/form-event')) return response(savedResponse);
      modes.push(closeMode(options));
      return response({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: false}});
    }, {docId: 'existing-card'}, true);
    app.form.values.set('Телефон', '(937)637-32-7');
    app.document.dispatch('input', {target: app.form.querySelector('[name="Телефон"]')});
    await app.context.obFire('SaveInsideHandler', 'Click');
    assert.equal(app.context._obFormDirty, false);
    assert.equal((await app.context.obRequestFormClose({reason: 'close'})).allowed, true);
    assert.equal(app.document.getElementById('ob-managed-close-confirm'), null);
    assert.deepEqual(modes, ['discard']);
  });
});

test('server reconcile response keeps the unknown close body and permanently fences writes', async () => {
  const bodies = [];
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    bodies.push(body);
    if (bodies.length === 1) throw new Error('lost after possible insert');
    if (bodies.length === 2) {
      return response({
        ok: false,
        error: 'manual reconciliation required',
        close: {intentId: body.closeIntent, allowed: false, saved: false, reconcile: true},
      }, false, 409);
    }
    return response({ok: true, close: {intentId: body.closeIntent, allowed: true, saved: true}});
  });

  assert.equal((await app.context.obRequestFormClose({reason: 'ok', mode: 'save'})).error, 'network');
  app.advanceClock(5000);
  const reconcile = await app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
  assert.equal(reconcile.reconcile, true);
  assert.equal(reconcile.allowed, false);
  assert.equal(bodies[1].toString(), bodies[0].toString(), 'reconcile retry changed the unknown UUID/body');

  assert.equal((await app.context.obRequestFormClose({reason: 'ok', mode: 'save'})).error, 'manual-reconciliation-required');
  await app.context.obFire('Unsafe', 'Click');
  assert.equal(dispatchSubmit(app).defaultPrevented, true);
  assert.equal(bodies.length, 2, 'manual reconciliation fence allowed another write request');
  assert.ok(app.applied.some((entry) => entry[0] === 'flash' && /manual reconciliation required/.test(entry[1])));
});

test('terminal decision dominates a stale reconcile flag and releases the form', async () => {
  const intents = [];
  const app = runtime(async (_url, options) => {
    const intentId = closeIntent(options);
    intents.push(intentId);
    return response({
      ok: true,
      close: {intentId, allowed: true, saved: false, terminal: true, reconcile: true},
    });
  });

  const first = await app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  assert.equal(first.allowed, true);
  assert.equal(first.terminal, true);
  assert.equal(first.reconcile, undefined);

  const second = await app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  assert.equal(second.allowed, true, 'stale reconcile flag activated the permanent fence');
  assert.equal(intents.length, 2);
  assert.notEqual(intents[1], intents[0], 'terminal response retained the old intent id');
});

test('standalone bottom link and Escape use the close controller before navigation', async () => {
  const reasons = [];
  const app = runtime(async (url, options) => {
    const intentId = closeIntent(options);
    reasons.push(closeReason(options));
    return response({ok: true, close: {intentId, allowed: true}});
  });
  app.context.__obEmbedded = false;

  app.closeButton.click();
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(reasons, ['close']);
  assert.deepEqual(app.assigned, ['/ui/catalog/Тест']);

  app.assigned.length = 0;
  app.document.dispatch('keydown', {
    key: 'Escape', keyCode: 27,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() { this.propagationStopped = true; },
    stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  });
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(reasons, ['close', 'escape']);
  assert.deepEqual(app.assigned, ['/ui/catalog/Тест']);
});

// ПередПроведением: стандартные «Провести и закрыть» и «Провести» сначала
// спрашивают обработчик формы; close-intent и отправка формы — только после
// ответа без отказа.
function beforePostRuntime(answers) {
  const calls = [];
  const app = runtime(async (url, options) => {
    calls.push({url, options});
    const next = answers.shift();
    if (typeof next === 'function') return response(next(url, options));
    return response(next);
  }, {kind: 'document', docId: 'doc-1', beforePost: true});
  return {app, calls};
}

function formEventName(call) { return call.options.body.get('_event'); }

async function waitFor(check) {
  for (let i = 0; i < 30 && !check(); i++) await new Promise((resolve) => setImmediate(resolve));
  assert.ok(check(), 'expected asynchronous browser action');
}

test('before-post: embedded standard button asks and posts without parallel writes', async () => {
  const {app, calls} = beforePostRuntime([
    {ok: true, question: {text: 'Провести?', variants: ['Да']}},
    {ok: true},
    (url, options) => ({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}}),
  ]);
  let question;
  let pending;
  app.context.obOpenQuestion = (payload, elementName, handlers) => { question = handlers; };
  app.context.parent = {postMessage(message, origin) {
    assert.equal(origin, 'http://onebase.test');
    assert.equal(message.source, 'obCloseTab');
    pending = app.context.obRequestFormClose({mode: message.mode, reason: message.reason});
  }};
  const delegateStart = managed.indexOf('function obManagedInitDelegates() {');
  const delegateEnd = managed.indexOf('obManagedReady(obManagedInitDelegates);', delegateStart);
  assert.ok(delegateStart >= 0 && delegateEnd > delegateStart);
  vm.runInNewContext(managed.slice(delegateStart, delegateEnd) + '\nobManagedInitDelegates();', app.context);
  app.closeButton.getAttribute = (name) => name === 'data-ob-form-close' ? 'post' : null;
  app.document.dispatch('click', {target: app.closeButton, preventDefault() {}});
  assert.ok(pending);
  await waitFor(() => question);
  assert.equal(calls.length, 1);
  assert.equal(dispatchSubmit(app).defaultPrevented, true);
  await app.context.obFire('other', 'Нажатие');
  assert.equal(calls.length, 1, 'another handler raced the question');
  assert.equal((await app.context.obRequestFormClose({mode: 'save'})).allowed, false);
  assert.equal(calls.length, 1, 'another close-save raced the question');
  question.onAnswer('Да');
  assert.equal((await pending).allowed, true);
  assert.equal(calls.length, 3);
  assert.equal(calls[1].options.body.get('_question_answer'), 'Да');
  assert.equal(closeMode(calls[2].options), 'post');
  assert.equal(dispatchSubmit(app).defaultPrevented, false, 'handoff remained locked');
});

for (const dismiss of [false, true]) {
  test('before-post: edits before the question survive ' + (dismiss ? 'dismissal' : 'answer and posting'), async () => {
    const rows = [{Количество: 2}];
    const table = [{Значение: 'новое'}];
    const {app, calls} = beforePostRuntime([
      {ok: true, dirty: true, values: {Наименование: 'Правка перед вопросом'},
        tableparts: {Товары: rows}, formTables: {Результат: table},
        question: {text: 'Провести?', variants: ['Да']}},
      {ok: true},
      (url, options) => ({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}}),
    ]);
    app.form.values.set('tp_json.Товары', '[]');
    app.context.applyTableParts = (parts) => {
      app.applied.push(['parts', parts]);
      for (const [name, data] of Object.entries(parts || {})) app.form.values.set('tp_json.' + name, JSON.stringify(data));
    };
    let question;
    app.context.obOpenQuestion = (payload, elementName, handlers) => { question = handlers; };
    const pending = app.context.obRequestFormClose({mode: 'post'});
    await waitFor(() => question);
    assert.equal(app.form.values.get('Наименование'), 'Правка перед вопросом');
    assert.equal(app.context._obFormDirty, true);
    assert.ok(app.applied.some(([kind, data]) => kind === 'tables' && data && data.Результат === table));
    if (dismiss) question.onDismiss();
    else question.onAnswer('Да');
    assert.equal((await pending).allowed, !dismiss);
    assert.equal(calls.length, dismiss ? 1 : 3);
    for (const call of calls.slice(1)) {
      assert.equal(call.options.body.get('Наименование'), 'Правка перед вопросом');
      assert.equal(call.options.body.get('tp_json.Товары'), JSON.stringify(rows));
    }
    if (dismiss) assert.equal(app.context._obFormDirty, true);
    assert.equal(dispatchSubmit(app).defaultPrevented, false);
  });
}

test('idle transport uses the GET mapping without overwriting form attributes', async () => {
  let sent;
  const app = runtime((_, options) => {
    sent = options.body;
    return Promise.resolve(response({ok: true}));
  }, {kind: 'catalog', docId: 'object-1', serviceFields: {
    _idle_proc: '_ob_service_idle_proc__', _idle_token: '_ob_service_idle_token__',
  }}, true);
  for (const name of ['_idle_proc', '_idle_token', '_ob_service_idle_proc', '_ob_service_idle_proc_']) {
    app.form.values.set(name, 'user ' + name);
  }
  await app.context.obFire('', 'ОбработкаОжидания', {_idle_proc: 'Опрос', _idle_token: 'signed'});
  assert.equal(sent.get('_ob_service_idle_proc__'), 'Опрос');
  assert.equal(sent.get('_ob_service_idle_token__'), 'signed');
  for (const name of ['_idle_proc', '_idle_token', '_ob_service_idle_proc', '_ob_service_idle_proc_']) {
    assert.deepEqual(sent.getAll(name), ['user ' + name]);
  }
});

for (const mode of ['editor', 'insert', 'delete', 'untouched', 'noop']) {
  test('idle response preserves concurrent table input: ' + mode, async () => {
    let complete;
    let activeEdit = false;
    const app = runtime(() => new Promise(resolve => { complete = resolve; }),
      {kind: 'document', docId: 'doc-1'}, true);
    app.form.values.set('Статус', 'до');
    app.form.values.set('tp_json.Строки', '[{"Количество":2},{"Количество":3}]');
    app.context.obGridSync = () => {
      if (activeEdit) {
        activeEdit = false;
        app.form.values.set('tp_json.Строки', '[{"Количество":7},{"Количество":3}]');
        app.context.obSetManagedFormDirty(true);
      }
      return true;
    };
    app.context.applyTableParts = parts => {
      for (const [name, rows] of Object.entries(parts || {})) app.form.values.set('tp_json.' + name, JSON.stringify(rows));
    };
    const pending = app.context.obFire('', 'ОбработкаОжидания', {_idle_proc: 'Опрос', _idle_token: 'signed'});
    await waitFor(() => complete);
    let expected = '[{"Количество":2},{"Количество":3}]';
    if (mode === 'editor' || mode === 'noop') {
      activeEdit = true;
      expected = '[{"Количество":7},{"Количество":3}]';
    } else if (mode === 'insert' || mode === 'delete') {
      expected = mode === 'insert' ? '[{"Количество":2},{"Количество":3},{"Количество":8}]' : '[{"Количество":2}]';
      app.form.values.set('tp_json.Строки', expected);
      app.context.obSetManagedFormDirty(true);
    } else {
      expected = '[{"Количество":99},{"Количество":3}]';
    }
    complete(response({ok: true, dirty: mode !== 'noop', values: {Статус: 'обработчик'},
      tableparts: {Строки: [{Количество: mode === 'noop' ? 2 : 99}, {Количество: 3}]}}));
    await pending;
    assert.equal(app.form.values.get('tp_json.Строки'), expected);
    assert.equal(app.form.values.get('Статус'), 'обработчик');
    assert.equal(app.context._obFormDirty, true);
  });
}

test('before-post: a question response preserves newer input and merges untouched fields', async () => {
  let complete;
  let question;
  const app = runtime(() => new Promise((resolve) => { complete = resolve; }),
    {kind: 'document', docId: 'doc-1', beforePost: true}, true);
  app.form.values.set('Статус', 'Исходный');
  app.form.values.set('tp_json.Товары', '[{"Количество":1}]');
  app.context.obOpenQuestion = (payload, elementName, handlers) => { question = handlers; };
  const pending = app.context.obRequestFormClose({mode: 'post'});
  await waitFor(() => complete);
  app.form.values.set('Наименование', 'Свежий ввод');
  app.form.values.set('tp_json.Товары', '[{"Количество":3}]');
  app.context.obSetManagedFormDirty(true);
  complete(response({ok: true, dirty: false, version: 2,
    values: {Наименование: 'Старый ответ', Статус: 'Правка обработчика'},
    tableparts: {Товары: [{Количество: 2}]},
    question: {text: 'Провести?', variants: ['Да']}}));
  await waitFor(() => question);
  assert.equal(app.form.values.get('Наименование'), 'Свежий ввод');
  assert.equal(app.form.values.get('Статус'), 'Правка обработчика');
  assert.ok(app.applied.some(([kind, data]) => kind === 'parts' && JSON.stringify(data) === '{}'));
  assert.equal(app.context._obFormDirty, true);
  question.onDismiss();
  assert.equal((await pending).allowed, false);
});

test('before-post: standard submit carries edits from before the question into posting', async () => {
  const {app, calls} = beforePostRuntime([
    {ok: true, dirty: true, values: {Наименование: 'До вопроса'},
      tableparts: {Товары: [{Количество: 2}]}, question: {text: 'Провести?', variants: ['Да']}},
    {ok: true},
  ]);
  let question;
  let posted;
  app.context.applyTableParts = (parts) => {
    for (const [name, rows] of Object.entries(parts || {})) app.form.values.set('tp_json.' + name, JSON.stringify(rows));
  };
  app.context.obOpenQuestion = (payload, elementName, handlers) => { question = handlers; };
  const submitter = {name: '_action', value: 'post'};
  function submit() {
    const event = {target: app.form, submitter, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopImmediatePropagation() { this.immediatePropagationStopped = true; }};
    app.document.dispatch('submit', event);
    if (!event.defaultPrevented) posted = new Map(app.form.values);
    return event;
  }
  app.form.requestSubmit = (button) => { assert.equal(button, submitter); submit(); };
  assert.equal(submit().defaultPrevented, true);
  await waitFor(() => question);
  assert.equal(posted, undefined);
  assert.equal(dispatchSubmit(app).defaultPrevented, true, 'save raced the question');
  question.onAnswer('Да');
  await waitFor(() => posted);
  assert.equal(calls.length, 2);
  assert.equal(calls[1].options.body.get('Наименование'), 'До вопроса');
  assert.equal(posted.get('Наименование'), 'До вопроса');
  assert.equal(posted.get('tp_json.Товары'), '[{"Количество":2}]');
});

for (const beforePost of [false, true]) {
  for (const action of ['submit', 'post_and_close']) {
    test('pending form event blocks ' + action + ' with a message and allows retry, beforePost=' + beforePost, async () => {
      let finish;
      const calls = [];
      const app = runtime((url, options) => {
        calls.push({url, options});
        if (calls.length === 1) return new Promise(resolve => { finish = resolve; });
        if (url.endsWith('/form-close-intent')) {
          return Promise.resolve(response({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}}));
        }
        return Promise.resolve(response({ok: true}));
      }, {kind: 'document', docId: 'doc-1', beforePost, closeTimeoutMs: 100, closeMessages: {operationPending: 'Busy'}});
      let submits = 0;
      const submitter = {name: '_action', value: 'post'};
      function submit() {
        if (!dispatchSubmit(app, submitter).defaultPrevented) submits++;
      }
      app.form.requestSubmit = submit;
      const postClose = () => app.context.obRequestFormClose({reason: action, mode: 'post'});
      const pending = app.context.obFire('Поле', 'ПриИзменении');
      await waitFor(() => finish);
      if (action === 'submit') submit();
      else assert.equal((await postClose()).allowed, false);
      await new Promise(resolve => setImmediate(resolve));
      assert.equal(submits, 0);
      assert.equal(calls.length, 1);
      assert.deepEqual(app.applied.filter(entry => entry[0] === 'flash').map(entry => [...entry]), [['flash', 'Busy', 'err']]);

      finish(response({ok: true}));
      await pending;
      if (action === 'submit') {
        submit();
        await waitFor(() => submits === 1);
      } else {
        assert.equal((await postClose()).allowed, true);
        assert.equal(closeMode(calls.at(-1).options), 'post');
      }
      assert.equal(calls.length, 1 + Number(beforePost) + Number(action === 'post_and_close'));
      if (beforePost) assert.equal(formEventName(calls[1]), 'ПередПроведением');
    });
  }
}

test('before-post: Отказ cancels post-and-close without a close intent', async () => {
  const {app, calls} = beforePostRuntime([{ok: true, cancel: true, messages: ['нельзя']}]);
  const decision = await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
  assert.equal(decision.allowed, false);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/ui/catalog/Тест/form-event');
  assert.equal(formEventName(calls[0]), 'ПередПроведением');
  assert.equal(calls[0].options.body.get('_element'), '');
  assert.ok(app.applied.some((entry) => entry[0] === 'flash' && entry[1] === 'нельзя'));
});

test('before-post: no objection continues with the post close intent', async () => {
  const {app, calls} = beforePostRuntime([
    {ok: true, values: {Наименование: 'Проверено'}},
    (url, options) => ({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}}),
  ]);
  const decision = await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
  assert.equal(decision.allowed, true);
  assert.equal(calls.length, 2);
  assert.equal(formEventName(calls[0]), 'ПередПроведением');
  assert.equal(calls[1].url, '/ui/catalog/Тест/form-close-intent');
  assert.equal(closeMode(calls[1].options), 'post');
  // Правка обработчика уходит в проведение.
  assert.equal(calls[1].options.body.get('Наименование'), 'Проверено');
});

test('before-post: question answer re-fires the same event, dismiss cancels', async () => {
  const opened = [];
  const {app, calls} = beforePostRuntime([
    {ok: true, question: {text: 'Выдать?', variants: ['Да', 'Отмена']}},
    {ok: true, values: {Наименование: 'Ответ Да'}},
    (url, options) => ({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}}),
    {ok: true, question: {text: 'Выдать?', variants: ['Да', 'Отмена']}},
  ]);
  app.context.obOpenQuestion = (payload, elementName, handlers) => opened.push({payload, elementName, handlers});

  const pending = app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
  for (let i = 0; i < 20 && !opened.length; i++) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(opened.length, 1);
  assert.equal(opened[0].elementName, '');
  assert.equal(calls.length, 1);
  opened[0].handlers.onAnswer('Да');
  const decision = await pending;
  assert.equal(decision.allowed, true);
  assert.equal(calls.length, 3);
  assert.equal(formEventName(calls[1]), 'ПередПроведением');
  assert.equal(calls[1].options.body.get('_question_answer'), 'Да');
  assert.equal(calls[2].options.body.get('Наименование'), 'Ответ Да');

  const second = app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
  for (let i = 0; i < 20 && opened.length < 2; i++) await new Promise((resolve) => setImmediate(resolve));
  opened[1].handlers.onDismiss();
  assert.equal((await second).allowed, false);
  assert.equal(calls.length, 4);
});

test('before-post: «Провести» submit waits for the handler and resubmits the same button', async () => {
  const {app, calls} = beforePostRuntime([{ok: true}]);
  const clicks = [];
  const submitter = {name: '_action', value: 'post', click() { clicks.push('post'); }};
  const event = {
    target: app.form, submitter, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() { this.propagationStopped = true; },
    stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  };
  app.document.dispatch('submit', event);
  assert.equal(event.defaultPrevented, true);
  for (let i = 0; i < 20 && !clicks.length; i++) await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(clicks, ['post']);
  assert.equal(calls.length, 1);
  assert.equal(formEventName(calls[0]), 'ПередПроведением');

  // Обычная «Записать» обработчик не спрашивает.
  const save = {
    target: app.form, submitter: {name: '_action', value: ''}, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {}, stopImmediatePropagation() { this.immediatePropagationStopped = true; },
  };
  app.document.dispatch('submit', save);
  assert.equal(save.defaultPrevented, false);
  assert.equal(calls.length, 1);
});

test('before-post: without a handler post-and-close goes straight to the close intent', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    calls.push({url, options});
    return response({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}});
  }, {kind: 'document', docId: 'doc-1'});
  assert.equal((await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'})).allowed, true);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/ui/catalog/Тест/form-close-intent');
});

for (const viaClose of [false, true]) {
  test('before-post: concurrent edits cancel ' + (viaClose ? 'post-and-close' : 'standard post') + ' until a fresh check', async () => {
    const calls = [];
    let complete;
    let posted;
    const app = runtime((url, options) => {
      calls.push({url, options});
      if (url.endsWith('/form-event')) return new Promise((resolve) => { complete = resolve; });
      return Promise.resolve(response({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}}));
    }, {kind: 'document', docId: 'doc-1', beforePost: true});
    const submitter = {name: '_action', value: 'post'};
    function submit() {
      const event = {target: app.form, submitter, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopImmediatePropagation() { this.immediatePropagationStopped = true; }};
      app.document.dispatch('submit', event);
      if (!event.defaultPrevented) posted = new Map(app.form.values);
    }
    app.form.requestSubmit = () => submit();
    const first = viaClose ? app.context.obRequestFormClose({mode: 'post'}) : (submit(), null);
    await waitFor(() => complete);
    assert.equal(calls[0].options.body.get('Наименование'), 'Черновик');
    app.form.values.set('Наименование', 'Новое значение требует проверки');
    app.context.obSetManagedFormDirty(true);
    complete(response({ok: true, values: {Наименование: 'Старый ответ'}}));
    if (viaClose) assert.equal((await first).allowed, false);
    else await new Promise((resolve) => setImmediate(resolve));
    assert.equal(posted, undefined, 'new fields were posted with old permission');
    assert.equal(calls.length, 1, 'old permission opened a close intent');
    assert.equal(app.form.values.get('Наименование'), 'Новое значение требует проверки');
    assert.equal(app.context._obFormDirty, true);
    complete = null;
    const second = viaClose ? app.context.obRequestFormClose({mode: 'post'}) : (submit(), null);
    await waitFor(() => complete);
    assert.equal(calls[1].options.body.get('Наименование'), 'Новое значение требует проверки');
    complete(response({ok: true}));
    if (viaClose) assert.equal((await second).allowed, true);
    else { await waitFor(() => posted); assert.equal(posted.get('Наименование'), 'Новое значение требует проверки'); }
    assert.equal(calls.length, viaClose ? 3 : 2);
  });
}

for (const failure of ['network', 'timeout']) {
  for (const edit of [false, true]) {
    test('before-post: ' + failure + ' replays post-close before a new check, edited=' + edit, async () => {
      const calls = [];
      const app = runtime(async (url, options) => {
        calls.push({url, options});
        if (url.endsWith('/form-event')) return response({ok: true});
        if (calls.length === 2) {
          const err = new Error('lost close result');
          if (failure === 'timeout') err.name = 'AbortError';
          throw err;
        }
        return response({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}});
      }, {kind: 'document', docId: 'doc-1', beforePost: true});
      const first = await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
      assert.equal(first.error, failure);
      if (edit) {
        app.form.values.set('Наименование', 'Ввод после потерянного ответа');
        app.context.obSetManagedFormDirty(true);
      }
      const recovered = await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
      assert.equal(calls.length, 3, 'replay must bypass a new form event');
      assert.equal(calls[2].url, calls[1].url);
      assert.equal(closeIntent(calls[2].options), first.intentId);
      assert.equal(calls[2].options.body.toString(), calls[1].options.body.toString());
      assert.equal(calls[2].options.headers['X-OneBase-Close-First-Attempt'], '');
      assert.equal(recovered.allowed, !edit);
      if (edit) {
        assert.equal(recovered.error, 'form-changed');
        assert.equal(app.form.values.get('Наименование'), 'Ввод после потерянного ответа');
      }
      assert.equal((await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'})).allowed, true);
      assert.equal(calls.length, 5);
      assert.equal(formEventName(calls[3]), 'ПередПроведением');
      assert.notEqual(closeIntent(calls[4].options), first.intentId);
      assert.equal(calls[3].options.body.get('Наименование'), edit ? 'Ввод после потерянного ответа' : 'Черновик');
    });
  }
}

test('before-post: edits committed while serializing post-close invalidate approval', async () => {
  const {app, calls} = beforePostRuntime([{ok: true}]);
  let syncs = 0;
  app.context.obGridSync = () => {
    // Form-event snapshots synchronize twice. The close snapshot runs next.
    if (++syncs === 3) {
      app.form.values.set('Наименование', 'Новая правка ячейки');
      app.context.obSetManagedFormDirty(true);
    }
    return true;
  };
  const result = await app.context.obRequestFormClose({mode: 'post'});
  assert.equal(result.allowed, false);
  assert.equal(result.error, 'form-changed');
  assert.equal(calls.length, 1);
  assert.equal(app.form.values.get('Наименование'), 'Новая правка ячейки');
});

test('before-post: native post recovers an unknown close before starting a fresh operation', async () => {
  const calls = [];
  const app = runtime(async (url, options) => {
    calls.push({url, options});
    if (url.endsWith('/form-event')) return response({ok: true});
    if (calls.length === 2) throw new Error('lost result');
    return response({ok: true, close: {intentId: closeIntent(options), allowed: true, saved: true}});
  }, {kind: 'document', docId: 'doc-1', beforePost: true});
  const first = await app.context.obRequestFormClose({reason: 'post_and_close', mode: 'post'});
  assert.equal(first.error, 'network');
  let posted = false;
  const submitter = {name: '_action', value: 'post'};
  app.form.requestSubmit = () => { posted = true; };
  const event = {target: app.form, submitter, defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopImmediatePropagation() { this.immediatePropagationStopped = true; }};
  app.document.dispatch('submit', event);
  assert.equal(event.defaultPrevented, true);
  await waitFor(() => calls.length === 3);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(posted, false, 'recovery must not start another post');
  assert.equal(closeIntent(calls[2].options), first.intentId);
  assert.equal(calls[2].options.body.toString(), calls[1].options.body.toString());
  assert.equal(calls.filter((call) => call.url.endsWith('/form-event')).length, 1);
  const second = {...event, defaultPrevented: false, immediatePropagationStopped: false};
  app.document.dispatch('submit', second);
  await waitFor(() => posted);
  assert.equal(calls.length, 4);
  assert.equal(formEventName(calls[3]), 'ПередПроведением');
});

// «Провести» на форме с файловым полем: файловый обработчик отменяет
// повторный submit после ПередПроведением, ждёт чтение и отправляет форму
// сам. Разрешение проверенного снимка должно дожить до этого повтора — одна
// проверка, один POST; правка во время чтения — новая проверка, POST новых
// данных, старые по старому разрешению не уходят.
function withFileSubmit(app) {
  const posts = [];
  let finishRead = null;
  let readDone = false;
  app.context.obManagedFileSubmitPending = new WeakSet();
  app.context.obManagedFileSubmitReentry = new WeakSet();
  app.context.obManagedSubmitAllowed = () => true;
  app.context.obManagedGridSubmitAllowed = () => true;
  app.context.__fileReads = () => readDone ? Promise.resolve(true) : new Promise((resolve) => {
    finishRead = (ok = true) => { readDone = true; resolve(ok); };
  });
  const helper = {getAttribute() { return null; }};
  app.form.querySelectorAll = (selector) => selector === '[data-ob-file-content-for]' ? [helper] : [];
  const submitter = {name: '_action', value: 'post'};
  function submit(button) {
    const event = {target: app.form, submitter: button || null, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this.propagationStopped = true; },
      stopImmediatePropagation() { this.immediatePropagationStopped = true; }};
    app.document.dispatch('submit', event);
    if (!event.defaultPrevented) posts.push(new Map(app.form.values));
    return event;
  }
  app.form.requestSubmit = (button) => submit(button);
  vm.runInNewContext(`(function(){
    function obManagedReady(){}
    function restoreFormAttrs(){}
    function stashFormAttrs(){}
    function flash(value, kind){ globalThis.__applied.push(['flash', value, kind]); }
    function awaitCurrentFileReads(helpers){ return globalThis.__fileReads(helpers); }
  ` + fileSubmitHandler + '\n})();', app.context, {filename: 'managed-file-submit.js'});
  return {
    posts, submitter, submit,
    readPending() { return !!finishRead && !readDone; },
    finishRead(ok = true) { finishRead(ok); },
  };
}

test('before-post: file field — one check, one POST after the file is read', async () => {
  const {app, calls} = beforePostRuntime([{ok: true}]);
  const file = withFileSubmit(app);
  const first = file.submit(file.submitter);
  assert.equal(first.defaultPrevented, true);
  await waitFor(() => file.readPending());
  assert.equal(file.posts.length, 0, 'posted before the file was read');
  file.finishRead();
  await waitFor(() => file.posts.length > 0);
  for (let i = 0; i < 10; i++) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(file.posts.length, 1);
  assert.equal(calls.length, 1, 'BeforePost repeated for the same snapshot');
  assert.equal(formEventName(calls[0]), 'ПередПроведением');
  assert.equal(app.form.__obBeforePostApproval, null, 'approval must be one-shot');
});

test('before-post: file field — edit while reading needs a fresh check and posts new data', async () => {
  const {app, calls} = beforePostRuntime([{ok: true}, {ok: true}]);
  const file = withFileSubmit(app);
  file.submit(file.submitter);
  await waitFor(() => file.readPending());
  app.form.values.set('Наименование', 'Правка во время чтения');
  app.context.obSetManagedFormDirty(true);
  file.finishRead();
  await waitFor(() => file.posts.length > 0);
  for (let i = 0; i < 10; i++) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(calls.length, 2, 'edited snapshot must be checked again');
  assert.equal(calls[0].options.body.get('Наименование'), 'Черновик');
  assert.equal(calls[1].options.body.get('Наименование'), 'Правка во время чтения');
  assert.equal(file.posts.length, 1);
  assert.equal(file.posts[0].get('Наименование'), 'Правка во время чтения');
});

test('before-post: file field — a later click is checked again', async () => {
  const {app, calls} = beforePostRuntime([{ok: true}, {ok: true, cancel: true}]);
  const file = withFileSubmit(app);
  file.submit(file.submitter);
  await waitFor(() => file.readPending());
  file.finishRead();
  await waitFor(() => file.posts.length > 0);
  const again = file.submit(file.submitter);
  assert.equal(again.defaultPrevented, true);
  await waitFor(() => calls.length === 2);
  for (let i = 0; i < 10; i++) await new Promise((resolve) => setImmediate(resolve));
  assert.equal(file.posts.length, 1, 'refused second post was sent');
});

for (const mode of ['post', 'post_and_close']) {
  test(`before-post: unavailable declared handler blocks ${mode}`, async () => {
    // The form-event endpoint reports both unavailable-handler cases as an
    // error. Neither standard posting adapter may turn that into a write.
    const error = 'процедура «ПроверитьПроведение» не найдена в .form.os';
    const {app, calls} = beforePostRuntime([{ok: false, error}]);
    const posts = [];
    if (mode === 'post_and_close') {
      const decision = await app.context.obRequestFormClose({reason: mode, mode: 'post'});
      assert.equal(decision.allowed, false);
    } else {
      const submitter = {name: '_action', value: 'post', click() { posts.push('post'); }};
      app.form.requestSubmit = () => posts.push('post');
      const event = {target: app.form, submitter, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, stopImmediatePropagation() {}};
      app.document.dispatch('submit', event);
      assert.equal(event.defaultPrevented, true);
      await new Promise((resolve) => setImmediate(resolve));
    }
    assert.deepEqual(posts, []);
    assert.equal(calls.length, 1, 'posting escaped the failed preflight');
    assert.equal(formEventName(calls[0]), 'ПередПроведением');
    assert.ok(app.applied.some(entry => entry[0] === 'flash' && entry[1] === error));
  });
}


for (const beforePost of [false, true]) {
  test('integrated form-event preserves native input and handler changes, beforePost=' + beforePost, async () => {
    let complete;
    let question;
    const app = runtime(() => new Promise((resolve) => { complete = resolve; }),
      {kind: 'document', docId: 'doc-1', beforePost}, true);
    app.form.values.set('Статус', 'Исходный');
    app.context.obOpenQuestion = (payload, elementName, handlers) => { question = handlers; };
    const pending = beforePost ? app.context.obRequestFormClose({mode: 'post'}) : app.context.obFire('Кнопка', 'Нажатие');
    await waitFor(() => complete);
    const input = app.form.querySelector('[name="Наименование"]');
    input.value = 'Свежий ввод';
    app.document.dispatch('input', {target: input});
    complete(response({ok: true, dirty: false, version: 3,
      values: {Наименование: 'Черновик', Статус: 'Правка обработчика'},
      ...(beforePost ? {question: {text: 'Провести?', variants: ['Да']}} : {})}));
    if (beforePost) {
      await waitFor(() => question);
      question.onDismiss();
      assert.equal((await pending).allowed, false);
    } else await pending;
    assert.equal(input.value, 'Свежий ввод');
    assert.equal(app.form.values.get('Статус'), 'Правка обработчика');
    assert.equal(app.versionInput.value, '3');
    assert.equal(app.context._obFormDirty, true);
  });
}

// The Go matrix supplies an actual mounted server for each database dialect.
// Use the production modal with this controller, preserving the ordinary
// Answer route and the separate BeforePost owner/queue and revision fences.
if (process.env.ONEBASE_QUESTION_HTTP_URL) {
  test('question fields mounted HTTP', {timeout: 30000}, async () => {
    const base = process.env.ONEBASE_QUESTION_HTTP_URL;
    const page = await fetch(base + '/ui/document/ДиалогПередПроведением/new');
    assert.equal(page.status, 200);
    const html = await page.text();
    const match = html.match(/<script type="application\/json" id="ob-managed-config">([^]*?)<\/script>/);
    assert.ok(match, 'rendered managed configuration');
    const cfg = JSON.parse(match[1]);
    assert.equal(cfg.beforePost, true);
    const transport = cfg.serviceFields._question_fields;
    assert.ok(transport && transport !== '_question_fields', 'business name must be remapped');
    const ui = fs.readFileSync('static/ui.js', 'utf8');
    const begin = ui.indexOf('// BEGIN onebase-question-modal');
    const end = ui.indexOf('// END onebase-question-modal', begin);
    assert.ok(begin >= 0 && end > begin);
    const modal = ui.slice(begin, end);
    function nodes(root) { return [root, ...(root.children || []).flatMap(nodes)]; }
    async function answer(app) {
      // A browser click is a new task after the response microtasks drain.
      await new Promise((resolve) => setImmediate(resolve));
      const current = app.document.getElementById('_question-modal');
      assert.ok(current);
      const fields = nodes(current);
      fields.find((n) => n.tagName === 'INPUT').value = 'дежурный';
      fields.find((n) => n.tagName === 'TEXTAREA').value = 'строка 1\nстрока 2';
      const button = fields.find((n) => n.tagName === 'BUTTON');
      button.dispatch('click', {target: button});
    }
    async function dismiss(app) {
      await new Promise((resolve) => setImmediate(resolve));
      const current = app.document.getElementById('_question-modal');
      assert.ok(current);
      current.dispatch('click', {target: current});
    }
    for (const mode of ['ordinary', 'ok', 'cancel', 'error', 'again', 'dismiss', 'edit']) {
      const calls = [];
      const responses = [];
      let answerReceived;
      const received = new Promise((resolve) => { answerReceived = resolve; });
      let releaseAnswer;
      const app = runtime(async (url, options) => {
        const body = new URLSearchParams(options.body.toString());
        calls.push(body);
        const result = await fetch(base + url, {...options, body});
        const data = await result.json();
        responses.push(data);
        if (mode === 'edit' && body.get('_question_answer')) {
          answerReceived();
          await new Promise((resolve) => { releaseAnswer = resolve; });
        }
        return response(data, result.ok, result.status);
      }, cfg);
      const opened = [];
      const waiters = [];
      const append = app.document.body.appendChild.bind(app.document.body);
      app.document.body.appendChild = (child) => {
        append(child);
        if (child.id === '_question-modal') {
          if (waiters.length) waiters.shift()(child);
          else opened.push(child);
        }
      };
      const nextModal = () => opened.length ? Promise.resolve(opened.shift()) : new Promise((resolve) => waiters.push(resolve));
      let lastEvent;
      const fire = app.context.obFire;
      app.context.obFire = (...args) => { lastEvent = fire(...args); return lastEvent; };
      app.form.values.set('_question_fields', 'бизнес-значение');
      app.form.values.set('Режим', mode);
      vm.runInNewContext(modal, app.context, {filename: 'question-modal.js'});
      if (mode === 'ordinary') {
        await app.context.obFire('', 'ПриОткрытии');
        await nextModal();
        await answer(app);
        await lastEvent;
        assert.ok(app.applied.some(([kind, text]) => kind === 'flash' && text === 'Ответ=Да;дежурный;строка 1\nстрока 2'));
        assert.equal(calls.length, 2, 'ordinary Answer must be sent once');
        assert.equal(formEventName({options: {body: calls[1]}}), 'Ответ');
      } else {
        let settled = false;
        const pending = app.context.obManagedBeforePost().then((allowed) => { settled = true; return allowed; });
        await nextModal();
        assert.equal(calls.length, 1);
        assert.equal(settled, false, 'question must not authorize posting');
        if (mode === 'dismiss') {
          await dismiss(app);
          assert.equal(await pending, false);
          assert.equal(calls.length, 1, 'backdrop must not send Answer');
          continue;
        }
        await answer(app);
        if (mode === 'edit') {
          await received;
          app.form.values.set('Наименование', 'новый ввод');
          app.context.obSetManagedFormDirty(true);
          releaseAnswer();
        }
        if (mode === 'again') {
          await nextModal();
          assert.equal(settled, false, 'new question must not authorize posting');
          await dismiss(app);
        }
        assert.equal(await pending, mode === 'ok', JSON.stringify({mode, responses, applied: app.applied}));
        assert.equal(calls.length, 2, 'callback must not send a parallel Answer');
        assert.equal(calls[1].get('_event'), 'ПередПроведением');
        if (mode !== 'error') assert.ok(app.applied.some(([kind, text]) => kind === 'flash' && text === 'ПередПроведением=Да;дежурный;строка 1\nстрока 2'));
      }
      assert.equal(calls[1].get('_element'), '');
      assert.equal(calls[1].get('_question_answer'), 'Да');
      assert.deepEqual(JSON.parse(calls[1].get(transport)), {Кому: 'дежурный', Комментарий: 'строка 1\nстрока 2'});
      assert.equal(calls[1].get('_question_fields'), 'бизнес-значение');
      if (mode !== 'error') assert.ok(app.applied.some(([kind, text]) => kind === 'flash' && text === 'Реквизит=бизнес-значение'));
    }
  });
}

test('BeforeClose question: answer repeats close with the answer, dismiss keeps the form open', async () => {
  const bodies = [];
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    bodies.push(body);
    const intentId = closeIntent(options);
    const answer = body.get('_question_answer');
    if (!answer) {
      return response({
        ok: true, close: {intentId, allowed: false, saved: false},
        question: {text: 'Заявок не найдено. Вернуться к звонку?', variants: ['Вернуться к звонку', 'Закрыть']},
      });
    }
    return response({ok: true, close: {intentId, allowed: answer === 'Закрыть', saved: false}});
  });
  let asked = null;
  app.context.obOpenQuestion = (payload, elementName, handlers) => { asked = {payload, handlers}; };
  const settle = async () => { for (let i = 0; i < 20 && !asked; i++) await new Promise((r) => setTimeout(r, 0)); };

  const pending = app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  await settle();
  assert.ok(asked, 'question from BeforeClose was not shown');
  assert.equal(asked.payload.text, 'Заявок не найдено. Вернуться к звонку?');
  asked.handlers.onAnswer('Закрыть', {_question_answer: 'Закрыть'});
  const decision = await pending;
  assert.equal(decision.allowed, true);
  assert.equal(bodies.length, 2, 'answer must repeat the close request');
  assert.equal(bodies[0].get('_question_answer'), null);
  assert.equal(bodies[1].get('_question_answer'), 'Закрыть');
  assert.equal(bodies[1].closeMode, 'discard');
  assert.equal(bodies[1].closeReason, 'close');
  assert.notEqual(bodies[1].closeIntent, bodies[0].closeIntent, 'the repeat is a new close intent');

  asked = null;
  const dismissed = app.context.obRequestFormClose({reason: 'close', mode: 'discard'});
  await settle();
  assert.ok(asked);
  asked.handlers.onDismiss();
  const kept = await dismissed;
  assert.equal(kept.allowed, false);
  assert.equal(bodies.length, 3, 'dismissing the question must not repeat the close');
});

function mountQuestionModal(app) {
  const ui = fs.readFileSync('static/ui.js', 'utf8');
  const begin = ui.indexOf('// BEGIN onebase-question-modal');
  const end = ui.indexOf('// END onebase-question-modal', begin);
  assert.ok(begin >= 0 && end > begin);
  vm.runInNewContext(ui.slice(begin, end), app.context, {filename: 'question-modal.js'});
}

function questionNodes(root) {
  return [root, ...(root.children || []).flatMap(questionNodes)];
}

async function closeQuestion(app) {
  for (let i = 0; i < 500 && !app.document.getElementById('_question-modal'); i++) {
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  assert.ok(app.document.getElementById('_question-modal'), JSON.stringify(app.applied));
  return app.document.getElementById('_question-modal');
}

for (const action of ['close', 'submit', 'event', 'escape']) {
  test('BeforeClose question owns pending operation: ' + action, async () => {
    const calls = [];
    const app = runtime(async (url, options) => {
      calls.push(url);
      return response({ok: true, close: {intentId: closeIntent(options), allowed: false, saved: false},
        question: {text: 'Закрыть?', variants: ['Да']}});
    });
    mountQuestionModal(app);
    const pending = app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
    const modal = await closeQuestion(app);
    let concurrent;
    if (action === 'close') concurrent = app.context.obRequestFormClose({reason: 'cross', mode: 'discard'});
    if (action === 'submit') assert.equal(dispatchSubmit(app).defaultPrevented, true);
    if (action === 'event') await app.context.obFire('Кнопка', 'Нажатие');
    if (action === 'escape') app.document.dispatch('keydown', {key: 'Escape',
      preventDefault() {}, stopImmediatePropagation() { this.immediatePropagationStopped = true; }});
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(calls.length, 1, 'another request raced the question');
    if (concurrent) assert.equal(concurrent, pending, 'callers must share the pending decision');
    if (action === 'escape') assert.equal(app.document.getElementById('_question-modal'), null);
    else modal.dispatch('click', {target: modal});
    assert.equal((await pending).allowed, false);
    // Dismissal must release ownership so a later explicit action can run.
    await app.context.obFire('Кнопка', 'Нажатие');
    assert.equal(calls.length, 2);
  });
}

for (const mode of ['save', 'post', 'save_and_select']) {
  test('BeforeClose question preserves one save: ' + mode, async () => {
    const bodies = [];
    const app = runtime(async (url, options) => {
      const body = capturedCloseBody(options);
      bodies.push(body);
      const saved = closeMode(options) !== 'discard';
      return response({ok: true, dirty: false, savedId: saved ? 'saved-once' : '', savedLabel: saved ? 'Запись' : '',
        version: saved ? bodies.length : 0,
        close: {intentId: closeIntent(options), allowed: !!body.get('_question_answer'), saved,
          formUrl: saved ? '/ui/catalog/Тест/saved-once' : ''},
        question: body.get('_question_answer') ? null : {text: 'Закрыть?', variants: ['Да']}});
    });
    mountQuestionModal(app);
    const pending = app.context.obRequestFormClose({reason: 'ok', mode});
    const modal = await closeQuestion(app);
    const button = questionNodes(modal).find((node) => node.tagName === 'BUTTON');
    button.dispatch('click', {target: button});
    const decision = await pending;
    assert.deepEqual(bodies.map((body) => body.closeMode), [mode, 'discard']);
    assert.equal(decision.allowed, true);
    assert.equal(decision.saved, true);
    assert.equal(decision.mode, mode);
    assert.equal(decision.savedId, 'saved-once');
    assert.equal(decision.savedLabel, 'Запись');
    assert.equal(decision.formUrl, '/ui/catalog/Тест/saved-once');
  });
}

test('BeforeClose question saves fresh input and unsaved hook state', async () => {
  for (const changed of ['input', 'hook', 'grid']) {
    const bodies = [];
    const app = runtime(async (url, options) => {
      const body = capturedCloseBody(options);
      bodies.push(body);
      return response({ok: true, dirty: changed === 'hook', savedId: 'saved-once', version: bodies.length,
        close: {intentId: closeIntent(options), allowed: !!body.get('_question_answer'), saved: true},
        question: body.get('_question_answer') ? null : {text: 'Закрыть?', variants: ['Да']}});
    });
    mountQuestionModal(app);
    const pending = app.context.obRequestFormClose({reason: 'ok', mode: 'save'});
    const modal = await closeQuestion(app);
    if (changed === 'input') app.form.values.set('Наименование', 'новый ввод');
    if (changed === 'grid') app.context.obGridSync = () => { app.form.values.set('tp.Товары.0.Количество', '2'); return true; };
    const button = questionNodes(modal).find((node) => node.tagName === 'BUTTON');
    button.dispatch('click', {target: button});
    assert.equal((await pending).allowed, true);
    assert.deepEqual(bodies.map((body) => body.closeMode), ['save', 'save'], changed);
    if (changed === 'input') assert.equal(bodies[1].get('Наименование'), 'новый ввод');
    if (changed === 'grid') assert.equal(bodies[1].get('tp.Товары.0.Количество'), '2');
  }
});

if (process.env.ONEBASE_CLOSE_QUESTION_HTTP_URL) {
  test('BeforeClose question saves once through mounted HTTP', {timeout: 30000}, async () => {
    const base = process.env.ONEBASE_CLOSE_QUESTION_HTTP_URL;
    const page = await fetch(base + '/ui/document/ЗакрытиеСВопросом/new');
    assert.equal(page.status, 200);
    const html = await page.text();
    const match = html.match(/<script type="application\/json" id="ob-managed-config">([^]*?)<\/script>/);
    assert.ok(match);
    const cfg = JSON.parse(match[1]);
    const cases = ['unchanged', 'first-read', 'second-read'].flatMap((scenario) =>
      ['save', 'post', 'save_and_select'].map((mode) => [scenario, mode]));
    for (const [scenario, mode] of cases) {
      const bodies = [], replies = [];
      const app = runtime(async (url, options) => {
        bodies.push(capturedCloseBody(options));
        const result = await fetch(base + url, options);
        const data = await result.json();
        replies.push(data);
        return response(data, result.ok, result.status);
      }, cfg, false, true);
      app.context.crypto = {randomUUID: require('node:crypto').randomUUID};
      if (mode === 'save_and_select') app.form.values.set('_popup', '1');
      // The harness's hidden controls must participate in real FormData just
      // as they do in a browser, including the optimistic version after save.
      app.context.FormData = class extends FakeFormData {
        constructor(form) {
          super(form);
          if (form && app.idInput.value) this.set('_id', app.idInput.value);
          if (form && app.versionInput.value) this.set('_version', app.versionInput.value);
        }
      };
      mountQuestionModal(app);
      const pending = app.context.obRequestFormClose({reason: 'ok', mode});
      const modal = await closeQuestion(app);
      assert.equal(replies[0].close.saved, true, JSON.stringify(replies));
      assert.equal(replies[0].version, 1);
      assert.equal(replies[0].dirty, false);
      let reads = 0;
      let edited = false;
      if (scenario !== 'unchanged') {
        const editOnRead = scenario === 'first-read' ? 1 : 2;
        const state = {get pending() {
          const read = ++reads;
          return Promise.resolve().then(() => {
            if (read === editOnRead) {
              edited = true;
              app.form.values.set('Наименование', 'Новая правка во время чтения файла');
              app.context.obSetManagedFormDirty(true);
            }
          });
        }};
        const helper = {_obFileReadState: state, getAttribute() { return null; }};
        const query = app.form.querySelectorAll.bind(app.form);
        app.form.querySelectorAll = (selector) => selector === '[data-ob-file-content-for]' ? [helper] : query(selector);
      }
      const button = questionNodes(modal).find((node) => node.textContent === 'Закрыть — ошиблись номером');
      assert.ok(button);
      button.dispatch('click', {target: button});
      const decision = await pending;
      if (scenario !== 'unchanged') {
        assert.equal(edited, true, 'the concurrent input must actually occur');
        assert.equal(app.form.values.get('Наименование'), 'Новая правка во время чтения файла');
        assert.ok(!decision.allowed || replies[1].close.saved === true,
          'new input must be saved or keep the form open: ' + JSON.stringify(replies));
        if (replies[1].close.saved) {
          assert.equal(bodies[1].closeMode, mode);
          assert.equal(bodies[1].get('Наименование'), 'Новая правка во время чтения файла');
          assert.equal(replies[1].version, 2);
        } else {
          assert.equal(decision.allowed, false);
          assert.equal(app.context._obFormDirty, true);
        }
        continue;
      }
      assert.equal(decision.allowed, true, JSON.stringify(replies));
      assert.equal(decision.saved, true);
      assert.equal(decision.savedId, replies[0].savedId);
      assert.equal(decision.mode, mode);
      assert.equal(replies[1].close.saved, false, 'answer repeated the save pipeline');
      assert.deepEqual(bodies.map((body) => body.closeMode), [mode, 'discard']);
      assert.equal(bodies[1].get('_id'), replies[0].savedId);
      assert.equal(bodies[1].get('_version'), '1');
      assert.equal(app.versionInput.value, '1');
    }
  });
}

test('BeforeClose question recovers a lost answer without losing saved picker identity', async () => {
  const bodies = [];
  const app = runtime(async (url, options) => {
    const body = capturedCloseBody(options);
    bodies.push(body);
    if (bodies.length === 2) throw Error('answer response lost');
    return response({ok: true, dirty: false, savedId: bodies.length === 1 ? 'saved-picker' : '',
      savedLabel: bodies.length === 1 ? 'Запись' : '', version: bodies.length === 1 ? 1 : 0,
      close: {intentId: closeIntent(options), allowed: bodies.length > 1, saved: bodies.length === 1,
        formUrl: bodies.length === 1 ? '/ui/catalog/Тест/saved-picker' : ''},
      question: bodies.length === 1 ? {text: 'Закрыть?', variants: ['Да']} : null});
  });
  mountQuestionModal(app);
  const pending = app.context.obRequestFormClose({reason: 'ok', mode: 'save_and_select'});
  const modal = await closeQuestion(app);
  const button = questionNodes(modal).find((node) => node.tagName === 'BUTTON');
  button.dispatch('click', {target: button});
  assert.equal((await pending).allowed, false);
  const posted = [];
  app.context.obManagedPostRefSaved = (decision) => posted.push(decision);
  app.context.location.search = '?_popup=1';
  assert.equal(dispatchSubmit(app).defaultPrevented, true);
  await waitFor(() => posted.length);
  assert.equal(posted[0].allowed, true);
  assert.equal(posted[0].saved, true);
  assert.equal(posted[0].savedId, 'saved-picker');
  assert.equal(posted[0].savedLabel, 'Запись');
  assert.equal(posted[0].formUrl, '/ui/catalog/Тест/saved-picker');
  assert.deepEqual(bodies.map((body) => body.closeMode), ['save_and_select', 'discard', 'discard']);
  assert.equal(bodies[2].closeIntent, bodies[1].closeIntent, 'unknown answer must reuse its own intent');
});
