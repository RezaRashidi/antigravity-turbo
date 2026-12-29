'use strict';

/**
 * Electron main-process hook for Antigravity App In-App Auto-Updater patch.
 */

const fs = require('fs');
const path = require('path');

let _cachedUiCode = null;
function getUpdaterUiCode() {
    if (_cachedUiCode === null) {
        const uiPath = path.join(__dirname, 'ui', 'auto_updater_ui.js');
        _cachedUiCode = fs.existsSync(uiPath) ? fs.readFileSync(uiPath, 'utf8') : '';
    }
    return _cachedUiCode;
}

module.exports = function attachAppAutoUpdaterHook(win) {
    if (!win || !win.webContents || win._antigravitySuiteAutoUpdaterAttached) return;
    win._antigravitySuiteAutoUpdaterAttached = true;

    const injectIntoTarget = async (target) => {
        try {
            if (!target || (typeof target.isDestroyed === 'function' && target.isDestroyed())) return;
            const currentURL = typeof target.getURL === 'function' ? target.getURL() : '';
            if (!currentURL || !/^https?:\/\/(?:127\.0\.0\.1|localhost):\d+/i.test(currentURL)) return;
            const code = getUpdaterUiCode();
            if (!code) return;
            const routerPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
            let cli = null;
            try { cli = require('./agy_turbo_client.js'); } catch (_) {}
            try {
                if (globalThis.__agyRouterStartPromise) {
                    await Promise.race([globalThis.__agyRouterStartPromise, new Promise((r) => setTimeout(r, 1800))]);
                } else if (cli && typeof cli.ensureGoDaemonRunning === 'function') {
                    await Promise.race([cli.ensureGoDaemonRunning(routerPort, 1200), new Promise((r) => setTimeout(r, 1300))]);
                }
            } catch (_) {}
            if (!target || (typeof target.isDestroyed === 'function' && target.isDestroyed())) return;
            let tokBoot = '';
            try { tokBoot = cli ? (cli.buildRendererSessionBootstrapJS(routerPort) + '\n;\n') : ''; } catch (_) {}
            const payload = `${tokBoot}window.__AGY_ROUTER_HOST__ = ${JSON.stringify(`http://127.0.0.1:${routerPort}`)};\nwindow.__AGY_UPDATER_TARGET__ = 'app';\n${code}`;
            if (typeof target.executeJavaScript === 'function') {
                await target.executeJavaScript(payload).catch(() => {});
            }
        } catch (_) {}
    };

    win.webContents.on('did-finish-load', () => { void injectIntoTarget(win.webContents); });
    win.webContents.on('did-frame-finish-load', (_e, isMainFrame, frameProcessId, frameRoutingId) => {
        if (isMainFrame) return;
        try {
            const { webFrameMain } = require('electron');
            if (webFrameMain && typeof webFrameMain.fromId === 'function' && frameRoutingId != null) {
                const frame = webFrameMain.fromId(frameProcessId, frameRoutingId);
                if (frame) void injectIntoTarget(frame);
            }
        } catch (_) {}
    });
    win.webContents.on('did-create-window', (childWin) => {
        try { attachAppAutoUpdaterHook(childWin); } catch (_) {}
    });
};
