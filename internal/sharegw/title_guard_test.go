package sharegw

import (
	"os/exec"
	"strings"
	"testing"
)

func TestBuildTitleGuardJSIdempotent(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := buildTitleGuardJS("Antigravity", false)
	probe := `
const assert = require('node:assert/strict');
let lastObsCb = null;
const doc = {
  _title: 'Project notes - Workspace - Antigravity',
  get title() { return this._title; },
  set title(v) { this._title = v; },
  querySelector(sel) { return sel === 'title' ? {} : null; },
};
global.document = doc;
global.MutationObserver = class {
  constructor(cb) { lastObsCb = cb; }
  observe() {}
};
` + script + `
assert.equal(doc.title, 'Project notes - Workspace · Antigravity');
for (let i = 0; i < 6; i++) lastObsCb();
assert.equal(doc.title, 'Project notes - Workspace · Antigravity');

doc.title = 'Project notes - Workspace - Antigravity · Antigravity · Antigravity · Antigravity';
lastObsCb();
assert.equal(doc.title, 'Project notes - Workspace · Antigravity');

doc.title = 'Antigravity · Antigravity';
lastObsCb();
assert.equal(doc.title, 'Antigravity');

doc.title = 'A'.repeat(95);
lastObsCb();
const longOnce = doc.title;
assert.ok(longOnce.endsWith('... · Antigravity'));
for (let i = 0; i < 4; i++) lastObsCb();
assert.equal(doc.title, longOnce);
`
	cmd := exec.Command(nodeBin, "-e", probe)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("title guard JS failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
}
