const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

const source = fs.readFileSync(require('node:path').join(__dirname, 'ui.js'), 'utf8');
const start = source.indexOf('function showListMenu(');
const end = source.indexOf('function listMenuNoSel(', start);
assert.ok(start !== -1 && end !== -1);

let menu;
let selected;
const document = {
  getElementById() { return null; },
  body: { appendChild(element) { menu = element; } },
  createElement() {
    return {
      style: {},
      children: [],
      appendChild(element) { this.children.push(element); },
      get offsetHeight() {
        return Math.min(this.children.length * 40, parseInt(this.style.maxHeight, 10) || Infinity);
      },
    };
  },
};
const context = vm.createContext({
  document,
  window: { innerHeight: 240 },
  listRowClick(_event, row) { selected = row; },
  listMenuItems(row) { return row.items; },
  setTimeout() {},
});
vm.runInContext(source.slice(start, end), context);

function invoke(y, count) {
  const row = {items: Array.from({length: count}, () => ({label: 'Open', fn() {}}))};
  let prevented = false;
  context.listCtxMenu({
    clientX: 16, clientY: y, target: {closest() { return null; }},
    preventDefault() { prevented = true; },
  }, row);
  assert.equal(selected, row);
  assert.equal(prevented, true);
}

invoke(25, 3);
assert.equal(menu.style.top, '25px');
invoke(228, 3);
assert.equal(menu.style.top, '108px');
invoke(35, 10);
assert.equal(menu.style.top, '0px');
assert.equal(menu.style.maxHeight, '240px');
assert.equal(menu.style.overflowY, 'auto');
console.log('list context menu: 3 viewport cases passed');
