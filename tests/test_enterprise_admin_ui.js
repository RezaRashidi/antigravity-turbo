'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function makeNode(tag) {
    return {
        tagName: String(tag || 'div').toUpperCase(),
        className: '',
        textContent: '',
        value: '',
        disabled: false,
        attrs: {},
        children: [],
        listeners: {},
        setAttribute(k, v) { this.attrs[k] = String(v); },
        getAttribute(k) { return this.attrs[k]; },
        appendChild(c) { this.children.push(c); return c; },
        addEventListener(ev, fn) { this.listeners[ev] = fn; },
    };
}

function loadAdminCore({ initialHash = '', fetchImpl } = {}) {
    const replacedHashes = [];
    const clearedTimers = [];
    let nextTimerId = 1;
    const appEl = makeNode('div');
    const storage = new Map();
    const docListeners = {};
    const winListeners = {};

    const sandbox = {
        console,
        URL,
        URLSearchParams,
        Date,
        Math,
        Set,
        Map,
        Promise,
        Number,
        String,
        Boolean,
        Array,
        Object,
        JSON,
        setInterval: () => nextTimerId++,
        clearInterval: (id) => clearedTimers.push(id),
        setTimeout: () => 0,
        clearTimeout: () => {},
        localStorage: {
            getItem: (k) => storage.get(k) || null,
            setItem: (k, v) => storage.set(k, String(v)),
        },
        document: {
            hidden: false,
            body: makeNode('body'),
            getElementById: (id) => (id === 'app' ? appEl : null),
            createElement: makeNode,
            createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
            createElementNS: (_ns, tag) => makeNode(tag),
            querySelector: () => null,
            addEventListener: (ev, fn) => { docListeners[ev] = fn; },
        },
        fetch: fetchImpl || (async () => ({ status: 200, json: async () => ({ ok: true }) })),
        window: null,
    };
    sandbox.window = {
        __agyEntAdmin: {},
        location: { hash: initialHash, origin: 'http://127.0.0.1:42000' },
        history: {
            replaceState: (_s, _t, url) => {
                replacedHashes.push(String(url));
                sandbox.window.location.hash = String(url);
            },
        },
        addEventListener: (ev, fn) => { winListeners[ev] = fn; },
        navigator: {},
    };

    const corePath = path.join(__dirname, '..', 'internal', 'enterprise', 'web', 'admin_core.js');
    const code = fs.readFileSync(corePath, 'utf8');
    vm.runInNewContext(code, sandbox, { filename: 'admin_core.js' });
    return { NS: sandbox.window.__agyEntAdmin, sandbox, replacedHashes, clearedTimers, docListeners, winListeners };
}

test('admin_core parseRouteFromHash enforces strict allowlist and safe fallback', () => {
    const { NS } = loadAdminCore();
    const cases = [
        ['', { tab: 'overview', usageSubTab: 'analytics' }],
        ['#overview', { tab: 'overview', usageSubTab: 'analytics' }],
        ['#users', { tab: 'users', usageSubTab: 'analytics' }],
        ['#profiles', { tab: 'profiles', usageSubTab: 'analytics' }],
        ['#upstream', { tab: 'upstream', usageSubTab: 'analytics' }],
        ['#usage', { tab: 'usage', usageSubTab: 'analytics' }],
        ['#usage/analytics', { tab: 'usage', usageSubTab: 'analytics' }],
        ['#usage/turns', { tab: 'usage', usageSubTab: 'turns' }],
        ['#usage/activity', { tab: 'usage', usageSubTab: 'activity' }],
        ['#usage/audit', { tab: 'usage', usageSubTab: 'audit' }],
        ['#security', { tab: 'security', usageSubTab: 'analytics' }],
        ['#network', { tab: 'network', usageSubTab: 'analytics' }],
        ['#logs', { tab: 'logs', usageSubTab: 'analytics' }],
        ['#__proto__', { tab: 'overview', usageSubTab: 'analytics' }],
        ['#constructor', { tab: 'overview', usageSubTab: 'analytics' }],
        ['#<script>alert(1)</script>', { tab: 'overview', usageSubTab: 'analytics' }],
        ['#usage/invalid', { tab: 'usage', usageSubTab: 'analytics' }],
        ['#usage/__proto__', { tab: 'usage', usageSubTab: 'analytics' }],
    ];
    for (const [hash, want] of cases) {
        assert.deepEqual(JSON.parse(JSON.stringify(NS.parseRouteFromHash(hash))), want, `hash=${hash}`);
    }
});

