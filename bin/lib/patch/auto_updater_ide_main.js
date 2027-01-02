/**
 * Antigravity IDE Main-Process Auto-Updater Hook + Cross-Window UI Bridge.
 * Prepended as `import './antigravity-auto-updater-main.js';` in resources/app/out/main.js.
 */
import * as electronModule from 'electron';
import fs from 'fs';
import http from 'http';
import { createRequire } from 'module';
import os from 'os';
import path from 'path';
import { fileURLToPath } from 'url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const requireCjs = createRequire(import.meta.url);

const electron = electronModule.default || electronModule;
const app = electronModule.app || electron.app;
const BrowserWindow = electronModule.BrowserWindow || electron.BrowserWindow;
const webContents = electronModule.webContents || electron.webContents;
const webFrameMain = electronModule.webFrameMain || electron.webFrameMain;
const sessionModule = electronModule.session || electron.session;

const ROUTER_PORT = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;

let _cachedUiCode = null;
function getUpdaterUiCode() {
    if (_cachedUiCode === null) {
        const uiPath = path.join(__dirname, 'auto_updater_ui.js');
        _cachedUiCode = fs.existsSync(uiPath) ? fs.readFileSync(uiPath, 'utf8') : '';
    }
    return _cachedUiCode;
}

function getTurboClient() {
    for (const rel of ['./agy_turbo_client.cjs', './agy_turbo_client.js', '../agy_turbo_client.cjs', '../agy_turbo_client.js']) {
        try {
            const mod = requireCjs(rel);
            if (mod && (typeof mod.buildRendererSessionBootstrapJS === 'function' || typeof mod.daemonFetch === 'function')) {
                return mod;
            }
        } catch (_) {}
    }
    return null;
}

function registerChainedHeadersHook(ses, id, fn) {
    if (!ses?.webRequest?.onHeadersReceived || typeof fn !== 'function') return;
    if (typeof globalThis.__agyRegisterHeadersHook !== 'function') {
        globalThis.__agyRegisterHeadersHook = (targetSes, hookId, hookFn) => {
            if (!targetSes?.webRequest?.onHeadersReceived || typeof hookFn !== 'function') return;
            if (!targetSes.__agyHeaderHooks) {
                targetSes.__agyHeaderHooks = new Map();
                targetSes.webRequest.onHeadersReceived((details, callback) => {
                    let headers = details?.responseHeaders ? { ...details.responseHeaders } : null;
                    let changed = false;
                    if (headers) {
                        for (const handler of targetSes.__agyHeaderHooks.values()) {
                            try {
                                const next = handler(details, headers);
                                if (next && typeof next === 'object') {
                                    headers = next;
                                    changed = true;
                                }
                            } catch (_) {}
                        }
                    }
                    callback(changed ? { responseHeaders: headers } : { cancel: false });
                });
            }
            targetSes.__agyHeaderHooks.set(String(hookId), hookFn);
        };
    }
    globalThis.__agyRegisterHeadersHook(ses, id, fn);
}

function relaxCspForRouter(ses) {
    if (!ses?.webRequest?.onHeadersReceived || ses._agyCspRelaxed) return;
    ses._agyCspRelaxed = true;
    try {
        registerChainedHeadersHook(ses, 'router-csp', (_details, responseHeaders) => {
            let changed = false;
            const originPair = `http://127.0.0.1:${ROUTER_PORT} http://localhost:${ROUTER_PORT}`;
            for (const key of Object.keys(responseHeaders)) {
                if (key.toLowerCase() === 'content-security-policy') {
                    const cspList = responseHeaders[key];
                    const arr = Array.isArray(cspList) ? cspList : [cspList];
                    responseHeaders[key] = arr.map((csp) => {
                        const s = String(csp || '');
                        if (s.includes(`http://127.0.0.1:${ROUTER_PORT}`)) return s;
                        if (/connect-src/i.test(s)) {
                            changed = true;
                            return s.replace(/connect-src\s+/i, `connect-src ${originPair} `);
                        }
                        if (/\bdefault-src\b/i.test(s) && !/\bconnect-src\s+'none'/i.test(s)) {
                            changed = true;
                            return s.replace(/\bdefault-src\s+/i, `default-src ${originPair} `);
                        }
                        return s;
                    });
                }
            }
            return changed ? responseHeaders : null;
        });
    } catch (_) {}
}

function readFallbackSessionToken() {
    if (process.env.AGY_SESSION_TOKEN) return String(process.env.AGY_SESSION_TOKEN).trim();
    if (process.env.AGY_ROUTER_SESSION_TOKEN) return String(process.env.AGY_ROUTER_SESSION_TOKEN).trim();
    try {
        const home = process.env.ANTIGRAVITY_PROFILE_ISOLATED_ACCOUNTS === '1'
            ? os.homedir()
            : (process.env.REAL_HOME || process.env.USERPROFILE || os.homedir());
        const cfgDir = process.env.ANTIGRAVITY_CONFIG_DIR || path.join(home, '.config', 'antigravity');
        const fp = path.join(cfgDir, 'router_session.json');
        if (!fs.existsSync(fp)) return '';
        const parsed = JSON.parse(fs.readFileSync(fp, 'utf8'));
        return parsed && parsed.token ? String(parsed.token).trim() : '';
    } catch (_) {
        return '';
    }
}

