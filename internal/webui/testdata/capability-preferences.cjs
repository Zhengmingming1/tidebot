// Dependency-preference dialog: save / reset redraw the list in place from the
// PUT / DELETE answer. Before: close + reopen + GET on every change (the dialog flashed).
const fs = require('node:fs'), vm = require('node:vm'), assert = require('node:assert/strict');
const ctx = vm.createContext({console});
const esc = s => String(s).replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
const document = {body: {tag: 'body'}, activeElement: null};
Object.assign(ctx, {document, state: {dict: {'cap.err_invalid_tool': 1}}, rcErrText: e => 'raw:' + e.message, T: k => 'T:' + k, ic: () => '', enc: encodeURIComponent, capText: k => k, esc});
vm.runInContext(fs.readFileSync('src/capabilities.js', 'utf8'), ctx);
const focusable = o => Object.assign(o, {focus() { document.activeElement = this; }});
let open = true, modals = 0, html = '';
const err = {textContent: ''}, save = focusable({disabled: false});
const field = v => focusable({value: v, checked: false, _tbTouched: true});
const form = {elements: {name: field('dws'), path: field('/usr/local/bin/dws'), prefer_managed: field('')}, ev: {},
  addEventListener(k, fn) { this.ev[k] = fn; }, reset() { this.elements.name.value = ''; this.elements.path.value = ''; this.elements.prefer_managed.checked = false; }};
const list = {draws: 0, buttons: [], _html: '', get innerHTML() { return this._html; }, set innerHTML(v) { this._html = v; this.draws++; },
  contains(a) { return this.buttons.includes(a); }};
const removeButtons = () => { list.buttons = [...list._html.matchAll(/data-preference-remove="([^"]*)"/g)].map(m => focusable({name: m[1], disabled: false, getAttribute: () => m[1], addEventListener(k, fn) { this.click = fn; }})); return list.buttons; };
ctx.$ = s => ({'[data-preference-error]': err, '#cap-preference-form': form, '[data-preferences]': list, button: save})[s];
ctx.$$ = s => s === '[data-preference-remove]' ? removeButtons() : [];
const root = {contains: () => open};
ctx.modal = (h, mount) => { modals++; html = h; list._html = (h.match(/<div data-preferences class="cap-pref-list">([\s\S]*?)<\/div><p data-preference-error/) || [])[1] || ''; mount(root, () => { open = false; }); };
const calls = [], pending = [];
ctx.api = (url, o) => { calls.push(o && o.method || 'GET'); if (!o || !o.method) return Promise.resolve({preferences: [{name: 'rg', path: '', prefer_managed: true}, {name: 'a"<b', path: '/x/"y"', prefer_managed: false}]});
  return new Promise((res, rej) => pending.push({res, rej, body: o.body, method: o.method})); };
const tick = async () => { for (let i = 0; i < 4; i++) await new Promise(setImmediate); };
const rows = (...names) => ({preferences: names.map(n => ({name: n, path: '/bin/' + n, prefer_managed: false}))});
(async () => {
  // Rows: name, then path · mode; an empty path is left out (before: "rg ·  · mode"); escaped.
  ctx.capPreferenceRows([]).includes('T:cap.preferences_empty') || assert.fail('empty list has no note');
  await ctx.capDependencyPreferences();
  assert.equal(modals, 1);
  assert.match(list.innerHTML, /<b class="cap-pref-name">rg<\/b><span class="muted sm cap-pref-meta" data-tip="T:cap.prefer_managed">T:cap.prefer_managed<\/span>/);
  assert.ok(!list.innerHTML.includes(' ·  · '));
  assert.ok(list.innerHTML.includes('a&quot;&lt;b') && list.innerHTML.includes('data-tip="/x/&quot;y&quot; · T:cap.system_first"') && !list.innerHTML.includes('a"<b'));
  console.log('PASS rows: name, path · mode with the full text in the tooltip, empty path left out, escaped');
  // Save: one PUT, the answer redraws the list, the form empties for the next tool.
  err.textContent = 'old';
  form.ev.submit({preventDefault() {}, currentTarget: form});
  assert.equal(save.disabled, true);
  pending.shift().res(rows('dws', 'rg')); await tick();
  assert.deepEqual(calls, ['GET', 'PUT']); assert.equal(modals, 1);
  assert.deepEqual(list.buttons.map(b => b.name), ['dws', 'rg']);
  assert.equal(form.elements.name.value, ''); assert.equal(form.elements.path.value, '');
  assert.equal(form.elements.name._tbTouched, false); assert.equal(form.elements.path._tbTouched, false);
  assert.equal(save.disabled, false); assert.equal(err.textContent, ''); assert.equal(document.activeElement, form.elements.name);
  console.log('PASS save: PUT answer redraws in place (no GET, dialog not reopened), form emptied, focus back in the name field');
  // Reset: the disabled button drops focus to <body>; after the redraw focus is in the dialog again.
  let b = list.buttons[0]; b.focus(); b.click(); document.activeElement = document.body;
  assert.equal(b.disabled, true); assert.equal(JSON.stringify(pending[0].body), '{"name":"dws"}');
  pending.shift().res(rows('rg')); await tick();
  assert.deepEqual(calls, ['GET', 'PUT', 'DELETE']); assert.equal(modals, 1);
  assert.deepEqual(list.buttons.map(b => b.name), ['rg']); assert.equal(document.activeElement, form.elements.name);
  console.log('PASS reset: DELETE answer redraws in place, focus kept in the dialog');
  // Two changes in flight: an older answer arriving last does not overwrite the newer list.
  form.elements.name.value = 'jq'; form.ev.submit({preventDefault() {}, currentTarget: form});
  list.buttons[0].click();
  const [put, del] = pending.splice(0);
  del.res(rows('jq')); await tick();
  const draws = list.draws; put.res(rows('jq', 'rg')); await tick();
  assert.equal(list.draws, draws); assert.deepEqual(list.buttons.map(b => b.name), ['jq']);
  assert.equal(save.disabled, false);
  console.log('PASS out of order: an older answer is skipped');
  // Failure: the code in the page language, the button usable again, the list untouched.
  b = list.buttons[0]; b.click(); const before = list.draws;
  const e = new Error('use a dependency command name'); e.status = 400; e.data = {code: 'invalid_tool'};
  pending.shift().rej(e); await tick();
  assert.equal(err.textContent, 'T:cap.err_invalid_tool'); assert.equal(b.disabled, false); assert.equal(list.draws, before);
  console.log('PASS failure: error line translated, button usable, list kept');
  // Closed before the answer: nothing is drawn into a dialog that is gone.
  list.buttons[0].click(); open = false; const n = list.draws;
  pending.shift().res(rows()); await tick();
  assert.equal(list.draws, n); assert.equal(modals, 1);
  console.log('PASS closed: a late answer after closing draws nothing');
})().catch(e => { console.error(e); process.exit(1); });
