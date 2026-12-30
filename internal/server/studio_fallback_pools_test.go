package server

import (
	"os/exec"
	"testing"
)

func TestStudioRejectsDuplicateFallbackPoolNames(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio script")
	}
	const script = `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const card = (name, models) => ({ querySelector: (s) => ({
  '.rt-pool-name': { value: name, focus() {} },
  '.rt-pool-models': { value: models },
  '.rt-pool-isolated': { checked: true },
}[s]) });
let cards = [];
const host = { querySelectorAll: () => cards };
const ctx = { console, setInterval: () => {}, document: { querySelector: (s) => s === '#rt-fallback-pools-list' ? host : null } };
vm.runInNewContext(source + '\nvar toasts = [], collected = 0; toast = (m, k) => toasts.push([m, k]); markDirty = () => {}; setTab = () => {}; validateSubagentEffortSelections = () => null; collectRoutingAndSync = () => { collected++; throw new Error("stop"); }; globalThis.test = { state, saveConfig, toasts, collected: () => collected };', ctx);
const { state, saveConfig, toasts, collected } = ctx.test;
(async () => {
  state.config = { providers: [] };
  state.routingFormRendered = true;
  cards = [card('main', 'p/a'), card(' main ', 'p/b')];
  assert.strictEqual(await saveConfig(), false);
  assert.strictEqual(collected(), 0, 'duplicate names must be rejected before serialization');
  assert.strictEqual(toasts.length, 1);
  assert.strictEqual(toasts[0][1], 'err');
  assert.ok(toasts[0][0].includes('main'), toasts[0][0]);

  // Distinct names and untouched blank cards proceed to serialization.
  cards = [card('main', 'p/a'), card('Main', 'p/b'), card('', ''), card('', '')];
  await assert.rejects(saveConfig(), /stop/);
  assert.strictEqual(toasts.length, 1);
})().catch((e) => { console.error(e); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio duplicate pool names: %v\n%s", err, out)
	}
}
