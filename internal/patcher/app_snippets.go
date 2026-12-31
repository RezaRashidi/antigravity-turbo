package patcher

func buildAppMultiAccountUiSnippet() string {
	return `/* MULTI_ACCOUNT_UI_START */
    let __agyLastCssUrl = null;
    let __agyLastJsUrl = null;
    let __agyCachedCss = null;
    let __agyCachedBundle = null;
    const __getAgyBundle = () => {
        if (__agyCachedBundle !== null) return __agyCachedBundle;
        const pMod = require('path');
        const fsMod = require('fs');
        const __agyRouterPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
        const parts = ['window.__AGY_ROUTER_HOST__ = "http://127.0.0.1:' + __agyRouterPort + '";'];
        for (const s of ['ui/flyout.js', 'ui/mount.js', 'ui/vpn_banner.js', 'multi_account_ui.js']) {
            const sp = pMod.join(__dirname, s);
            if (fsMod.existsSync(sp)) parts.push(fsMod.readFileSync(sp, 'utf8'));
        }
        __agyCachedBundle = parts.join('\n;\n');
        return __agyCachedBundle;
    };
    const __injectMultiAccountUI = async () => {
        try {
            if (!win || !win.webContents || win.webContents.isDestroyed?.()) return;
            const curUrl = typeof win.webContents.getURL === 'function' ? win.webContents.getURL() : '';
            const fsMod = require('fs');
            const cssPath = require('path').join(__dirname, 'ui', 'styles.css');
            if (__agyLastCssUrl !== curUrl && fsMod.existsSync(cssPath)) {
                __agyLastCssUrl = curUrl;
                if (__agyCachedCss === null) __agyCachedCss = fsMod.readFileSync(cssPath, 'utf8');
                void win.webContents.insertCSS(__agyCachedCss);
            }
            if (__agyLastJsUrl !== curUrl || !curUrl) {
                __agyLastJsUrl = curUrl || '__loaded__';
                const __rp = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
                let __cli = null;
                try { __cli = require('./agy_turbo_client.js'); } catch (_) {}
                try {
                    if (globalThis.__agyRouterStartPromise) {
                        await Promise.race([globalThis.__agyRouterStartPromise, new Promise(r => setTimeout(r, 1800))]);
                    } else if (__cli && typeof __cli.ensureGoDaemonRunning === 'function') {
                        await Promise.race([__cli.ensureGoDaemonRunning(__rp, 1200), new Promise(r => setTimeout(r, 1300))]);
                    }
                } catch (_) {}
                if (!win || !win.webContents || win.webContents.isDestroyed?.()) return;
                let __tokBoot = '';
                try { __tokBoot = __cli ? (__cli.buildRendererSessionBootstrapJS(__rp) + '\n;\n') : ''; } catch (_) {}
                let __initStateJs = '';
                try {
                    if (__cli && typeof __cli.daemonFetch === 'function') {
                        const __st = await Promise.race([
                            __cli.daemonFetch('/api/multi-account/state', undefined, __rp),
                            new Promise(r => setTimeout(() => r(null), 900))
                        ]);
                        if (__st && Array.isArray(__st.accounts) && __st.accounts.length > 0) {
                            __initStateJs = 'window.__AGY_INITIAL_STATE__ = ' + JSON.stringify(__st) + ';\n';
                        }
                    }
                } catch (_) {}
                if (!win || !win.webContents || win.webContents.isDestroyed?.()) return;
                void win.webContents.executeJavaScript(__tokBoot + __initStateJs + __getAgyBundle()).catch(e => console.error('[MultiAccount] UI bundle error:', e.message));
            }
        } catch (e) { console.error('[MultiAccount] UI injection error:', e.message); }
    };
    if (win && win.webContents && !win._agyMultiAccountUiAttached) {
        win._agyMultiAccountUiAttached = true;
        let __lastPushedTok = '';
        win.webContents.on('did-start-loading', () => { __agyLastJsUrl = null; __lastPushedTok = ''; });
        win.webContents.on('did-finish-load', () => { void __injectMultiAccountUI(); });
        const __tokSyncTimer = setInterval(() => {
            try {
                if (!win || !win.webContents || win.webContents.isDestroyed?.()) { clearInterval(__tokSyncTimer); return; }
                const __rp = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
                const __cli = require('./agy_turbo_client.js');
                const __t = __cli.getRouterSessionToken();
                if (__t && __t !== __lastPushedTok) {
                    __lastPushedTok = __t;
                    void win.webContents.executeJavaScript(__cli.buildRendererSessionBootstrapJS(__rp)).catch(() => {});
                }
            } catch (_) {}
        }, 6000);
        if (__tokSyncTimer && typeof __tokSyncTimer.unref === 'function') __tokSyncTimer.unref();
        if (typeof win.once === 'function') win.once('closed', () => { clearInterval(__tokSyncTimer); });
    }
    /* MULTI_ACCOUNT_UI_END */`
}

