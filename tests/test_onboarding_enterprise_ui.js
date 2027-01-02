const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const ROOT = path.resolve(__dirname, '..');
const read = (rel) => fs.readFileSync(path.join(ROOT, rel), 'utf8');

function createMiniDom() {
    class MiniEl {
        constructor(tagName) {
            this.tagName = String(tagName || 'DIV').toUpperCase();
            this.id = '';
            this.className = '';
            this.style = { cssText: '' };
            this.dataset = {};
            this.attributes = {};
            this.children = [];
            this.parentElement = null;
            this.textContent = '';
            this._listeners = {};
            this.classList = {
                contains: (c) => this.className.split(/\s+/).includes(c),
                add: (c) => { if (!this.classList.contains(c)) this.className = (this.className ? this.className + ' ' : '') + c; },
                remove: (c) => { this.className = this.className.split(/\s+/).filter((x) => x && x !== c).join(' '); },
            };
        }
        get isConnected() {
            let cur = this;
            while (cur) {
                if (cur === doc.documentElement || cur === doc.body || cur === doc.head) return true;
                cur = cur.parentElement;
            }
            return false;
        }
        get firstElementChild() { return this.children[0] || null; }
        get nextElementSibling() {
            if (!this.parentElement) return null;
            const idx = this.parentElement.children.indexOf(this);
            return idx >= 0 ? (this.parentElement.children[idx + 1] || null) : null;
        }
        setAttribute(k, v) {
            this.attributes[k] = String(v);
            if (k === 'id') this.id = String(v);
            if (k === 'class') this.className = String(v);
            if (k === 'style') this.style.cssText = String(v);
        }
        getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attributes, k) ? this.attributes[k] : null; }
        appendChild(child) {
            if (!child) return child;
            if (child.parentElement) child.remove();
            child.parentElement = this;
            this.children.push(child);
            return child;
        }
        insertBefore(child, ref) {
            if (!child) return child;
            if (child === ref) return child;
            if (child.parentElement) child.remove();
            child.parentElement = this;
            if (!ref) {
                this.children.push(child);
                return child;
            }
            const idx = this.children.indexOf(ref);
            if (idx < 0) this.children.push(child);
            else this.children.splice(idx, 0, child);
            return child;
        }
        remove() {
            if (!this.parentElement) return;
            const idx = this.parentElement.children.indexOf(this);
            if (idx >= 0) this.parentElement.children.splice(idx, 1);
            this.parentElement = null;
        }
        addEventListener(ev, fn) { (this._listeners[ev] ||= []).push(fn); }
        removeEventListener(ev, fn) { this._listeners[ev] = (this._listeners[ev] || []).filter((f) => f !== fn); }
    }

    function walk(root, out = []) {
        for (const c of root.children) {
            out.push(c);
            walk(c, out);
        }
        return out;
    }

    function matchesSimple(el, sel) {
        const s = sel.trim();
        if (!s) return false;
        const mIdCls = s.match(/^#([A-Za-z0-9_-]+)\.([A-Za-z0-9_-]+)$/);
        if (mIdCls) return el.id === mIdCls[1] && el.classList.contains(mIdCls[2]);
        if (s.startsWith('#')) return el.id === s.slice(1);
        const mAttr = s.match(/^\[data-testid="([^"]+)"\]$/);
        if (mAttr) return el.getAttribute('data-testid') === mAttr[1];
        if (s.startsWith('.')) return el.classList.contains(s.slice(1));
        return false;
    }

    const doc = {
        hidden: false,
        readyState: 'complete',
        documentElement: new MiniEl('html'),
        head: new MiniEl('head'),
        body: new MiniEl('body'),
        _listeners: {},
        createElement: (tag) => new MiniEl(tag),
        createElementNS: (_ns, tag) => new MiniEl(tag),
        getElementById: (id) => walk(doc.documentElement).find((e) => e.id === id) || null,
        querySelectorAll: (selector) => {
            const parts = String(selector).split(',').map((s) => s.trim()).filter(Boolean);
            return walk(doc.documentElement).filter((el) => parts.some((p) => matchesSimple(el, p)));
        },
        querySelector: (selector) => doc.querySelectorAll(selector)[0] || null,
        addEventListener: (ev, fn) => { (doc._listeners[ev] ||= []).push(fn); },
        removeEventListener: (ev, fn) => { doc._listeners[ev] = (doc._listeners[ev] || []).filter((f) => f !== fn); },
    };
    doc.documentElement.appendChild(doc.head);
    doc.documentElement.appendChild(doc.body);
    return { doc, MiniEl };
}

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
    const css = read('bin/lib/patch/ui/styles.css');
    const share = read('bin/lib/patch/ui/share_parts/01_core_utils.js');
    const sel = read('bin/lib/patch/ui/multi_account_parts/02_selector_render.js');
    const prov = read('bin/lib/patch/ui/auto_updater_parts/05_providers_and_patches_tabs.js');

    assert.match(core, /isTopFrameWindow\(\)/);
    assert.match(core, /isIdeWindowContext\(\)/);
    assert.match(core, /_turboFloatingFallbackAllowed && isTopFrameWindow\(\) && !isIdeWindowContext\(\)/);
    assert.match(core, /isFloating:\s*true/);
    assert.match(core, /suite-turbo-floating/);
    assert.match(core, /bottom:14px;left:14px;top:auto!important;right:auto!important;/);
    assert.match(css, /#suite-turbo-topbar-wrapper\.suite-turbo-floating\s*\{[\s\S]*?bottom:\s*14px;[\s\S]*?left:\s*14px;[\s\S]*?top:\s*auto\s*!important;[\s\S]*?right:\s*auto\s*!important;/);
    assert.doesNotMatch(css, /#suite-turbo-topbar-wrapper\.suite-turbo-floating\s*\{[\s\S]*?top:\s*10px;[\s\S]*?right:\s*12px;/);
    assert.match(modal, /!curWrap\.classList\.contains\('suite-turbo-floating'\)/);
    assert.match(modal, /_turboFloatingFallbackAllowed\s*=\s*true/);
    assert.match(modal, /visibilitychange/);
    assert.match(share, /!turboWrap\.classList\.contains\("suite-turbo-floating"\)/);
    assert.doesNotMatch(sel, /id:\s*'agy-acc-ent-direct'/);
    assert.match(sel, /id:\s*'agy-provider-menu'[\s\S]*?'data-provider-tab':\s*'enterprise'/);
    assert.match(sel, /antigravity:open-turbo-tab/);
    assert.match(prov, /resp\.bridge_activated/);
    assert.match(prov, /restartLanguageServer\?\.\(\{\s*force:\s*true\s*\}\)/);
});