test('admin_core syncRouteHash writes canonical hash via replaceState', () => {
    const { NS, replacedHashes } = loadAdminCore();
    NS.state.tab = 'usage';
    NS.state.usageSubTab = 'turns';
    NS.syncRouteHash(true);
    assert.deepEqual(replacedHashes, ['#usage/turns']);

    NS.state.tab = 'logs';
    NS.syncRouteHash(true);
    assert.deepEqual(replacedHashes, ['#usage/turns', '#logs']);
});

test('admin_core stopAllPollTimers clears logTimer, overviewPollTimer, and usagePollTimer', () => {
    const { NS, clearedTimers } = loadAdminCore();
    NS.state.logTimer = 101;
    NS.state.logAutoRefresh = true;
    NS.state.overviewPollTimer = 151;
    NS.state.usagePollTimer = 202;
    NS.state.activityPollTimer = 303;
    NS.stopAllPollTimers();
    assert.equal(NS.state.logTimer, null);
    assert.equal(NS.state.logAutoRefresh, false);
    assert.equal(NS.state.overviewPollTimer, null);
    assert.equal(NS.state.usagePollTimer, null);
    assert.equal(NS.state.activityPollTimer, null);
    assert.deepEqual(clearedTimers, [101, 151, 202, 303]);
});

test('admin_core fetchUsageTurns guards overlapping calls and keeps silent errors out of global msg', async () => {
    let resolveReq;
    let calls = 0;
    const { NS } = loadAdminCore({
        fetchImpl: () => {
            calls++;
            return new Promise((resolve) => {
                resolveReq = resolve;
            });
        },
    });
    NS.state.msg = '';
    const p1 = NS.fetchUsageTurns({ silent: true, highlightNew: true });
    const p2 = NS.fetchUsageTurns({ silent: true, highlightNew: true });
    assert.equal(await p2, false, 'overlapping call must be skipped');
    assert.equal(calls, 1, 'only one fetch should be in flight');
    resolveReq({ status: 500, json: async () => ({ ok: false, error: 'boom' }) });
    assert.equal(await p1, false);
    assert.equal(NS.state.usageTurnsInFlight, false);
    assert.equal(NS.state.usageTurnsSyncErr, 'Sync failed — retrying');
    assert.equal(NS.state.msg, '', 'silent poll error must not overwrite global toast');
});

test('admin_core fetchUsageTurns highlights only newly arrived rows on subsequent polls', async () => {
    let turnSet = [{ id: 't1', model_id: 'gemini-4-neon-high', status_code: 200 }];
    const { NS } = loadAdminCore({
        fetchImpl: async () => ({
            status: 200,
            json: async () => ({ ok: true, turns: turnSet, total: turnSet.length, page: 1, limit: 50 }),
        }),
    });
    assert.equal(await NS.fetchUsageTurns({ silent: true, highlightNew: true }), true);
    assert.equal(NS.state.usageNewTurnKeys.size, 0, 'initial load must not pulse all rows as new');

    turnSet = [
        { id: 't2', model_id: 'gemini-4-neon-high', status_code: 200 },
        { id: 't1', model_id: 'gemini-4-neon-high', status_code: 200 },
    ];
    assert.equal(await NS.fetchUsageTurns({ silent: true, highlightNew: true }), true);
    assert.equal(NS.state.usageNewTurnKeys.has('t2'), true);
    assert.equal(NS.state.usageNewTurnKeys.has('t1'), false);
    assert.ok(NS.state.usageTurnsLastUpdated.length === 8, 'expected HH:MM:SS timestamp');
});

