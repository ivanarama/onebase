const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');
const vm = require('node:vm');

const ui = fs.readFileSync('static/ui.js', 'utf8');
const managed = fs.readFileSync('static/managed.js', 'utf8');
function slice(src, from, to) {
  const start = src.indexOf(from);
  const end = src.indexOf(to, start + from.length);
  if (start < 0 || end < 0) throw new Error('block is absent: ' + from);
  return src.slice(start, end);
}

// Реальные делегаты списка, обычной и управляемой формы на document. Все
// ловят щелчок по 🔍; до правки один щелчок открывал окно выбора дважды, и
// второе открытие отменяло запрос первого.
function runtime() {
  const handlers = [];
  const fields = { 'ref-Дом': { id: 'ref-Дом' } };
  const document = {
    addEventListener(type, fn) { if (type === 'click') handlers.push(fn); },
    querySelectorAll() { return []; },
    getElementById(id) { return fields[id] || null; },
  };
  const opened = [];
  const sandbox = {
    window: {}, document, console,
    openRefPicker(target) { opened.push(target); },
    open(url, target) { opened.push([url, target]); },
    obReady() {},
  };
  sandbox.window = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(slice(ui, '// BEGIN onebase-ref-picker-claim', '// END onebase-ref-picker-claim'), sandbox);
  vm.runInContext(slice(ui, 'function obInitListDelegates() {', '\nfunction ') + '\nobInitListDelegates();', sandbox);
  vm.runInContext(slice(ui, 'function obInitFormDelegates() {', '\nfunction ') + '\nobInitFormDelegates();', sandbox);
  vm.runInContext(slice(ui, 'function obClosestSelect(', '\nfunction '), sandbox);
  vm.runInContext(slice(ui, 'function openRefCurrent(', '\nfunction '), sandbox);
  vm.runInContext(slice(managed, 'function obManagedClosestSelect(', '\nfunction '), sandbox);
  vm.runInContext(slice(managed, 'function obManagedInitDelegates()', 'obManagedReady(obManagedInitDelegates)') + '\nobManagedInitDelegates();', sandbox);
  return { handlers, opened };
}


function click(attr, value) {
  const select = {
    value: '42',
    getAttribute(key) { return key === 'data-ref-entity' ? 'Items' : null; },
  };
  const button = {
    getAttribute(key) { return key === attr ? value : null; },
    hasAttribute(key) { return key === attr; },
    parentElement: { querySelector(selector) { return selector === 'select' ? select : null; } },
  };
  const target = {
    closest(selector) { return selector.split(',').includes('[' + attr + ']') ? button : null; },
  };
  return { target, preventDefault() {}, stopPropagation() {} };
}

for (const [name, attr, value] of [
  ['подбор по id', 'data-ob-ref-picker', 'ref-Дом'],
  ['подбор по ближайшему полю', 'data-ob-ref-picker', 'closest'],
  ['открытие карточки', 'data-ob-ref-current', 'closest'],
]) {
  test(name + ': одно открытие на щелчок при загруженных ui.js и managed.js', () => {
    const { handlers, opened } = runtime();
    assert.ok(handlers.length >= 3);
    for (let i = 1; i <= 2; i++) {
      const ev = click(attr, value);
      for (const handler of handlers) handler(ev);
      assert.equal(opened.length, i);
      if (attr === 'data-ob-ref-current') {
        assert.deepEqual(opened[i - 1], ['/ui/_ref-open/Items/42', '_blank']);
      } else {
        assert.equal(typeof opened[i - 1], 'object');
      }
    }
  });
}
