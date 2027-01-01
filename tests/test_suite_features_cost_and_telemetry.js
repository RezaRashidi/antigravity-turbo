'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const { test } = require('node:test');

const ROOT = path.resolve(__dirname, '..');
const { loadUiSource } = require(path.join(ROOT, 'bin/lib/patch/ui_parts_loader.js'));

function makeMiniNode(tag, doc) {
    const node = {
        tagName: String(tag || 'div').toUpperCase(),
        nodeType: 1,
        children: [],
        childNodes: [],
        style: {},
        dataset: {},
        attrs: {},
        className: '',
        textContent: '',
        parentElement: null,
        listeners: {},
        offsetWidth: 336,
        offsetHeight: 220,
        classList: {
            contains(cls) { return String(node.className || '').split(/\s+/).includes(cls); },
        },
        setAttribute(k, v) {
            this.attrs[k] = String(v);
            if (k === 'class') this.className = String(v);
        },
        getAttribute(k) {
            return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null;
        },
        appendChild(ch) {
            if (ch && typeof ch === 'object') {
                ch.parentElement = this;
                this.children.push(ch);
                this.childNodes.push(ch);
            }
            return ch;
        },
        replaceChildren(...items) {
            this.children = [];
            this.childNodes = [];
            for (const it of items) this.appendChild(it);
        },
        remove() {
            if (this.parentElement) {
                this.parentElement.children = this.parentElement.children.filter((c) => c !== this);
                this.parentElement.childNodes = this.parentElement.childNodes.filter((c) => c !== this);
                this.parentElement = null;
            }
        },
        addEventListener(type, fn) {
            (this.listeners[type] ||= []).push(fn);
        },
        removeEventListener(type, fn) {
            if (this.listeners[type]) this.listeners[type] = this.listeners[type].filter((f) => f !== fn);
        },
        contains(target) {
            if (target === this) return true;
            return this.children.some((c) => typeof c.contains === 'function' && c.contains(target));
        },
        getBoundingClientRect() {
            return { left: 420, top: 380, right: 448, bottom: 408, width: 28, height: 28 };
        },
        insertAdjacentElement(pos, newEl) {
            if (pos === 'afterend' && this.parentElement) {
                const idx = this.parentElement.children.indexOf(this);
                if (idx >= 0) {
                    newEl.parentElement = this.parentElement;
                    this.parentElement.children.splice(idx + 1, 0, newEl);
                    this.parentElement.childNodes.splice(idx + 1, 0, newEl);
                }
            }
            return newEl;
        },
        matches(sel) {
            return sel.split(',').map((s) => s.trim()).some((part) => {
                if (part === '.suite-response-cost-btn') return this.classList.contains('suite-response-cost-btn');
                if (part === '.suite-response-save-btn') return this.classList.contains('suite-response-save-btn');
                if (part === '[data-testid="cascade-system-message-toolbar"]') return this.attrs['data-testid'] === 'cascade-system-message-toolbar';
                if (part === '[data-testid="agent-response"]') return this.attrs['data-testid'] === 'agent-response';
                if (part === '[data-testid="user-message"][data-step-index]') return this.attrs['data-testid'] === 'user-message' && this.attrs['data-step-index'] != null;
                if (part === 'button[aria-label="Copy"]') return this.tagName === 'BUTTON' && this.attrs['aria-label'] === 'Copy';
                if (part === 'button[aria-label*="Cost summary"]') return this.tagName === 'BUTTON' && String(this.attrs['aria-label'] || '').includes('Cost summary');
                if (part === 'button[title*="Cost summary"]') return this.tagName === 'BUTTON' && String(this.attrs.title || '').includes('Cost summary');
                return false;
            });
        },
        closest(sel) {
            let cur = this;
            while (cur) {
                if (cur.matches && cur.matches(sel)) return cur;
                cur = cur.parentElement;
            }
            return null;
        },
        querySelectorAll(sel) {
            const out = [];
            const walk = (n) => {
                for (const ch of n.children || []) {
                    if (ch.matches && ch.matches(sel)) out.push(ch);
                    walk(ch);
                }
            };
            walk(this);
            return out;
        },
        querySelector(sel) {
            return this.querySelectorAll(sel)[0] || null;
        },
        collectText() {
            const parts = [];
            if (this.textContent) parts.push(this.textContent);
            for (const ch of this.children || []) {
                if (typeof ch.collectText === 'function') parts.push(ch.collectText());
                else if (ch && ch.nodeValue) parts.push(ch.nodeValue);
            }
            return parts.join(' ');
        },
    };
    return node;
}