test('admin_users_profiles sortUserRows sorts cleanly by 5h, weekly, pct, streams, and username', () => {
    const { NS, sandbox } = loadAdminCore();
    const upPath = path.join(__dirname, '..', 'internal', 'enterprise', 'web', 'admin_users_profiles.js');
    vm.runInNewContext(fs.readFileSync(upPath, 'utf8'), sandbox, { filename: 'admin_users_profiles.js' });

    const mk = (username, g5u, g5l, gwu, gwl, streams) => ({
        user: { id: username, username },
        active_streams: streams,
        quota: {
            quotas: [
                { family: 'gemini', window: '5h', used_tokens: g5u, limit_tokens: g5l },
                { family: 'gemini', window: 'weekly', used_tokens: gwu, limit_tokens: gwl },
                { family: 'claude', window: '5h', used_tokens: 0, limit_tokens: 1_000_000 },
                { family: 'claude', window: 'weekly', used_tokens: 0, limit_tokens: 5_000_000 },
            ],
        },
    });
    const rows = [
        mk('alpha', 1_000_000, 10_000_000, 40_000_000, 80_000_000, 0),
        mk('bravo', 8_000_000, 10_000_000, 10_000_000, 80_000_000, 1),
        mk('charlie', 2_000_000, 2_000_000, 20_000_000, 80_000_000, 3),
    ];
    const ids = (mode) => NS.sortUserRows(rows, mode).map((r) => r.user.username);
    assert.deepEqual(ids('used_5h_desc'), ['bravo', 'charlie', 'alpha']);
    assert.deepEqual(ids('used_weekly_desc'), ['alpha', 'charlie', 'bravo']);
    assert.deepEqual(ids('used_pct_desc'), ['charlie', 'bravo', 'alpha']);
    assert.deepEqual(ids('streams_desc'), ['charlie', 'bravo', 'alpha']);
    assert.deepEqual(ids('username_asc'), ['alpha', 'bravo', 'charlie']);
});

