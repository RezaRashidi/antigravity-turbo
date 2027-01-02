// Antigravity Multi-Account IDE Main-Process Injection Hook
import crypto from 'crypto';
import * as electronModule from 'electron';
import fs from 'fs';
import net from 'net';
import os from 'os';
import path from 'path';
import { fileURLToPath } from 'url';
import { createRequire } from 'module';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const require = createRequire(import.meta.url);

const electron = electronModule.default || electronModule;
let app = electronModule.app || electron.app;
let ipcMain = electronModule.ipcMain || electron.ipcMain;
let BrowserWindow = electronModule.BrowserWindow || electron.BrowserWindow;
let webContents = electronModule.webContents || electron.webContents;
let webFrameMain = electronModule.webFrameMain || electron.webFrameMain;
let sessionModule = electronModule.session || electron.session;

if (!app || !webContents) {
    try {
        const el = require('electron');
        app = app || el.app || el.default?.app;
        ipcMain = ipcMain || el.ipcMain || el.default?.ipcMain;
        BrowserWindow = BrowserWindow || el.BrowserWindow || el.default?.BrowserWindow;
        webContents = webContents || el.webContents || el.default?.webContents;
        webFrameMain = webFrameMain || el.webFrameMain || el.default?.webFrameMain;
        sessionModule = sessionModule || el.session || el.default?.session;
    } catch (_) {}
}

const ROUTER_PORT = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
const ROUTER_BASE = `http://127.0.0.1:${ROUTER_PORT}`;
const IDE_BRIDGE_TOKEN = crypto.randomBytes(16).toString('hex');
let _lastIdeLsRestartAt = 0;

function getRouterEndpoint() {
    return process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT || `http://127.0.0.1:${Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999}`;
}

function ensureLoopbackNoProxy() {
    for (const key of ['NO_PROXY', 'no_proxy']) {
        const cur = String(process.env[key] || '');
        const rawParts = cur.split(',').map(s => s.trim()).filter(Boolean);
        let changed = rawParts.includes('*');
        const parts = rawParts.filter(s => s !== '*');
        for (const host of ['127.0.0.1', 'localhost', '::1']) {
            if (!parts.includes(host)) {
                parts.push(host);
                changed = true;
            }
        }
        if (changed) process.env[key] = parts.join(',');
    }
}
ensureLoopbackNoProxy();

function syncRouterProcessEnv(rPort = ROUTER_PORT) {
    const port = Number(rPort || ROUTER_PORT || 41999) || 41999;
    const ep = process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT || `http://127.0.0.1:${port}`;
    process.env.ANTIGRAVITY_ROUTER_PORT = String(port);
    process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT = ep;
    process.env.CLOUD_CODE_URL = ep;
    process.env.GOOGLE_GEMINI_BASE_URL = ep;
    const tlsEp = String(ep || '').replace(/^http:\/\/127\.0\.0\.1:/, 'https://localhost:');
    process.env.AICODE_ENDPOINT_URL = tlsEp;
    process.env.AICODE_PREDICTION_ENDPOINT_URL = tlsEp;
    process.env.AICODE_MANAGEMENT_ENDPOINT_URL = tlsEp;
    process.env.AICODE_REMOTE_AGENT_ENDPOINT_URL = tlsEp;
    process.env.AICODE_TELEMETRY_ENDPOINT_URL = tlsEp;
    process.env.BAICODE_ENDPOINT_URL = tlsEp;
    process.env.BAICODE_PREDICTION_ENDPOINT_URL = tlsEp;
    process.env.BAICODE_MANAGEMENT_ENDPOINT_URL = tlsEp;
    process.env.BAICODE_REMOTE_AGENT_ENDPOINT_URL = tlsEp;
    process.env.BAICODE_TELEMETRY_ENDPOINT_URL = tlsEp;
    process.env.ANTIGRAVITY_ROUTER_ALIVE = '1';
    const home = process.env.ANTIGRAVITY_PROFILE_ISOLATED_ACCOUNTS === '1'
        ? os.homedir()
        : (process.env.REAL_HOME || (process.platform === 'win32' ? (process.env.USERPROFILE || os.homedir()) : os.homedir()));
    const cfgDir = process.env.ANTIGRAVITY_CONFIG_DIR || path.join(home, '.config', 'antigravity');
    try {
        const caCert = path.join(cfgDir, 'local_ca.pem');
        if (fs.existsSync(caCert)) {
            process.env.AGY_CA_CERT = caCert;
            process.env.AGY_LLM_GATEWAY_CA_CERT = caCert;
            const curNodeCa = String(process.env.NODE_EXTRA_CA_CERTS || '').trim();
            if (!curNodeCa || curNodeCa === '/etc/ssl/cert.pem' || curNodeCa === '/etc/ssl/certs/ca-certificates.crt') {
                process.env.NODE_EXTRA_CA_CERTS = caCert;
            }
        }
        const caBundle = path.join(cfgDir, 'local_ca_bundle.pem');
        if (process.platform === 'darwin') {
            if (process.env.SSL_CERT_FILE === '/etc/ssl/cert.pem') {
                delete process.env.SSL_CERT_FILE;
            }
        } else if (process.platform === 'linux') {
            const curSsl = String(process.env.SSL_CERT_FILE || '').trim();
            if ((!curSsl || curSsl === '/etc/ssl/certs/ca-certificates.crt') && fs.existsSync(caBundle)) {
                process.env.SSL_CERT_FILE = caBundle;
            }
        }
    } catch (_) {}
    // Do NOT mutate global Electron process.env.HTTPS_PROXY here — agy_router_env.js and ide_hooks.go
    // inject bridge proxy env strictly into language_server child processes so IDE terminals, MCPs,
    // and respawned antigravity-daemon never enter a self-proxy loop.
    ensureLoopbackNoProxy();
}

