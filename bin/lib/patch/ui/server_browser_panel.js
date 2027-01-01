/**
 * Antigravity Server Mode — Live Electron Built-in Browser Panel (WCV over WSS).
 * Streams real Electron WebContentsView tabs directly over HTTPS/WSS (no WebRTC/UDP).
 * Pure DOM builders (Trusted Types & CSP safe, Dark/Light theme aware).
 */
(function () {
    'use strict';
    if (typeof window === 'undefined' || typeof document === 'undefined') return;
    if (window.__AGY_SERVER_BROWSER_PANEL_MOUNTED__) return;
    const gw = window.__AGY_SHARE_GATEWAY_CONFIG__ || window.__ANTIGRAVITY_SHARE_GATEWAY__;
    if (!gw || !gw.isServerSession) return;
    window.__AGY_SERVER_BROWSER_PANEL_MOUNTED__ = true;

    const el = (tag, style, text, attrs) => {
        const n = document.createElement(tag);
        if (style) n.style.cssText = style;
        if (text !== undefined && text !== null) n.textContent = String(text);
        if (attrs) {
            for (const [k, v] of Object.entries(attrs)) {
                if (v !== undefined && v !== null) n.setAttribute(k, String(v));
            }
        }
        return n;
    };

    const isDark = () => {
        const cls = (document.documentElement.className + ' ' + (document.body?.className || '')).toLowerCase();
        if (cls.includes('light')) return false;
        if (cls.includes('dark')) return true;
        return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-color-scheme: dark)').matches;
    };

    let open = false;
    let expanded = false;
    let ws = null;
    let reconnectTimer = null;
    let statusTimer = null;
    let connected = false;
    let electronConfigured = false;
    let tabs = [];
    let activeTab = '';
    let quality = 'auto';
    let remoteW = 1280;
    let remoteH = 800;
    let lastMoveAt = 0;
    let touchStartY = 0;
    let touchStartX = 0;
    let touchMoved = false;

    let triggerBtn = null;
    let triggerBadge = null;
    let drawer = null;
    let tabBar = null;
    let urlInput = null;
    let backBtn = null;
    let fwdBtn = null;
    let reloadBtn = null;
    let qualBtn = null;
    let expandBtn = null;
    let canvasWrap = null;
    let canvas = null;
    let ctx2d = null;
    let emptyBox = null;
    let mobileTypeRow = null;
    let mobileTypeIn = null;
    let isLoading = false;

    function sendCmd(obj) {
        if (ws && ws.readyState === WebSocket.OPEN) {
            try { ws.send(JSON.stringify(obj)); } catch (_) {}
        }
    }

    function normalizeNavUrl(raw) {
        const s = String(raw || '').trim();
        if (!s) return '';
        if (/^https?:\/\//i.test(s) || s.toLowerCase() === 'about:blank') return s;
        if (/^[a-z][a-z0-9+.-]*:/i.test(s)) return '';
        if (/^(localhost|127\.0\.0\.1|\[::1\])(?::\d+)?(\/|$)/i.test(s)) return 'http://' + s;
        return 'https://' + s;
    }

    function updateTriggerBadge() {
        if (!triggerBadge) return;
        const count = Array.isArray(tabs) ? tabs.length : 0;
        const hasAgent = Array.isArray(tabs) && tabs.some((t) => t && t.agentOwned);
        if (count > 0) {
            triggerBadge.textContent = String(count);
            triggerBadge.style.display = 'inline-flex';
            triggerBadge.style.background = hasAgent ? '#2563eb' : '#10b981';
        } else {
            triggerBadge.style.display = 'none';
        }
        if (triggerBtn) {
            triggerBtn.title = connected
                ? `Electron Built-in Browser (${count} tab${count === 1 ? '' : 's'})`
                : 'Server Built-in Browser (Electron Xvfb host offline)';
        }
    }

    function renderTabs() {
        if (!tabBar) return;
        tabBar.replaceChildren();
        const dark = isDark();
        for (const t of tabs) {
            const isAct = t.tabKey === activeTab;
            const bg = isAct ? (dark ? '#27272a' : '#e2e8f0') : 'transparent';
            const fg = isAct ? (dark ? '#f8fafc' : '#0f172a') : (dark ? '#a1a1aa' : '#475569');
            const item = el('div', `display:inline-flex;align-items:center;gap:6px;max-width:190px;padding:4px 8px;border-radius:7px;background:${bg};color:${fg};font-size:11.5px;cursor:pointer;flex-shrink:0;border:1px solid ${isAct ? 'rgba(59,130,246,0.45)' : 'transparent'};`);
            if (t.agentOwned) {
                item.appendChild(el('span', 'padding:1px 4px;border-radius:4px;background:#2563eb;color:#fff;font-size:9.5px;font-weight:700;', 'AI'));
            }
            const lbl = el('span', 'overflow:hidden;text-overflow:ellipsis;white-space:nowrap;', t.title || t.url || 'New Tab');
            item.appendChild(lbl);
            const closeX = el('button', 'border:none;background:transparent;color:inherit;opacity:0.7;cursor:pointer;padding:0 2px;font-size:13px;line-height:1;', '×', { type: 'button', title: 'Close tab' });
            closeX.addEventListener('click', (ev) => {
                ev.stopPropagation();
                sendCmd({ type: 'close', tabKey: t.tabKey });
            });
            item.appendChild(closeX);
            item.addEventListener('click', () => {
                activeTab = t.tabKey;
                sendCmd({ type: 'select', tabKey: t.tabKey });
                if (urlInput && t.url) urlInput.value = t.url;
                renderTabs();
            });
            tabBar.appendChild(item);
        }
        const addBtn = el('button', `border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:transparent;color:${dark ? '#e4e4e7' : '#1e293b'};border-radius:6px;padding:2px 8px;font-size:13px;cursor:pointer;flex-shrink:0;`, '+', { type: 'button', title: 'Open new Electron browser tab' });
        addBtn.addEventListener('click', () => sendCmd({ type: 'open', url: 'https://www.google.com' }));
        tabBar.appendChild(addBtn);
    }

    function updateEmptyState() {
        if (!emptyBox || !canvas) return;
        const showCanvas = connected && Boolean(activeTab);
        canvas.style.display = showCanvas ? 'block' : 'none';
        emptyBox.style.display = showCanvas ? 'none' : 'flex';
        if (showCanvas) return;
        emptyBox.replaceChildren();
        const dark = isDark();
        if (!connected) {
            emptyBox.appendChild(el('div', 'font-weight:700;font-size:14px;margin-bottom:6px;', 'Electron Built-in Browser Offline'));
            emptyBox.appendChild(el('div', `font-size:12px;max-width:420px;line-height:1.6;color:${dark ? '#a1a1aa' : '#475569'};margin-bottom:10px;`,
                'Server Mode is currently running standalone language_server. Enable Electron Browser Mode (Xvfb) on the server so real WebContentsView tabs and the browser subagent stream live over WSS:'));
            emptyBox.appendChild(el('code', `padding:8px 10px;border-radius:8px;background:${dark ? '#09090b' : '#f1f5f9'};border:1px solid ${dark ? '#27272a' : '#cbd5e1'};font-size:11.5px;user-select:all;word-break:break-all;`,
                'antigravity-turbo server setup --electron-browser=true && systemctl --user restart antigravity-server'));
        } else {
            emptyBox.appendChild(el('div', 'font-weight:700;font-size:14px;margin-bottom:6px;', 'No Open Electron Browser Tabs'));
            emptyBox.appendChild(el('div', `font-size:12px;color:${dark ? '#a1a1aa' : '#475569'};margin-bottom:12px;`,
                'Open a tab manually or let the AI browser subagent open one — it will appear here live.'));
            const openBtn = el('button', 'padding:7px 14px;border-radius:8px;border:none;background:#2563eb;color:#fff;font-size:12px;font-weight:600;cursor:pointer;', 'Open New Tab', { type: 'button' });
            openBtn.addEventListener('click', () => sendCmd({ type: 'open', url: 'https://www.google.com' }));
            emptyBox.appendChild(openBtn);
        }
    }

    async function drawBinaryFrame(buf) {
        if (!canvas || !ctx2d || !buf || buf.byteLength <= 8) return;
        const dv = new DataView(buf);
        const w = dv.getUint32(0, false) || 1280;
        const h = dv.getUint32(4, false) || 800;
        remoteW = w;
        remoteH = h;
        const blob = new Blob([buf.slice(8)], { type: 'image/jpeg' });
        if (typeof createImageBitmap === 'function') {
            try {
                const bmp = await createImageBitmap(blob);
                if (canvas.width !== bmp.width || canvas.height !== bmp.height) {
                    canvas.width = bmp.width;
                    canvas.height = bmp.height;
                }
                ctx2d.drawImage(bmp, 0, 0);
                bmp.close();
                return;
            } catch (_) {}
        }
        const objUrl = URL.createObjectURL(blob);
        const img = new Image();
        img.onload = () => {
            if (canvas.width !== img.naturalWidth || canvas.height !== img.naturalHeight) {
                canvas.width = img.naturalWidth;
                canvas.height = img.naturalHeight;
            }
            ctx2d.drawImage(img, 0, 0);
            URL.revokeObjectURL(objUrl);
        };
        img.onerror = () => URL.revokeObjectURL(objUrl);
        img.src = objUrl;
    }

    function mapCoords(clientX, clientY) {
        if (!canvas) return { x: 0, y: 0 };
        const r = canvas.getBoundingClientRect();
        if (!r.width || !r.height) return { x: 0, y: 0 };
        const sx = remoteW / r.width;
        const sy = remoteH / r.height;
        return {
            x: Math.max(0, Math.min(remoteW, Math.round((clientX - r.left) * sx))),
            y: Math.max(0, Math.min(remoteH, Math.round((clientY - r.top) * sy))),
        };
    }

    function extractModifiers(ev) {
        const m = [];
        if (ev.shiftKey) m.push('shift');
        if (ev.ctrlKey) m.push('control');
        if (ev.altKey) m.push('alt');
        if (ev.metaKey) m.push('meta');
        return m;
    }

    function syncCanvasResize() {
        if (!open || !canvasWrap) return;
        const r = canvasWrap.getBoundingClientRect();
        const w = Math.max(360, Math.min(1920, Math.round(r.width)));
        const h = Math.max(360, Math.min(1200, Math.round(r.height)));
        sendCmd({ type: 'resize', width: w, height: h });
    }

    function connectWS() {
        if (!open || (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING))) return;
        const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
        const sock = new WebSocket(`${proto}//${location.host}/_suite/browser-stream-ws`);
        sock.binaryType = 'arraybuffer';
        ws = sock;
        sock.onopen = () => {
            sendCmd({ type: 'quality', quality });
            syncCanvasResize();
        };
        sock.onmessage = (ev) => {
            if (ev.data instanceof ArrayBuffer) {
                void drawBinaryFrame(ev.data);
                return;
            }
            if (typeof ev.data !== 'string') return;
            try {
                const msg = JSON.parse(ev.data);
                if (msg.type === 'tabs' || msg.type === 'status') {
                    connected = Boolean(msg.connected);
                    tabs = Array.isArray(msg.tabs) ? msg.tabs : [];
                    if (msg.activeTab !== undefined) activeTab = String(msg.activeTab || '');
                    updateTriggerBadge();
                    renderTabs();
                    updateEmptyState();
                } else if (msg.type === 'meta') {
                    isLoading = Boolean(msg.loading);
                    if (urlInput && document.activeElement !== urlInput && msg.url) urlInput.value = msg.url;
                    if (backBtn) backBtn.disabled = !msg.canGoBack;
                    if (fwdBtn) fwdBtn.disabled = !msg.canGoForward;
                    if (reloadBtn) reloadBtn.textContent = isLoading ? '✕' : '↻';
                }
            } catch (_) {}
        };
        sock.onclose = () => {
            if (ws === sock) ws = null;
            if (open) {
                clearTimeout(reconnectTimer);
                reconnectTimer = setTimeout(connectWS, 2000);
            }
        };
    }

    function closeWS() {
        clearTimeout(reconnectTimer);
        if (ws) {
            try { ws.close(1000, 'panel closed'); } catch (_) {}
            ws = null;
        }
    }

    function applyDrawerGeometry() {
        if (!drawer) return;
        const dark = isDark();
        const isMob = window.innerWidth < 768;
        const w = (isMob || expanded) ? '100vw' : 'min(54vw, 860px)';
        drawer.style.width = w;
        drawer.style.background = dark ? '#121317' : '#ffffff';
        drawer.style.color = dark ? '#f4f4f5' : '#0f172a';
        drawer.style.borderLeft = (isMob || expanded) ? 'none' : `1px solid ${dark ? '#27272a' : '#e2e8f0'}`;
        if (mobileTypeRow) mobileTypeRow.style.display = isMob ? 'flex' : 'none';
    }

    function ensureDrawer() {
        if (drawer) return;
        const dark = isDark();
        drawer = el('div', 'position:fixed;top:0;right:0;bottom:0;z-index:2147483635;display:none;flex-direction:column;box-shadow:-12px 0 36px rgba(0,0,0,0.42);font-family:system-ui,-apple-system,sans-serif;direction:ltr;', null, { id: 'agy-server-browser-drawer', role: 'dialog', 'aria-label': 'Built-in Electron Browser' });

        const topRow = el('div', `display:flex;align-items:center;justify-content:space-between;gap:8px;padding:8px 10px;border-bottom:1px solid ${dark ? '#27272a' : '#e2e8f0'};`);
        tabBar = el('div', 'display:flex;align-items:center;gap:6px;overflow-x:auto;flex:1 1 auto;min-width:0;');
        const winCtrls = el('div', 'display:flex;align-items:center;gap:4px;flex-shrink:0;');
        qualBtn = el('button', `border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:transparent;color:inherit;border-radius:6px;padding:3px 7px;font-size:11px;cursor:pointer;`, 'Auto', { type: 'button', title: 'Cycle stream quality (Auto / Low / High)' });
        qualBtn.addEventListener('click', () => {
            quality = quality === 'auto' ? 'low' : (quality === 'low' ? 'high' : 'auto');
            qualBtn.textContent = quality === 'low' ? 'Low' : (quality === 'high' ? 'High' : 'Auto');
            sendCmd({ type: 'quality', quality });
        });
        expandBtn = el('button', `border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:transparent;color:inherit;border-radius:6px;padding:3px 7px;font-size:11px;cursor:pointer;`, '⤢', { type: 'button', title: 'Toggle full width' });
        expandBtn.addEventListener('click', () => {
            expanded = !expanded;
            applyDrawerGeometry();
            setTimeout(syncCanvasResize, 120);
        });
        const closeBtn = el('button', `border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:transparent;color:inherit;border-radius:6px;padding:3px 8px;font-size:13px;cursor:pointer;`, '×', { type: 'button', title: 'Close browser panel' });
        closeBtn.addEventListener('click', () => setOpen(false));
        winCtrls.append(qualBtn, expandBtn, closeBtn);
        topRow.append(tabBar, winCtrls);

        const navRow = el('div', `display:flex;align-items:center;gap:6px;padding:6px 10px;border-bottom:1px solid ${dark ? '#27272a' : '#e2e8f0'};`);
        const navBtnCss = `min-width:28px;height:28px;border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:transparent;color:inherit;border-radius:6px;cursor:pointer;font-size:13px;flex-shrink:0;`;
        backBtn = el('button', navBtnCss, '←', { type: 'button', title: 'Back' });
        fwdBtn = el('button', navBtnCss, '→', { type: 'button', title: 'Forward' });
        reloadBtn = el('button', navBtnCss, '↻', { type: 'button', title: 'Reload / Stop' });
        backBtn.addEventListener('click', () => sendCmd({ type: 'control', action: 'back' }));
        fwdBtn.addEventListener('click', () => sendCmd({ type: 'control', action: 'forward' }));
        reloadBtn.addEventListener('click', () => sendCmd({ type: 'control', action: isLoading ? 'stop' : 'reload' }));
        urlInput = el('input', `flex:1 1 auto;min-width:0;height:28px;padding:0 10px;border-radius:7px;border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:${dark ? '#18181b' : '#f8fafc'};color:inherit;font-size:12px;outline:none;`, null, { type: 'url', placeholder: 'Enter URL (https://... or http://localhost:3000)...' });
        urlInput.addEventListener('keydown', (ev) => {
            if (ev.key === 'Enter') {
                const target = normalizeNavUrl(urlInput.value);
                if (target) {
                    if (!activeTab) sendCmd({ type: 'open', url: target });
                    else sendCmd({ type: 'navigate', url: target });
                }
                urlInput.blur();
            }
        });
        navRow.append(backBtn, fwdBtn, reloadBtn, urlInput);

        mobileTypeRow = el('div', `display:none;align-items:center;gap:6px;padding:6px 10px;border-bottom:1px solid ${dark ? '#27272a' : '#e2e8f0'};`);
        mobileTypeIn = el('input', `flex:1;height:30px;padding:0 9px;border-radius:7px;border:1px solid ${dark ? '#3f3f46' : '#cbd5e1'};background:${dark ? '#18181b' : '#f8fafc'};color:inherit;font-size:12px;`, null, { type: 'text', placeholder: 'Type text to send to page...' });
        const sendTxtBtn = el('button', 'height:30px;padding:0 10px;border-radius:7px;border:none;background:#2563eb;color:#fff;font-size:11.5px;font-weight:600;cursor:pointer;', 'Send', { type: 'button' });
        const flushMobileText = () => {
            const v = mobileTypeIn.value;
            if (!v) return;
            sendCmd({ type: 'input', event: { kind: 'insertText', text: v } });
            mobileTypeIn.value = '';
        };
        sendTxtBtn.addEventListener('click', flushMobileText);
        mobileTypeIn.addEventListener('keydown', (ev) => {
            if (ev.key === 'Enter') {
                flushMobileText();
                sendCmd({ type: 'input', event: { kind: 'keyDown', keyCode: 'Enter' } });
                sendCmd({ type: 'input', event: { kind: 'keyUp', keyCode: 'Enter' } });
            }
        });
        mobileTypeRow.append(mobileTypeIn, sendTxtBtn);

        canvasWrap = el('div', 'position:relative;flex:1 1 auto;min-height:0;overflow:hidden;display:flex;align-items:center;justify-content:center;background:#09090b;');
        canvas = el('canvas', 'width:100%;height:100%;object-fit:contain;display:none;outline:none;touch-action:none;cursor:default;', null, { tabindex: '0' });
        ctx2d = canvas.getContext('2d');
        emptyBox = el('div', 'display:flex;flex-direction:column;align-items:center;justify-content:center;text-align:center;padding:24px;width:100%;height:100%;box-sizing:border-box;');
        canvasWrap.append(canvas, emptyBox);

        const mouseBtn = (b) => (b === 1 ? 'middle' : (b === 2 ? 'right' : 'left'));
        canvas.addEventListener('mousedown', (ev) => {
            canvas.focus();
            const pt = mapCoords(ev.clientX, ev.clientY);
            sendCmd({ type: 'input', event: { kind: 'mouseDown', x: pt.x, y: pt.y, button: mouseBtn(ev.button), clickCount: ev.detail || 1, modifiers: extractModifiers(ev) } });
        });
        canvas.addEventListener('mouseup', (ev) => {
            const pt = mapCoords(ev.clientX, ev.clientY);
            sendCmd({ type: 'input', event: { kind: 'mouseUp', x: pt.x, y: pt.y, button: mouseBtn(ev.button), clickCount: ev.detail || 1, modifiers: extractModifiers(ev) } });
        });
        canvas.addEventListener('mousemove', (ev) => {
            const now = Date.now();
            if (now - lastMoveAt < 35) return;
            lastMoveAt = now;
            const pt = mapCoords(ev.clientX, ev.clientY);
            sendCmd({ type: 'input', event: { kind: 'mouseMove', x: pt.x, y: pt.y, modifiers: extractModifiers(ev) } });
        });
        canvas.addEventListener('wheel', (ev) => {
            ev.preventDefault();
            const pt = mapCoords(ev.clientX, ev.clientY);
            sendCmd({ type: 'input', event: { kind: 'mouseWheel', x: pt.x, y: pt.y, deltaX: -Math.round(ev.deltaX), deltaY: -Math.round(ev.deltaY), modifiers: extractModifiers(ev) } });
        }, { passive: false });
        canvas.addEventListener('contextmenu', (ev) => ev.preventDefault());
        canvas.addEventListener('touchstart', (ev) => {
            if (ev.touches.length !== 1) return;
            touchStartX = ev.touches[0].clientX;
            touchStartY = ev.touches[0].clientY;
            touchMoved = false;
        }, { passive: true });
        canvas.addEventListener('touchmove', (ev) => {
            if (ev.touches.length !== 1) return;
            const dy = ev.touches[0].clientY - touchStartY;
            const dx = ev.touches[0].clientX - touchStartX;
            if (Math.abs(dy) > 6 || Math.abs(dx) > 6) {
                touchMoved = true;
                const pt = mapCoords(ev.touches[0].clientX, ev.touches[0].clientY);
                sendCmd({ type: 'input', event: { kind: 'mouseWheel', x: pt.x, y: pt.y, deltaX: Math.round(dx * 1.5), deltaY: Math.round(dy * 1.5) } });
                touchStartX = ev.touches[0].clientX;
                touchStartY = ev.touches[0].clientY;
            }
        }, { passive: true });
        canvas.addEventListener('touchend', (ev) => {
            if (touchMoved || !ev.changedTouches.length) return;
            const t = ev.changedTouches[0];
            const pt = mapCoords(t.clientX, t.clientY);
            sendCmd({ type: 'input', event: { kind: 'mouseDown', x: pt.x, y: pt.y, button: 'left', clickCount: 1 } });
            sendCmd({ type: 'input', event: { kind: 'mouseUp', x: pt.x, y: pt.y, button: 'left', clickCount: 1 } });
        });
        canvas.addEventListener('keydown', (ev) => {
            ev.preventDefault();
            const mods = extractModifiers(ev);
            if (ev.key.length === 1 && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
                sendCmd({ type: 'input', event: { kind: 'insertText', text: ev.key } });
                return;
            }
            sendCmd({ type: 'input', event: { kind: 'keyDown', keyCode: ev.key, modifiers: mods } });
        });
        canvas.addEventListener('keyup', (ev) => {
            if (ev.key.length === 1 && !ev.ctrlKey && !ev.metaKey && !ev.altKey) return;
            ev.preventDefault();
            sendCmd({ type: 'input', event: { kind: 'keyUp', keyCode: ev.key, modifiers: extractModifiers(ev) } });
        });
        canvas.addEventListener('paste', (ev) => {
            const txt = ev.clipboardData?.getData('text/plain');
            if (txt) {
                ev.preventDefault();
                sendCmd({ type: 'input', event: { kind: 'insertText', text: txt } });
            }
        });

        drawer.append(topRow, navRow, mobileTypeRow, canvasWrap);
        document.body.appendChild(drawer);
    }

    function setOpen(next) {
        open = Boolean(next);
        ensureDrawer();
        applyDrawerGeometry();
        drawer.style.display = open ? 'flex' : 'none';
        if (open) {
            updateEmptyState();
            connectWS();
            setTimeout(syncCanvasResize, 120);
        } else {
            closeWS();
        }
    }

    async function pollBrowserStatus() {
        if (document.hidden || open) return;
        try {
            const r = await fetch('/_suite/browser-status', { credentials: 'same-origin' });
            if (!r.ok) return;
            const d = await r.json();
            connected = Boolean(d.connected);
            window.__AGY_WCV_BRIDGE_READY__ = connected;
            if (d.hubWindowId) window.__AGY_HUB_WINDOW_ID__ = String(d.hubWindowId);
            electronConfigured = Boolean(d.electronBrowser);
            tabs = Array.isArray(d.tabs) ? d.tabs : [];
            if (!activeTab && tabs.length > 0) activeTab = String(tabs[0].tabKey || '');
            updateTriggerBadge();
        } catch (_) {}
    }

    function mountTrigger() {
        if (triggerBtn || !document.body) return;
        const dark = isDark();
        triggerBtn = el('button',
            `position:fixed;right:14px;bottom:max(72px,calc(env(safe-area-inset-bottom,0px) + 64px));z-index:2147483630;display:inline-flex;align-items:center;gap:6px;padding:7px 12px;border-radius:999px;border:1px solid ${dark ? 'rgba(148,163,184,0.35)' : 'rgba(15,23,42,0.18)'};background:${dark ? 'rgba(18,19,23,0.92)' : 'rgba(255,255,255,0.94)'};color:${dark ? '#f4f4f5' : '#0f172a'};box-shadow:0 8px 24px rgba(0,0,0,0.28);font:600 12px/1 system-ui,-apple-system,sans-serif;cursor:pointer;backdrop-filter:blur(8px);direction:ltr;`,
            null,
            { id: 'agy-server-browser-btn', type: 'button', title: 'Open Live Built-in Electron Browser' }
        );
        triggerBtn.appendChild(el('span', '', 'Browser'));
        triggerBadge = el('span', 'display:none;align-items:center;justify-content:center;min-width:17px;height:17px;padding:0 5px;border-radius:999px;color:#fff;font-size:10.5px;font-weight:700;', '0');
        triggerBtn.appendChild(triggerBadge);
        triggerBtn.addEventListener('click', () => setOpen(!open));
        document.body.appendChild(triggerBtn);
        void pollBrowserStatus();
        statusTimer = setInterval(pollBrowserStatus, 12000);
    }

    window.addEventListener('resize', () => {
        if (open) {
            applyDrawerGeometry();
            syncCanvasResize();
        }
    });
    window.addEventListener('beforeunload', () => {
        clearInterval(statusTimer);
        closeWS();
    });
    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', mountTrigger, { once: true });
    } else {
        mountTrigger();
    }
    window.__antigravityOpenServerBrowser = () => setOpen(true);
})();