test('all admin UI bundles render overview (with live stream speeds), users, and usage tabs without ReferenceError', () => {
    const { NS, sandbox } = loadAdminCore();
    const webDir = path.join(__dirname, '..', 'internal', 'enterprise', 'web');
    for (const f of ['admin_overview_upstream.js', 'admin_users_profiles.js', 'admin_ops_security.js']) {
        vm.runInNewContext(fs.readFileSync(path.join(webDir, f), 'utf8'), sandbox, { filename: f });
    }
    NS.state.authed = true;
    NS.state.username = 'admin';
    NS.state.overview = {
        active_streams: 3,
        active_stream_users: 2,
        live_streams: [
            { user_id: 'u1', username: 'alice', model_id: 'gemini-4-neon-high', upstream_account: 'up@example.com', phase: 'streaming', elapsed_sec: 8, live_tok_per_sec: 100, est_tokens: 800, exact_tokens: false, waiting_content: false },
            { user_id: 'u1', username: 'alice', model_id: 'gemini-4-neon-high', upstream_account: 'up@example.com', phase: 'streaming', elapsed_sec: 8, live_tok_per_sec: 100, est_tokens: 800, exact_tokens: false, waiting_content: false },
            { user_id: 'u2', username: 'bob', model_id: 'gemini-helium-high', upstream_account: 'up@example.com', phase: 'thinking', elapsed_sec: 4, live_tok_per_sec: 0, waiting_content: false },
        ],
    };
    NS.state.usageSummary = {
        totals: {
            requests: 10, input_tokens: 10000, cache_read_tokens: 8000, output_tokens: 1000, thoughts_tokens: 200,
            effective_tokens: 2500, e2e_tok_per_sec: 119.0, decode_tok_per_sec: 218.3, avg_ttft_ms: 4309, p50_ttft_ms: 2500,
            peak_concurrent: 3, exclude_utility: true,
        },
        by_model: [{ key: 'gemini-4-neon-high', requests: 10, input_tokens: 10000, cache_hit_pct: 80, p50_ttft_ms: 2500, e2e_tok_per_sec: 119.0, effective_tokens: 2500, cache_savings_usd: 0.1 }],
        by_upstream: [{ key: 'up@example.com', requests: 10, input_tokens: 10000, cache_hit_pct: 80, p50_ttft_ms: 2500, e2e_tok_per_sec: 119.0, effective_tokens: 2500, cache_savings_usd: 0.1 }],
        timeline: [],
        ultra_capacity_summary: [{
            account_email: 'up@example.com',
            family: 'gemini',
            ratio_weekly_to_5h: 2.9,
            window_5h: { est_100pct_eff_gross: 1120000000, est_100pct_eff_net: 1320000000, est_100pct_raw_gross: 1170000000, est_100pct_usd_gross: 274, est_100pct_usd_net: 324, sample_count: 32, confidence: 'high' },
            window_weekly: { est_100pct_eff_gross: 3130000000, est_100pct_eff_net: 4320000000, est_100pct_raw_gross: 3240000000, est_100pct_usd_gross: 773, est_100pct_usd_net: 1065, sample_count: 25, confidence: 'medium' },
        }],
        ultra_burn: [
            { account_email: 'up@example.com', family: 'gemini', window: '5h', from_at: '2026-12-29T06:30:00Z', to_at: '2026-12-29T11:26:00Z', gross_drop_pct: 12.7, net_drop_pct: 10.7, tokens_per_1pct: 11100000, est_100pct_tokens: 1110000000, est_100pct_usd: 274, avg_cache_hit_pct: 95.1, confidence: 'high', sample_count: 32 },
            { account_email: 'up@example.com', family: 'gemini', window: '5h', from_at: '2026-12-28T19:19:00Z', to_at: '2026-12-28T19:29:00Z', gross_drop_pct: 0.2, net_drop_pct: 0.2, tokens_per_1pct: 13500000, est_100pct_tokens: 1350000000, avg_cache_hit_pct: 98.4, confidence: 'low', sample_count: 2 },
        ],
    };
    NS.state.usageTurns = {
        total: 1, page: 1, limit: 50,
        rows: [{ id: 1, username: 'alice', model_id: 'gemini-4-neon-high', input_tokens: 1000, cache_read_tokens: 800, output_tokens: 200, thoughts_tokens: 50, effective_tokens: 300, cache_hit_pct: 80, cache_status: 'HIT', ttft_ms: 2500, tok_per_sec: 119.0, status_code: 200, created_at: '2026-12-29T12:00:00Z' }],
    };

    const collectText = (n) => {
        if (!n) return '';
        let out = n.textContent || '';
        for (const c of (n.children || [])) out += ' ' + collectText(c);
        return out;
    };

    NS.state.tab = 'overview';
    NS.render();
    const ovText = collectText(NS.app);
    assert.match(ovText, /Live Active Streams \(3\)/);
    assert.match(ovText, /~200 tok\/s total/);
    assert.match(ovText, /thinking 4s/);
    assert.match(ovText, /Backend cache \(no Google call\)/);

    NS.state.tab = 'usage';
    NS.state.usageSubTab = 'analytics';
    NS.render();
    const usText = collectText(NS.app);
    assert.match(usText, /119\.0 tok\/s/);
    assert.match(usText, /TTFT p50 2500ms/);
    assert.match(usText, /GEMINI 5h \(HIGH\)/);
    assert.match(usText, /GEMINI Weekly \(MEDIUM\)/);
    assert.match(usText, /~2\.9× of 5h/);
    assert.match(usText, /Polling: 5m during active traffic/);
    assert.match(usText, /Refresh/);
    assert.match(usText, /Show Low-Confidence \(1\)/);
    assert.doesNotMatch(usText, /1350M/);

    NS.state.showLowConfidenceBurn = true;
    NS.render();
    assert.match(collectText(NS.app), /Hide Low-Confidence/);
    assert.match(collectText(NS.app), /1350M/);

    NS.state.usageSubTab = 'turns';
    NS.render();
    assert.match(collectText(NS.app), /119\.0t\/s e2e/);
});

