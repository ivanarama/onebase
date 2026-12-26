'use strict';

// markdown: true — кнопка «Изменить» и новое значение от обработчика формы
// переключают поле с серверного просмотра на исходник. Проверяем настоящую
// функцию managed.js, вырезанную из файла, на минимальной модели DOM.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');
const vm = require('node:vm');

const source = fs.readFileSync('static/managed.js', 'utf8');
const start = source.indexOf('function obMarkdownShowSource(');
const end = source.indexOf('function obManagedInitDelegates(', start);
assert.ok(start >= 0 && end > start, 'managed.js: obMarkdownShowSource не найдена');
const ctx = {};
vm.runInNewContext(source.slice(start, end) + '\nthis.obMarkdownShowSource = obMarkdownShowSource;', ctx);

function block() {
  const parts = {
    '[data-ob-markdown-view]': {hidden: false},
    '[data-ob-markdown-edit]': {hidden: false},
    '[data-ob-markdown-source]': {hidden: true, focused: false, focus() { this.focused = true; }},
  };
  return {parts, querySelector: (sel) => parts[sel] || null};
}

test('показ исходника прячет просмотр и кнопку и открывает textarea', () => {
  const b = block();
  const source = ctx.obMarkdownShowSource(b);
  assert.equal(b.parts['[data-ob-markdown-view]'].hidden, true);
  assert.equal(b.parts['[data-ob-markdown-edit]'].hidden, true);
  assert.equal(b.parts['[data-ob-markdown-source]'].hidden, false);
  assert.equal(source, b.parts['[data-ob-markdown-source]']);
});

test('readonly_when снимается без изменения текста заметки', () => {
  const b = block();
  const button = b.parts['[data-ob-markdown-edit]'];
  const input = b.parts['[data-ob-markdown-source]'];
  input.value = '**текст**';
  input.readOnly = button.disabled = true;
  input.closest = button.closest = sel => sel === '[data-ob-el]' ? b : null;
  b.querySelectorAll = sel => [input, button].filter(n => sel.includes(n === input ? 'textarea' : 'button'));
  const env = {window: {}, document: {querySelector: () => b}};
  vm.runInNewContext(source.slice(source.indexOf('function applyElementStates('),
    source.indexOf('// END onebase-ro-apply-states')), env);
  env.window.applyElementStates({readonly: {Заметка: false}});
  assert.equal(button.disabled, false);
  assert.equal(input.readOnly, false);
  assert.equal(input.hidden, true);
  ctx.obMarkdownShowSource(b);
  assert.equal(input.hidden, false);
  assert.equal(input.value, '**текст**');
  env.window.applyElementStates({readonly: {Заметка: true}});
  assert.equal(input.readOnly, true);
  assert.equal(button.disabled, true);
});

test('без блока и без просмотра функция не падает', () => {
  assert.equal(ctx.obMarkdownShowSource(null), null);
  const only = {querySelector: (sel) => (sel === '[data-ob-markdown-source]' ? {hidden: false} : null)};
  assert.equal(ctx.obMarkdownShowSource(only).hidden, false);
});

test('кнопка «Изменить» обрабатывается делегатом формы', () => {
  const delegates = source.slice(source.indexOf('function obManagedInitDelegates('));
  assert.match(delegates, /\[data-ob-markdown-edit\]'\) : null;/);
  assert.match(delegates, /hasAttribute\('data-ob-markdown-edit'\)[\s\S]{0,200}obMarkdownShowSource\(btn\.closest\('\[data-ob-markdown\]'\)\)/);
});

test('applyValues переключает на исходник, когда обработчик меняет текст', () => {
  const apply = source.slice(source.indexOf('function applyValues('), source.indexOf('// END onebase-ro-apply-values'));
  assert.match(apply, /data-ob-markdown-source[\s\S]*inp\.value !== val[\s\S]*obMarkdownShowSource/);
});
