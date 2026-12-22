'use strict';

/**
 * Electron main-process hook for standalone Media & Voice Studio (TTS / Music / Image) in Antigravity App.
 */

const fs = require('fs');
const path = require('path');
const {
    loadConfig,
    readTurboBootstrapJS,
    readCommonUIJS,
    attachRendererInjector,
} = require('../ui/suite_hook_shared.cjs');

let cachedUiCode = null;
function getUiCode() {
    if (cachedUiCode === null) {
        const p = path.join(__dirname, 'media_voice_ui.js');
        cachedUiCode = fs.existsSync(p) ? fs.readFileSync(p, 'utf8') : '';
    }
    return cachedUiCode;
}

module.exports = function attachAppMediaVoiceHook(win) {
    attachRendererInjector({
        win,
        mode: 'app',
        markerProp: '_antigravitySuiteMediaVoiceAttached',
        buildInjectionJS: () => {
            const uiCode = getUiCode();
            if (!uiCode) return '';
            const cfg = loadConfig(null);
            const routerPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
            const tokBoot = readTurboBootstrapJS([__dirname, path.join(__dirname, '..')], routerPort);
            const commonCode = readCommonUIJS([__dirname, path.join(__dirname, '..')]);
            return `${tokBoot}${commonCode}${uiCode}\n;\nif (window.__antigravityMountMediaVoice) { window.__antigravityMountMediaVoice(${JSON.stringify(cfg)}); }`;
        },
    });
};