function probeLocalPort(port, timeoutMs = 150) {
    return new Promise((resolve) => {
        let settled = false;
        const done = (ok) => {
            if (settled) return;
            settled = true;
            try { sock.destroy(); } catch (_) {}
            resolve(ok);
        };
        const sock = net.createConnection({ host: '127.0.0.1', port });
        sock.setTimeout(timeoutMs);
        sock.once('connect', () => done(true));
        sock.once('timeout', () => done(false));
        sock.once('error', () => done(false));
    });
}

globalThis.__agyResolveCloudCodeUrl = (overrideUrl) => {
    ensureLoopbackNoProxy();
    const routerEndpoint = getRouterEndpoint();
    if (!overrideUrl || typeof overrideUrl !== 'string') return undefined;
    const trimmed = overrideUrl.trim();
    if (!trimmed) return undefined;
    if (/^https?:\/\/(?:daily-|autopush-|preprod-daily-)?cloudcode-pa(?:\.sandbox)?\.googleapis\.com(?:$|[/?#])/i.test(trimmed)) {
        return routerEndpoint;
    }
    if (/^https?:\/\/(?:127\.0\.0\.1|localhost):5099[89](?:$|[/?#])/i.test(trimmed)) {
        return routerEndpoint;
    }
    return trimmed;
};

globalThis.__agySelectCloudCodeUrl = (baseUrl, _rpcPath) => {
    ensureLoopbackNoProxy();
    const routerEndpoint = getRouterEndpoint();
    return globalThis.__agyResolveCloudCodeUrl(baseUrl) || routerEndpoint;
};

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

function relaxCsp(ses) {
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
                    responseHeaders[key] = arr.map(csp => {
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
if (app?.isReady?.()) {
    try {
        if (sessionModule?.defaultSession) relaxCsp(sessionModule.defaultSession);
    } catch (_) {}
}
if (app?.on) {
    app.on('session-created', (ses) => relaxCsp(ses));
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

function getTurboClient() {
    for (const rel of ['./agy_turbo_client.cjs', './agy_turbo_client.js', '../agy_turbo_client.cjs', '../agy_turbo_client.js']) {
        try {
            const mod = require(rel);
            if (mod && (typeof mod.buildRendererSessionBootstrapJS === 'function' || typeof mod.daemonFetch === 'function')) {
                return mod;
            }
        } catch (_) {}
    }
    return null;
}

async function ensureIdeRouterAlive() {
    const rPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || ROUTER_PORT) || ROUTER_PORT;
    const cli = getTurboClient();
    if (cli) {
        const res = await cli.ensureGoDaemonRunning(rPort, 5000);
        if (res && res.ok) {
            syncRouterProcessEnv(rPort);
            return true;
        }
    }
    const ok = await probeLocalPort(rPort, 150);
    if (ok) syncRouterProcessEnv(rPort);
    return ok;
}

async function restartIdeLanguageServer(opts = {}) {
    const cli = getTurboClient();
    const res = cli
        ? await cli.daemonFetch('/api/multi-account/ls-restart', opts || {}, ROUTER_PORT).catch(() => ({ ok: false }))
        : { ok: false };
    syncRouterProcessEnv(ROUTER_PORT);
    const force = Boolean(opts && opts.force);
    const now = Date.now();
    let reloaded = false;
    if (force && now - _lastIdeLsRestartAt >= 5000) {
        _lastIdeLsRestartAt = now;
        try {
            const wins = BrowserWindow?.getAllWindows?.() || [];
            for (const w of wins) {
                if (w && !w.isDestroyed?.() && w.webContents && !w.webContents.isDestroyed?.()) {
                    w.webContents.reloadIgnoringCache?.();
                    reloaded = true;
                }
            }
        } catch (_) {}
    }
    return Object.assign({ ok: true, reloaded }, res || {});
}

function relaunchIdeApp() {
    try {
        if (app?.relaunch) {
            app.relaunch();
            app.exit(0);
            return { ok: true };
        }
    } catch (_) {}
    return { ok: false };
}

let _probeTimer = null;
let _scanTimer = null;
try {
    await ensureIdeRouterAlive();
    _probeTimer = setInterval(() => { void ensureIdeRouterAlive(); }, 5000);
    if (_probeTimer && typeof _probeTimer.unref === 'function') _probeTimer.unref();
} catch (e) {
    console.error('[MultiAccount IDE] Error starting Go daemon:', e?.message || e);
}

function registerIpc() {
    try {
        if (ipcMain._multiAccountRegistered) return;
        ipcMain._multiAccountRegistered = true;
        const call = (p, body) => {
            const cli = getTurboClient();
            return cli ? cli.daemonFetch(p, body, ROUTER_PORT) : Promise.resolve({ ok: false });
        };
        ipcMain.handle('multi-account:get-state', () => call('/api/multi-account/state'));
        ipcMain.handle('multi-account:bind-cascade', (_e, c, em, m) => call('/api/multi-account/bind', { cascadeId: c, email: em, model: m || '' }).then(() => true).catch(() => false));
        ipcMain.handle('multi-account:set-active-account', (_e, em) => call('/api/multi-account/set-active', { email: em }).then(() => true).catch(() => false));
        ipcMain.handle('multi-account:set-primary', (_e, em) => call('/api/multi-account/set-primary', { email: em }).then((r) => Boolean(r?.ok)).catch(() => false));
        ipcMain.handle('multi-account:reorder', (_e, order) => call('/api/multi-account/reorder', { order }).then((r) => Boolean(r?.ok)).catch(() => false));
        ipcMain.handle('multi-account:remove-account', (_e, em) => call('/api/multi-account/remove', { email: em }).then(() => true).catch(() => false));
        ipcMain.handle('multi-account:start-login', () => call('/api/multi-account/login', { openBrowser: true }).then((r) => Boolean(r?.ok)).catch(() => false));
        ipcMain.handle('multi-account:restart-language-server', (_e, opts) => restartIdeLanguageServer(opts || {}));
        ipcMain.handle('suite:relaunch-app', () => relaunchIdeApp());
    } catch (_) {}
}
registerIpc();

function getInjectionScripts(initialState = null) {
    const cssPath = path.join(__dirname, 'ui', 'styles.css');
    let cssCode = '';
    if (fs.existsSync(cssPath)) {
        try { cssCode = fs.readFileSync(cssPath, 'utf8'); } catch (_) {}
    }
    let tokBoot = '';
    try {
        const cli = getTurboClient();
        if (cli && typeof cli.getRouterSessionToken === 'function' && cli.getRouterSessionToken()) {
            tokBoot = cli.buildRendererSessionBootstrapJS(ROUTER_PORT) + '\n;\n';
        }
    } catch (_) {}
    if (!tokBoot) {
        const fallbackTok = readFallbackSessionToken();
        if (fallbackTok) {
            const tokLit = JSON.stringify(fallbackTok);
            tokBoot = `window.__AGY_ROUTER_HOST__ = ${JSON.stringify(ROUTER_BASE)}; window.__AGY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN = ${tokLit};\n;\n`;
        }
    }
    const initStateBlock = (initialState && Array.isArray(initialState.accounts) && initialState.accounts.length > 0)
        ? `window.__AGY_INITIAL_STATE__ = ${JSON.stringify(initialState)};\n`
        : '';
    const initStateScript = `${tokBoot}${initStateBlock}window.__AGY_ROUTER_HOST__ = ${JSON.stringify(ROUTER_BASE)};`;
    const bridge = `if (!window.antigravityMultiAccount) {
        const __rb = window.__AGY_ROUTER_HOST__ || ${JSON.stringify(ROUTER_BASE)};
        const __agyHdr = (extra) => {
            const h = Object.assign({}, extra || {});
            const t = window.__AGY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN || '';
            if (t && !h['X-Agy-Session-Token']) h['X-Agy-Session-Token'] = String(t).trim();
            return h;
        };
        window.antigravityMultiAccount = {
            getState: () => fetch(__rb + '/api/multi-account/state', { headers: __agyHdr() }).then(r => r.json()),
            bindCascade: (c, e, m) => fetch(__rb + '/api/multi-account/bind', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify({cascadeId:c,email:e,model:m})}).then(r => r.json()),
            setActiveAccount: (e) => fetch(__rb + '/api/multi-account/bind', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify({cascadeId:'__default__',email:e,active:true})}).then(r => r.json()),
            setPrimary: (e) => fetch(__rb + '/api/multi-account/set-primary', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify({email:e})}).then(r => r.json()),
            reorder: (o) => fetch(__rb + '/api/multi-account/reorder', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify({order:o})}).then(r => r.json()),
            removeAccount: (e) => fetch(__rb + '/api/multi-account/remove', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify({email:e})}).then(r => r.json()),
            startLogin: (opts) => fetch(__rb + '/api/multi-account/login', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify({remote:Boolean(opts&&opts.remote),copyUrl:Boolean(opts&&opts.copyUrl)})}).then(r => r.json()),
            restartLanguageServer: async (opts) => {
                try {
                    const ipc = window.ipcRenderer || window.electron?.ipcRenderer || window.vscode?.ipcRenderer;
                    if (ipc && typeof ipc.invoke === 'function') {
                        return await ipc.invoke('multi-account:restart-language-server', opts || {});
                    }
                } catch (_) {}
                const res = await fetch(__rb + '/api/multi-account/ls-restart', {method:'POST',headers:__agyHdr({'Content-Type':'application/json'}),body:JSON.stringify(opts || {})}).then(r => r.json()).catch(() => ({ ok: false }));
                if (opts && opts.force) {
                    try { console.info('AGY_MA_IDE|' + ${JSON.stringify(IDE_BRIDGE_TOKEN)} + '|restart_ls'); } catch (_) {}
                }
                return res;
            },
            relaunchApp: async () => {
                try {
                    const ipc = window.ipcRenderer || window.electron?.ipcRenderer || window.vscode?.ipcRenderer;
                    if (ipc && typeof ipc.invoke === 'function') {
                        return await ipc.invoke('suite:relaunch-app');
                    }
                } catch (_) {}
                try { console.info('AGY_MA_IDE|' + ${JSON.stringify(IDE_BRIDGE_TOKEN)} + '|relaunch_app'); } catch (_) {}
                return { ok: true };
            }
        };
    };`;
    const scripts = [];
    if (cssCode) {
        scripts.push(`(function(){
            if (!document.getElementById('antigravity-suite-styles')) {
                const s = document.createElement('style');
                s.id = 'antigravity-suite-styles';
                s.textContent = ${JSON.stringify(cssCode)};
                (document.head || document.documentElement).appendChild(s);
            }
        })();`);
    }
    scripts.push(initStateScript);
    scripts.push(bridge);

    for (const s of ['ui/flyout.js', 'ui/mount.js', 'ui/vpn_banner.js', 'multi_account_ui.js']) {
        const sp = path.join(__dirname, s);
        if (fs.existsSync(sp)) {
            try { scripts.push(fs.readFileSync(sp, 'utf8')); } catch (_) {}
        }
    }
    return scripts.join('\n;\n');
}

function tryInjectTarget(target) {
    if (!target) return;
    try {
        if (target._agyInjected || target._agyInjecting) return;
        const url = (typeof target.getURL === 'function' ? target.getURL() : target.url) || '';
        const isTarget = url.includes('127.0.0.1') || url.includes('localhost') || url.includes('workbench') || url.includes('vscode-app') || url.startsWith('vscode-file:') || url.includes('vscode-webview') || url === '';
        if (!isTarget) return;

        target._agyInjecting = true;
        const checkScript = `(function() {
            if (window.__antigravityUiActive && (document.getElementById('antigravity-account-pill') || document.getElementById('agy-onboarding-enterprise-btn'))) return 'active';
            if (window.__antigravityUiInjecting) return 'busy';
            const tb = document.querySelector('[data-testid="input-box-bottom-toolbar"], [data-testid="agent-input-box"], [data-testid="conversation-view"], [data-testid="model-selector-trigger"]');
            const hasOnboard = !tb && Array.from(document.querySelectorAll('button')).some((b) => /sign\\s*in\\s*with\\s*google|continue\\s*with\\s*google/i.test(String(b.textContent || '').trim()));
            if (tb || hasOnboard) {
                window.__antigravityUiInjecting = true;
                window.__antigravityUiActive = true;
                return 'inject';
            }
            return 'none';
        })()`;

        if (typeof target.executeJavaScript === 'function') {
            target.executeJavaScript(checkScript).then(async (status) => {
                if (status === 'active') {
                    target._agyInjected = true;
                    target._agyInjecting = false;
                } else if (status === 'busy') {
                    target._agyInjecting = false;
                } else if (status === 'inject') {
                    target._agyInjected = true;
                    await ensureIdeRouterAlive().catch(() => {});
                    let initialState = null;
                    try {
                        const cli = getTurboClient();
                        if (cli && typeof cli.daemonFetch === 'function') {
                            initialState = await Promise.race([
                                cli.daemonFetch('/api/multi-account/state', undefined, ROUTER_PORT),
                                new Promise((r) => setTimeout(() => r(null), 850)),
                            ]);
                        }
                    } catch (_) {}
                    const payload = getInjectionScripts(initialState);
                    await target.executeJavaScript(payload).catch(() => {});
                    target._agyInjecting = false;
                } else {
                    target._agyInjecting = false;
                }
            }).catch(() => {
                target._agyInjecting = false;
            });
        } else {
            target._agyInjecting = false;
        }
    } catch (_) {
        try { target._agyInjecting = false; } catch (_) {}
    }
}

function pushFreshTokenToAllRenderers() {
    try {
        const cli = getTurboClient();
        const tok = (cli && typeof cli.getRouterSessionToken === 'function' && cli.getRouterSessionToken()) || readFallbackSessionToken();
        if (!tok) return;
        const hostLit = JSON.stringify(`http://127.0.0.1:${ROUTER_PORT}`);
        const tokLit = JSON.stringify(tok);
        const bootJs = `if (window.__AGY_SESSION_TOKEN__ !== ${tokLit}) { window.__AGY_ROUTER_HOST__ = ${hostLit}; window.__AGY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN__ = ${tokLit}; window.__ANTIGRAVITY_SESSION_TOKEN = ${tokLit}; }`;
        const list = webContents?.getAllWebContents?.() || (BrowserWindow?.getAllWindows?.() || []).map((w) => w.webContents).filter(Boolean);
        for (const wc of list) {
            if (!wc || wc.isDestroyed?.()) continue;
            void wc.executeJavaScript(bootJs).catch(() => {});
            for (const f of collectAllFramesFromWc(wc)) {
                if (f && f !== wc.mainFrame && typeof f.executeJavaScript === 'function') {
                    void f.executeJavaScript(bootJs).catch(() => {});
                }
            }
        }
    } catch (_) {}
}

function collectAllFramesFromWc(wc) {
    if (!wc || wc.isDestroyed?.()) return [];
    const frames = [];
    try {
        const root = wc.mainFrame;
        if (root) {
            if (root.framesInSubtree) {
                return root.framesInSubtree;
            }
            const queue = [root];
            while (queue.length > 0) {
                const current = queue.shift();
                frames.push(current);
                if (current.frames && Array.isArray(current.frames)) {
                    queue.push(...current.frames);
                }
            }
        }
    } catch (_) {}
    return frames;
}

function processWebContents(wc) {
    if (!wc || wc.isDestroyed?.()) return;
    tryInjectTarget(wc);
    const frames = collectAllFramesFromWc(wc);
    for (const f of frames) {
        if (f && f !== wc.mainFrame) {
            tryInjectTarget(f);
        }
    }
}

function scanAllTargets() {
    try {
        let list = [];
        if (webContents?.getAllWebContents) {
            list = webContents.getAllWebContents();
        } else if (BrowserWindow?.getAllWindows) {
            list = BrowserWindow.getAllWindows().map(w => w.webContents).filter(Boolean);
        }
        for (const wc of list) {
            processWebContents(wc);
        }
        pushFreshTokenToAllRenderers();
    } catch (_) {}
}

if (app) {
    const hookWebContents = (wc) => {
        if (!wc || wc.__agyIdeMultiAccountHooked) return;
        wc.__agyIdeMultiAccountHooked = true;
        try {
            if (typeof wc.setMaxListeners === 'function') {
                wc.setMaxListeners(Math.max(wc.getMaxListeners?.() || 10, 24));
            }
        } catch (_) {}
        wc.on('did-start-loading', () => {
            wc._agyInjected = false;
            wc._agyInjecting = false;
            for (const f of collectAllFramesFromWc(wc)) {
                if (f) { f._agyInjected = false; f._agyInjecting = false; }
            }
        });
        wc.on('did-frame-navigate', () => {
            for (const f of collectAllFramesFromWc(wc)) {
                if (f && f !== wc.mainFrame) { f._agyInjected = false; f._agyInjecting = false; }
            }
        });
        wc.on('console-message', (_e, ...args) => {
            const msg = (args.length === 1 && typeof args[0] === 'object' && args[0] !== null)
                ? args[0].message
                : args[1];
            if (typeof msg !== 'string') return;
            const prefix = `AGY_MA_IDE|${IDE_BRIDGE_TOKEN}|`;
            if (!msg.startsWith(prefix)) return;
            const action = msg.slice(prefix.length);
            if (action === 'restart_ls') void restartIdeLanguageServer({ force: true });
            else if (action === 'relaunch_app') relaunchIdeApp();
        });
        wc.on('did-finish-load', () => {
            processWebContents(wc);
            pushFreshTokenToAllRenderers();
        });
        wc.on('did-frame-finish-load', () => processWebContents(wc));
    };

    app.on('browser-window-created', (_event, win) => {
        hookWebContents(win?.webContents);
    });

    app.on('web-contents-created', (_event, wc) => {
        hookWebContents(wc);
    });

    app.whenReady().then(() => {
        try {
            if (sessionModule?.defaultSession) relaxCsp(sessionModule.defaultSession);
        } catch (_) {}
        scanAllTargets();
        _scanTimer = setInterval(scanAllTargets, 15000);
        if (_scanTimer && typeof _scanTimer.unref === 'function') _scanTimer.unref();
    });
    if (typeof app.once === 'function') {
        app.once('will-quit', () => {
            if (_probeTimer) { clearInterval(_probeTimer); _probeTimer = null; }
            if (_scanTimer) { clearInterval(_scanTimer); _scanTimer = null; }
            try {
                const cli = getTurboClient();
                if (cli && typeof cli.notifyHostExit === 'function') {
                    cli.notifyHostExit(Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999);
                }
            } catch (_) {}
        });
    }
}
