const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const { test } = require('node:test');
const html = fs.readFileSync(require('node:path').join(__dirname, '../monitor/panel.html'), 'utf8');
const javascript = html.split('<script>')[1].split('</script>')[0];

function mockPage(payload) {
  const elements = new Map();
  class Element {
    constructor() {
      this.value = '';
      this.parentElement = {};
      this.children = [];
    }
    append(...elements) { this.children.push(...elements); }
    replaceChildren() { this.children = []; }
  }
  const element = id => {
    if (!elements.has(id)) elements.set(id, new Element());
    return elements.get(id);
  };
  element('setup-data').textContent = JSON.stringify(payload);
  let saved;
  const context = {
    document: {
      getElementById: element, querySelectorAll: () => [],
      createElement: tag => tag === 'a' ? { click() {} } : new Element(),
    },
    location: { hash: '' }, history: {},
    Blob: class { constructor(parts) { saved = JSON.parse(parts.join('')); } },
    URL: {createObjectURL: () => 'blob:test', revokeObjectURL() {}},
    setTimeout: fn => fn(),
    fetch: () => { throw new Error('offline panel cannot use network'); },
  };
  vm.runInNewContext(javascript, context);
  const row = id => element('list').children
    .map(li => li.children[0].children)
    .find(([box, label]) => label.textContent === id)[0];
  return { element, selection: () => saved, row };
}

test('first use starts empty; only explicit choices are saved', () => {
  const page = mockPage({
    request: 'fixture', configured: false, directory: {c1:'Ana', c3:'Bia', g2:'Grupo'}, selected: [],
  });
  assert.equal(page.row('Ana').checked, false);
  assert.equal(page.row('Bia').checked, false);
  assert.equal(page.row('Grupo').checked, false);
  assert.equal(page.selection(), undefined);
  page.element('no-contacts').onclick();
  assert.equal(page.row('Ana').checked, false);
  const group = page.row('Grupo');
  group.checked = true;
  group.onchange();
  page.element('save').onclick();
  assert.deepEqual(page.selection(), { request: 'fixture', selected: ['g2'] });
});

test('a saved empty selection does not re-select contacts', () => {
  const page = mockPage({
    request: 'fixture', configured: true, directory: {c1:'Ana', g2:'Grupo'}, selected: [],
  });
  assert.equal(page.row('Ana').checked, false);
  assert.equal(page.row('Grupo').checked, false);
});