test('Windows Turbo floating button migrates cleanly into v2.43+ titlebar anchors and never blocks close controls', () => {
    const core = read('bin/lib/patch/ui/auto_updater_parts/01_core_theme_and_api.js');
    const sliceStart = core.indexOf('function buildBoltSvg(');
    const sliceEnd = core.indexOf('function computeBadgeSignature()');
    assert.ok(sliceStart > 0 && sliceEnd > sliceStart, 'failed to locate mount helper slice');

    const { doc } = createMiniDom();
    const intervals = new Map();
    let nextId = 1;
    const ctx = {
        document: doc,
        window: { innerWidth: 1280 },
        setInterval: (fn, ms) => { const id = nextId++; intervals.set(id, { fn, ms }); return id; },
        clearInterval: (id) => { intervals.delete(id); },
        domEl: (tag, attrs = {}, children = []) => {
            const el = doc.createElement(tag);
            for (const [k, v] of Object.entries(attrs || {})) {
                if (v === undefined) continue;
                if (k === 'text') el.textContent = String(v);
                else if (k === 'className') el.className = String(v);
                else if (k === 'style') el.style.cssText = String(v);
                else el.setAttribute(k, v);
            }
            for (const c of children || []) if (c) el.appendChild(c);
            return el;
        },
        markBadgeSeen: () => {},
        updateButtonVisual: () => {},
        openUpdaterModal: () => {},
    };
    ctx.window.top = ctx.window;
    vm.createContext(ctx);
    vm.runInContext(
        core.slice(sliceStart, sliceEnd) +
        '\nthis.__test = { findTurboMountPoint, getOrMountButton, stopFloatingMigrateTimer, setFallback: (v) => { _turboFloatingFallbackAllowed = v; } };',
        ctx
    );

    // 1. Before grace delay on empty Onboarding screen: nothing mounted yet.
    assert.equal(ctx.__test.getOrMountButton(), null);
    assert.equal(doc.getElementById('suite-turbo-topbar-wrapper'), null);

    // 2. After fallback delay with no titlebar: mounts floating pill (bottom-left via CSS) + starts migration watchdog.
    ctx.__test.setFallback(true);
    assert.ok(ctx.__test.getOrMountButton());
    let wrap = doc.getElementById('suite-turbo-topbar-wrapper');
    assert.ok(wrap && wrap.classList.contains('suite-turbo-floating'));
    assert.equal(wrap.parentElement, doc.body);
    assert.equal(intervals.size, 1, 'expected floating migration watchdog interval active');

    // 3. Home/Settings view loads with left sidebar controls only: floating disappears immediately and mounts in left titlebar.
    const titlebar = doc.createElement('div');
    const leftCluster = doc.createElement('div');
    const sidebarToggle = doc.createElement('button');
    sidebarToggle.setAttribute('data-testid', 'sidebar-toggle');
    const sidebarSearch = doc.createElement('button');
    sidebarSearch.setAttribute('data-testid', 'sidebar-search-button');
    leftCluster.appendChild(sidebarToggle);
    leftCluster.appendChild(sidebarSearch);
    titlebar.appendChild(leftCluster);
    doc.body.appendChild(titlebar);

    assert.ok(ctx.__test.getOrMountButton());
    wrap = doc.getElementById('suite-turbo-topbar-wrapper');
    assert.ok(wrap && !wrap.classList.contains('suite-turbo-floating'), 'floating class must be removed once titlebar mounts');
    assert.equal(wrap.parentElement, leftCluster);
    assert.equal(wrap.dataset.agyMountSlot, 'left');
    assert.equal(doc.querySelectorAll('#suite-turbo-topbar-wrapper').length, 1);
    assert.equal(intervals.size, 0, 'floating migration watchdog must stop after mounting in titlebar');

    // 4. Windows window-controls-reserve mounts: Turbo upgrades from left cluster to right slot BEFORE reserve (never over X).
    const rightRow = doc.createElement('div');
    const spacer = doc.createElement('div');
    const reserve = doc.createElement('div');
    reserve.setAttribute('data-testid', 'window-controls-reserve');
    rightRow.appendChild(spacer);
    rightRow.appendChild(reserve);
    titlebar.appendChild(rightRow);

    assert.ok(ctx.__test.getOrMountButton());
    wrap = doc.getElementById('suite-turbo-topbar-wrapper');
    assert.equal(wrap.parentElement, rightRow);
    assert.equal(wrap.nextElementSibling, reserve, 'Turbo must sit strictly before window-controls-reserve');
    assert.equal(wrap.dataset.agyMountSlot, 'right-reserve');
    assert.equal(doc.querySelectorAll('#suite-turbo-topbar-wrapper').length, 1);

    // 5. Chat aux sidebar button mounts: Turbo mounts inside right action cluster cleanly.
    const auxCluster = doc.createElement('div');
    const auxBtn = doc.createElement('button');
    auxBtn.setAttribute('data-testid', 'toggle-aux-sidebar');
    auxCluster.appendChild(auxBtn);
    rightRow.insertBefore(auxCluster, reserve);

    assert.ok(ctx.__test.getOrMountButton());
    wrap = doc.getElementById('suite-turbo-topbar-wrapper');
    assert.equal(wrap.parentElement, auxCluster);
    assert.equal(wrap.nextElementSibling, auxBtn);
    assert.equal(wrap.dataset.agyMountSlot, 'right');
    assert.equal(doc.querySelectorAll('#suite-turbo-topbar-wrapper').length, 1);
});

