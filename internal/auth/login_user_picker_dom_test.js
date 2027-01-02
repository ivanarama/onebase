'use strict';
const assert = require('node:assert/strict');
const vm = require('node:vm');
const fixture = JSON.parse(require('node:fs').readFileSync(0, 'utf8'));

function page() {
  const elements = fixture.elements.map(spec => ({
    id: spec.attrs.id,
    attrs: {...spec.attrs}, value: spec.attrs.value || '', hidden: 'hidden' in spec.attrs,
    handlers: {}, classList: {add() {}, remove() {}},
    getAttribute(name) { return this.attrs[name] ?? null; },
    setAttribute(name, value) { this.attrs[name] = value; },
    removeAttribute(name) { delete this.attrs[name]; },
    addEventListener(type, callback) { (this.handlers[type] ||= []).push(callback); },
    scrollIntoView() {}, focus() {},
    closest(selector) { assert.equal(selector, 'li[data-login]'); return this; },
    fire(type, properties = {}) {
      const event = {target: this, preventDefault() { this.defaultPrevented = true; }, ...properties};
      for (const handler of this.handlers[type] || []) handler(event);
      return event;
    }
  }));
  const byID = Object.fromEntries(elements.filter(e => e.attrs.id).map(e => [e.attrs.id, e]));
  const input = byID['ob-login'], list = byID['ob-users'], password = byID['ob-password'];
  const rows = elements.filter(e => 'data-login' in e.attrs);
  assert.equal(rows.length, 3, 'users come from LoginPage');
  list.querySelectorAll = selector => { assert.equal(selector, 'li[data-login]'); return rows; };
  const timers = new Map();
  let nextID = 0;
  vm.runInNewContext(fixture.script, {
    document: {getElementById: id => byID[id] || null},
    setTimeout(callback) { timers.set(++nextID, callback); return nextID; },
    clearTimeout(id) { timers.delete(id); }
  });
  return {input, list, password, toggle: byID['ob-users-toggle'], rows,
    flush() { for (const [id, callback] of timers) { timers.delete(id); callback(); } },
    visible() { return list.hidden ? [] : rows.filter(r => !r.hidden).map(r => r.attrs['data-login']); },
    autofill() {
      input.value = 'admin'; password.value = 'saved-admin-password';
      input.fire('beforeinput', {inputType: 'insertReplacementText', data: null});
      input.fire('input', {inputType: 'insertReplacementText', data: null});
    }
  };
}

