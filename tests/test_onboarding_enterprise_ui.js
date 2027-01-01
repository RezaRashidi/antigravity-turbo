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

test('Turbo button avoids IDE floating duplicates, delays App floating fallback, and migrates back into topbar', () => {
    const core = read('bin/lib/patch/ui/auto_updater_parts/01_core_theme_and_api.js');
    const modal = read('bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js');
    const sel = read('bin/lib/patch/ui/multi_account_parts/02_selector_render.js');
    const prov = read('bin/lib/patch/ui/auto_updater_parts/05_providers_and_patches_tabs.js');

    assert.match(core, /isTopFrameWindow\(\)/);
    assert.match(core, /isIdeWindowContext\(\)/);
    assert.match(core, /_turboFloatingFallbackAllowed && isTopFrameWindow\(\) && !isIdeWindowContext\(\)/);
    assert.match(core, /isFloating:\s*true/);
    assert.match(core, /suite-turbo-floating/);
    assert.match(modal, /!curWrap\.classList\.contains\('suite-turbo-floating'\)/);
    assert.match(modal, /_turboFloatingFallbackAllowed\s*=\s*true/);
    assert.doesNotMatch(sel, /id:\s*'agy-acc-ent-direct'/);
    assert.match(sel, /id:\s*'agy-provider-menu'[\s\S]*?'data-provider-tab':\s*'enterprise'/);
    assert.match(sel, /antigravity:open-turbo-tab/);
    assert.match(prov, /resp\.bridge_activated/);
    assert.match(prov, /restartLanguageServer\?\.\(\{\s*force:\s*true\s*\}\)/);
});

test('Patch versions bumped for selector, auto_updater, and scroll_fix', () => {
    const pv = JSON.parse(read('bin/lib/patch/patch_versions.json'));
    const cmp = (a, b) => {
        const pa = String(a).split('.').map(Number);
        const pb = String(b).split('.').map(Number);
        for (let i = 0; i < 3; i++) {
            if ((pa[i] || 0) !== (pb[i] || 0)) return (pa[i] || 0) - (pb[i] || 0);
        }
        return 0;
    };
    assert.ok(cmp(pv.patches.selector.version, '4.1.44') >= 0, `selector version ${pv.patches.selector.version}`);
    assert.ok(cmp(pv.patches.auto_updater.version, '2.0.39') >= 0, `auto_updater version ${pv.patches.auto_updater.version}`);
    assert.ok(pv.patches.scroll_fix && cmp(pv.patches.scroll_fix.version, '1.0.0') >= 0, 'scroll_fix standalone patch missing');
});