function resolveActiveSessionToken() {
    const cli = getTurboClient();
    if (cli && typeof cli.getRouterSessionToken === 'function') {
        try {
            const t = String(cli.getRouterSessionToken() || '').trim();
            if (t) return t;
        } catch (_) {}
    }
    return readFallbackSessionToken();
}

function buildSessionBootstrapJS() {
    const tok = resolveActiveSessionToken();
    const hostLit = JSON.stringify(`http://127.0.0.1:${ROUTER_PORT}`);
    if (tok) {
        const tokLit = JSON.stringify(tok);
        return `window.__AGY_ROUTER_HOST__ = ${hostLit}; window.__AGY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN = ${tokLit};\n;\n`;
    }
    const cli = getTurboClient();
    if (cli && typeof cli.buildRendererSessionBootstrapJS === 'function') {
        try {
            return cli.buildRendererSessionBootstrapJS(ROUTER_PORT) + '\n;\n';
        } catch (_) {}
    }
    return `window.__AGY_ROUTER_HOST__ = ${hostLit};\n;\n`;
}

let _daemonReadyPromise = null;
async function ensureDaemonReady() {
    const cli = getTurboClient();
    if (!cli || typeof cli.ensureGoDaemonRunning !== 'function') return false;
    if (!_daemonReadyPromise) {
        _daemonReadyPromise = cli.ensureGoDaemonRunning(ROUTER_PORT, 5000)
            .catch(() => ({ ok: false }))
            .finally(() => { _daemonReadyPromise = null; });
    }
    const res = await _daemonReadyPromise;
    return Boolean(res && res.ok);
}

async function injectIntoTarget(target) {
    try {
        if (!target || target.isDestroyed?.()) return;
        const url = (typeof target.getURL === 'function' ? target.getURL() : target.url) || '';
        if (!url || (!url.includes('workbench') && !url.includes('jetski') && !url.startsWith('vscode-webview://') && !url.startsWith('vscode-file:'))) return;
        const uiCode = getUpdaterUiCode();
        if (!uiCode) return;
        await ensureDaemonReady();
        if (!target || target.isDestroyed?.()) return;
        const tokBoot = buildSessionBootstrapJS();
        const payload = `${tokBoot}window.__AGY_ROUTER_HOST__ = ${JSON.stringify(`http://127.0.0.1:${ROUTER_PORT}`)};\nwindow.__AGY_UPDATER_TARGET__ = 'ide';\n${uiCode}`;
        if (typeof target.executeJavaScript === 'function') {
            await target.executeJavaScript(payload);
        }
    } catch (_) {}
}

function attachWindow(win) {
    if (!win || !win.webContents || win._antigravitySuiteIdeUpdaterAttached) return;
    win._antigravitySuiteIdeUpdaterAttached = true;

    win.webContents.on('dom-ready', () => { void injectIntoTarget(win.webContents); });
    win.webContents.on('did-finish-load', () => { void injectIntoTarget(win.webContents); });
    win.webContents.on('did-frame-finish-load', (_e, isMainFrame, frameProcessId, frameRoutingId) => {
        if (isMainFrame) return;
        try {
            if (typeof webFrameMain?.fromId === 'function' && frameRoutingId != null) {
                const targetFrame = webFrameMain.fromId(frameProcessId, frameRoutingId);
                if (targetFrame) void injectIntoTarget(targetFrame);
            }
        } catch (_) {}
    });
}

function collectAllFrames(wc) {
    if (!wc || wc.isDestroyed?.()) return [];
    try {
        const root = wc.mainFrame;
        if (root?.framesInSubtree) return root.framesInSubtree;
        if (!root) return [];
        const out = [];
        const q = [root];
        while (q.length) {
            const cur = q.shift();
            out.push(cur);
            if (Array.isArray(cur.frames)) q.push(...cur.frames);
        }
        return out;
    } catch (_) {
        return [];
    }
}

async function handleBridgeOpenTab(ev) {
    try {
        const wins = (BrowserWindow?.getAllWindows?.() || []).filter((w) => w && !w.isDestroyed?.() && w.webContents && !w.webContents.isDestroyed?.());
        const targetWin = wins.find((w) => w.isFocused?.()) || wins[0];
        if (!targetWin) return;
        try { if (targetWin.isMinimized?.()) targetWin.restore(); targetWin.focus(); } catch (_) {}
        await injectIntoTarget(targetWin.webContents);
        const detail = { tab: String(ev.tab || 'control') };
        if (ev.endpointId) detail.endpointId = String(ev.endpointId);
        const js = `window.dispatchEvent(new CustomEvent('antigravity:open-turbo-tab', { detail: ${JSON.stringify(detail)} }));`;
        await targetWin.webContents.executeJavaScript(js).catch(() => {});
    } catch (_) {}
}

