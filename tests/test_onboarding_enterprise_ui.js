const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const ROOT = path.resolve(__dirname, '..');
const read = (rel) => fs.readFileSync(path.join(ROOT, rel), 'utf8');

test('Onboarding Enterprise button & dual-tab modal are theme-aware and respawn LS on bridge_activated', () => {
    const mount = read('bin/lib/patch/ui/mount.js');
    const css = read('bin/lib/patch/ui/styles.css');

    assert.match(mount, /Quick Connect Link/);
    assert.match(mount, /Username & Password/);
    assert.match(mount, /resolveOnboardingSessionToken/);
    assert.match(mount, /data\.bridge_activated/);
    assert.match(mount, /restartLanguageServer\?\.\(\{\s*force:\s*true\s*\}\)/);
    assert.match(mount, /new MutationObserver/);
    assert.match(mount, /window\.removeEventListener\('keydown',\s*onKeyDown\)/);

    assert.match(css, /\.agy-onboard-ent-btn/);
    assert.match(css, /\.agy-ent-onboard-card/);
    assert.match(css, /\.suite-turbo-floating/);
});

test('Turbo button has floating fallback mount and Account Selector exposes direct Enterprise shortcut', () => {
    const core = read('bin/lib/patch/ui/auto_updater_parts/01_core_theme_and_api.js');
    const sel = read('bin/lib/patch/ui/multi_account_parts/02_selector_render.js');
    const prov = read('bin/lib/patch/ui/auto_updater_parts/05_providers_and_patches_tabs.js');

    assert.match(core, /isFloating:\s*true/);
    assert.match(core, /suite-turbo-floating/);
    assert.match(sel, /id:\s*'agy-acc-ent-direct'/);
    assert.match(sel, /antigravity:open-turbo-tab/);
    assert.match(prov, /resp\.bridge_activated/);
    assert.match(prov, /restartLanguageServer\?\.\(\{\s*force:\s*true\s*\}\)/);
});

test('Patch versions bumped for selector and auto_updater', () => {
    const pv = JSON.parse(read('bin/lib/patch/patch_versions.json'));
    assert.equal(pv.patches.selector.version, '4.1.42');
    assert.equal(pv.patches.auto_updater.version, '2.0.37');
});
