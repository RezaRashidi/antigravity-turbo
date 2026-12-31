'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const ROOT = path.resolve(__dirname, '..');

test('stall_guard pauses recovery when networkOffline and installs App WebSocket resilience shim', () => {
    const src = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/stall_guard/stall_guard_ui.js'), 'utf8');
    assert.ok(!src.includes('.innerHTML'), 'stall_guard_ui.js must not use innerHTML');
    assert.match(src, /function installAppWebSocketResilience\(/);
    assert.match(src, /connect-websocket/);
    assert.match(src, /voice\\\/ws/);

    // Extract and run pure evaluateStallRecoveryState in vm to prove offline pause & online resume.
    const fnMatch = src.match(/function evaluateStallRecoveryState\(ctx\)\s*\{[\s\S]*?\n    \}/);
    assert.ok(fnMatch, 'missing evaluateStallRecoveryState');
    const ctx = vm.createContext({});
    const evaluate = vm.runInContext(`(${fnMatch[0]})`, ctx);

    const base = {
        enabled: true,
        timeoutMs: 30000,
        isWorking: true,
        isStreaming: false,
        now: 200000,
        lastProgressAtMs: 100000,
        recoveryAttempts: 0,
        maxAttempts: 2,
    };
    const offline = evaluate({ ...base, networkOffline: true, networkDiagState: 'internet_down' });
    assert.equal(offline.action, 'wait_network');
    assert.equal(offline.reason, 'internet_down');

    const online = evaluate({ ...base, networkOffline: false });
    assert.equal(online.action, 'trigger');
});

test('vpn_banner formatDiagCopy distinguishes ISP outage from VPN tunnel and proxy port failures', () => {
    const src = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/vpn_banner.js'), 'utf8');
    assert.ok(!src.includes('.innerHTML'), 'vpn_banner.js must not use innerHTML');

    const fnMatch = src.match(/function formatDiagCopy\(st, via, reason\)\s*\{[\s\S]*?\n    \}/);
    assert.ok(fnMatch, 'missing formatDiagCopy in vpn_banner.js');
    const formatDiagCopy = vm.runInContext(`(${fnMatch[0]})`, vm.createContext({}));

    const isp = formatDiagCopy({ diagState: 'internet_down' }, 'Auto', 'EOF');
    assert.match(isp.title, /Internet Outage/i);
    assert.match(isp.sub, /not a VPN\/proxy error/i);

    const localNet = formatDiagCopy({ diagState: 'local_network_down' }, 'Auto', 'EOF');
    assert.match(localNet.title, /No Wi-Fi/i);

    const proxyClosed = formatDiagCopy({ diagState: 'proxy_local_down', suggestedProxy: 'http://127.0.0.1:7890' }, '127.0.0.1:10808', 'refused');
    assert.match(proxyClosed.title, /Proxy App Closed/i);
    assert.match(proxyClosed.sub, /7890/);

    const exit403 = formatDiagCopy({ diagState: 'vpn_tunnel_down', diagSubReason: 'vpn_exit_blocked_403' }, 'TUN', 'HTTP 403');
    assert.match(exit403.title, /VPN Exit IP Blocked/i);

    const directBlocked = formatDiagCopy({ diagState: 'google_geo_or_filter_blocked' }, 'Direct', 'HTTP 403');
    assert.match(directBlocked.title, /VPN Off/i);
});

test('network settings tab exposes Poor-Network Mode toggle and diagnostic state', () => {
    const src = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js'), 'utf8');
    assert.match(src, /resilientNetwork/);
    assert.match(src, /Poor-Network Mode/);
    assert.match(src, /diagState/);
});

test('server_browser_panel and share_app_hook enforce pure-DOM rendering and strict WCV token/URL security', () => {
    const panel = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/server_browser_panel.js'), 'utf8');
    assert.ok(!panel.includes('.innerHTML'), 'server_browser_panel.js must remain Pure-DOM with zero innerHTML');
    assert.match(panel, /\/_suite\/browser-status/);
    assert.match(panel, /\/_suite\/browser-stream-ws/);
    assert.match(panel, /createImageBitmap/);

    const hook = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/share_app_hook.js'), 'utf8');
    assert.match(hook, /timingSafeEqual/);
    assert.match(hook, /x-agy-wcv-token/);
    assert.match(hook, /\/api\/share\/register-wcv/);
    assert.match(hook, /u\.protocol === 'http:' \|\| u\.protocol === 'https:'/);
});

test('network lab panel is pure-DOM, wired into Network tab, and covers chaos + stress bench + auto-tuning', () => {
    const lab = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/07_network_lab.js'), 'utf8');
    assert.ok(!lab.includes('.innerHTML'), '07_network_lab.js must remain Pure-DOM with zero innerHTML');
    for (const token of ['net-lab/state', 'net-lab/chaos', 'net-lab/run', 'net-lab/tuning', 'Apply Recommended Settings', 'renderNetworkLabSection']) {
        assert.ok(lab.includes(token), `missing ${token} in 07_network_lab.js`);
    }
    const sysTab = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js'), 'utf8');
    assert.match(sysTab, /renderNetworkLabSection\(nodes, cfg\)/);
});