function loadSuiteFeaturesHarness() {
    const commonCode = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/ui/suite_ui_common.js'), 'utf8');
    const telemetryCode = loadUiSource(path.join(ROOT, 'bin/lib/patch/telemetry/telemetry_ui.js'));
    const costCode = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/context_cost/response_cost_ui.js'), 'utf8');
    const code = [commonCode, telemetryCode, costCode].join('\n;\n');
    const body = makeMiniNode('body');
    const docEl = makeMiniNode('html');
    const winListeners = {};
    const docListeners = {};

    const doc = {
        hidden: false,
        body,
        documentElement: docEl,
        head: makeMiniNode('head'),
        activeElement: null,
        createElement: (tag) => makeMiniNode(tag),
        createElementNS: (_ns, tag) => makeMiniNode(tag),
        createTextNode: (txt) => ({ nodeType: 3, nodeValue: String(txt) }),
        querySelector: (sel) => body.querySelector(sel),
        querySelectorAll: (sel) => body.querySelectorAll(sel),
        getElementById: () => null,
        addEventListener: (ev, fn) => { (docListeners[ev] ||= []).push(fn); },
        removeEventListener: (ev, fn) => { if (docListeners[ev]) docListeners[ev] = docListeners[ev].filter((f) => f !== fn); },
    };
    const win = {
        innerWidth: 1280,
        innerHeight: 800,
        location: { href: 'http://127.0.0.1:41999/' },
        addEventListener: (ev, fn) => { (winListeners[ev] ||= []).push(fn); },
        removeEventListener: (ev, fn) => { if (winListeners[ev]) winListeners[ev] = winListeners[ev].filter((f) => f !== fn); },
        dispatchEvent: (ev) => {
            for (const fn of winListeners[ev.type] || []) fn(ev);
            return true;
        },
    };
    const sandbox = {
        window: win,
        document: doc,
        CustomEvent: function CustomEvent(type, init) { this.type = type; this.detail = init?.detail; },
        navigator: { clipboard: { writeText: async () => {} } },
        setInterval: () => 0,
        clearInterval: () => {},
        setTimeout: () => 0,
        clearTimeout: () => {},
        fetch: async () => ({ ok: false, json: async () => ({}) }),
        console,
    };
    sandbox.globalThis = sandbox;
    vm.createContext(sandbox);
    vm.runInContext(code, sandbox);
    return { sandbox, win, doc, body, features: win.__antigravitySuiteFeatures };
}

