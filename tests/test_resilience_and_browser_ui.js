'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const ROOT = path.resolve(__dirname, '..');

test('stall_guard pauses recovery when networkOffline, protects WS priming fetch, and never swallows WS close', async () => {
    const src = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/stall_guard/stall_guard_ui.js'), 'utf8');
    assert.ok(!src.includes('.innerHTML'), 'stall_guard_ui.js must not use innerHTML');
    assert.match(src, /function installAppWebSocketResilience\(/);
    assert.match(src, /connect-websocket/);
    assert.ok(!src.includes('class ResilientAppWebSocket'), 'must not wrap/swallow WebSocket close events on stateful /connect-websocket streams');

    // Execute installAppWebSocketResilience in vm to prove window.WebSocket stays native while priming fetch retries.
    const resMatch = src.match(/function installAppWebSocketResilience\(\)\s*\{[\s\S]*?\n    \}/);
    assert.ok(resMatch, 'missing installAppWebSocketResilience');
    class FakeNativeWS {}
    const fetchCalls = [];
    const fakeWin = {
        WebSocket: FakeNativeWS,
        fetch: async (url, init) => {
            fetchCalls.push({ url, init });
            if (fetchCalls.length === 1) throw new Error('transient priming timeout');
            return { ok: true, status: 204 };
        },
    };
    const resCtx = vm.createContext({
        window: fakeWin,
        globalThis: { __SUITE_WS_GRACE_MS: 25000 },
        AbortSignal: { timeout: (ms) => ({ timeoutMs: ms }) },
    });
    vm.runInContext(`(${resMatch[0]})()`, resCtx);
    assert.equal(fakeWin.WebSocket, FakeNativeWS, 'window.WebSocket must remain unwrapped so occ receives close and re-subscribes StreamAgentStateUpdates');
    const primingRes = await fakeWin.fetch('https://anti.odirect.app/connect-websocket', { mode: 'no-cors', credentials: 'include' });
    assert.equal(primingRes.status, 204);
    assert.equal(fetchCalls.length, 2, 'transient /connect-websocket priming failure must retry once');
    assert.equal(fetchCalls[0].init.signal.timeoutMs, 25000);
    await fakeWin.fetch('https://anti.odirect.app/api/multi-account/state', { credentials: 'same-origin' });
    assert.equal(fetchCalls.length, 3, 'non-priming fetch must pass through directly');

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

    // Active streaming chunk (even 0 output tokens during thinking) or recent transcript write MUST wait (never auto-Continue).
    const activeThink = evaluate({ ...base, isStreaming: true, liveOutputTokens: 0, lastChunkAtMs: 185000 });
    assert.equal(activeThink.action, 'wait');
    const activeTool = evaluate({ ...base, isStreaming: false, lastTranscriptMtimeMs: 175000 });
    assert.equal(activeTool.action, 'wait');
    const aliveSub = evaluate({ ...base, hasAliveSubagent: true });
    assert.equal(aliveSub.action, 'blocked_subagent');

    // Real Go watchdog abort codes must trigger postRouterStuck cleanly.
    const wdStuck = evaluate({
        ...base,
        lastProgressAtMs: 180000,
        routerAbortReason: 'stream_idle_stall',
        routerAbortAtMs: 185000,
    });
    assert.equal(wdStuck.action, 'trigger');

    // Network recovery must NEVER bypass evaluation/countdown with blind executeStopAndContinue(null).
    assert.ok(!src.includes('void executeStopAndContinue(null)'), 'waitingForNetwork recovery must re-evaluate instead of calling executeStopAndContinue(null) blindly');
    assert.match(src, /resumedDom \|\| resumedStream \|\| subAlive/);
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

test('network settings tab exposes single unified Poor-Network Mode toggle and diagnostic state', () => {
    const sysTab = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js'), 'utf8');
    const netLab = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/07_network_lab.js'), 'utf8');
    assert.match(sysTab, /diagState/);
    assert.match(sysTab, /renderNetworkLabSection\(nodes, cfg\)/);
    assert.ok(!sysTab.includes('Poor-Network Mode'), '06_system_tabs_and_modal.js must NOT render a duplicate Poor-Network Mode button');
    const toggleMatches = netLab.match(/data-netlab-poor-network-toggle/g) || [];
    assert.equal(toggleMatches.length, 1, '07_network_lab.js must expose exactly one Poor-Network Mode toggle');
    assert.ok(!netLab.includes("'Poor-Network Mode',\n                'Raises default timeouts"), 'Advanced Resilience Tuning drawer must not duplicate Poor-Network Mode switch');
});

test('server_browser_panel and share_app_hook enforce pure-DOM native YAc host mode, Element Picker, and strict WCV security', () => {
    const panel = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/server_browser_panel.js'), 'utf8');
    assert.ok(!panel.includes('.innerHTML'), 'server_browser_panel.js must remain Pure-DOM with zero innerHTML');
    assert.ok(!panel.includes('agy-server-browser-btn'), 'server_browser_panel.js must NOT render a floating Browser popup button');
    assert.match(panel, /__AGY_SHARE_GATEWAY_CONFIG__/);
    assert.match(panel, /__AGY_MOUNT_SERVER_BROWSER_PANE__/);
    assert.match(panel, /\/api\/server\/browser-status/);
    assert.match(panel, /\/api\/server\/browser-stream-ws/);
    assert.match(panel, /createImageBitmap/);
    assert.match(panel, /captureDataUrl/);
    assert.match(panel, /toggleInspect/);
    assert.match(panel, /inspect_result/);
    assert.match(panel, /onPickElement/);
    assert.match(panel, /__AGY_SERVER_DOWNLOADS_API__/);
    assert.match(panel, /__AGY_AUTO_OPEN_BROWSER_PANE__/);
    assert.match(panel, /parseAgentTabKey/);
    assert.match(panel, /mapDomKeyToElectron/);
    assert.match(panel, /visibilitychange/);
    assert.match(panel, /compositionend/);
    assert.match(panel, /browser-screenshot/);
    assert.match(panel, /browser-clear-site-data/);
    assert.match(panel, /browser-stop-agent/);

    const keyMatch = panel.match(/function parseAgentTabKey\(tabKey\)\s*\{[\s\S]*?\n    \}/);
    assert.ok(keyMatch, 'missing parseAgentTabKey');
    const parseAgentTabKey = vm.runInContext(`(${keyMatch[0]})`, vm.createContext({}));
    assert.deepEqual({ ...parseAgentTabKey('builtin-browser:cc8b69ae:tab-1') }, { scopeId: 'cc8b69ae', tabId: 'tab-1' });
    assert.equal(parseAgentTabKey('server-browser:abc'), null);

    const domKeyMatch = panel.match(/function mapDomKeyToElectron\(key\)\s*\{[\s\S]*?\n    \}/);
    assert.ok(domKeyMatch, 'missing mapDomKeyToElectron');
    const mapDomKeyToElectron = vm.runInContext(`(${domKeyMatch[0]})`, vm.createContext({}));
    assert.equal(mapDomKeyToElectron('ArrowLeft'), 'Left');
    assert.equal(mapDomKeyToElectron('ArrowDown'), 'Down');
    assert.equal(mapDomKeyToElectron('Enter'), 'Return');
    assert.equal(mapDomKeyToElectron(' '), 'Space');

    // Verify formatPickedElement escapes HTML/backticks and strips sensitive text cleanly.
    const fmtMatch = panel.match(/function formatPickedElement\(elem\)\s*\{[\s\S]*?\n    \}/);
    assert.ok(fmtMatch, 'missing formatPickedElement');
    const formatPickedElement = vm.runInContext(`(${fmtMatch[0]})`, vm.createContext({ URL }));
    const picked = formatPickedElement({
        url: 'https://example.org/login?tok=1',
        selector: 'button#submit',
        tag: 'button',
        role: 'button',
        name: 'Sign In <now>',
        sensitive: false,
        box: { x: 10.4, y: 20.6, w: 100, h: 40 },
        styles: { color: 'rgb(0,0,0)' },
    });
    assert.match(picked, /origin: https:\/\/example\.org/);
    assert.match(picked, /selector: button#submit/);
    assert.match(picked, /name: Sign In &lt;now>/);
    const sensPicked = formatPickedElement({ url: 'https://example.org', selector: 'input#pw', tag: 'input', name: 'my-secret', sensitive: true });
    assert.ok(!sensPicked.includes('my-secret'), 'sensitive element text must never leak into chat');
    assert.match(sensPicked, /sensitive: true/);

    const hook = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/share_app_hook.js'), 'utf8');
    assert.match(hook, /timingSafeEqual/);
    assert.match(hook, /x-agy-wcv-token/);
    assert.match(hook, /\/api\/share\/register-wcv/);
    assert.match(hook, /\/wcv\/register-convo/);
    assert.match(hook, /\/wcv\/inspect/);
    assert.match(hook, /\/wcv\/downloads\/file/);
    assert.match(hook, /\/wcv\/stream-state/);
    assert.match(hook, /\/wcv\/clear-site-data/);
    assert.match(hook, /\/wcv\/stop-agent/);
    assert.match(hook, /persist:hub-browser-shared/);
    assert.match(hook, /beginFrameSubscription/);
    assert.match(hook, /setWindowOpenHandler/);
    assert.match(hook, /will-download/);
    assert.ok(!/\.setBackgroundThrottling\s*\(\s*true\s*\)/.test(hook), 'must never throttle background JS/AI execution');
    assert.match(hook, /listHubWebContents/);
    assert.match(hook, /isBrowserTabWc/);
    assert.match(hook, /u\.protocol === 'http:' \|\| u\.protocol === 'https:'/);
});

test('network lab panel is pure-DOM, renders guided UX with descriptions, runs benchmark and applies recommendations', async () => {
    const lab = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/07_network_lab.js'), 'utf8');
    assert.ok(!lab.includes('.innerHTML'), '07_network_lab.js must remain Pure-DOM with zero innerHTML');
    for (const token of ['net-lab/state', 'net-lab/chaos', 'net-lab/run', 'net-lab/tuning', 'Apply Recommended Settings', 'renderNetworkLabSection', 'stopNetLabPoll']) {
        assert.ok(lab.includes(token), `missing ${token} in 07_network_lab.js`);
    }
    const sysTab = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js'), 'utf8');
    assert.match(sysTab, /renderNetworkLabSection\(nodes, cfg\)/);
    assert.match(sysTab, /stopNetLabPoll/);

    // Execute 07_network_lab.js in a minimal Pure-DOM harness to verify interactive UX + descriptions.
    function makeNode(tag) {
        const node = {
            tagName: String(tag || 'DIV').toUpperCase(),
            id: '',
            className: '',
            textContent: '',
            type: '',
            value: '',
            disabled: false,
            style: { cssText: '' },
            attrs: {},
            children: [],
            listeners: {},
            setAttribute(k, v) { this.attrs[k] = String(v); },
            getAttribute(k) { return this.attrs[k] ?? null; },
            appendChild(ch) { if (ch) this.children.push(ch); return ch; },
            replaceChildren(...items) { this.children = items.filter(Boolean); },
            addEventListener(ev, fn) { (this.listeners[ev] ||= []).push(fn); },
            async click() { for (const fn of (this.listeners.click || [])) await fn({ target: this }); },
        };
        return node;
    }
    function collectText(el) {
        if (!el) return '';
        if (typeof el === 'string') return el;
        return [el.textContent || '', ...(el.children || []).map(collectText)].filter(Boolean).join(' ');
    }
    function findNode(root, pred) {
        if (!root || typeof root === 'string') return null;
        if (pred(root)) return root;
        for (const ch of (root.children || [])) {
            const hit = findNode(ch, pred);
            if (hit) return hit;
        }
        return null;
    }

    const posted = [];
    const toasts = [];
    let currentNodes = [];
    const statePayload = {
        ok: true,
        resilientNetwork: false,
        tuning: { dialTimeoutSec: 15, tlsTimeoutSec: 15, headerTimeoutSec: 30, h2IdleSec: 20, h2PingSec: 12, maxRetries: 2, wsGraceSec: 18, sseKeepaliveSec: 18, preferHTTP1: false },
        chaos: { running: false },
        presets: [
            { id: 'normal', label: 'Clean Passthrough', description: 'Baseline', config: { preset: 'normal' } },
            { id: 'iran_weak_vpn', label: 'Weak VPN / Throttled', description: 'Congested VPN simulation', config: { preset: 'iran_weak_vpn', latencyMs: 700, jitterMs: 1100, bandwidthKBps: 45, dropPreHeaderPct: 18, dropMidStreamPct: 12, blackoutMs: 2500, wsDropEverySec: 15, autoStopMin: 10 } },
        ],
    };
    const mockReport = {
        ok: true,
        durationMs: 4200,
        routeLabel: 'Chaos[iran_weak_vpn] -> Auto',
        usedChaos: true,
        dns: {
            targetHost: 'daily-cloudcode-pa.googleapis.com',
            systemIp: '192.19.2.103',
            realIp: '142.250.180.14',
            dohProvider: 'Cloudflare DoH',
            dohMs: 42,
            fakeIpDetected: true,
            localProxyHop: true,
            estimatedRealRttMs: 310,
            fakeIpReasons: ['System DNS returned synthetic/non-public IP 192.19.2.103 (custom_fake_ip_192_19)'],
        },
        http2: { samples: 4, succeeded: 4, successRatePct: 100, negotiatedProto: 'HTTP/2.0', tcpLocalHop: true, estimatedRttMs: 310, tcp: { p50Ms: 1, p95Ms: 1, maxMs: 2 }, tls: { p50Ms: 621, p95Ms: 630, maxMs: 635 }, ttfb: { p50Ms: 1200, p95Ms: 1900, jitterMs: 310 }, warmTtfb: { p50Ms: 320 } },
        http1: { samples: 4, succeeded: 4, successRatePct: 100, ttfb: { p50Ms: 1150, p95Ms: 1800, jitterMs: 280 } },
        chatProbe: { tested: true, postBytes: 12288, postUploadMs: 480, postStatus: 401, postProto: 'HTTP/2.0', postOk: true },
        stream: { mode: 'real_vpn', targetHost: 'speed.cloudflare.com', attempted: 2, completed: 2, midStreamDrops: 1, retryRecovered: 1, bandwidthKBps: 420.5, chunkJitterMs: 18 },
        websocket: { tested: true, mode: 'real_vpn', reachable: false, skippedReason: 'Public WSS echo unreachable or blocked by active proxy', handshakeMs: 0, pingP50Ms: 0, pingJitterMs: 0, reconnectOk: false, reconnectMs: 0, simulatedDrops: 0 },
        recommendation: {
            score: 58,
            grade: 'Unstable',
            headline: 'Unstable/high-jitter link — enable Poor-Network Mode',
            findings: ['High jitter (310ms) — widen HTTP/2 Ping & WebSocket reconnect grace window.'],
            resilientNetwork: true,
            recommendedTuning: { dialTimeoutSec: 28, tlsTimeoutSec: 28, headerTimeoutSec: 60, h2IdleSec: 35, h2PingSec: 18, maxRetries: 4, wsGraceSec: 55, sseKeepaliveSec: 12, preferHTTP1: false },
        },
    };

    const ctx = vm.createContext({
        console,
        setTimeout,
        clearTimeout,
        setInterval,
        clearInterval,
        document: {
            createElement: (t) => makeNode(t),
            createTextNode: (t) => String(t),
            getElementById: (id) => findNode({ children: currentNodes }, (n) => n.id === id),
        },
        domEl(tag, opts, children) {
            const n = makeNode(tag);
            if (opts) {
                if (opts.id) n.id = opts.id;
                if (opts.className) n.className = opts.className;
                if (opts.style) n.style.cssText = opts.style;
                if (opts.text !== undefined) n.textContent = String(opts.text);
                if (opts.type) n.type = opts.type;
                if (opts.value !== undefined) n.value = String(opts.value);
                if (opts.disabled !== undefined) n.disabled = Boolean(opts.disabled);
                if (opts.attrs) for (const [k, v] of Object.entries(opts.attrs)) n.setAttribute(k, v);
            }
            if (Array.isArray(children)) for (const c of children) if (c) n.appendChild(c);
            return n;
        },
        getRouterBase: () => 'http://127.0.0.1:41999',
        agyFetch: async () => ({ ok: true, json: async () => statePayload }),
        postTurbo: async (ep, body) => {
            posted.push({ ep, body });
            if (ep === 'net-lab/run') return mockReport;
            if (ep === 'net-lab/tuning') return { ok: true, resilientNetwork: Boolean(body.resilientNetwork), tuning: body.tuning };
            return { ok: true };
        },
        fetchCheck: async () => {},
        showToast: (msg, kind) => { toasts.push({ msg, kind }); },
        renderModalBody: () => {
            currentNodes = [];
            ctx.renderNetworkLabSection(currentNodes, { resilientNetwork: false });
        },
    });
    vm.runInContext(lab, ctx);

    await ctx.fetchNetLabState(false);
    ctx.renderModalBody();
    const initialTxt = collectText({ children: currentNodes });
    assert.match(initialTxt, /What this test measures & recommends/);
    assert.match(initialTxt, /Real Network \/ Active VPN/);

    // Switch to Chaos Lab mode -> presets appear with descriptions & chips.
    const chaosModeBtn = findNode({ attrs: {}, children: currentNodes }, (n) => n.attrs?.['data-netlab-mode'] === 'chaos');
    assert.ok(chaosModeBtn, 'missing Chaos Lab mode switch button');
    await chaosModeBtn.click();
    const chaosTxt = collectText({ children: currentNodes });
    assert.match(chaosTxt, /Weak VPN \/ Throttled/);
    assert.match(chaosTxt, /Congested VPN simulation/);

    // Expand Chaos customization drawer and Advanced Resilience Tuning drawer -> verify helper descriptions render.
    const chaosDrawerBtn = findNode({ attrs: {}, children: currentNodes }, (n) => n.tagName === 'BUTTON' && collectText(n).includes('Customize Chaos Parameters'));
    assert.ok(chaosDrawerBtn, 'missing Chaos customization drawer button');
    await chaosDrawerBtn.click();
    const tuningDrawerBtn = findNode({ attrs: {}, children: currentNodes }, (n) => n.tagName === 'BUTTON' && collectText(n).includes('Advanced Resilience Tuning'));
    assert.ok(tuningDrawerBtn, 'missing Advanced Resilience Tuning drawer button');
    await tuningDrawerBtn.click();
    const expandedTxt = collectText({ children: currentNodes });
    assert.match(expandedTxt, /Fixed delay added to every connection/);
    assert.match(expandedTxt, /Max wait for AI response headers/);
    assert.match(expandedTxt, /Disables HTTP\/2 multiplexing/);

    // Expand Test Options drawer -> verify opt-in Live AI Chat Stream Probe defaults to OFF.
    const optsDrawerBtn = findNode({ attrs: {}, children: currentNodes }, (n) => n.tagName === 'BUTTON' && collectText(n).includes('Test Options'));
    assert.ok(optsDrawerBtn, 'missing Test Options drawer button');
    await optsDrawerBtn.click();
    const liveAISwitch = findNode({ attrs: {}, children: currentNodes }, (n) => n.attrs?.role === 'switch' && (n.attrs?.['aria-label'] || '').includes('Include Live AI Chat Stream Probe'));
    assert.ok(liveAISwitch, 'missing opt-in Include Live AI Chat Stream Probe switch');
    assert.equal(liveAISwitch.getAttribute('aria-checked'), 'false', 'Live AI Chat Stream Probe must default to OFF');

    // Run Chaos Stress Test & verify Fake-IP DNS card, Local Hop TCP, Chat POST, Real Stream, honest WS Skipped, score & 1-click Apply.
    const runBtn = findNode({ attrs: {}, children: currentNodes }, (n) => n.attrs?.['data-netlab-run'] === '1');
    assert.ok(runBtn, 'missing Run Network Test button');
    await runBtn.click();
    assert.equal(posted[0].ep, 'net-lab/run');
    assert.equal(posted[0].body.useChaos, true);
    assert.equal(posted[0].body.includeLiveAIChat, false);

    const resultTxt = collectText({ children: currentNodes });
    assert.match(resultTxt, /58\/100/);
    assert.match(resultTxt, /Unstable/);
    assert.match(resultTxt, /Fake-IP Detected/);
    assert.match(resultTxt, /192\.19\.2\.103/);
    assert.match(resultTxt, /142\.250\.180\.14/);
    assert.match(resultTxt, /Real RTT \(Est\.\)/);
    assert.match(resultTxt, /~320 ms/);
    assert.match(resultTxt, /via warm keep-alive · local TCP hop 1ms/);
    assert.match(resultTxt, /Chat POST \(MTU\)/);
    assert.match(resultTxt, /Stream \(Real VPN\)/);
    assert.match(resultTxt, /Blocked \/ Skipped/);
    assert.match(resultTxt, /Auto-Diagnosis/);
    assert.match(resultTxt, /Apply Recommended Settings/);

    const applyBtn = findNode({ attrs: {}, children: currentNodes }, (n) => n.tagName === 'BUTTON' && n.textContent.includes('Apply Recommended Settings'));
    assert.ok(applyBtn, 'missing Apply Recommended Settings button');
    await applyBtn.click();
    assert.equal(posted[1].ep, 'net-lab/tuning');
    assert.equal(posted[1].body.resilientNetwork, true);
    assert.equal(posted[1].body.tuning.maxRetries, 4);

    // Unified Poor-Network Mode switch saves immediately via net-lab/tuning.
    const poorNetBox = findNode({ attrs: {}, children: currentNodes }, (n) => n.attrs?.['data-netlab-poor-network-toggle'] === '1');
    assert.ok(poorNetBox, 'missing unified Poor-Network Mode toggle container');
    const poorNetSwitch = findNode(poorNetBox, (n) => n.attrs?.role === 'switch');
    assert.ok(poorNetSwitch, 'missing unified Poor-Network Mode switch');
    await poorNetSwitch.click();
    assert.equal(posted[2].ep, 'net-lab/tuning');
    ctx.stopNetLabPoll();
});