func buildAppIpcHandlersSnippet() string {
	return `
    /* AGY_MULTI_ACCOUNT_IPC_START */
    const __agyCall = (p, body) => {
        try {
            return require('./agy_turbo_client.js').daemonFetch(p, body, Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999);
        } catch (e) {
            return Promise.resolve({ ok: false, error: e?.message || String(e) });
        }
    };
    electron_1.ipcMain.handle('multi-account:get-state', async () => {
        try { return await __agyCall('/api/multi-account/state'); } catch (_) { return { accounts: [], bindings: {} }; }
    });
    electron_1.ipcMain.handle('multi-account:bind-cascade', async (_event, cascadeId, email, model) => {
        try { const r = await __agyCall('/api/multi-account/bind', { cascadeId, email, model: model || '' }); return Boolean(r?.ok !== false); } catch (_) { return false; }
    });
    electron_1.ipcMain.handle('multi-account:set-active-account', async (_event, email) => {
        try { const r = await __agyCall('/api/multi-account/set-active', { email }); return Boolean(r?.ok !== false); } catch (_) { return false; }
    });
    electron_1.ipcMain.handle('multi-account:set-primary', async (_event, email) => {
        try { const r = await __agyCall('/api/multi-account/set-primary', { email }); return Boolean(r?.ok); } catch (_) { return false; }
    });
    electron_1.ipcMain.handle('multi-account:reorder', async (_event, order) => {
        try { const r = await __agyCall('/api/multi-account/reorder', { order }); return Boolean(r?.ok); } catch (_) { return false; }
    });
    electron_1.ipcMain.handle('multi-account:start-login', async () => {
        try { const r = await __agyCall('/api/multi-account/login', { openBrowser: true }); return Boolean(r?.ok); } catch (_) { return false; }
    });
    electron_1.ipcMain.handle('multi-account:remove-account', async (_event, email) => {
        try { await __agyCall('/api/multi-account/remove', { email }); return true; } catch (_) { return false; }
    });
    electron_1.ipcMain.handle('multi-account:log', async (_event, msg) => {
        try {
            const p = electron_1.app?.getPath ? electron_1.app.getPath('userData') : require('path').join(require('os').homedir(), '.config', 'antigravity');
            require('fs').mkdirSync(p, { recursive: true });
            require('fs').appendFileSync(require('path').join(p, 'ui_debug.log'), '[' + new Date().toISOString() + '] ' + msg + '\\n');
        } catch (_) {}
        return true;
    });
    electron_1.ipcMain.handle('multi-account:restart-language-server', async (_event, opts) => {
        try {
            const ls = require('./languageServer.js');
            if (typeof ls.restartLanguageServer === 'function') {
                return await ls.restartLanguageServer(opts || {});
            }
            return await __agyCall('/api/multi-account/ls-restart', opts || {});
        } catch (e) { return { ok: false, error: e && e.message ? e.message : String(e) }; }
    });
    electron_1.ipcMain.handle('multi-account:native-gemini-key', async (_event, payload) => {
        try {
            const action = String(payload?.action || 'status');
            if (action === 'set' || action === 'clear') {
                return await __agyCall('/api/multi-account/native-gemini-key', { action, apiKey: payload?.apiKey || '' });
            }
            return await __agyCall('/api/multi-account/native-gemini-key');
        } catch (e) { return { ok: false, supported: false, error: e && e.message ? e.message : String(e) }; }
    });
    electron_1.ipcMain.handle('suite:relaunch-app', async () => {
        try {
            try { return require('./relaunch_helper.js').scheduleCleanRelaunch(electron_1.app); } catch (_) {
                return require('./experiments/relaunch_helper.js').scheduleCleanRelaunch(electron_1.app);
            }
        } catch (_) {
            setTimeout(() => {
                try { electron_1.app.releaseSingleInstanceLock?.(); } catch (_) {}
                try { electron_1.app.relaunch(); } catch (_) {}
                try { electron_1.app.quit(); } catch (_) {}
            }, 80);
            return true;
        }
    });
    /* AGY_MULTI_ACCOUNT_IPC_END */
`
}

