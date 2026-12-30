// Окно подбора ссылки (openRefPicker): поздний отказ поиска (422) старого
// запроса не стирает результат нового. Без AbortController старый запрос не
// отменяется: его тело ошибки дочитывается уже после свежего ответа, и раньше
// ветка 422 очищала список и писала «Search unavailable» до проверки
// актуальности. Исполняется настоящий loadServer из ui.js (срез), окружение —
// подставное: fetch с ручным ответом, поле и диалог.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');

const source = fs.readFileSync('static/ui.js', 'utf8');
const start = source.indexOf('  var pickerRequests = Object.create(null);');
const end = source.indexOf('  window._rpTarget = sel;', start);
assert.ok(start >= 0 && end > start, 'срез loadServer не найден');

function runtime({snapshot = null, pickerView = '', controller = undefined} = {}) {
  const requests = [];
  const fetch = (url, options) => new Promise((resolve) => requests.push({url, options, resolve}));
  const state = {rendered: [], tree: [], status: {textContent: ''}, snapshot};
  const sel = {value: '', form: {}, getAttribute() { return null; }};
  const env = {
    state,
    refEntity: 'Улицы',
    pickerView,
    paintPickerView() {},
    window: {fetch, AbortController: controller},
    fetch,
    sel,
    modal: {},
    status: state.status,
    renderLocal() { state.rendered.push('local'); },
    renderItems(items) { state.rendered.push(items.map((i) => i.label)); },
    list: {set innerHTML(value) { if (!value) state.tree = []; }},
    rpReveal() {},
    rpActiveId() { return ''; },
    rpApplyPreviewLayout() {},
    rpPaintPreview() {},
    obRefChoiceSnapshot() { return state.snapshot; },
    obRefChoiceQuery() { return ''; },
    obRefFilterParam() { return ''; },
    // Есть не во всех сборках (отметка помеченных, #2365); лишний параметр
    // фабрики безвреден.
    obRefMarkedParam() { return ''; },
    obRefFilterValues() { return {}; },
    obRefSourceValue() { return ''; },
    obChoiceSelectIsLive() { return true; },
  };
  const names = Object.keys(env);
  const factory = new Function(...names,
    'var rpPreviewField = "", rpActive = -1, pickerBranches = {}, pickerExpanded = {};\n' +
    'function renderPickerTree() {\n' +
    '  state.tree = Object.fromEntries(Object.entries(pickerBranches).map(([id, branch]) => [id, branch.rows.map(row => row.label)]));\n' +
    '}\n' + source.slice(start, end) + '\nreturn {loadServer, resetPickerResults};');
  const {loadServer, resetPickerResults} = factory(...names.map((n) => env[n]));
  async function respond(index, status, data) {
    requests[index].resolve({ok: status === 200, status, json: async () => data});
    for (let i = 0; i < 5; i++) await new Promise((r) => setImmediate(r));
  }
  return {loadServer, resetPickerResults, requests, state, respond};
}

test('поздний 422 старого запроса не стирает новый результат', async () => {
  const r = runtime();
  r.loadServer('стар');
  r.loadServer('новая');
  assert.equal(r.requests.length, 2);
  await r.respond(1, 200, {items: [{id: 'n1', _label: 'New result'}], total: 1});
  assert.deepEqual(r.state.rendered, [['New result']]);
  assert.equal(r.state.status.textContent, '');
  await r.respond(0, 422, {error: 'Search unavailable', items: []});
  assert.deepEqual(r.state.rendered, [['New result']], 'поздний 422 перерисовал список');
  assert.equal(r.state.status.textContent, '', 'поздний 422 сменил статус');
});

test('поздний 422 после смены контекста выбора тоже игнорируется', async () => {
  const r = runtime({snapshot: {query: '&ctx=a', fingerprint: 'A'}});
  r.loadServer('стар');
  r.state.snapshot = {query: '&ctx=b', fingerprint: 'B'};
  await r.respond(0, 422, {error: 'Search unavailable', items: []});
  assert.deepEqual(r.state.rendered, [], 'отказ для прежнего контекста перерисовал список');
  assert.equal(r.state.status.textContent, 'Загрузка...');
});

test('актуальный 422 по-прежнему показывает отказ функции поиска', async () => {
  const r = runtime();
  r.loadServer('стар');
  await r.respond(0, 422, {error: 'Search unavailable', items: []});
  assert.deepEqual(r.state.rendered, [[]]);
  assert.equal(r.state.status.textContent, 'Search unavailable');
});

function treePage(id, label) {
  return {items: [{id, _label: label}], picker_hierarchy: true, picker_tree: {[id]: {pick: true}}};
}

test('две папки загружаются независимо, включая поздний ответ первой', async () => {
  const r = runtime({pickerView: 'tree', controller: AbortController});
  r.loadServer('', 'first');
  r.loadServer('', 'second');
  assert.equal(r.requests[0].options.signal.aborted, false);
  await r.respond(1, 200, treePage('2', 'Вторая'));
  await r.respond(0, 200, treePage('1', 'Первая'));
  assert.deepEqual(r.state.tree, {first: ['Первая'], second: ['Вторая']});
});

test('смена отбора сбрасывает сохранённые ветви и отклоняет старые ответы', async () => {
  const r = runtime({pickerView: 'tree', snapshot: {query: '&ctx=a', fingerprint: 'A'}});
  r.loadServer('', 'folder');
  await r.respond(0, 200, treePage('1', 'Старый элемент'));
  r.loadServer('', 'pending');
  r.state.snapshot = {query: '&ctx=b', fingerprint: 'B'};
  r.resetPickerResults();
  assert.deepEqual(r.state.tree, []);
  r.loadServer('');
  await r.respond(2, 200, treePage('folder', 'Та же папка'));
  await r.respond(1, 200, treePage('2', 'Поздний старый ответ'));
  assert.deepEqual(r.state.tree, {'': ['Та же папка']});
  r.loadServer('', 'folder');
  assert.match(r.requests[3].url, /ctx=b/);
  await r.respond(3, 200, treePage('3', 'Новый элемент'));
  assert.deepEqual(r.state.tree, {'': ['Та же папка'], folder: ['Новый элемент']});
});