test('overview live streams in-place patch, bulk reset all quotas bar, and upstream OAuth config panel', () => {
    const { NS, sandbox } = loadAdminCore();
    const webDir = path.join(__dirname, '..', 'internal', 'enterprise', 'web');
    for (const f of ['admin_overview_upstream.js', 'admin_users_profiles.js']) {
        vm.runInNewContext(fs.readFileSync(path.join(webDir, f), 'utf8'), sandbox, { filename: f });
    }
    const collectText = (n) => {
        if (!n) return '';
        let out = n.textContent || '';
        for (const c of (n.children || [])) out += ' ' + collectText(c);
        return out;
    };

    NS.state.authed = true;
    NS.state.username = 'admin';
    NS.state.users = [
        { user: { id: 'u1', username: 'alice', status: 'active' }, quota: { quotas: [] }, active_streams: 0 },
        { user: { id: 'u2', username: 'bob', status: 'active' }, quota: { quotas: [] }, active_streams: 0 },
    ];
    NS.state.overview = { active_streams: 0, active_stream_users: 0, live_streams: [] };

    // Overview: Reset All Quotas inline confirmation bar renders family & window selectors.
    NS.state.tab = 'overview';
    NS.state.confirmBulkReset = true;
    NS.render();
    const ovText = collectText(NS.app);
    assert.match(ovText, /Reset All Quotas/);
    assert.match(ovText, /Confirm Reset All \(2\)/);
    assert.match(ovText, /Gemini Only/);
    assert.match(ovText, /Claude Only/);

    // Users tab: Reset All Quotas toolbar button + inline confirmation bar.
    NS.state.tab = 'users';
    NS.render();
    const usersText = collectText(NS.app);
    assert.match(usersText, /Reset Quota for All Users \(2\)/);
    assert.match(usersText, /Confirm Reset All \(2\)/);

    // Upstream tab: OAuth credentials status + inline headless configuration panel.
    NS.state.tab = 'upstream';
    NS.state.oauthStatus = { configured: false, source: 'none', db_configured: false };
    NS.state.showOAuthConfigBox = true;
    NS.render();
    const upText = collectText(NS.app);
    assert.match(upText, /Google OAuth Client:/);
    assert.match(upText, /Not Configured/);
    assert.match(upText, /Save Encrypted to DB/);
});

