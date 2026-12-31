'use strict';

/**
 * Electron main-process hook for Streaming Scroll Fix (App 2.43.x standalone removable patch).
 */

const fs = require('fs');
const path = require('path');
const { attachRendererInjector } = require('../ui/suite_hook_shared.cjs');

let cachedUiCode = null;
function getUiCode() {
    if (cachedUiCode === null) {
        const p = path.join(__dirname, 'scroll_fix_ui.js');
        cachedUiCode = fs.existsSync(p) ? fs.readFileSync(p, 'utf8') : '';
    }
    return cachedUiCode;
}

module.exports = function attachAppScrollFixHook(win) {
    attachRendererInjector({
        win,
        mode: 'app',
        markerProp: '_antigravitySuiteScrollFixAttached',
        buildInjectionJS: () => {
            const uiCode = getUiCode();
            if (!uiCode) return '';
            return `${uiCode}\n;\nif (window.__antigravityMountScrollFix) { window.__antigravityMountScrollFix(); }`;
        },
    });
};
