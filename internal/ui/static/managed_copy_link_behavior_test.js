'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');
const vm = require('node:vm');

const js = fs.readFileSync('static/managed.js', 'utf8');
const start = js.indexOf('function obManagedCopyOnHTTP(');
const end = js.indexOf('obManagedReady(obManagedInitDelegates);', start);
assert.ok(start >= 0 && end > start);

async function click({dirty = false, value = 'А 42', visible = true, mode = 'https'} = {}) {
  const listeners = new Map();
  const calls = [];
  const doc = {
    addEventListener: (name, fn) => listeners.set(name, fn),
    removeEventListener: name => listeners.delete(name),
    execCommand(op) {
      assert.equal(op, 'copy');
      listeners.get('copy')({preventDefault() {}, clipboardData: {
        setData(type, url) { calls.push([type, url]); }
      }});
      return true;
    }
  };
  const field = {name: 'Код', value, matches: () => true, getClientRects: () => visible ? [{}] : []};
  const btn = {
    dataset: {obCopyField:'Код', obCopyPath:'/hs/requests/', obCopyOk:'ok', obCopyManual:'manual', obCopyError:'error'},
    form: {elements:[field]}, getAttribute: () => null, hasAttribute: name => name === 'data-ob-copy-path',
    closest: selector => selector.includes('[data-ob-copy-path]') ? btn : null
  };
  const win = {
    _obFormDirty:dirty, obFire:assert.fail, obFlash: msg => calls.push(msg),
    prompt: (msg, url) => calls.push([msg, url])
  };
  const navigator = mode === 'http' ? {} : {clipboard:{async writeText(url) {
    if (mode === 'denied') throw Error('denied');
    calls.push(['text/plain', url]);
  }}};
  vm.runInNewContext(js.slice(start, end) + '\nobManagedInitDelegates();', {
    document:doc, window:win, location:{origin:'https://example.org'}, navigator,
    getComputedStyle: () => ({visibility:'visible'})
  });
  listeners.get('click')({target:btn, preventDefault() {}});
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(win._obFormDirty, dirty);
  assert.equal(listeners.has('copy'), false);
  return calls;
}

const url = 'https://example.org/hs/requests/%D0%90%2042';
test('copy button preserves clean and dirty forms without a server event', async () => {
  assert.deepEqual(await click(), [['text/plain', url], 'ok']);
  assert.deepEqual(await click({dirty:true, mode:'http'}), [['text/plain', url], 'ok']);
  assert.deepEqual(await click({mode:'denied'}), [['manual', url]]);
});
test('missing or hidden values do not change the clipboard', async () => {
  for (const options of [{value:''}, {value:'..'}, {visible:false}]) {
    assert.deepEqual(await click(options), ['error']);
  }
});
