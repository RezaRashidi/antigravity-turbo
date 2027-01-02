'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const ROOT = path.resolve(__dirname, '..');

test('agy_turbo_client replaces Node router/proxy dependencies cleanly', () => {
    const clientPath = path.join(ROOT, 'bin/lib/patch/agy_turbo_client.js');
    const src = fs.readFileSync(clientPath, 'utf8');
    assert.ok(src.includes('buildRendererSessionBootstrapJS'));
    assert.ok(src.includes('getRouterSessionToken'));
    assert.ok(src.includes('ensureGoDaemonRunning'));
    assert.ok(!/require\s*\(\s*['"][^'"]*(?:multi_account_router|go_daemon_boot)/.test(src));
});

test('multi-account selector formats Codex OAuth usernames without full email domains', () => {
    const { loadUiSource } = require(path.join(ROOT, 'bin/lib/patch/ui_parts_loader.js'));
    const fullUi = loadUiSource(path.join(ROOT, 'bin/lib/patch/multi_account_ui.js'));

    // Extract getAccountDisplayEmail & getAccountShortName and run unit checks in isolated Function scope
    const fnSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/multi_account_parts/01_state_and_widgets.js'), 'utf8');
    assert.ok(fnSrc.includes('getAccountDisplayEmail'));
    assert.ok(fnSrc.includes('getAccountShortName'));
    assert.ok(fullUi.includes('getAccountShortName'));

    const idxStart = fnSrc.indexOf('function getAccountDisplayEmail');
    const idxEnd = fnSrc.indexOf('function ', fnSrc.indexOf('function getAccountShortName') + 25);
    assert.ok(idxStart >= 0 && idxEnd > idxStart);
    const snippet = fnSrc.slice(idxStart, idxEnd);
    const helpers = new Function(`
        ${snippet}
        return { getAccountDisplayEmail, getAccountShortName };
    `)();

    const codexAcc = { email: 'codex-123', provider: 'codex_oauth', label: 'user1@example.com', display_email: 'user1@example.com' };
    assert.equal(helpers.getAccountDisplayEmail(codexAcc), 'user1@example.com');
    assert.equal(helpers.getAccountShortName(codexAcc), 'user1');

    const codexEmailInId = { email: 'codex-user2@example.com', provider: 'codex_oauth' };
    assert.equal(helpers.getAccountDisplayEmail(codexEmailInId), 'user2@example.com');
    assert.equal(helpers.getAccountShortName(codexEmailInId), 'user2');

    const codexCustomLabel = { email: 'codex-456', provider: 'codex_oauth', label: 'Work Codex' };
    assert.equal(helpers.getAccountShortName(codexCustomLabel), 'Work Codex');

    const googleAcc = { email: 'user1@example.com', provider: 'google' };
    assert.equal(helpers.getAccountDisplayEmail(googleAcc), 'user1@example.com');
    assert.equal(helpers.getAccountShortName(googleAcc), 'user1');
});

test('speed telemetry script omits literal unknown model and falls back to e2e ~t/s', () => {
    const speedSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/telemetry/parts/03_speed_telemetry.js'), 'utf8');
    const costSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/context_cost/response_cost_ui.js'), 'utf8');
    assert.ok(speedSrc.includes('e2eTokPerSec'));
    assert.ok(speedSrc.includes('~${t.e2eTokPerSec} t/s'));
    assert.ok(speedSrc.includes('~${d.e2eTokPerSec} t/s'));
    assert.ok(speedSrc.includes('data-suite-buffered-note'));
    assert.ok(speedSrc.includes('Buffered burst:'));
    assert.ok(costSrc.includes("addRow('Buffered Burst'"));
    assert.ok(speedSrc.includes("String(t.model).toLowerCase() !== 'unknown'"));
    assert.ok(!speedSrc.includes('tok/s'));
});

test('all renderer API fetches attach X-Agy-Session-Token and bootstrap sets standardized token globals', () => {
    const clientSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/agy_turbo_client.js'), 'utf8');
    assert.ok(clientSrc.includes('process.env.AGY_SESSION_TOKEN'));
    assert.ok(clientSrc.includes('__AGY_SESSION_TOKEN__'));
    assert.ok(clientSrc.includes('__ANTIGRAVITY_SESSION_TOKEN__'));
    assert.ok(clientSrc.includes('__ANTIGRAVITY_SESSION_TOKEN'));

    const rendererFiles = [
        'bin/lib/patch/antigravity-multi-account-ide.js',
        'bin/lib/patch/ui/mount.js',
        'bin/lib/patch/ui/vpn_banner.js',
        'bin/lib/patch/ui/multi_account_parts/01_state_and_widgets.js',
        'bin/lib/patch/ui/multi_account_parts/02_selector_render.js',
        'bin/lib/patch/ui/multi_account_parts/03_events_and_lifecycle.js',
        'bin/lib/patch/ui/share_parts/01_core_utils.js',
        'bin/lib/patch/ui/share_parts/02_modal_lists_history.js',
        'bin/lib/patch/ui/share_parts/03_modal_form.js',
        'bin/lib/patch/ui/share_parts/04_modal_shell.js',
        'bin/lib/patch/ui/auto_updater_parts/01_core_theme_and_api.js',
        'bin/lib/patch/ui/auto_updater_parts/02_control_tab.js',
        'bin/lib/patch/ui/auto_updater_parts/03_accounts_and_guards.js',
        'bin/lib/patch/ui/auto_updater_parts/05_providers_and_patches_tabs.js',
        'bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js',
        'bin/lib/patch/experiments/experiments_ui_app.js',
        'bin/lib/patch/experiments/experiments_ui_ide.js',
        'bin/lib/patch/ui/suite_ui_common.js',
        'bin/lib/patch/telemetry/parts/02_usage_dashboard_modal.js',
        'bin/lib/patch/telemetry/parts/03_speed_telemetry.js',
        'bin/lib/patch/stall_guard/stall_guard_ui.js',
        'bin/lib/patch/chat_tools/chat_tools_ui.js',
        'bin/lib/patch/context_cost/response_cost_ui.js',
    ];
    for (const rel of rendererFiles) {
        const src = fs.readFileSync(path.join(ROOT, rel), 'utf8');
        assert.ok(src.includes('X-Agy-Session-Token') || src.includes('agyFetch(') || src.includes('agyShareFetch(') || src.includes('agyExpFetch('), `${rel} must use auth token helper`);
        const re = /(?<![A-Za-z0-9_])fetch\s*\(/g;
        let m;
        while ((m = re.exec(src)) !== null) {
            const call = src.slice(m.index, m.index + 280);
            if (!/\/api\//.test(call)) continue;
            const before = src.slice(Math.max(0, m.index - 16), m.index);
            const isHelperDef = /\breturn\s+$/.test(before);
            const hasHdr = /__agyHdr|stateHdr|_hdr|X-Agy-Session-Token/.test(call);
            assert.ok(isHelperDef || hasHdr, `${rel} has unauthenticated fetch() for /api/: ${call.split('\n')[0]}`);
        }
    }
});

test('CSP default-src fallback, patch_versions manifest, and dead legacy cleanup hold', () => {
    const ideMaSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/antigravity-multi-account-ide.js'), 'utf8');
    const rtlIdeSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/rtl/rtl_ide_main.js'), 'utf8');
    assert.ok(ideMaSrc.includes('default-src'), 'antigravity-multi-account-ide relaxCsp needs default-src fallback');
    assert.ok(rtlIdeSrc.includes('default-src'), 'rtl_ide_main CSP needs default-src fallback');

    const flyoutSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/flyout.js'), 'utf8');
    assert.ok(!flyoutSrc.includes('__antigravityBuildFlyout'));

    const copySrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/response_export/response_export_ui.js'), 'utf8');
    assert.ok(copySrc.includes('https?:|mailto:|#'));

    const pv = JSON.parse(fs.readFileSync(path.join(ROOT, 'bin/lib/patch/patch_versions.json'), 'utf8'));
    const sf = pv.patches.selector.sharedFiles || [];
    for (const f of ['ui/styles.css', 'ui/flyout.js', 'ui/mount.js', 'ui/vpn_banner.js']) {
        assert.ok(sf.includes(f), `selector.sharedFiles missing ${f}`);
    }

    for (const deadCli of ['bin/antigravity-experiments-patch.js', 'bin/antigravity-fork-patch.js', 'bin/antigravity-selector-patch.js']) {
        assert.equal(fs.existsSync(path.join(ROOT, deadCli)), false, `${deadCli} should be deleted`);
    }
});

test('share_ui modal renders all tabs and executes Create Link / Server requests cleanly without ReferenceError', async () => {
    const vm = require('node:vm');
    const { loadUiSource } = require(path.join(ROOT, 'bin/lib/patch/ui_parts_loader.js'));
    const shareCode = loadUiSource(path.join(ROOT, 'bin/lib/patch/ui/share_ui.js'));

    const makeNode = (tag) => {
        const listeners = {};
        const attrs = {};
        const node = {
            tagName: tag.toUpperCase(),
            id: '', className: '', style: {}, dataset: {}, value: '', textContent: '',
            checked: false, disabled: false, scrollTop: 0, isConnected: true, children: [], parentElement: null,
            classList: { contains: () => false, add() {}, remove() {}, toggle() {} },
            setAttribute(k, v) { attrs[k] = v; if (k === 'id') node.id = v; if (k === 'value') node.value = v; if (k === 'type') node.type = v; },
            getAttribute(k) { return k === 'data-cascade-id' ? '11111111-2222-3333-4444-555555555555' : (attrs[k] ?? null); },
            addEventListener(ev, fn) { (listeners[ev] = listeners[ev] || []).push(fn); },
            removeEventListener(ev, fn) { listeners[ev] = (listeners[ev] || []).filter((x) => x !== fn); },
            dispatch(ev, extra = {}) {
                const e = { type: ev, target: node, stopPropagation() {}, preventDefault() {}, ...extra };
                return Promise.all((listeners[ev] || []).map((fn) => fn(e)));
            },
            appendChild(c) { if (c && typeof c === 'object') { c.parentElement = node; node.children.push(c); } return c; },
            append(...cs) { for (const c of cs) if (c) node.appendChild(typeof c === 'string' ? { nodeType: 3, textContent: c } : c); },
            replaceChildren(...cs) { node.children = []; for (const c of cs) node.appendChild(c); },
            remove() {}, focus() {}, select() {}, contains() { return false; },
            querySelector(sel) {
                for (const c of node.children) {
                    if (sel.includes('suite-share-topbar-btn') && c.id === 'suite-share-topbar-btn') return c;
                    const f = c.querySelector && c.querySelector(sel);
                    if (f) return f;
                }
                return null;
            },
            querySelectorAll() { return []; }, closest() { return null; },
        };
        return node;
    };
    const findBtns = (n, out = []) => {
        if (!n || typeof n !== 'object') return out;
        if (n.tagName === 'BUTTON') out.push(n);
        for (const c of (n.children || [])) findBtns(c, out);
        return out;
    };

    const body = makeNode('body');
    const doc = {
        readyState: 'complete', hidden: false, title: 'Antigravity', body,
        documentElement: makeNode('html'), activeElement: null,
        createElement: makeNode, createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
        getElementById(id) {
            const walk = (n) => {
                if (!n || typeof n !== 'object') return null;
                if (n.id === id) return n;
                for (const c of (n.children || [])) { const r = walk(c); if (r) return r; }
                return null;
            };
            return walk(body);
        },
        querySelector: () => null, querySelectorAll: () => [],
        addEventListener() {}, removeEventListener() {}, execCommand() {},
    };
    const fetchCalls = [];
    const win = {
        document: doc,
        location: { href: 'http://127.0.0.1:34227/', pathname: '/', hash: '', hostname: '127.0.0.1' },
        __AGY_ROUTER_HOST__: 'http://127.0.0.1:41999',
        __AGY_SESSION_TOKEN__: 'tok-test',
        __antigravityDetectCascadeId: () => '11111111-2222-3333-4444-555555555555',
        CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
        dispatchEvent() {}, addEventListener() {}, removeEventListener() {},
        getComputedStyle: () => ({ backgroundColor: 'rgb(24,24,27)' }),
        navigator: { clipboard: { writeText: async () => {} } },
        setTimeout, clearTimeout, setInterval, clearInterval,
        fetch: async (url, opts) => {
            fetchCalls.push({ url, method: opts?.method || 'GET', hasTok: Boolean(opts?.headers?.['X-Agy-Session-Token']) });
            if (url.includes('/api/share/list')) {
                return { ok: true, status: 200, json: async () => ({
                    ok: true, lsConnected: true, lanIps: ['192.0.2.10'], lanInterfaces: [{ ip: '192.0.2.10', label: 'LAN' }],
                    ports: { chat: 42999, full: 43000, server: 43001 }, shares: [], history: [], accounts: [], counts: { total: 0 },
                }) };
            }
            if (url.includes('/api/share/create')) {
                return { ok: true, status: 200, json: async () => ({ ok: true, share: { token: 'abc', url: 'http://192.0.2.10:42999/s/abc' } }) };
            }
            return { ok: true, status: 200, json: async () => ({ ok: true, server: { enabled: true } }) };
        },
    };
    win.window = win;
    win.globalThis = win;
    const ctx = vm.createContext({ ...win, CSS: { escape: (s) => s } });
    vm.runInContext(shareCode, ctx);
    ctx.window.__antigravitySuiteFeatures.openShareChatModal();
    await new Promise((r) => setTimeout(r, 30));

    let btns = findBtns(body);
    await btns.find((b) => b.textContent.includes('Create & Copy LAN Share Link')).dispatch('click');
    await new Promise((r) => setTimeout(r, 20));
    btns = findBtns(body);
    await btns.find((b) => b.textContent.startsWith('Full Access')).dispatch('click');
    btns = findBtns(body);
    await btns.find((b) => b.textContent.includes('Create & Copy Full Access')).dispatch('click');
    await new Promise((r) => setTimeout(r, 20));
    btns = findBtns(body);
    await btns.find((b) => b.textContent.startsWith('Server')).dispatch('click');
    btns = findBtns(body);
    await btns.find((b) => b.textContent.includes('Enable & Start Server Mode')).dispatch('click');

    const creates = fetchCalls.filter((c) => c.url.includes('/api/share/create'));
    assert.equal(creates.length, 2, 'Single Chat + Full Access create links must fire POST /api/share/create');
    assert.ok(creates.every((c) => c.method === 'POST' && c.hasTok));
    assert.ok(fetchCalls.some((c) => c.url.includes('/api/share/server/update') && c.hasTok));
});

test('multi-account pickRowQuotaDisplay and buildRowQuotaWidgetEl render aligned 5h & weekly resets without separator', () => {
    const vm = require('vm');
    const src = fs.readFileSync(path.join(__dirname, '..', 'bin', 'lib', 'patch', 'ui', 'multi_account_parts', '01_state_and_widgets.js'), 'utf8');
    const mkEl = (tag) => ({
        tagName: String(tag || 'span').toLowerCase(),
        className: '',
        textContent: '',
        style: {},
        attrs: {},
        children: [],
        setAttribute(k, v) { this.attrs[k] = String(v); },
        getAttribute(k) { return this.attrs[k]; },
        appendChild(c) { if (c) this.children.push(c); return c; },
    });
    const win = {
        document: { createElement: mkEl },
        location: { hostname: '127.0.0.1', protocol: 'http:' },
        __AGY_ROUTER_HOST__: 'http://127.0.0.1:41999',
        __AGY_SESSION_TOKEN__: 'tok-test',
        setTimeout, clearTimeout, setInterval, clearInterval,
    };
    win.window = win;
    win.globalThis = win;
    const ctx = vm.createContext(win);
    vm.runInContext(
        src + '; this.__pickRowQuotaDisplay = pickRowQuotaDisplay; this.__buildRowQuotaWidgetEl = buildRowQuotaWidgetEl; this.__rowQuotaSig = rowQuotaSig;',
        ctx
    );

    const in2h15m = new Date(Date.now() + (2 * 60 + 15) * 60 * 1000 + 30000).toISOString();
    const in4d6h = new Date(Date.now() + (4 * 24 + 6) * 3600 * 1000 + 120000).toISOString();
    const in18h30m = new Date(Date.now() + (18 * 60 + 30) * 60 * 1000 + 30000).toISOString();

    const paidClaudeOnly = ctx.__pickRowQuotaDisplay({
        provider: 'google_oauth',
        tier: 'Paid Pro',
        tier_type: 'Paid Pro',
        license_status: 'ok',
        quotas: [
            { family: 'claude', window: '5h', fraction: 1, percent: 100 },
            { family: 'claude', window: 'weekly', fraction: 0.99, percent: 99, reset_time: in4d6h },
        ],
    });
    assert.ok(paidClaudeOnly && paidClaudeOnly.rings.length === 2, 'Paid Pro Claude-only account must render 2 quota rings');
    assert.deepEqual(Array.from(paidClaudeOnly.rings, (r) => `${r.label}:${r.pct}:${r.slot}`), ['Claude 5h:100:short', 'Claude 7d:99:weekly']);
    assert.equal(paidClaudeOnly.rings[1].resetTxt, '4d6h');

    const paidMergedAcc = {
        provider: 'google_oauth',
        tier: 'Paid Pro',
        tier_type: 'Paid Pro',
        license_status: 'ok',
        quotas: [
            { family: 'gemini', window: '5h', fraction: 0, percent: 0, reset_time: in2h15m },
            { family: 'gemini', window: 'weekly', fraction: 0.14, percent: 14, reset_time: in4d6h },
            { family: 'claude', window: '5h', fraction: 1, percent: 100 },
            { family: 'claude', window: 'weekly', fraction: 0.9, percent: 90 },
        ],
    };
    const paidMerged = ctx.__pickRowQuotaDisplay(paidMergedAcc);
    assert.ok(paidMerged && paidMerged.rings.length === 2, 'Paid Pro Gemini+Claude account must render 2 Gemini rings (5h & 7d)');
    assert.deepEqual(Array.from(paidMerged.rings, (r) => r.label), ['Gemini 5h', 'Gemini 7d']);
    assert.equal(paidMerged.rings[0].resetTxt, '2h15m');
    assert.equal(paidMerged.rings[1].resetTxt, '4d6h');

    const paidWidget = ctx.__buildRowQuotaWidgetEl(paidMergedAcc);
    assert.equal(paidWidget.className, 'agy-acc-quota-mini');
    assert.equal(paidWidget.children.length, 2, 'aligned widget must have exactly 2 pairs and no separator element');
    assert.equal(paidWidget.children[0].className, 'agy-quota-pair agy-quota-pair-short');
    assert.equal(paidWidget.children[1].className, 'agy-quota-pair agy-quota-pair-weekly');
    assert.equal(paidWidget.children[0].children[0].textContent, '2h15m');
    assert.ok(paidWidget.children[0].children[0].className.includes('is-empty'), '0% exhausted reset must get is-empty tone');
    assert.equal(paidWidget.children[1].children[0].textContent, '4d6h');
    assert.ok(paidWidget.children[1].children[0].className.includes('is-urgent'), '<20% low weekly reset must get is-urgent tone');
    assert.ok(!paidWidget.children[0].children.some(c => /\b5h\b/i.test(c.textContent || '')), 'must not render 5h text label');
    assert.ok(!paidWidget.children[1].children.some(c => /\b7d\b/i.test(c.textContent || '')), 'must not render 7d text label');

    const freeAcc = {
        provider: 'google_oauth',
        tier: 'FREE',
        tier_type: 'Free',
        license_status: 'ok',
        quotas: [
            { family: 'gemini', window: 'weekly', fraction: 0.4, percent: 40, reset_in: 'Resets in 3d 12h' },
            { family: 'claude', window: '5h', fraction: 1, percent: 100 },
        ],
    };
    const freeAccount = ctx.__pickRowQuotaDisplay(freeAcc);
    assert.ok(freeAccount && freeAccount.rings.length === 1, 'Free tier must render 1 Gemini ring');
    assert.deepEqual(Array.from(freeAccount.rings, (r) => `${r.label}:${r.slot}:${r.resetTxt}`), ['Gemini 7d:weekly:3d12h']);
    const freeWidget = ctx.__buildRowQuotaWidgetEl(freeAcc);
    assert.equal(freeWidget.children.length, 2, 'Free row must keep empty short spacer so weekly rings align vertically');
    assert.ok(freeWidget.children[0].className.includes('is-spacer'));
    assert.equal(freeWidget.children[1].children[0].textContent, '3d12h');

    const codexAcc = {
        provider: 'codex_oauth',
        tier: 'Codex',
        license_status: 'ok',
        quotas: [
            { family: 'codex_5h', window: '5h', fraction: 0.6, percent: 60, reset_time: in18h30m },
            { family: 'codex_7d', window: 'weekly', fraction: 0.8, percent: 80, description: 'Quota will refresh in 5 days, 2 hours.' },
        ],
    };
    const codexDisp = ctx.__pickRowQuotaDisplay(codexAcc);
    assert.equal(codexDisp.rings[0].resetTxt, '18h', '>=10h duration must stay compact without minutes');
    assert.equal(codexDisp.rings[1].resetTxt, '5d2h');
    assert.ok(ctx.__rowQuotaSig(codexAcc).includes('weekly:Codex 7d:80:5d2h'), 'rowQuotaSig must include weekly reset countdown');

    const expiredDisp = ctx.__pickRowQuotaDisplay({
        provider: 'google_oauth',
        tier: 'FREE',
        tier_type: 'Free',
        license_status: 'ok',
        quotas: [
            { family: 'gemini', window: 'weekly', fraction: 0.5, percent: 50, reset_time: '2025-01-01T00:00:00Z', description: 'Quota will refresh in 4 hours.' },
        ],
    });
    assert.equal(expiredDisp.rings[0].resetTxt, '', 'expired reset_time must not fall back to stale description text');
});

test('auto-updater BASE badge wraps across lines and Flags & Usage pricing card uses agyFetch safely', () => {
    const coreCss = fs.readFileSync(path.join(__dirname, '..', 'bin', 'lib', 'patch', 'ui', 'auto_updater_parts', '01_core_theme_and_api.js'), 'utf8');
    assert.ok(coreCss.includes('.tb-badge{') && coreCss.includes('white-space:normal;') && coreCss.includes('overflow-wrap:anywhere;'), '.tb-badge must allow multi-line wrapping to avoid colliding with switches');
    const sysTab = fs.readFileSync(path.join(__dirname, '..', 'bin', 'lib', 'patch', 'ui', 'auto_updater_parts', '06_system_tabs_and_modal.js'), 'utf8');
    assert.ok(sysTab.includes('/api/usage/pricing') && sysTab.includes('renderPricingCard'), 'Flags & Usage tab must include Model & Fallback Pricing card');
    assert.ok(sysTab.includes('agyFetch(getRouterBase() + \'/api/usage/pricing\''), 'Pricing card must use agyFetch');
    assert.ok(!sysTab.includes('innerHTML'), '06_system_tabs_and_modal.js must not use innerHTML');
});
