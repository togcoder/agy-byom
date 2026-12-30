package server

import (
	"os/exec"
	"testing"
)

func TestStudioRetargetsFallbackPoolRefs(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
let removed = 0;
const box = { value: 'Paid/m1\npaid/org/m2\nfree/m1' }, gone = { value: 'paid/m1' };
const card = (ta) => ({ querySelector: () => ta, remove: () => { removed++; } });
const host = { querySelectorAll: () => [card(box), card(gone)] };
const ctx = { console, setInterval: () => {}, document: { querySelector: (s) => s === '#rt-fallback-pools-list' ? host : null } };
vm.runInNewContext(source + '\nglobalThis.test = { state, holdPoolId, trackRename, renameProviderInPools, renameModelInPools, removeFromPools };', ctx);
const { state, holdPoolId, trackRename, renameProviderInPools, renameModelInPools, removeFromPools } = ctx.test;
const pools = () => JSON.parse(JSON.stringify(state.config.routing.fallbackPools));
const p = (id, ...ids) => ({ id, enabled: true, models: ids.map((m) => ({ id: m, enabled: true })) });
const off = (entry) => ({ ...entry, enabled: false });

const paid = p('paid', 'm1', 'org/m2');
state.config = { providers: [paid, p('free', 'm1')], routing: { fallbackPools: { a: { models: ['paid/m1', 'paid/org/m2', 'free/m1'] }, b: { models: ['paid/m1'] } } } };
renameProviderInPools(paid, 'pro');
paid.id = 'pro';
assert.strictEqual(box.value, 'pro/m1\npro/org/m2\nfree/m1');
assert.deepStrictEqual(pools().a.models, ['pro/m1', 'pro/org/m2', 'free/m1']);
renameModelInPools(paid, paid.models[0], 'm9');
paid.models[0].id = 'm9';
assert.strictEqual(box.value, 'pro/m9\npro/org/m2\nfree/m1');
assert.strictEqual(gone.value, 'pro/m9');
removeFromPools(paid, paid.models[0]);
assert.strictEqual(box.value, 'pro/org/m2\nfree/m1');
assert.strictEqual(removed, 1, 'a pool left empty is dropped');
assert.deepStrictEqual(Object.keys(pools()), ['a']);
removeFromPools(paid);
assert.deepStrictEqual(pools().a.models, ['free/m1']);

// Go accepts provider and model IDs that differ only in case, and the router
// matches refs ignoring case (first enabled entry wins). Neither a rename nor a
// removal may move another entry's refs.
const check = (name, providers, models, op, want) => {
  state.config = { providers, routing: { fallbackPools: { a: { models: [...models] } } } };
  box.value = ''; gone.value = '';
  op(...providers);
  assert.deepStrictEqual(pools().a.models, want, name);
};

check('rename case twin', [p('Paid', 'm1'), p('paid', 'm2')], ['Paid/m1', 'paid/m2', 'Paid/unlisted'],
  (_, b) => renameProviderInPools(b, 'pro'), ['Paid/m1', 'pro/m2', 'Paid/unlisted']);
check('remove case twin', [p('Paid', 'm1'), p('paid', 'm2')], ['Paid/m1', 'paid/m2', 'Paid/unlisted'],
  (_, b) => removeFromPools(b), ['Paid/m1', 'Paid/unlisted']);
check('rename without twin ignores case', [p('paid', 'm1')], ['PAID/m1'],
  (a) => renameProviderInPools(a, 'pro'), ['pro/m1']);
check('case-only rename', [p('paid', 'm1')], ['paid/m1'],
  (a) => renameProviderInPools(a, 'Paid'), ['Paid/m1']);
check('rename the twin the router picks', [p('Paid', 'm1'), p('paid', 'm1')], ['paid/m1'],
  (a) => renameProviderInPools(a, 'pro'), ['pro/m1']);
check('disabled twin does not claim the ref', [off(p('Paid', 'm1')), p('paid', 'm1')], ['paid/m1'],
  (_, b) => renameProviderInPools(b, 'pro'), ['pro/m1']);
check('rename case-twin model', [p('p', 'M1', 'm1')], ['p/m1'],
  (a) => renameModelInPools(a, a.models[1], 'm9'), ['p/m1']);
check('remove case-twin model', [p('p', 'M1', 'm1')], ['p/m1'],
  (a) => removeFromPools(a, a.models[1]), ['p/m1']);
check('case-twin provider keeps its model', [p('Paid', 'm1'), p('paid', 'm9')], ['Paid/m1'],
  (_, b) => renameModelInPools(b, b.models[0], 'm1'), ['Paid/m1']);

// While an ID is being edited the Studio can hold two entries with the same one.
// The refs stay with the entry that had it committed. type() edits the live ID
// and fires change on an input bound by the latest render.
const bind = (entry, siblings, follow) => {
  const input = { addEventListener: (_, fn) => { input.change = fn; } };
  trackRename(input, () => entry, siblings, (_, id) => follow(id));
  return (id) => { holdPoolId(entry); entry.id = id; input.value = id; input.change(); };
};
const bindProvider = (e) => bind(e, () => state.config.providers, (id) => renameProviderInPools(e, id));
const bindModel = (e, m) => bind(m, () => e.models, (id) => renameModelInPools(e, m, id));

check('rename the original while another holds its ID', [p('paid', 'm1'), p('b', 'm1')], ['paid/m1', 'b/m1'], (a, b) => {
  const typeA = bindProvider(a), typeB = bindProvider(b);
  typeB('paid');
  typeA('old');
}, ['old/m1', 'b/m1']);
check('rename the newcomer away again, after a rerender', [p('paid', 'm1'), p('b', 'm1')], ['paid/m1', 'b/m1'], (a, b) => {
  bindProvider(a);
  bindProvider(b)('paid');
  bindProvider(b)('y');
}, ['paid/m1', 'y/m1']);
check('a half-typed ID is not claimed by a third entry', [p('paid', 'm1'), p('free', 'm1'), p('b', 'm1')], ['paid/m1'], (a, f, b) => {
  const typeA = bindProvider(a), typeB = bindProvider(b);
  bindProvider(f);
  typeA('free');
  typeB('paid');
  typeB('z');
}, ['paid/m1']);
check('remove the original while another holds its ID', [p('paid', 'm1'), p('b', 'm1')], ['paid/m1', 'b/m1'], (a, b) => {
  bindProvider(a);
  bindProvider(b)('paid');
  removeFromPools(a);
}, ['b/m1']);
check('remove the newcomer', [p('paid', 'm1'), p('b', 'm1')], ['paid/m1', 'b/m1'], (a, b) => {
  bindProvider(a);
  bindProvider(b)('paid');
  removeFromPools(b);
}, ['paid/m1']);
check('rename and remove models while IDs collide', [p('p', 'm1', 'm2'), p('q', 'm1')], ['p/m1', 'p/m2', 'q/m1'], (a, b) => {
  bindProvider(a);
  bindProvider(b)('p');
  const type1 = bindModel(a, a.models[0]), type2 = bindModel(a, a.models[1]);
  type2('m1');
  type1('m9');
  removeFromPools(b, b.models[0]);
}, ['p/m9', 'p/m2']);
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio pool refs: %v\n%s", err, out)
	}
}