test('user activity global subtab, per-user manage activity tab, and in-page updates notice', () => {
    const { NS, sandbox } = loadAdminCore();
    const webDir = path.join(__dirname, '..', 'internal', 'enterprise', 'web');
    for (const f of ['admin_users_profiles.js', 'admin_ops_security.js', 'admin_user_activity.js', 'admin_updates.js']) {
        vm.runInNewContext(fs.readFileSync(path.join(webDir, f), 'utf8'), sandbox, { filename: f });
    }
    const collectText = (n) => {
        if (!n) return '';
        let out = n.textContent || '';
        for (const c of (n.children || [])) out += ' ' + collectText(c);
        return out;
    };

    NS.state.authed = true;
    NS.state.username = 'admin';
    NS.state.users = [
        { user: { id: 'u1', username: 'alice', status: 'active' }, quota: { quotas: [] }, active_streams: 0 },
    ];
    NS.state.activitySummary = { logins_24h: 7, failures_24h: 2, connects_24h: 3, unique_users_24h: 4, unique_ips_24h: 5 };
    NS.state.activity = [
        {
            id: 1,
            created_at: '2027-01-02T10:00:00Z',
            user_id: 'u1',
            username: 'alice',
            event_type: 'user_login_failed',
            status: 'error',
            reason: 'invalid_password',
            ip: '198.51.100.22',
            device_info: 'Workstation',
            token_prefix: '',
            detail: '',
        },
        {
            id: 2,
            created_at: '2027-01-02T10:05:00Z',
            user_id: 'u1',
            username: 'alice',
            event_type: 'client_connected',
            status: 'warn',
            reason: 'ip_changed',
            ip: '203.0.113.10',
            device_info: 'Laptop',
            token_prefix: 'agy_tok1',
            detail_json: '{"old_ip":"198.51.100.22","new_ip":"203.0.113.10"}',
        },
    ];
    NS.state.activityTotal = 2;

    // 1. Global Usage -> User Activity subtab
    NS.state.tab = 'usage';
    NS.state.usageSubTab = 'activity';
    NS.render();
    const actText = collectText(NS.app);
    assert.match(actText, /User Activity/);
    assert.match(actText, /Failures Only/);
    assert.match(actText, /Login Failed/);
    assert.match(actText, /Wrong password/);
    assert.match(actText, /Client Connected/);
    assert.match(actText, /Client IP changed/);
    assert.match(actText, /198\.51\.100\.22 -> 203\.0\.113\.10/);
    assert.match(actText, /Export CSV/);
    assert.match(actText, /4 users/);

    // 2. Per-user Users -> Manage -> Activity tab
    NS.state.tab = 'users';
    NS.state.expandedUser = { u1: 'manage' };
    NS.state.manageUserTab = { u1: 'activity' };
    NS.state.userActivity = { u1: NS.state.activity };
    NS.render();
    const userActText = collectText(NS.app);
    assert.match(userActText, /Recent Activity for alice/);
    assert.match(userActText, /Login Failed/);
    assert.match(userActText, /203\.0\.113\.10/);

    // 3. System & Updates in-page update available banner (and zero sidebar .ent-nav-dot)
    NS.state.tab = 'updates';
    NS.state.updateInfo = {
        current_version: '4.1.64',
        latest_version: '4.1.65',
        update_available: true,
        writable: false,
        zero_downtime_capable: true,
    };
    NS.render();
    const updText = collectText(NS.app);
    assert.match(updText, /NEW RELEASE AVAILABLE/);
    assert.match(updText, /v4\.1\.65/);
    assert.match(updText, /ProtectSystem=strict/);
    const hasNavDot = (n) => {
        if (!n) return false;
        if (String(n.className || '').includes('ent-nav-dot')) return true;
        return (n.children || []).some(hasNavDot);
    };
    assert.equal(hasNavDot(NS.app), false, 'sidebar must not render unexplained ent-nav-dot');

    // 4. Invite panel shows Close button both in row toggle and inside expanded invite panel, and closes cleanly
    NS.state.tab = 'users';
    NS.state.expandedUser = { u1: 'invite' };
    NS.state.inviteLinks = { u1: { link: 'antigravity://enterprise/connect?server=https%3A%2F%2Fhub.example.org&code=inv123' } };
    NS.render();
    const invText = collectText(NS.app);
    assert.match(invText, /24h Single-Use Invite Link for alice/);
    const findButtonsByText = (n, txt, acc = []) => {
        if (!n) return acc;
        if (n.tagName === 'BUTTON' && n.textContent === txt) acc.push(n);
        for (const c of (n.children || [])) findButtonsByText(c, txt, acc);
        return acc;
    };
    const closeBtns = findButtonsByText(NS.app, 'Close');
    assert.ok(closeBtns.length >= 2, `expected Close button on row toggle and inside invite panel, got ${closeBtns.length}`);
    NS.app.children.length = 0;
    closeBtns[closeBtns.length - 1].listeners.click();
    assert.equal(NS.state.expandedUser.u1, '');
    assert.doesNotMatch(collectText(NS.app), /24h Single-Use Invite Link for alice/);
});