function broadcastEventToAllRenderers(eventName, detailObj) {
    try {
        const list = webContents?.getAllWebContents?.() || (BrowserWindow?.getAllWindows?.() || []).map((w) => w.webContents).filter(Boolean);
        const js = `try { window.dispatchEvent(new CustomEvent(${JSON.stringify(eventName)}, { detail: ${JSON.stringify(detailObj || {})} })); } catch (_) {}`;
        for (const wc of list) {
            if (!wc || wc.isDestroyed?.()) continue;
            void wc.executeJavaScript(js).catch(() => {});
            for (const f of collectAllFrames(wc)) {
                if (f && typeof f.executeJavaScript === 'function') {
                    void f.executeJavaScript(js).catch(() => {});
                }
            }
        }
    } catch (_) {}
}

function pushFreshSessionTokenToRenderers() {
    try {
        const tok = resolveActiveSessionToken();
        if (!tok) return;
        const hostLit = JSON.stringify(`http://127.0.0.1:${ROUTER_PORT}`);
        const tokLit = JSON.stringify(tok);
        // Only assign when empty or stale so newly opened windows/subframes self-heal without churn.
        const bootJs = `if (window.__AGY_SESSION_TOKEN__ !== ${tokLit}) { window.__AGY_ROUTER_HOST__ = ${hostLit}; window.__AGY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN = ${tokLit}; }`;
        const list = webContents?.getAllWebContents?.() || (BrowserWindow?.getAllWindows?.() || []).map((w) => w.webContents).filter(Boolean);
        for (const wc of list) {
            if (!wc || wc.isDestroyed?.()) continue;
            void wc.executeJavaScript(bootJs).catch(() => {});
            for (const f of collectAllFrames(wc)) {
                if (f && typeof f.executeJavaScript === 'function') {
                    void f.executeJavaScript(bootJs).catch(() => {});
                }
            }
        }
    } catch (_) {}
}

let _bridgeReq = null;
let _bridgeRetryTimer = null;
let _bridgeStopped = false;

function startUiBridgeStream() {
    if (_bridgeStopped || _bridgeReq) return;
    const tok = resolveActiveSessionToken();
    if (!tok) {
        _bridgeRetryTimer = setTimeout(() => { _bridgeRetryTimer = null; startUiBridgeStream(); }, 2500);
        if (_bridgeRetryTimer.unref) _bridgeRetryTimer.unref();
        return;
    }
    const headers = { Accept: 'text/event-stream', 'X-Agy-Session-Token': tok };
    let buf = '';
    const scheduleReconnect = (ms = 3000) => {
        _bridgeReq = null;
        if (_bridgeStopped || _bridgeRetryTimer) return;
        _bridgeRetryTimer = setTimeout(() => { _bridgeRetryTimer = null; startUiBridgeStream(); }, ms);
        if (_bridgeRetryTimer.unref) _bridgeRetryTimer.unref();
    };
    try {
        const req = http.request({ hostname: '127.0.0.1', port: ROUTER_PORT, path: '/api/turbo/ui-bridge/events', method: 'GET', headers }, (res) => {
            if (res.statusCode !== 200) {
                res.resume();
                scheduleReconnect(4000);
                return;
            }
            pushFreshSessionTokenToRenderers();
            res.setEncoding('utf8');
            res.on('data', (chunk) => {
                buf += chunk;
                let idx;
                while ((idx = buf.indexOf('\n\n')) !== -1) {
                    const frame = buf.slice(0, idx);
                    buf = buf.slice(idx + 2);
                    for (const line of frame.split('\n')) {
                        if (!line.startsWith('data:')) continue;
                        try {
                            const ev = JSON.parse(line.slice(5).trim());
                            if (ev?.type === 'open_tab') void handleBridgeOpenTab(ev);
                            else if (ev?.type === 'accounts_updated') broadcastEventToAllRenderers('antigravity:accounts-updated', ev);
                        } catch (_) {}
                    }
                }
            });
            res.on('end', () => scheduleReconnect(2500));
            res.on('error', () => scheduleReconnect(3500));
        });
        req.on('error', () => scheduleReconnect(3500));
        req.end();
        _bridgeReq = req;
    } catch (_) {
        scheduleReconnect(4000);
    }
}

if (app) {
    if (app.isReady?.() && sessionModule?.defaultSession) {
        relaxCspForRouter(sessionModule.defaultSession);
    }
    app.on('session-created', (ses) => relaxCspForRouter(ses));
    app.on('browser-window-created', (_event, win) => attachWindow(win));
    app.whenReady().then(async () => {
        if (sessionModule?.defaultSession) relaxCspForRouter(sessionModule.defaultSession);
        for (const w of (BrowserWindow?.getAllWindows?.() || [])) attachWindow(w);
        await ensureDaemonReady();
        pushFreshSessionTokenToRenderers();
        startUiBridgeStream();
        const tokTimer = setInterval(pushFreshSessionTokenToRenderers, 6000);
        if (tokTimer.unref) tokTimer.unref();
        app.once('will-quit', () => {
            _bridgeStopped = true;
            clearInterval(tokTimer);
            if (_bridgeRetryTimer) clearTimeout(_bridgeRetryTimer);
            try { _bridgeReq?.destroy?.(); } catch (_) {}
        });
    }).catch(() => {});
}