// The 3.5s poll replaces state.config without redrawing unchanged provider
// cards, so handlers bound before a reload must act on the reloaded entries.
func TestStudioPoolRefsFollowHandlersAfterReload(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');

// Just enough DOM for bindProviderEvents: one element per selector.
const element = (lists = {}) => {
  const found = {}, on = {};
  return {
    value: '', checked: false, dataset: {}, matches: () => false,
    querySelector(s) { return found[s] ??= element(); },
    querySelectorAll: (s) => lists[s] || [],
    addEventListener(type, fn) { (on[type] ??= []).push(fn); },
    fire(type) { for (const fn of on[type] || []) fn({ target: this }); },
  };
};
const boxLists = {}, cardLists = {};
const card = element(cardLists), item = element(), box = element(boxLists);
const found = { '.model-adv': box, '.m-id': box.querySelector('.m-id') };
item.querySelector = ((fallback) => (s) => found[s] ??= fallback(s))(item.querySelector);
card.dataset.pi = '0'; item.dataset.mi = '0'; box.dataset.mi = '0';
const modelInput = box.querySelector('.m-id');
const providerInput = card.querySelector('.prov-body').querySelector('.p-id');
card.querySelector = ((fallback) => (s) => s === '.p-id' ? providerInput : fallback(s))(card.querySelector);
cardLists['.model-item'] = [item];
cardLists['.prov-body input, .prov-body select'] = [providerInput];
boxLists['input, select, textarea'] = [modelInput];

const ctx = { console, setInterval: () => {}, window: { confirm: () => true },
  document: { querySelector: () => null, getElementById: () => null, querySelectorAll: (s) => s === '.prov-card' ? [card] : [] } };
vm.runInNewContext(source + '\nrenderRoutingForm = () => {}; rerenderRoutingFormPreservingDrafts = () => {};\nglobalThis.test = { state, bindProviderEvents };', ctx);
const { state, bindProviderEvents } = ctx.test;

const server = { providers: [{ id: 'zz-b', enabled: true, models: [{ id: 'm1', enabled: true }, { id: 'm2', enabled: true }] }],
  routing: { fallbackPools: { two: { models: ['zz-b/m1', 'zz-b/m2'] } } } };
const reload = () => { state.config = JSON.parse(JSON.stringify(state.config || server)); };
const refs = () => JSON.parse(JSON.stringify(state.config.routing.fallbackPools.two.models));
const type = (input, value) => {
  for (let i = 1; i <= value.length; i++) { input.value = value.slice(0, i); input.fire('input'); }
  input.fire('change');
};
const fill = () => {
  const p = state.config.providers[0];
  providerInput.value = p.id;
  modelInput.value = p.models[0].id;
};

reload(); fill(); bindProviderEvents(); reload();
type(modelInput, 'm9');
assert.deepStrictEqual(refs(), ['zz-b/m9', 'zz-b/m2'], 'model rename');
reload();
type(providerInput, 'zz-c');
assert.deepStrictEqual(refs(), ['zz-c/m9', 'zz-c/m2'], 'provider rename');
reload();
item.querySelector('.m-del').onclick().then(() => {
  assert.deepStrictEqual(refs(), ['zz-c/m2'], 'model delete');
}).catch((e) => { console.error(e); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio pool refs after reload: %v\n%s", err, out)
	}
}