test('Share button mounts on Home screen, never strands in document.body, and follows Turbo into chat titlebar', () => {
    const shareCore = read('bin/lib/patch/ui/share_parts/01_core_utils.js');
    const { doc } = createMiniDom();
    const listeners = {};
    const ctx = {
        document: doc,
        window: {
            innerWidth: 1280,
            location: { href: 'http://127.0.0.1:41059/', pathname: '/', hash: '' },
            addEventListener: (ev, fn) => { (listeners[ev] ||= []).push(fn); },
            dispatchEvent: (ev) => { for (const fn of (listeners[ev.type] || [])) fn(ev); },
        },
        CustomEvent: class CustomEvent { constructor(type, init) { this.type = type; this.detail = init?.detail; } },
        openShareChatModal: () => {},
        setTimeout,
        clearTimeout,
        navigator: {},
    };
    ctx.root = ctx.window;
    vm.createContext(ctx);
    const endIdx = shareCore.indexOf('function applyShareCounts(');
    assert.ok(endIdx > 0, 'failed to locate mountShareButtons slice');
    vm.runInContext(shareCore.slice(0, endIdx) + '\nthis.__mountShareButtons = mountShareButtons;', ctx);

    // 1. Floating Turbo in document.body: Share MUST NOT mount into document.body.
    const floatingTurbo = doc.createElement('div');
    floatingTurbo.id = 'suite-turbo-topbar-wrapper';
    floatingTurbo.className = 'suite-turbo-floating';
    doc.body.appendChild(floatingTurbo);
    ctx.__mountShareButtons();
    assert.equal(doc.getElementById('suite-share-topbar-wrapper'), null, 'Share must not mount into document.body beside floating Turbo');

    // 2. Home screen (before opening any chat) renders window-controls-reserve: Turbo & Share both mount in topbar.
    floatingTurbo.remove();
    const titlebar = doc.createElement('div');
    const rightRow = doc.createElement('div');
    const reserve = doc.createElement('div');
    reserve.setAttribute('data-testid', 'window-controls-reserve');
    const homeTurbo = doc.createElement('div');
    homeTurbo.id = 'suite-turbo-topbar-wrapper';
    rightRow.appendChild(homeTurbo);
    rightRow.appendChild(reserve);
    titlebar.appendChild(rightRow);
    doc.body.appendChild(titlebar);

    ctx.__mountShareButtons();
    let shareWrap = doc.getElementById('suite-share-topbar-wrapper');
    assert.ok(shareWrap && shareWrap.isConnected, 'Share must mount on Home screen before opening a chat');
    assert.equal(shareWrap.parentElement, rightRow);
    assert.equal(shareWrap.nextElementSibling, homeTurbo, 'Share must sit directly before Turbo');

    // 3. Even if Share were stranded in document.body, mountShareButtons rescues it into the real titlebar.
    doc.body.appendChild(shareWrap);
    ctx.__mountShareButtons();
    shareWrap = doc.getElementById('suite-share-topbar-wrapper');
    assert.equal(shareWrap.parentElement, rightRow, 'Share must detach from document.body and re-anchor in titlebar');

    // 4. Opening a chat moves Turbo into conversation header (titlebar-more-actions): Share follows Turbo immediately!
    const chatHeader = doc.createElement('div');
    const moreBtn = doc.createElement('button');
    moreBtn.setAttribute('data-testid', 'titlebar-more-actions');
    chatHeader.appendChild(homeTurbo);
    chatHeader.appendChild(moreBtn);
    titlebar.appendChild(chatHeader);

    ctx.__mountShareButtons();
    shareWrap = doc.getElementById('suite-share-topbar-wrapper');
    assert.equal(shareWrap.parentElement, chatHeader, 'Share must follow Turbo when Turbo migrates into chat header');
    assert.equal(shareWrap.nextElementSibling, homeTurbo);
});