func buildForkPreloadSnippet() string {
	return `/* FORK_EXP_PRELOAD_START */
try {
    const { webFrame } = require('electron');
    let __expFlags = {};
    try {
        const __fs = require('fs');
        const __os = require('os');
        const __path = require('path');
        const expPath = __path.join(process.env.REAL_HOME || __os.homedir(), '.config', 'antigravity', 'experiments.json');
        if (__fs.existsSync(expPath)) {
            const raw = JSON.parse(__fs.readFileSync(expPath, 'utf8'));
            if (raw && raw.flags && typeof raw.flags === 'object') __expFlags = raw.flags;
        }
    } catch (_) {}
    const __expJson = JSON.stringify(__expFlags);
    const __forkBootCode = ` + "`" + `(function() {
        try {
            const enableDevMode = (cfg) => {
                if (cfg && typeof cfg === 'object') cfg.devMode = true;
                return cfg;
            };
            if (window.__APP_CONFIG__) {
                enableDevMode(window.__APP_CONFIG__);
            } else {
                let _cfg;
                Object.defineProperty(window, '__APP_CONFIG__', {
                    configurable: true,
                    enumerable: true,
                    get() { return _cfg; },
                    set(v) { _cfg = enableDevMode(v); }
                });
            }
            const savedFlags = ${__expJson};
            const k = 'jetski.developer.customFlagOverrides';
            const forkDefaults = ['enable-conversation-forking', 'enable-fork-in-new-worktree', 'enable-fork-at-historical-step'];
            const legacyDefaults = { 'enable-developer-mode': false, 'enable-git-vcs-ui': false, 'enable-jj-vcs-ui': false, 'enable-abfs-workspace-ui': false, 'google-workspace-mentions': false };
            const mergeOverrides = (base) => {
                const f = (base && typeof base === 'object' && !Array.isArray(base)) ? Object.assign({}, base) : {};
                for (const fk of forkDefaults) {
                    if (typeof savedFlags[fk] === 'boolean') f[fk] = savedFlags[fk];
                    else if (!(fk in f)) f[fk] = true;
                }
                for (const [eid, evalBool] of Object.entries(savedFlags)) {
                    if (typeof evalBool === 'boolean') f[eid] = evalBool;
                }
                for (const [lk, lv] of Object.entries(legacyDefaults)) {
                    if (!(lk in f)) f[lk] = lv;
                }
                return f;
            };
            let _origSetItem = null;
            if (typeof Storage !== 'undefined' && Storage.prototype && typeof Storage.prototype.setItem === 'function') {
                _origSetItem = Storage.prototype._agyOrigSetItem || Storage.prototype.setItem;
                Storage.prototype._agyOrigSetItem = _origSetItem;
                if (!Storage.prototype._agyForkSetItemPatched) {
                    Storage.prototype._agyForkSetItemPatched = true;
                    Storage.prototype.setItem = function(key, val) {
                        if (key === k && this === window.localStorage && !window.__ANTIGRAVITY_SUITE_EXPERIMENTS_LOADED__) {
                            try {
                                const parsed = JSON.parse(String(val || '{}'));
                                return _origSetItem.call(this, key, JSON.stringify(mergeOverrides(parsed)));
                            } catch (_) {}
                        }
                        return _origSetItem.call(this, key, val);
                    };
                }
            }
            const applyForkAndExpOverrides = () => {
                try {
                    let f = {};
                    try { f = JSON.parse(window.localStorage.getItem(k) || '{}'); } catch (_) {}
                    const nextStr = JSON.stringify(mergeOverrides(f));
                    if (_origSetItem) _origSetItem.call(window.localStorage, k, nextStr);
                    else window.localStorage.setItem(k, nextStr);
                    if (typeof savedFlags['enable-context-usage-indicator'] === 'boolean') {
                        window.localStorage.setItem('contextUsageIndicatorEnabled', savedFlags['enable-context-usage-indicator'] ? 'true' : 'false');
                    } else if (window.localStorage.getItem('contextUsageIndicatorEnabled') === null) {
                        window.localStorage.setItem('contextUsageIndicatorEnabled', 'true');
                    }
                    window.localStorage.removeItem('jetski.developer.featureEnvironmentOverride');
                } catch (_) {}
            };
            applyForkAndExpOverrides();
            if (typeof document !== 'undefined' && document && typeof document.addEventListener === 'function') {
                document.addEventListener('DOMContentLoaded', applyForkAndExpOverrides, { once: true });
            }
        } catch (_) {}
    })();` + "`" + `;
    if (webFrame && typeof webFrame.executeJavaScriptInIsolatedWorld === 'function') {
        webFrame.executeJavaScriptInIsolatedWorld(0, [{ code: __forkBootCode }]);
    } else if (webFrame && typeof webFrame.executeJavaScript === 'function') {
        webFrame.executeJavaScript(__forkBootCode);
    }
} catch (_) {}
/* FORK_EXP_PRELOAD_END */
`
}