for (const method of ['cut', 'paste', 'drop', 'insertText', 'deleteContentBackward', 'historyUndo', 'composition', 'beforeinput']) {
  const p = page(); p.autofill();
  const types = {cut: 'deleteByCut', paste: 'insertFromPaste', drop: 'insertFromDrop', composition: 'insertCompositionText', beforeinput: 'insertFromPaste'};
  const inputType = types[method] || method;
  if (['cut', 'paste', 'drop'].includes(method)) p.input.fire(method);
  if (method === 'composition') p.input.fire('compositionstart');
  p.input.fire('beforeinput', {inputType, data: 'olga', isComposing: method === 'composition'});
  p.input.value = method === 'cut' ? '' : 'olga';
  p.input.fire('input', method === 'beforeinput' ? {} : {inputType, data: 'olga', isComposing: method === 'composition'});
  assert.equal(p.password.value, '', method + ' without keydown clears the previous password');
  assert.ok(p.visible().includes(method === 'cut' ? 'admin' : 'olga'), method + ' opens matching users');
  if (method === 'composition') p.input.fire('compositionend');
}
for (const key of ['ArrowDown', 'ArrowUp', 'toggle']) {
  const p = page(); p.autofill();
  assert.equal(p.password.value, 'saved-admin-password', 'autofill preserves the password');
  assert.equal(p.list.hidden, true, 'autofill does not open a filtered list');
  if (key === 'toggle') p.toggle.fire('mousedown'); else p.input.fire('keydown', {key});
  assert.equal(p.visible().length, 3, key + ' first opens every user after autofill');
  assert.equal(p.input.getAttribute('aria-expanded'), 'true');
}
{
  const p = page(); p.autofill();
  p.input.fire('input');
  assert.equal(p.password.value, 'saved-admin-password', 'unclassified autofill preserves the password');
  p.input.fire('keydown', {key: 'x'}); // A key with no edit must not taint later autofill.
  p.input.value = 'ivan'; p.input.fire('input', {inputType: 'insertText', data: null});
  assert.equal(p.password.value, 'saved-admin-password');
  assert.equal(p.list.hidden, true);
  p.input.fire('paste'); p.flush(); // A cancelled paste must not taint later autofill either.
  p.input.value = 'olga'; p.input.fire('input');
  assert.equal(p.password.value, 'saved-admin-password');
}
{
  const p = page(); p.autofill();
  p.input.fire('beforeinput', {inputType: 'insertText', data: 'o'});
  p.input.value = 'olga'; p.input.fire('input', {inputType: 'insertText', data: 'o'});
  assert.deepEqual(p.visible(), ['olga'], 'manual typing filters');
  p.password.value = 'olga-password';
  p.input.fire('input', {inputType: 'insertText', data: ''});
  assert.equal(p.password.value, 'olga-password', 'same login preserves password');
  p.input.fire('keydown', {key: 'Escape'});
  assert.equal(p.list.hidden, true);
  p.toggle.fire('mousedown');
  const row = p.rows.find(r => r.attrs['data-login'] === 'ivan');
  p.list.fire('mousedown', {target: row});
  assert.equal(p.input.value, 'ivan'); assert.equal(p.password.value, ''); assert.equal(p.list.hidden, true);
}
for (const event of ['cut', 'beforeinput', 'compositionstart']) {
  const p = page();
  // Some password managers set values without an input event.
  p.input.value = 'admin'; p.password.value = 'saved-admin-password';
  p.input.fire(event, event === 'beforeinput' ? {inputType: 'deleteContentBackward'} : {});
  p.input.value = ''; p.input.fire('input');
  assert.equal(p.password.value, '', event + ' snapshots silent autofill before editing');
}
{
  const p = page(); p.autofill();
  p.input.fire('blur');
  p.toggle.fire('mousedown');
  p.flush();
  assert.equal(p.visible().length, 3, 'old blur must not close the reopened list');
  assert.equal(p.password.value, 'saved-admin-password');
  p.input.fire('blur');
  p.input.fire('focus');
  p.flush();
  assert.equal(p.input.getAttribute('aria-expanded'), 'true', 'focus cancels pending close');
  p.input.fire('blur');
  assert.equal(p.list.hidden, false, 'blur defers closing');
  p.flush();
  assert.equal(p.list.hidden, true);
  assert.equal(p.input.getAttribute('aria-expanded'), 'false');
}
{
  const p = page(); p.autofill();
  p.toggle.fire('mousedown');
  p.list.fire('mousedown', {target: p.rows.find(r => r.attrs['data-login'] === 'ivan')});
  p.input.fire('blur'); // choose moves focus to the password field.
  p.toggle.fire('mousedown');
  p.flush();
  assert.equal(p.visible().length, 3);
  p.input.fire('keydown', {key: 'Tab'});
  assert.equal(p.list.hidden, true);
}
{
  const p = page();
  const key = key => p.input.fire('keydown', {key});
  const type = value => {
    p.input.value = value;
    p.input.fire('input', {inputType: 'insertText', data: value});
  };
  const active = row => {
    assert.equal(p.input.getAttribute('aria-activedescendant'), row ? row.id : null);
    if (row) {
      assert.ok(!p.list.hidden && !row.hidden);
      assert.equal(row.getAttribute('aria-selected'), 'true');
    }
  };
  assert.equal(p.input.getAttribute('aria-controls'), p.list.id);
  assert.equal(new Set(p.rows.map(row => row.id)).size, p.rows.length);
  for (const row of p.rows) assert.match(row.id, /^ob-user-\d+$/);
  active(null);
  key('ArrowDown'); active(p.rows[0]);
  key('ArrowDown'); active(p.rows[1]);
  key('ArrowUp'); active(p.rows[0]);
  const olga = p.rows.find(row => row.attrs['data-login'] === 'olga');
  type('olg'); active(null);
  key('ArrowDown'); active(olga);
  type('missing'); active(null);
  assert.ok(p.list.hidden);
  type('olga'); active(olga);
  key('Escape'); active(null);
  for (const action of ['Tab', 'blur', 'toggle', 'Enter', 'mouse']) {
    p.toggle.fire('mousedown'); active(olga);
    if (action === 'blur') { p.input.fire('blur'); p.flush(); }
    else if (action === 'toggle') p.toggle.fire('mousedown');
    else if (action === 'mouse') p.list.fire('mousedown', {target: olga});
    else key(action);
    assert.ok(p.list.hidden);
    active(null);
  }
}
console.log('LoginPage DOM event regressions passed');