test('formatAbortReasonForUI cleans truncated Google 429 JSON, HTML errors, and keeps watchdog codes', () => {
    const { features } = loadSuiteFeaturesHarness();
    const raw429 = '{ "error": { "code": 429, "message": "Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 2h11m41s.", "status": "RESOURCE_EXHAUSTED", "details": [ { "@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "QUOTA_EXHAUSTED", "domain": "cloudcode-pa.googleapis.com", "metadata": { "uiMes';
    const cleaned = features.formatAbortReasonForUI(raw429);
    assert.ok(cleaned.startsWith('HTTP 429: Individual quota reached.'), cleaned);
    assert.ok(!/[{}"]/.test(cleaned), `expected no raw JSON punctuation, got: ${cleaned}`);
    assert.ok(cleaned.length <= 160);

    assert.strictEqual(features.formatAbortReasonForUI('thinking_stall_watchdog'), 'thinking_stall_watchdog');
    assert.strictEqual(features.formatAbortReasonForUI('<html><title>Error 502 (Bad Gateway)!!1</title></html>'), 'Error 502 (Bad Gateway)');
});

test('mountResponseCostSummary adds bar-chart cost button next to Save, hides native duplicate, and shows Orchestrator per-model breakdown', async () => {
    const { win, doc, body, features } = loadSuiteFeaturesHarness();

    const turnWrap = makeMiniNode('div');
    const userMsg = makeMiniNode('div');
    userMsg.setAttribute('data-testid', 'user-message');
    userMsg.setAttribute('data-step-index', '10');
    const agentResp = makeMiniNode('div');
    agentResp.setAttribute('data-testid', 'agent-response');
    const toolbar = makeMiniNode('div');
    toolbar.setAttribute('data-testid', 'cascade-system-message-toolbar');

    const copyBtn = makeMiniNode('button');
    copyBtn.setAttribute('aria-label', 'Copy');
    const saveBtn = makeMiniNode('button');
    saveBtn.className = 'suite-response-save-btn';
    const nativeCostBtn = makeMiniNode('button');
    nativeCostBtn.setAttribute('aria-label', 'Cost summary: $0.00');

    toolbar.appendChild(copyBtn);
    toolbar.appendChild(saveBtn);
    toolbar.appendChild(nativeCostBtn);
    agentResp.appendChild(toolbar);
    turnWrap.appendChild(userMsg);
    turnWrap.appendChild(agentResp);
    body.appendChild(turnWrap);

    features.mountResponseCostSummary(() => true);

    const costBtn = toolbar.querySelector('.suite-response-cost-btn');
    assert.ok(costBtn, 'expected .suite-response-cost-btn inserted in toolbar');
    assert.strictEqual(toolbar.children.indexOf(costBtn), toolbar.children.indexOf(saveBtn) + 1, 'cost button must sit directly after Save button');
    assert.strictEqual(nativeCostBtn.style.display, 'none', 'duplicate native Cost summary button must be hidden');
    assert.strictEqual(costBtn.children[0].attrs['data-suite-cost-icon'], 'bar-chart');

    const usagePayload = {
        cascadeId: 'cid-test',
        accountEmail: 'alice@example.com',
        sessionCostUsd: 1.45,
        turnsList: [
            {
                userStepIndex: 10,
                model: 'Orchestrator (Neon)',
                steps: 3,
                inputTokens: 15000,
                cacheReadTokens: 185000,
                outputTokens: 6000,
                thoughtsTokens: 1200,
                cacheHitPct: 92.5,
                costUsd: 0.142,
                savingsUsd: 0.33,
                cumulativeCostUsd: 1.45,
                tokPerSec: 184.2,
                ttftMs: 1400,
                durationMs: 12000,
                accountEmail: 'alice@example.com',
                modelBreakdown: [
                    { model: 'Orchestrator (Neon)', steps: 2, inputTokens: 10000, cacheReadTokens: 125000, outputTokens: 2000, costUsd: 0.089 },
                    { model: 'Gemini 4 Hydrogen', steps: 1, inputTokens: 5000, cacheReadTokens: 60000, outputTokens: 4000, costUsd: 0.053 },
                ],
            },
        ],
    };

    win.dispatchEvent({ type: 'suite:usage-active', detail: usagePayload });
    assert.ok(costBtn.attrs.title.includes('2 models'), `expected tooltip to mention 2 models: ${costBtn.attrs.title}`);

    // Click cost button to open popover
    for (const fn of costBtn.listeners.click || []) {
        await fn({ stopPropagation() {}, preventDefault() {} });
    }
    const pop = body.children.find((c) => c.classList.contains('suite-turn-cost-popover'));
    assert.ok(pop, 'expected turn cost popover appended to document.body');
    const text = pop.collectText();
    assert.ok(text.includes('Prompt Cost Details'), text);
    assert.ok(text.includes('3 reqs'), text);
    assert.ok(text.includes('Orchestrator · By Model Breakdown'), text);
    assert.ok(text.includes('Orchestrator (Neon) (2×)'), text);
    assert.ok(text.includes('Gemini 4 Hydrogen (1×)'), text);
    assert.ok(text.includes('$0.089'), text);
    assert.ok(text.includes('$0.053'), text);
    assert.ok(text.includes('$1.45'), text);

    // Single-endpoint Orchestrator turn still renders the breakdown section cleanly with routing note
    const singleBox = makeMiniNode('div');
    features.buildTurnCostPopoverContent(singleBox, {
        model: 'Orchestrator (Neon)',
        steps: 2,
        inputTokens: 10000,
        cacheReadTokens: 90000,
        outputTokens: 1500,
        cacheHitPct: 90,
        costUsd: 0.056,
        modelBreakdown: [
            { model: 'Orchestrator (Neon)', steps: 2, inputTokens: 10000, cacheReadTokens: 90000, outputTokens: 1500, costUsd: 0.056 },
        ],
    }, usagePayload);
    const singleText = singleBox.collectText();
    assert.ok(singleText.includes('Orchestrator · By Model Breakdown'), singleText);
    assert.ok(singleText.includes('server-side'), singleText);

    // Rich Prompt Cost Details renders wall time, tool breakdown, and internal sub-steps
    const richBox = makeMiniNode('div');
    features.buildTurnCostPopoverContent(richBox, {
        model: 'Gemini 4 Hydrogen High',
        provider: 'google_oauth',
        accountEmail: 'user1@example.com',
        steps: 2,
        promptWallMs: 24300,
        aiSumMs: 16900,
        toolExecMs: 7400,
        toolsCount: 3,
        toolBreakdown: [{ name: 'read_file', count: 2 }, { name: 'run_command', count: 1 }],
        inputTokens: 12000,
        cacheReadTokens: 288000,
        outputTokens: 1500,
        thoughtsTokens: 1300,
        cacheHitPct: 96,
        tokPerSec: 259.9,
        e2eTokPerSec: 146.8,
        rateQuality: 'ok',
        costUsd: 0.042,
        subSteps: [
            { stepIndex: 1, model: 'Gemini 4 Hydrogen High', inputTokens: 6000, cacheReadTokens: 140000, outputTokens: 500, thoughtsTokens: 600, cacheHitPct: 95.9, durationMs: 7000, tokPerSec: 210.5, tools: ['read_file'], costUsd: 0.018 },
            { stepIndex: 2, model: 'Gemini 4 Hydrogen High', inputTokens: 6000, cacheReadTokens: 148000, outputTokens: 1000, thoughtsTokens: 700, cacheHitPct: 96.1, durationMs: 9900, tokPerSec: 260.2, tools: ['read_file', 'run_command'], costUsd: 0.024 },
        ],
    }, usagePayload);
    const richText = richBox.collectText();
    assert.ok(richText.includes('Prompt Wall Time') && richText.includes('24.30s'), richText);
    assert.ok(richText.includes('Tools Executed (3)') && richText.includes('read_file ×2') && richText.includes('run_command ×1'), richText);
    assert.ok(richText.includes('Internal Steps (2)') && richText.includes('210.5t/s'), richText);
});

test('modular feature UI files contain zero innerHTML and single-line Thinking/Stall styling', () => {
    const uiFiles = [
        'bin/lib/patch/ui/suite_ui_common.js',
        'bin/lib/patch/telemetry/parts/01_daily_svg_chart.js',
        'bin/lib/patch/telemetry/parts/02_usage_dashboard_modal.js',
        'bin/lib/patch/telemetry/parts/03_speed_telemetry.js',
        'bin/lib/patch/response_export/response_export_ui.js',
        'bin/lib/patch/stall_guard/stall_guard_ui.js',
        'bin/lib/patch/chat_tools/chat_tools_ui.js',
        'bin/lib/patch/context_cost/response_cost_ui.js',
    ];
    for (const rel of uiFiles) {
        const raw = fs.readFileSync(path.join(ROOT, rel), 'utf8');
        assert.ok(!raw.includes('innerHTML'), `${rel} must not use innerHTML`);
    }
    const speedSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/telemetry/parts/03_speed_telemetry.js'), 'utf8');
    assert.ok(speedSrc.includes("'Thinking/Stall'"), 'expected concise single-line Thinking/Stall label');
    assert.ok(speedSrc.includes('width:440px') || speedSrc.includes('width:416px'), 'expected widened single-line-friendly telemetry popover');
    assert.ok(speedSrc.includes('Total Tokens') && speedSrc.includes('By Account') && speedSrc.includes('By Model'), 'expected rich multi-account and per-model breakdown in speed popover');
    assert.ok(speedSrc.includes('white-space:nowrap;flex-shrink:0;'), 'expected nowrap key labels');
    const modalSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/telemetry/parts/02_usage_dashboard_modal.js'), 'utf8');
    assert.ok(modalSrc.includes('By Account Breakdown') && modalSrc.includes('By Model Breakdown') && modalSrc.includes('Subagents / Swarm Activity'), 'expected enriched Session Audit breakdown sections');
});

test('mountSpeedTelemetry renders account name on main chat AND independent model+account telemetry inside subagent tabs', async () => {
    const speedSrc = fs.readFileSync(path.join(ROOT, 'bin/lib/patch/telemetry/parts/03_speed_telemetry.js'), 'utf8');
    const makeEl = (tag) => {
        const node = {
            tagName: String(tag || 'div').toUpperCase(),
            id: '',
            className: '',
            textContent: '',
            title: '',
            attrs: {},
            dataset: {},
            style: {},
            children: [],
            parentElement: null,
            isConnected: true,
            scrollTop: 0,
            scrollHeight: 100,
            clientHeight: 100,
            setAttribute(k, v) { this.attrs[k] = String(v); if (k === 'id') this.id = String(v); if (k === 'class') this.className = String(v); },
            getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; },
            appendChild(ch) { if (ch && typeof ch === 'object') { ch.parentElement = this; this.children.push(ch); } return ch; },
            insertBefore(ch, ref) {
                if (ch && typeof ch === 'object') {
                    ch.parentElement = this;
                    const idx = ref ? this.children.indexOf(ref) : -1;
                    if (idx >= 0) this.children.splice(idx, 0, ch);
                    else this.children.push(ch);
                }
                return ch;
            },
            remove() {
                if (!this.parentElement) return;
                const i = this.parentElement.children.indexOf(this);
                if (i >= 0) this.parentElement.children.splice(i, 1);
                this.parentElement = null;
            },
            replaceChildren(...items) { this.children = []; items.forEach((c) => this.appendChild(c)); },
            addEventListener() {},
            removeEventListener() {},
            getBoundingClientRect() { return { left: 10, top: 10, right: 50, bottom: 30, width: 40, height: 20 }; },
            matches(sel) {
                const parts = sel.split(',').map((s) => s.trim());
                return parts.some((p) => {
                    if (p === '[data-testid="agent-response"]') return this.attrs['data-testid'] === 'agent-response';
                    if (p === '[data-testid="conversation-view"]' || p === '[data-testid="conversation-view"]:not([hidden])') return this.attrs['data-testid'] === 'conversation-view';
                    if (p === '[data-testid="subagent-tab-conversation"][data-cascade-id]') return this.attrs['data-testid'] === 'subagent-tab-conversation' && Boolean(this.attrs['data-cascade-id']);
                    if (p === '[data-testid="side-question-tab-conversation"][data-cascade-id]') return this.attrs['data-testid'] === 'side-question-tab-conversation' && Boolean(this.attrs['data-cascade-id']);
                    if (p === '[data-testid="user-message"][data-step-index]') return this.attrs['data-testid'] === 'user-message' && this.attrs['data-step-index'] != null;
                    if (p === ':scope > .suite-turn-telemetry-row' || p === '.suite-turn-telemetry-row') return this.className.includes('suite-turn-telemetry-row');
                    if (p === ':scope > h6') return this.tagName === 'H6';
                    if (p === '[data-step-rows] > *') return Boolean(this.parentElement && this.parentElement.attrs['data-step-rows']);
                    return false;
                });
            },
            closest(sel) {
                let cur = this;
                while (cur) { if (cur.matches(sel)) return cur; cur = cur.parentElement; }
                return null;
            },
            querySelectorAll(sel) {
                const out = [];
                const walk = (n, depth) => {
                    for (const ch of n.children) {
                        if (sel.startsWith(':scope > ')) {
                            if (depth === 0 && ch.matches(sel)) out.push(ch);
                        } else {
                            if (ch.matches(sel)) out.push(ch);
                            walk(ch, depth + 1);
                        }
                    }
                };
                walk(this, 0);
                return out;
            },
            querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
        };
        return node;
    };

    const docRoot = makeEl('body');
    const mainView = makeEl('div');
    mainView.setAttribute('data-testid', 'conversation-view');
    mainView.setAttribute('data-cascade-id', 'main-chat-1');
    const mainTurnWrap = makeEl('div');
    const mainUserMsg = makeEl('div');
    mainUserMsg.setAttribute('data-testid', 'user-message');
    mainUserMsg.setAttribute('data-step-index', '0');
    const mainResp = makeEl('div');
    mainResp.setAttribute('data-testid', 'agent-response');
    mainTurnWrap.appendChild(mainUserMsg);
    mainTurnWrap.appendChild(mainResp);
    mainView.appendChild(mainTurnWrap);

    const subView = makeEl('div');
    subView.setAttribute('data-testid', 'subagent-tab-conversation');
    subView.setAttribute('data-cascade-id', 'sub-codex-1');
    const subTurnWrap = makeEl('div');
    // Subagents start from SYSTEM_MESSAGE and have NO [data-testid="user-message"][data-step-index]!
    const subResp = makeEl('div');
    subResp.setAttribute('data-testid', 'agent-response');
    subTurnWrap.appendChild(subResp);
    subView.appendChild(subTurnWrap);

    docRoot.appendChild(mainView);
    docRoot.appendChild(subView);

    const head = makeEl('head');
    const doc = {
        hidden: false,
        head,
        body: docRoot,
        documentElement: { dataset: {}, appendChild(c) { head.appendChild(c); } },
        createElement: makeEl,
        createElementNS: (_ns, t) => makeEl(t),
        createTextNode: (t) => t,
        getElementById: () => null,
        querySelector: (s) => docRoot.querySelector(s),
        querySelectorAll: (s) => docRoot.querySelectorAll(s),
    };

    const payloads = {
        'main-chat-1': {
            cascadeId: 'main-chat-1',
            model: 'Gemini Helium (Medium)',
            accountEmail: 'user1@example.com',
            accountDisplayEmail: 'user1@example.com',
            turnsList: [{
                userStepIndex: 0,
                model: 'Gemini Helium (Medium)',
                accountEmail: 'user1@example.com',
                accountDisplayEmail: 'user1@example.com',
                inputTokens: 37100,
                cacheReadTokens: 32000,
                outputTokens: 648,
                thoughtsTokens: 32,
                cacheHitPct: 46.3,
                cacheStatus: 'hit',
                tokPerSec: 0,
                e2eTokPerSec: 76.6,
                rateQuality: 'buffered',
            }],
        },
        'sub-codex-1': {
            cascadeId: 'sub-codex-1',
            model: 'GPT-6.3-Astra',
            accountEmail: 'codex-user2',
            accountDisplayEmail: 'Codex (user2)',
            turnsList: [{
                userStepIndex: 0,
                model: 'GPT-6.3-Astra',
                accountEmail: 'codex-user2',
                accountDisplayEmail: 'Codex (user2)',
                inputTokens: 4000,
                cacheReadTokens: 12000,
                outputTokens: 510,
                thoughtsTokens: 0,
                cacheHitPct: 75,
                cacheStatus: 'hit',
                tokPerSec: 94.2,
                e2eTokPerSec: 81.0,
                rateQuality: 'ok',
            }],
        },
    };

    const fetchedURLs = [];
    const scopeFns = [];
    const ctx = {
        window: { innerWidth: 1280, dispatchEvent() {}, addEventListener() {}, removeEventListener() {} },
        document: doc,
        CustomEvent: function CustomEvent(t, o) { this.type = t; this.detail = o?.detail; },
        setTimeout,
        clearTimeout,
        el(tag, css, children, attrs) {
            const node = makeEl(tag);
            if (attrs) {
                for (const [k, v] of Object.entries(attrs)) {
                    if (k === 'className') node.className = v;
                    else if (k === 'text') node.textContent = v;
                    else if (v != null) node.setAttribute(k, v);
                }
            }
            if (Array.isArray(children)) children.forEach((c) => c && node.appendChild(c));
            else if (typeof children === 'string') node.textContent = children;
            return node;
        },
        fmtTok: (v) => (v >= 1000 ? `${(v / 1000).toFixed(1).replace(/\.0$/, '')}k` : String(v)),
        fmtMs: (m) => `${m}ms`,
        fmtUsd: (u) => `$${Number(u || 0).toFixed(2)}`,
        formatUsageAccountLabel: (e) => String(e || '').replace(/^codex-/i, ''),
        isDarkSurface: () => true,
        detectActiveCascadeId: () => 'main-chat-1',
        getRouterBase: () => 'http://127.0.0.1:41999',
        agyExpFetch: async (url) => {
            fetchedURLs.push(url);
            const m = String(url).match(/cascadeId=([^&]+)/);
            const cid = m ? decodeURIComponent(m[1]) : '';
            const body = payloads[cid] || { turnsList: [] };
            return { ok: true, status: 200, headers: { get: () => '' }, json: async () => body };
        },
        registerUiAttachCallback: () => {},
        _suiteFeaturesScope: {
            isDisposed: false,
            add(fn) { scopeFns.push(fn); },
            on() {},
            interval() {},
        },
    };
    vm.runInNewContext(speedSrc, ctx);
    ctx.mountSpeedTelemetry(() => true);
    await new Promise((r) => setTimeout(r, 40));

    // Clean up timers
    ctx._suiteFeaturesScope.isDisposed = true;
    while (scopeFns.length) scopeFns.pop()();

    const mainBadge = mainResp.querySelector(':scope > .suite-turn-telemetry-row');
    assert.ok(mainBadge, 'main conversation turn must render telemetry row');
    assert.ok(mainBadge.textContent.includes('Gemini Helium (Medium)'), mainBadge.textContent);
    assert.ok(mainBadge.textContent.includes('· user1 ·'), `main telemetry row must show username only, got: ${mainBadge.textContent}`);
    assert.ok(!mainBadge.textContent.includes('@example.com'), `main telemetry row must omit email domain, got: ${mainBadge.textContent}`);
    assert.ok(mainBadge.title.includes('Account: user1@example.com'), `tooltip must keep full email, got: ${mainBadge.title}`);
    assert.ok(mainBadge.textContent.includes('~76.6 t/s (buffered e2e)'), mainBadge.textContent);

    const subBadge = subResp.querySelector(':scope > .suite-turn-telemetry-row');
    assert.ok(subBadge, 'subagent-tab-conversation turn must render telemetry row even without user-message[data-step-index]');
    assert.ok(subBadge.textContent.includes('GPT-6.3-Astra'), `subagent row must show subagent model, got: ${subBadge.textContent}`);
    assert.ok(subBadge.textContent.includes('Codex (user2)'), `subagent row must show subagent account, got: ${subBadge.textContent}`);
    assert.ok(!subBadge.textContent.includes('Gemini Helium'), 'subagent row must NEVER inherit main chat model');
    assert.ok(fetchedURLs.some((u) => u.includes('cascadeId=sub-codex-1')), `must fetch active usage for subagent cascadeId, got: ${fetchedURLs}`);
});
