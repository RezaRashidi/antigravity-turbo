'use strict';

const { describe, test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const ROOT = path.resolve(__dirname, '..');
const ENT_WEB_DIR = path.join(ROOT, 'internal', 'enterprise', 'web');
const PATCH_UI_DIR = path.join(ROOT, 'bin', 'lib', 'patch', 'ui');

function extractFunction(src, fnName) {
    const marker = `function ${fnName}(`;
    const start = src.indexOf(marker);
    assert.notEqual(start, -1, `Expected ${marker} in source`);
    let braceIdx = src.indexOf('{', start);
    assert.notEqual(braceIdx, -1, `Expected opening brace for ${fnName}`);
    let depth = 0;
    for (let i = braceIdx; i < src.length; i++) {
        const ch = src[i];
        if (ch === '{') depth++;
        else if (ch === '}') {
            depth--;
            if (depth === 0) {
                return src.slice(start, i + 1);
            }
        }
    }
    throw new Error(`Unterminated function ${fnName}`);
}

function makeMiniNode(tag) {
    const attrs = new Map();
    const listeners = new Map();
    const node = {
        nodeType: 1,
        tagName: String(tag || 'div').toUpperCase(),
        className: '',
        id: '',
        type: '',
        value: '',
        placeholder: '',
        readOnly: false,
        disabled: false,
        checked: false,
        selected: false,
        scrollTop: 0,
        scrollHeight: 200,
        clientHeight: 100,
        children: [],
        childNodes: [],
        parentElement: null,
        _text: '',
        get textContent() {
            if (node.childNodes.length) {
                return node.childNodes.map((c) => c.textContent).join('');
            }
            return node._text;
        },
        set textContent(v) {
            node._text = String(v || '');
            node.children = [];
            node.childNodes = node._text ? [{ nodeType: 3, textContent: node._text }] : [];
        },
        setAttribute(k, v) {
            attrs.set(k, String(v));
            if (k === 'id') node.id = String(v);
            else if (k === 'class') node.className = String(v);
        },
        getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
        addEventListener(ev, fn) {
            if (!listeners.has(ev)) listeners.set(ev, []);
            listeners.get(ev).push(fn);
        },
        appendChild(ch) {
            if (!ch) return ch;
            ch.parentElement = node;
            node.childNodes.push(ch);
            if (ch.nodeType === 1) node.children.push(ch);
            return ch;
        },
        replaceChildren(...items) {
            node._text = '';
            node.children = [];
            node.childNodes = [];
            for (const it of items) {
                if (typeof it === 'string') node.childNodes.push({ nodeType: 3, textContent: it });
                else if (it) node.appendChild(it);
            }
        },
        querySelector(sel) {
            const cls = sel.startsWith('.') ? sel.slice(1) : null;
            const id = sel.startsWith('#') ? sel.slice(1) : null;
            const walk = (n) => {
                for (const c of n.children || []) {
                    if (cls && String(c.className || '').split(/\s+/).includes(cls)) return c;
                    if (id && c.id === id) return c;
                    const found = walk(c);
                    if (found) return found;
                }
                return null;
            };
            return walk(node);
        },
        querySelectorAll(sel) {
            const cls = sel.startsWith('.') ? sel.slice(1) : null;
            const tagName = (!cls && !sel.startsWith('#')) ? sel.toUpperCase() : null;
            const out = [];
            const walk = (n) => {
                for (const c of n.children || []) {
                    if (cls && String(c.className || '').split(/\s+/).includes(cls)) out.push(c);
                    else if (tagName && c.tagName === tagName) out.push(c);
                    walk(c);
                }
            };
            walk(node);
            return out;
        },
        click() {
            for (const fn of (listeners.get('click') || [])) fn({ target: node, preventDefault: () => {} });
        },
    };
    return node;
}

function loadAdminBundle(fetchImpl) {
    const appEl = makeMiniNode('div');
    appEl.id = 'app';
    const bodyEl = makeMiniNode('body');
    let clearedIntervals = 0;
    const win = {
        location: { origin: 'https://hub.example.org' },
        isSecureContext: true,
    };
    const ctx = {
        window: win,
        document: {
            readyState: 'loading',
            body: bodyEl,
            getElementById: (id) => (id === 'app' ? appEl : null),
            createElement: (tag) => makeMiniNode(tag),
            createElementNS: (_ns, tag) => makeMiniNode(tag),
            createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
            addEventListener: () => {},
        },
        localStorage: { getItem: () => 'dark', setItem: () => {} },
        URL,
        URLSearchParams,
        fetch: fetchImpl || (async () => ({ status: 200, json: async () => ({ ok: true }) })),
        setInterval: () => 42,
        clearInterval: () => { clearedIntervals++; },
        setTimeout,
        clearTimeout,
        Date,
        Math,
        Number,
        String,
        Boolean,
        Array,
        Object,
        JSON,
        Promise,
    };

    for (const mod of ['admin_core.js', 'admin_overview_upstream.js', 'admin_users_profiles.js', 'admin_user_activity.js', 'admin_ops_security.js', 'admin_updates.js']) {
        const code = fs.readFileSync(path.join(ENT_WEB_DIR, mod), 'utf8');
        vm.runInNewContext(code, ctx);
    }

    return { appEl, bodyEl, win, ns: win.__agyEntAdmin, getClearedIntervals: () => clearedIntervals };
}

describe('Enterprise Web UI & Antigravity Patch UI Hardening', () => {
    test('parseEnterpriseConnectLinkPreview handles LAN HTTP, HTTPS, 24h invites, invalid scheme, and missing token', () => {
        const src = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '05_providers_and_patches_tabs.js'), 'utf8');
        assert.ok(src.includes('agy-ent://... (24h single-use invite link)'), '05_providers_and_patches_tabs.js must show 24h single-use invite link placeholder');
        const fnSrc = extractFunction(src, 'parseEnterpriseConnectLinkPreview');
        const ctx = { URL };
        vm.runInNewContext(`${fnSrc}\nthis.fn = parseEnterpriseConnectLinkPreview;`, ctx);
        const parse = ctx.fn;

        assert.equal(parse(''), null);
        assert.equal(parse('   '), null);

        const lanRes = parse('agy-ent://192.168.1.10:42000?token=agy_ent_abc123&scheme=http&org=Acme');
        assert.deepEqual({ ...lanRes }, { server: 'http://192.168.1.10:42000', org: 'Acme', hasToken: true });

        const invRes = parse('agy-ent://192.168.1.10:42000?invite=agy_inv_abc123&scheme=http&org=Acme');
        assert.deepEqual({ ...invRes }, { server: 'http://192.168.1.10:42000', org: 'Acme', hasToken: true, isInvite: true });

        const httpsRes = parse('agy-ent://hub.example.org/sub/?token=agy_ent_xyz789&org=ExampleOrg');
        assert.deepEqual({ ...httpsRes }, { server: 'https://hub.example.org/sub', org: 'ExampleOrg', hasToken: true });

        const badScheme = parse('https://hub.example.org?token=agy_ent_xyz789');
        assert.ok(badScheme && badScheme.error, 'Non agy-ent:// scheme must return error');

        const missingTok = parse('agy-ent://hub.example.org?org=Acme');
        assert.ok(missingTok && missingTok.error, 'Missing token must return error');

        const wrongTok = parse('agy-ent://hub.example.org?token=bad_prefix_123');
        assert.ok(wrongTok && wrongTok.error, 'Token without agy_ent_ or agy_inv_ prefix must return error');
    });

    test('sanitizeEnterprisePortalUrl allows HTTPS & private LAN HTTP and rejects dangerous/public HTTP URLs', () => {
        const sources = [
            { name: '05_providers_and_patches_tabs.js', file: path.join(PATCH_UI_DIR, 'auto_updater_parts', '05_providers_and_patches_tabs.js') },
            { name: 'flyout.js', file: path.join(PATCH_UI_DIR, 'flyout.js') },
        ];

        for (const item of sources) {
            const src = fs.readFileSync(item.file, 'utf8');
            const fnSrc = extractFunction(src, 'sanitizeEnterprisePortalUrl');
            const ctx = { URL };
            vm.runInNewContext(`${fnSrc}\nthis.fn = sanitizeEnterprisePortalUrl;`, ctx);
            const sanitize = ctx.fn;

            // Allowed HTTPS
            assert.equal(sanitize('https://hub.example.org/enterprise/me'), 'https://hub.example.org/enterprise/me', `${item.name}: HTTPS allowed`);
            assert.equal(sanitize('https://hub.example.org:8443/enterprise/me'), 'https://hub.example.org:8443/enterprise/me', `${item.name}: HTTPS with port allowed`);

            // Allowed loopback & RFC1918 LAN HTTP
            assert.equal(sanitize('http://localhost:42000/enterprise/me'), 'http://localhost:42000/enterprise/me', `${item.name}: localhost HTTP allowed`);
            assert.equal(sanitize('http://127.0.0.1:42000/enterprise/me'), 'http://127.0.0.1:42000/enterprise/me', `${item.name}: 127.0.0.1 HTTP allowed`);
            assert.equal(sanitize('http://[::1]:42000/enterprise/me'), 'http://[::1]:42000/enterprise/me', `${item.name}: ::1 HTTP allowed`);
            assert.equal(sanitize('http://10.0.0.5:42000/enterprise/me'), 'http://10.0.0.5:42000/enterprise/me', `${item.name}: 10.* HTTP allowed`);
            assert.equal(sanitize('http://192.168.1.10:42000/enterprise/me'), 'http://192.168.1.10:42000/enterprise/me', `${item.name}: 192.168.* HTTP allowed`);
            assert.equal(sanitize('http://172.16.0.2:42000/enterprise/me'), 'http://172.16.0.2:42000/enterprise/me', `${item.name}: 172.16.* HTTP allowed`);
            assert.equal(sanitize('http://172.31.255.10:42000/enterprise/me'), 'http://172.31.255.10:42000/enterprise/me', `${item.name}: 172.31.* HTTP allowed`);

            // Rejected schemes & public HTTP
            assert.equal(sanitize('javascript:alert(1)'), '', `${item.name}: javascript: rejected`);
            assert.equal(sanitize('file:///etc/passwd'), '', `${item.name}: file: rejected`);
            assert.equal(sanitize('data:text/html,<script>alert(1)</script>'), '', `${item.name}: data: rejected`);
            assert.equal(sanitize('http://hub.example.org/enterprise/me'), '', `${item.name}: public HTTP rejected`);
            assert.equal(sanitize('http://8.8.8.8:42000/enterprise/me'), '', `${item.name}: public IP HTTP rejected`);
            assert.equal(sanitize('http://172.15.0.1:42000/enterprise/me'), '', `${item.name}: 172.15.* non-RFC1918 HTTP rejected`);
            assert.equal(sanitize('http://172.32.0.1:42000/enterprise/me'), '', `${item.name}: 172.32.* non-RFC1918 HTTP rejected`);
            assert.equal(sanitize(''), '', `${item.name}: empty rejected`);
            assert.equal(sanitize(null), '', `${item.name}: null rejected`);
        }
    });

    test('Zero-Unsafe CSP & syntax check across all internal/enterprise/web/*.js modules', () => {
        assert.equal(fs.existsSync(path.join(ENT_WEB_DIR, 'admin.js')), false, 'Old monolithic admin.js must be deleted');
        const expectedFiles = [
            'admin_core.js',
            'admin_overview_upstream.js',
            'admin_users_profiles.js',
            'admin_ops_security.js',
            'admin_user_activity.js',
            'admin_netlab.js',
            'admin_updates.js',
            'portal.js',
        ];
        const actualFiles = fs.readdirSync(ENT_WEB_DIR).filter((f) => f.endsWith('.js')).sort();
        assert.deepEqual(actualFiles, expectedFiles.slice().sort(), 'Enterprise web JS file list must match modular split');

        const forbiddenPatterns = [
            { name: 'inline style: property', re: /\bstyle\s*:/ },
            { name: '.style.* mutation', re: /\.style\b/ },
            { name: 'innerHTML/outerHTML/insertAdjacentHTML', re: /\b(innerHTML|outerHTML|insertAdjacentHTML)\b/ },
            { name: 'eval() / new Function()', re: /\b(eval\s*\(|new\s+Function\s*\()/ },
        ];

        for (const fname of actualFiles) {
            const fp = path.join(ENT_WEB_DIR, fname);
            const src = fs.readFileSync(fp, 'utf8');
            // 1. node --check syntax validation
            execFileSync(process.execPath, ['--check', fp], { stdio: 'pipe' });
            // 2. Zero-Unsafe CSP audit
            for (const rule of forbiddenPatterns) {
                assert.equal(rule.re.test(src), false, `${fname} violated Zero-Unsafe CSP rule: ${rule.name}`);
            }
        }
    });

    test('enterprise.css enforces calm Turbo palette, tonal buttons, and mobile/tablet responsive breakpoints', () => {
        const css = fs.readFileSync(path.join(ENT_WEB_DIR, 'enterprise.css'), 'utf8');
        // Dark & Light Turbo palette tokens
        assert.ok(css.includes('--bg: #141416'), 'Dark --bg must match Turbo #141416');
        assert.ok(css.includes('--surface: #1B1B1E'), 'Dark --surface must match Turbo #1B1B1E');
        assert.ok(css.includes('--surface-2: #222226'), 'Dark --surface-2 must match Turbo #222226');
        assert.ok(css.includes('--sel-bg: rgba(255, 255, 255, 0.10)'), 'Dark --sel-bg must be present');
        assert.ok(css.includes('--text: #0A0A0C'), 'Light --text must match Turbo #0A0A0C');
        assert.ok(css.includes('--surface-2: #F7F7F8'), 'Light --surface-2 must match Turbo #F7F7F8');
        // Calm tonal buttons & no loud blue brand gradient
        assert.equal(css.includes('linear-gradient(135deg, #1a73e8'), false, 'Harsh blue gradient brand mark must be removed');
        assert.equal(css.includes('background: #d93025'), false, 'Loud solid red danger button must be replaced with tonal var(--err-soft)');
        assert.equal(css.includes('background: #f9ab00'), false, 'Loud solid yellow warn button must be replaced with tonal var(--warn-soft)');
        // Mobile & tablet responsiveness
        assert.ok(css.includes('@media (max-width: 820px)'), 'Must define 820px responsive media query');
        assert.ok(css.includes('font-size: 16px'), 'Mobile inputs must use 16px font-size to prevent iOS zoom');
        assert.ok(css.includes('min-height: 40px'), 'Mobile buttons/nav must have >=40px touch targets');
        assert.ok(css.includes('overflow-x: clip'), 'Body/layout must use overflow-x: clip to prevent horizontal overflow while keeping sticky sidebar working');
    });

    test('Sidebar navigation order, always-visible optional 2FA login, and Users/Profiles/Usage/Security redesign contracts', () => {
        const usersProfilesSrc = fs.readFileSync(path.join(ENT_WEB_DIR, 'admin_users_profiles.js'), 'utf8');
        assert.equal(usersProfilesSrc.includes('Custom / Default'), false, 'Custom / Default option must be removed');
        assert.equal(/\bBonus\b/i.test(usersProfilesSrc), false, 'All Bonus UI/labels must be removed');
        assert.equal(usersProfilesSrc.includes('Token Counting Mode'), false, 'Token Counting Mode select must be removed');
        assert.ok(usersProfilesSrc.includes("counting_mode: 'cache90'"), 'Profiles must always submit counting_mode: cache90');
        assert.ok(usersProfilesSrc.includes('90% prompt-cache baseline'), 'Profiles header must include cache90 helper note');

        const { appEl, ns } = loadAdminBundle();

        // 1. Admin login always renders optional 2FA TOTP input even when adminTotpEnabled is false
        ns.state.authed = false;
        ns.state.adminTotpEnabled = false;
        ns.render();
        const totpInput = appEl.querySelector('#adm-t');
        assert.ok(totpInput, 'Admin login must ALWAYS render optional TOTP input');
        assert.equal(totpInput.placeholder, '2FA Code (if enabled)');

        // 2. Exact sidebar navigation order
        ns.state.authed = true;
        ns.state.tab = 'overview';
        ns.render();
        const navBtns = appEl.querySelectorAll('.ent-nav-btn');
        const navOrder = navBtns.map((b) => [b.getAttribute('data-nav-id'), b.textContent]);
        assert.deepEqual(navOrder, [
            ['overview', 'Overview'],
            ['users', 'Users'],
            ['profiles', 'Quota Profiles'],
            ['upstream', 'Upstream Pool'],
            ['usage', 'Usage & Audit'],
            ['security', 'Security'],
            ['network', 'Network & Proxy'],
            ['updates', 'System & Updates'],
            ['logs', 'Logs'],
        ]);

        // 2b. Upstream Account Pool Quotas must render Gemini Pool BEFORE Claude Pool
        ns.state.upstreamAccounts = [
            {
                id: 'up-1', email: 'pool@example.com', tier: 'Ultra', plan: 'Google AI Ultra', enabled: true, model_count: 10,
                quotas: [
                    { family: 'claude', window: '5h', percent: 100, reset_time: '' },
                    { family: 'claude', window: 'weekly', percent: 100, reset_time: '' },
                    { family: 'gemini', window: '5h', percent: 90, reset_time: '' },
                    { family: 'gemini', window: 'weekly', percent: 95, reset_time: '' },
                ],
            },
        ];
        ns.state.tab = 'overview';
        ns.render();
        const poolHdrs = appEl.querySelectorAll('.ent-pool-box-hdr').map((n) => n.textContent);
        assert.ok(poolHdrs.length >= 2 && poolHdrs[0].includes('Gemini Pool') && poolHdrs[1].includes('Claude Pool'),
            `Expected Gemini Pool before Claude Pool, got: ${JSON.stringify(poolHdrs)}`);

        // 3. Users tab: only actual profiles (with Default tag, no Custom / Default), 2 crisp row actions, 4-tab Manage panel, NO admin password on Delete
        ns.state.profiles = [
            { id: 'prof-1', name: 'Standard', is_default: true, limit_5h_tokens: 16e6, limit_weekly_tokens: 80e6, allowed_models: ['*'] },
            { id: 'prof-2', name: 'Pro', is_default: false, limit_5h_tokens: 32e6, limit_weekly_tokens: 160e6, allowed_models: ['*'] },
        ];
        ns.state.users = [
            {
                user: { id: 'u1', username: 'alice', display_name: 'Alice', status: 'active', quota_profile_id: 'prof-1', max_concurrent_streams: 2, allowed_cidrs: [] },
                quota: { quotas: [], allowed_models: [] },
            },
        ];
        ns.state.tab = 'users';
        ns.state.expandedUser = { u1: 'manage' };
        ns.state.manageUserTab = { u1: 'quota' };
        ns.render();
        const usersText = appEl.textContent;
        assert.ok(usersText.includes('Standard (Default)'), 'Default profile must be labeled (Default)');
        assert.equal(usersText.includes('Custom / Default'), false, 'Rendered Users view must not contain Custom / Default');
        assert.ok(usersText.includes('Invite (24h)'), 'User row must include Invite (24h) button');
        assert.ok(usersText.includes('Reset 5h Quota'), 'Manage Quota tab must include Reset 5h Quota');
        assert.ok(usersText.includes('Reset Weekly Quota'), 'Manage Quota tab must include Reset Weekly Quota');
        assert.equal(/Grant Bonus|\+Bonus/i.test(usersText), false, 'Manage panel must not contain Bonus controls');
        assert.equal(usersProfilesSrc.includes('step_up_password'), false, 'Delete User must not require admin step-up password');
        assert.equal(usersProfilesSrc.includes('Admin Password'), false, 'Delete User UI must not show Admin Password input');

        // 4. Usage & Audit tab renders 3 sub-tabs, SVG chart, and Ultra Quota Burn Correlation
        ns.state.tab = 'usage';
        ns.state.usageSubTab = 'analytics';
        ns.state.usageSummary = {
            totals: { input_tokens: 500000, cache_read_tokens: 450000, cache_hit_pct: 90, output_tokens: 5000, thoughts_tokens: 1000, effective_tokens: 500000, cache_savings_usd: 1.25, avg_ttft_ms: 420, avg_tok_per_sec: 85.4, requests: 12 },
            timeline: [{ bucket: '2026-01-01 10:00', effective_tokens: 200000, input_tokens: 200000, cache_read_tokens: 180000 }],
            ultra_burn: [{ account: 'pool@example.com', family: 'gemini', window: '5h', quota_drop_pct: 10, tokens_per_1pct: 1600000, est_100pct_capacity: 160000000, avg_cache_hit_pct: 90 }],
            by_user: [], by_model: [], by_upstream: [],
        };
        ns.render();
        const segBtns = appEl.querySelectorAll('.ent-seg-btn').map((b) => b.textContent);
        assert.deepEqual(segBtns, ['Usage Analytics', 'Request Ledger (Turns)', 'User Activity', 'Audit Log']);
        assert.ok(appEl.querySelector('.ent-chart-svg'), 'Usage Analytics must render CSP-safe SVG timeline chart');
        assert.ok(appEl.textContent.includes('Ultra Quota Burn Correlation'), 'Usage Analytics must render Ultra Quota Burn Correlation card');

        // 4b. User Activity sub-tab and in-page System & Updates notice (no sidebar dot)
        ns.state.usageSubTab = 'activity';
        ns.state.activitySummary = { logins_24h: 3, connects_24h: 2, failures_24h: 1, unique_users_24h: 2, unique_ips_24h: 2 };
        ns.state.activity = [
            { id: 1, user_id: 'u1', username: 'alice', event_type: 'user_login_failed', status: 'error', reason: 'invalid_password', ip: '198.51.100.10', created_at: '2026-01-02T10:00:00Z' },
        ];
        ns.render();
        assert.ok(appEl.textContent.includes('User Login, Connection & Failure Log'), 'User Activity sub-tab must render');
        assert.ok(appEl.textContent.includes('Wrong password'), 'User Activity must translate failure reasons');

        ns.state.tab = 'updates';
        ns.state.updateInfo = { current_version: '4.1.63', latest_version: '4.1.65', update_available: true, writable: false };
        ns.render();
        assert.equal(appEl.querySelectorAll('.ent-nav-dot').length, 0, 'Sidebar must not render unexplained update dot');
        assert.ok(appEl.textContent.includes('NEW RELEASE AVAILABLE'), 'System & Updates page must explain available release clearly inside page');
        assert.ok(appEl.textContent.includes('v4.1.65 is available on GitHub Releases'), 'System & Updates banner must compare latest vs running version');

        // 5. Security tab renders Session & Reset Policy controls
        ns.state.tab = 'security';
        ns.state.config = { admin_session_idle_hours: 168, admin_session_max_days: 30, weekly_reset_mode: 'auto', sync_5h_with_upstream: true, max_token_subnets: 2 };
        ns.state.secDraft = null;
        ns.render();
        const secText = appEl.textContent;
        assert.ok(secText.includes('Session & Reset Policy'), 'Security tab must render Session & Reset Policy card');
        assert.ok(secText.includes('Sign Out All Other Admin Sessions'), 'Security tab must include revoke-all sessions button');
        assert.ok(secText.includes('Sync 5h Window with Upstream'), 'Security tab must include Sync 5h Window checkbox');
    });

    test('admin_core + admin_ops_security preserve log scrollTop on in-place refresh and stop timer on 401', async () => {
        let nextFetchStatus = 200;
        const { appEl, ns, getClearedIntervals } = loadAdminBundle(async () => ({
            status: nextFetchStatus,
            json: async () => (nextFetchStatus === 200 ? { ok: true } : { ok: false, error: 'unauthorized' }),
        }));

        assert.ok(ns && typeof ns.stopLogTimer === 'function', 'admin_core must expose window.__agyEntAdmin');
        assert.equal(typeof ns.renderOverview, 'function');
        assert.equal(typeof ns.renderUsers, 'function');
        assert.equal(typeof ns.renderProfiles, 'function');
        assert.equal(typeof ns.renderLogs, 'function');
        assert.equal(typeof ns.updateLogConsoleInPlace, 'function');

        // Test in-place log refresh preserves scrollTop without wiping #app
        ns.state.authed = true;
        ns.state.tab = 'logs';
        ns.state.logs = [{ time: '2026-01-01T00:00:00Z', level: 'info', category: 'system', message: 'first entry' }];
        ns.render();
        const logConsoleBefore = appEl.querySelector('.ent-log-console');
        assert.ok(logConsoleBefore, 'renderLogs must create .ent-log-console');
        logConsoleBefore.scrollTop = 77;
        ns.state.logs.push({ time: '2026-01-01T00:00:03Z', level: 'warn', category: 'proxy', message: 'second entry' });
        ns.updateLogConsoleInPlace();
        const logConsoleAfter = appEl.querySelector('.ent-log-console');
        assert.strictEqual(logConsoleAfter, logConsoleBefore, 'In-place update must keep exact .ent-log-console DOM node');
        assert.equal(logConsoleAfter.scrollTop, 77, 'In-place update must preserve scrollTop');
        assert.equal(logConsoleAfter.children.length, 2, 'In-place update must render updated log entries');

        // Test stopLogTimer resets logAutoRefresh and 401 invokes stopLogTimer
        ns.state.logTimer = 99;
        ns.state.logAutoRefresh = true;
        nextFetchStatus = 401;
        await ns.api('/enterprise/api/admin/logs', 'GET');
        assert.equal(ns.state.logTimer, null, '401 must clear logTimer');
        assert.equal(ns.state.logAutoRefresh, false, '401 must reset logAutoRefresh to false');
        assert.equal(ns.state.authed, false, '401 must de-authenticate admin state');
        assert.equal(getClearedIntervals(), 1, 'clearInterval must be invoked on 401');
    });

    test('portal.js includes optional totp_code input and isolates user vs admin auth role queries', () => {
        const portalSrc = fs.readFileSync(path.join(ENT_WEB_DIR, 'portal.js'), 'utf8');
        const adminCoreSrc = fs.readFileSync(path.join(ENT_WEB_DIR, 'admin_core.js'), 'utf8');
        assert.ok(portalSrc.includes("payload.totp_code = pwTotp.value.trim()"), 'portal.js must send optional totp_code on password change');
        assert.ok(portalSrc.includes('/enterprise/api/auth/me?role=user'), 'portal.js must query role=user');
        assert.ok(portalSrc.includes('/enterprise/api/auth/logout?role=user'), 'portal.js must logout role=user only');
        assert.ok(adminCoreSrc.includes('/enterprise/api/auth/me?role=admin'), 'admin_core.js must query role=admin');
        assert.ok(adminCoreSrc.includes('/enterprise/api/auth/logout?role=admin'), 'admin_core.js must logout role=admin only');
    });

    test('enterprise UI defaults to light theme, centers ultrawide layout, stacks breakdown tables cleanly, and supports Today range', () => {
        const css = fs.readFileSync(path.join(ENT_WEB_DIR, 'enterprise.css'), 'utf8');
        const adminHtml = fs.readFileSync(path.join(ENT_WEB_DIR, 'admin.html'), 'utf8');
        const portalHtml = fs.readFileSync(path.join(ENT_WEB_DIR, 'portal.html'), 'utf8');
        const adminCore = fs.readFileSync(path.join(ENT_WEB_DIR, 'admin_core.js'), 'utf8');
        const portalSrc = fs.readFileSync(path.join(ENT_WEB_DIR, 'portal.js'), 'utf8');
        const opsSec = fs.readFileSync(path.join(ENT_WEB_DIR, 'admin_ops_security.js'), 'utf8');

        assert.match(adminHtml, /<body data-theme="light">/);
        assert.match(portalHtml, /<body data-theme="light">/);
        assert.match(adminCore, /localStorage\.getItem\('ent_theme'\)\s*\|\|\s*'light'/);
        assert.match(portalSrc, /localStorage\.getItem\('ent_theme'\)\s*\|\|\s*'light'/);
        assert.match(css, /\.ent-main\s*\{[\s\S]*?max-width:\s*1680px;[\s\S]*?margin-inline:\s*auto;/);
        assert.match(css, /@media\s*\(min-width:\s*1800px\)/);
        assert.match(css, /\.ent-table td\.ent-mono[\s\S]*?white-space:\s*nowrap;/);
        assert.match(css, /\.ent-table th\.ent-num,\s*\.ent-table td\.ent-num[\s\S]*?tabular-nums;/);
        assert.doesNotMatch(opsSec, /ent-grid2[\s\S]{0,160}Breakdown by Model/);
        assert.match(opsSec, /\['today',\s*'Today'\]/);
        assert.match(adminCore, /if \(f\.range === 'today'\)[\s\S]*?tz_offset/);

        // Behavioral check: empty localStorage boots admin in light theme and attaches tz_offset for Today range.
        const saved = {};
        const lightCtx = vm.createContext({
            window: {},
            document: {
                readyState: 'loading',
                body: { attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } },
                getElementById: () => makeMiniNode('div'),
                createElement: (t) => makeMiniNode(t),
                createTextNode: (t) => ({ textContent: String(t) }),
                addEventListener: () => {},
            },
            localStorage: { getItem: (k) => saved[k] || null, setItem: (k, v) => { saved[k] = v; } },
            URL, URLSearchParams, Date, Math, Number, String, Boolean, Array, Object, JSON, Promise,
            setTimeout, clearTimeout, setInterval: () => 1, clearInterval: () => {},
            fetch: async () => ({ status: 200, json: async () => ({ ok: true }) }),
        });
        lightCtx.window = lightCtx;
        lightCtx.window.location = { hash: '', pathname: '/enterprise/admin', search: '', origin: 'http://127.0.0.1' };
        lightCtx.window.history = { replaceState: () => {} };
        lightCtx.window.addEventListener = () => {};
        vm.runInContext(adminCore, lightCtx);
        assert.equal(lightCtx.window.__agyEntAdmin.state.theme, 'light', 'empty localStorage must default to light theme');
        assert.equal(lightCtx.document.body.attrs['data-theme'], 'light');
        assert.equal(lightCtx.window.__agyEntAdmin.state.usageFilters.range, 'today', 'usageFilters.range must default to today');
        const qs = lightCtx.window.__agyEntAdmin.buildUsageQueryParams(false);
        assert.equal(qs.get('range'), 'today');
        assert.ok(qs.get('tz_offset') !== null && qs.get('tz_offset') !== '', 'today range must include tz_offset');

        // Custom DNS mode & presets wired cleanly in Enterprise Admin UI and NetLab.
        const netlabSrc = fs.readFileSync(path.join(ENT_WEB_DIR, 'admin_netlab.js'), 'utf8');
        assert.match(opsSec, /\['dns',\s*'Anti-Sanction \/ Custom DNS/);
        assert.match(opsSec, /dns_servers/);
        assert.match(opsSec, /dns_probes/);
        assert.match(opsSec, /free\.shecan\.ir/);
        assert.match(netlabSrc, /mode === 'dns'/);
    });

    test('03_accounts_and_guards.js does not pollute window.__agyEntLoginUI and patch UI adheres to security & privacy contracts', () => {
        const accountsGuardsSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '03_accounts_and_guards.js'), 'utf8');
        assert.equal(accountsGuardsSrc.includes('__agyEntLoginUI'), false, '03_accounts_and_guards.js must not touch window.__agyEntLoginUI');

        const providersSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '05_providers_and_patches_tabs.js'), 'utf8');
        const forbiddenLanIP = ['192', '168', '10', '122'].join('.');
        assert.equal(providersSrc.includes(forbiddenLanIP), false, '05_providers_and_patches_tabs.js must not contain hardcoded personal LAN IP');
        assert.equal(/\binnerHTML\b/.test(providersSrc), false, '05_providers_and_patches_tabs.js must not use innerHTML');
        assert.equal(/(?<![A-Za-z0-9_])fetch\s*\(/.test(providersSrc), false, '05_providers_and_patches_tabs.js must use agyFetch instead of raw fetch');

        const selectorRenderSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'multi_account_parts', '02_selector_render.js'), 'utf8');
        assert.match(
            selectorRenderSrc,
            /state\?\.patches_enabled\?\.auto_updater\s*!==\s*false[\s\S]{0,180}Enterprise Hub/,
            'Enterprise Hub menu button must be guarded by state?.patches_enabled?.auto_updater !== false'
        );

        const stateWidgetsSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'multi_account_parts', '01_state_and_widgets.js'), 'utf8');
        assert.equal(
            /enterprise_hub[\s\S]{0,120}color:#60a5fa/.test(stateWidgetsSrc),
            false,
            'Enterprise Hub badge must not hardcode light-theme-failing #60a5fa'
        );
    });

    test('Phase 6 offline-resilience: bundled PDF/RTL fonts, chained CSP hooks, IDE bridge, banner & updater fixes', async () => {
        // 1. response_exporter omits Google Fonts <link> when bundled Vazirmatn base64 is embedded.
        const exporter = require(path.join(ROOT, 'bin', 'lib', 'patch', 'response_export', 'response_exporter.js'));
        const htmlWithFont = exporter.markdownToPrintableHtml('سلام دنیا', { title: 'Test', fontBase64: 'AAAA' });
        assert.equal(htmlWithFont.includes('fonts.googleapis.com'), false, 'Bundled base64 font must omit Google Fonts stylesheet');
        const htmlNoFont = exporter.markdownToPrintableHtml('سلام دنیا', { title: 'Test', fontBase64: '' });
        assert.equal(htmlNoFont.includes('fonts.googleapis.com'), true, 'Empty fontBase64 may fall back to Google Fonts stylesheet');

        // 2. rtl_styles guards Google Fonts fallback when bundled font or offline/Enterprise mode is active.
        const rtlStyles = require(path.join(ROOT, 'bin', 'lib', 'patch', 'rtl', 'rtl_styles.js'));
        assert.equal(rtlStyles.ensureGoogleFontLink({ createElement: () => { throw new Error('must not create link'); } }, 'AAAA'), false);
        const origAct = globalThis.__antigravityActiveAccount;
        try {
            globalThis.__antigravityActiveAccount = { provider: 'enterprise_hub', email: 'enterprise-alice-1234' };
            assert.equal(rtlStyles.buildBaseFontCSS('').includes('fonts.googleapis.com'), false, 'Enterprise mode must suppress @import Google Fonts');
            assert.equal(rtlStyles.buildDynamicCSS({}, '').includes('fonts.googleapis.com'), false, 'Enterprise mode must suppress dynamic @import Google Fonts');
            assert.equal(rtlStyles.ensureGoogleFontLink({ createElement: () => { throw new Error('must not create link'); } }, ''), false);
        } finally {
            globalThis.__antigravityActiveAccount = origAct;
        }

        // 3. Chained globalThis.__agyRegisterHeadersHook composes router-csp and rtl-fonts-csp without clobbering.
        const rtlAppSrc = fs.readFileSync(path.join(ROOT, 'bin', 'lib', 'patch', 'rtl', 'rtl_app_hook.js'), 'utf8');
        const rtlIdeSrc = fs.readFileSync(path.join(ROOT, 'bin', 'lib', 'patch', 'rtl', 'rtl_ide_main.js'), 'utf8');
        const updMainSrc = fs.readFileSync(path.join(ROOT, 'bin', 'lib', 'patch', 'auto_updater_ide_main.js'), 'utf8');
        const ideMainSrc = fs.readFileSync(path.join(ROOT, 'bin', 'lib', 'patch', 'antigravity-multi-account-ide.js'), 'utf8');
        for (const [name, src] of [['rtl_app_hook.js', rtlAppSrc], ['rtl_ide_main.js', rtlIdeSrc], ['auto_updater_ide_main.js', updMainSrc], ['antigravity-multi-account-ide.js', ideMainSrc]]) {
            assert.match(src, /globalThis\.__agyRegisterHeadersHook/, `${name} must use shared __agyRegisterHeadersHook chain`);
        }
        const hookCtx = { globalThis: {}, Map };
        hookCtx.globalThis = hookCtx;
        vm.runInNewContext(`${extractFunction(ideMainSrc, 'registerChainedHeadersHook')}\nthis.reg = registerChainedHeadersHook;`, hookCtx);
        let registeredFn = null;
        const fakeSes = { webRequest: { onHeadersReceived: (fn) => { registeredFn = fn; } } };
        hookCtx.reg(fakeSes, 'router-csp', (_d, h) => ({ ...h, 'content-security-policy': [h['content-security-policy'][0].replace('connect-src ', 'connect-src http://127.0.0.1:41999 ')] }));
        hookCtx.reg(fakeSes, 'rtl-fonts-csp', (_d, h) => ({ ...h, 'content-security-policy': [h['content-security-policy'][0] + '; font-src data:'] }));
        let finalOut = null;
        registeredFn({ responseHeaders: { 'content-security-policy': ["default-src 'self'; connect-src 'self'"] } }, (res) => { finalOut = res; });
        assert.match(finalOut.responseHeaders['content-security-policy'][0], /127\.0\.0\.1:41999/);
        assert.match(finalOut.responseHeaders['content-security-policy'][0], /font-src data:/);

        // 4. IDE main hook env sanitization, NO_PROXY '*' strip, 5000ms daemon wait, and LS restart bridge.
        assert.match(ideMainSrc, /rawParts\.filter\(s => s !== '\*'\)/);
        assert.match(ideMainSrc, /GOOGLE_GEMINI_BASE_URL/);
        assert.match(ideMainSrc, /BAICODE_ENDPOINT_URL/);
        assert.match(ideMainSrc, /AICODE_PREDICTION_ENDPOINT_URL/);
        assert.match(ideMainSrc, /process\.env\.SSL_CERT_FILE === '\/etc\/ssl\/cert\.pem'/);
        assert.match(ideMainSrc, /ensureGoDaemonRunning\(rPort,\s*5000\)/);
        assert.match(ideMainSrc, /restartLanguageServer:\s*async/);
        assert.match(ideMainSrc, /relaunchApp:\s*async/);

        // 5. Selector, events, mount, vpn_banner, and auto_updater_parts fixes.
        const selRenderSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'multi_account_parts', '02_selector_render.js'), 'utf8');
        assert.equal(selRenderSrc.includes('executeLogoutAccount'), false, 'Undefined executeLogoutAccount must be replaced with doLogout');
        const eventsSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'multi_account_parts', '03_events_and_lifecycle.js'), 'utf8');
        assert.match(eventsSrc, /ls_restart_requested/);
        assert.match(eventsSrc, /accounts_updated/);
        const mountSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'mount.js'), 'utf8');
        assert.match(mountSrc, /startsWith\('enterprise-'\)/);
        assert.match(mountSrc, /targetProv === 'enterprise_hub'/);
        assert.match(mountSrc, /new AbortController\(\)/);
        const vpnSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'vpn_banner.js'), 'utf8');
        assert.match(vpnSrc, /st\.accountsCount === 0/);
        assert.match(vpnSrc, /antigravity:account-switched/);
        assert.match(vpnSrc, /Enterprise Hub Direct/);
        const accTabSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '03_accounts_and_guards.js'), 'utf8');
        assert.match(accTabSrc, /prov === 'enterprise_hub' \? 'ENTERPRISE'/);
        assert.match(accTabSrc, /\/api\/enterprise\/client\/refresh/);
        const provTabSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '05_providers_and_patches_tabs.js'), 'utf8');
        assert.equal(provTabSrc.includes('turbo-auto-updater-overlay'), false, 'Old overlay ID typo must be replaced with suite-turbo-modal-backdrop');
        assert.match(provTabSrc, /await fetchCheck\(false\);[\s\S]{0,300}antigravity:account-switched/);
        const coreApiSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '01_core_theme_and_api.js'), 'utf8');
        assert.match(coreApiSrc, /agyFetchWithTimeout[\s\S]{0,300}12000/);
        const ctrlTabSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '02_control_tab.js'), 'utf8');
        assert.match(ctrlTabSrc, /discoveryError/);
        const netTabSrc = fs.readFileSync(path.join(PATCH_UI_DIR, 'auto_updater_parts', '06_system_tabs_and_modal.js'), 'utf8');
        assert.match(netTabSrc, /Enterprise Hub Direct/);
    });
});
