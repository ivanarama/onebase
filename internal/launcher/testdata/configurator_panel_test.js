'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync('static/configurator.js', 'utf8');
function section(start, end) {
  const a = source.indexOf(start), b = source.indexOf(end, a);
  assert.ok(a >= 0 && b > a);
  return source.slice(a, b);
}

function classes(...names) {
  const set = new Set(names);
  return {add: n => set.add(n), remove: n => set.delete(n), contains: n => set.has(n)};
}
const items = ['e-A', 'e-B', 'e-C', 'e-D'].map(id => ({dataset: {id}, classList: classes()}));
const panels = new Map();
const retry = {}, loading = {dataset: {error: 'Error', loading: 'Loading'}};
const status = {querySelector: s => s === 'button' ? retry : loading};
const requests = [], posts = [], redirects = [];
let submit;
const document = {
  getElementById: id => id === 'cfg-panel-status' ? status : panels.get(id),
  querySelectorAll: s => s === '.cfg-item' ? items : [...panels.values()],
  querySelector: s => {
    assert.equal(s, '.cfg-right');
    return {appendChild: panel => panels.set(panel.id, panel)};
  },
  addEventListener(type, fn) { if (type === 'submit') submit = fn; },
  createElement(tag) {
    assert.equal(tag, 'template');
    return {set innerHTML(html) {
      const id = html.match(/id="([^"]+)"/)[1];
      const panel = {id, dataset: {}, classList: classes('cfg-panel'),
        querySelector: () => null, querySelectorAll: () => [], input: {value: ''}};
      panel.form = {tagName: 'FORM', closest: () => panel, querySelector: () => null,
        querySelectorAll: () => [], getAttribute: () => '/bases/test/configurator/fields',
        input: panel.input};
      this.content = {childNodes: [panel], firstElementChild: panel, querySelector: () => null};
    }};
  }
};
const env = {document, URL, URLSearchParams,
  window: {__cfg: {baseId: 'test'}, location: {href: 'http://localhost/', assign: u => redirects.push(u)}},
  FormData: class { constructor(form) { return [['field.0.name', form.input.value]]; } },
  cfgToast() {}, cfgMarkDirtyStar() {},
  fetch(url, opts) {
    if (opts) {
      posts.push({url, opts});
      return Promise.resolve({json: async () => ({ok: true})});
    }
    return new Promise(resolve => requests.push((id, extra) => resolve({
      url, status: 200, headers: {get: () => 'text/html; charset=utf-8'},
      text: async () => '<div class="cfg-panel" id="' + id + '"></div>', ...extra
    })));
  }
};
vm.runInNewContext(section('var cfgPendingPanels', '// Context menu for tree items') +
  section('function cfgIsAjaxForm', 'function cfgSaveActive') +
  section('// Глобальный перехват сабмита', '// ── Перемещение объектов'), env);

async function run() {
  const click = i => env.selItem(items[i]);
  const a = click(0), again = click(0), b = click(1);
  assert.equal(requests.length, 2);
  assert.ok(items[1].classList.contains('sel'));
  requests[1]('e-B');
  await b;
  requests[0]('e-A');
  await Promise.all([a, again]);
  const A = panels.get('e-A');
  assert.ok(!A.classList.contains('active') && panels.get('e-B').classList.contains('active'));
  click(0);
  A.input.value = 'edited';
  click(1);
  click(0);
  assert.equal(requests.length, 2);
  assert.ok(A.classList.contains('active'));
  assert.equal(panels.get('e-A').input.value, 'edited');
  let prevented = false;
  submit({target: A.form, preventDefault() { prevented = true; }});
  assert.ok(prevented);
  assert.equal(posts[0].opts.headers['X-Onebase-Ajax'], '1');
  assert.equal(posts[0].opts.body, 'field.0.name=edited');

  const c = click(2);
  requests[2]('e-Wrong');
  await c;
  assert.ok(!retry.hidden && !panels.has('e-Wrong'));
  retry.onclick();
  requests[3]('e-C');
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(panels.get('e-C').classList.contains('active'));
  const d = click(3);
  requests[4]('e-D', {redirected: true});
  await d;
  assert.deepEqual(redirects, ['/bases/test/configurator/login']);
  assert.ok(!panels.has('e-D'));
}
run().catch(err => { console.error(err); process.exitCode = 1; });
