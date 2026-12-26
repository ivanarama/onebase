const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, 'ui.js'), 'utf8');
const start = source.indexOf('(function () {\n  if (window.__obNavInit)');
const end = source.indexOf('\nfunction obApplyValueAxisFormatter', start);
assert.ok(start >= 0 && end > start, 'production navigation initializer exists');
const production = source.slice(start, end);

function detail(id, legacy, open = true) {
  return {
    open,
    getAttribute(name) { return name === 'data-navsec' ? id : name === 'data-navsec-legacy' ? legacy : null; },
    addEventListener(name, fn) { this[name] = fn; },
    toggleTo(value) { this.open = value; this.toggle(); },
  };
}

function initialize(details, values, controls = {}) {
  const classList = {contains() { return false; }, toggle() {}};
  const document = {
    documentElement: {classList}, body: {classList}, addEventListener() {},
    getElementById() { return null; },
    querySelector() { return null; },
    querySelectorAll(selector) { return selector === 'aside details.navsec' ? details : []; },
    ...controls.document,
  };
  const sandbox = {
    window: {matchMedia() { return {matches: false, addEventListener() {}}; }, ...controls.window}, document,
    obReady(fn) { fn(); },
    localStorage: {
      getItem(key) { return values.has(key) ? values.get(key) : null; },
      setItem(key, value) { values.set(key, value); },
    },
  };
  vm.runInNewContext(production, sandbox, {filename: 'ui.js#navigation'});
}

test('rename and language changes retain saved section/folder state', () => {
  const saved = new Map();
  const section = detail('stable-school-section', 'School');
  const folder = detail('stable-school-folder', null, false);
  initialize([section, folder], saved);
  section.toggleTo(false);
  folder.toggleTo(true);
  const renamed = detail('stable-school-section', 'Education');
  const translatedFolder = detail('stable-school-folder', null, false);
  initialize([renamed, translatedFolder], saved);
  assert.equal(renamed.open, false);
  assert.equal(translatedFolder.open, true);
  const otherContext = detail('another-context-school-section', 'Education');
  initialize([otherContext], saved);
  assert.equal(otherContext.open, true);
});

test('legacy preferences migrate once; stable identity takes precedence', () => {
  const saved = new Map([['navsec:Catalogs', '0']]);
  const section = detail('stable-catalogs', 'Catalogs');
  initialize([section], saved);
  assert.equal(section.open, false);
  section.toggleTo(true);
  const translated = detail('stable-catalogs', 'Справочники', false);
  initialize([translated], saved);
  assert.equal(translated.open, true);
  assert.equal(saved.get('navsec:Catalogs'), '0');
});

test('system dropdown dismisses outside or on Escape and remains usable inside', () => {
  const handlers = {click: [], keydown: []};
  const classes = new Set();
  const picker = {closest() { return null; }};
  const outside = {closest() { return null; }};
  let expanded = 'false';
  let focused = false;
  let blur;
  const wrapper = {contains(node) { return node === picker || node === button; }};
  const button = {
    closest(selector) { return selector === '.sys-menu' ? wrapper : selector === '[data-ob-toggle-target]' ? button : null; },
    getAttribute() { return 'sysd'; },
    setAttribute(name, value) { assert.equal(name, 'aria-expanded'); expanded = value; },
    focus() { focused = true; },
  };
  const dropdown = {classList: {
    toggle(name) {
      if (classes.delete(name)) return false;
      classes.add(name);
      return true;
    },
    remove(name) { classes.delete(name); },
    contains(name) { return classes.has(name); },
  }};
  const document = {
    activeElement: button,
    addEventListener(name, fn, capture) { handlers[name][capture ? 'unshift' : 'push'](fn); },
    querySelector(selector) { return selector === '[data-ob-toggle-target="sysd"]' ? button : null; },
    getElementById(id) { return id === 'sysd' ? dropdown : null; },
  };
  initialize([], new Map(), {
    document, window: {
      addEventListener(name, fn) { assert.equal(name, 'blur'); blur = fn; },
      setTimeout(fn) { fn(); },
    },
  });
  const click = target => handlers.click.forEach(fn => fn({target, preventDefault() {}}));
  const key = value => handlers.keydown.forEach(fn => fn({key: value}));
  const state = open => {
    assert.equal(classes.has('open'), open);
    assert.equal(expanded, String(open));
  };
  click(button);
  state(true);
  click(picker);
  key('Enter');
  state(true);
  click(outside);
  state(false);
  assert.equal(focused, false);
  click(button);
  key('Escape');
  state(false);
  assert.equal(focused, true);
  click(button);
  click(button);
  state(false);
  click(button);
  document.activeElement.tagName = 'IFRAME';
  blur();
  state(false);
});