test('Patch versions bumped for selector, share, auto_updater, and scroll_fix', () => {
    const pv = JSON.parse(read('bin/lib/patch/patch_versions.json'));
    const cmp = (a, b) => {
        const pa = String(a).split('.').map(Number);
        const pb = String(b).split('.').map(Number);
        for (let i = 0; i < 3; i++) {
            if ((pa[i] || 0) !== (pb[i] || 0)) return (pa[i] || 0) - (pb[i] || 0);
        }
        return 0;
    };
    assert.ok(cmp(pv.patches.selector.version, '4.1.52') >= 0, `selector version ${pv.patches.selector.version}`);
    assert.ok(cmp(pv.patches.share.version, '2.0.48') >= 0, `share version ${pv.patches.share.version}`);
    assert.ok(cmp(pv.patches.auto_updater.version, '2.0.48') >= 0, `auto_updater version ${pv.patches.auto_updater.version}`);
    assert.ok(pv.patches.scroll_fix && cmp(pv.patches.scroll_fix.version, '1.0.0') >= 0, 'scroll_fix standalone patch missing');

    // In-App Turbo Control Center exposes Custom DNS mode, presets, and probe test.
    const sysTabs = read('bin/lib/patch/ui/auto_updater_parts/06_system_tabs_and_modal.js');
    assert.match(sysTabs, /CUSTOM DNS/);
    assert.match(sysTabs, /dns_servers/);
    assert.match(sysTabs, /Save & Apply DNS/);
    assert.match(sysTabs, /\/api\/multi-account\/proxy-test/);
});