func buildOpenIdePreloadSnippet() string {
	return `/* OPEN_IDE_PRELOAD_START */
try {
    const { webFrame } = require('electron');
    let __showOpenIde = true;
    try {
        const __fs = require('fs'), __os = require('os'), __path = require('path');
        const expPath = __path.join(process.env.REAL_HOME || __os.homedir(), '.config', 'antigravity', 'experiments.json');
        if (__fs.existsSync(expPath)) {
            const raw = JSON.parse(__fs.readFileSync(expPath, 'utf8'));
            if (raw && raw.flags && raw.flags['enable-open-in-ide-button'] === false) __showOpenIde = false;
        }
    } catch (_) {}
    if (webFrame && typeof webFrame.executeJavaScriptInIsolatedWorld === 'function') {
        webFrame.executeJavaScriptInIsolatedWorld(0, [{
            code: ` + "`" + `(function() {
                try {
                    const applyOpenIde = ${__showOpenIde ? 'true' : 'false'};
                    const os = Map.prototype.set, og = Map.prototype.get;
                    Map.prototype.set = function(k, v) {
                        if (k === 'titlebarComponent' && v && typeof v === 'object') {
                            v.showOpenIde = applyOpenIde;
                        }
                        return os.call(this, k, v);
                    };
                    Map.prototype.get = function(k) {
                        const v = og.call(this, k);
                        if (k === 'titlebarComponent' && v && typeof v === 'object') {
                            v.showOpenIde = applyOpenIde;
                            return v;
                        }
                        return v;
                    };
                } catch (_) {}
            })();` + "`" + `
        }]);
    }
} catch (_) {}
/* OPEN_IDE_PRELOAD_END */
`
}
