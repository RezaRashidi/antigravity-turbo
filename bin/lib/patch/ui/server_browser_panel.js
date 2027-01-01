/**
 * Antigravity Server Mode — Native Built-in Browser Pane (WCV over WSS).
 * Mounts directly inside Antigravity's built-in Side Panel ("Browser" tab & Overview menu),
 * matching Antigravity Desktop 1:1 with zero floating popup buttons.
 * Pure DOM builders (Trusted Types & CSP safe, Dark/Light theme aware).
 */
(function () {
    'use strict';
    if (typeof window === 'undefined' || typeof document === 'undefined') return;
    if (window.__AGY_SERVER_BROWSER_PANE_INIT__) return;
    const gw = window.__AGY_SHARE_GATEWAY_CONFIG__ || window.__ANTIGRAVITY_SHARE_GATEWAY__;
    if (!gw || !gw.isServerSession) return;
    window.__AGY_SERVER_BROWSER_PANE_INIT__ = true;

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

    function normalizeNavUrl(raw) {
        const s = String(raw || '').trim();
        if (!s) return '';
        if (/^https?:\/\//i.test(s) || s.toLowerCase() === 'about:blank') return s;
        if (/^[a-z][a-z0-9+.-]*:/i.test(s)) return '';
        if (/^(localhost|127\.0\.0\.1|\[::1\])(?::\d+)?(\/|$)/i.test(s)) return 'http://' + s;
        return 'https://' + s;
    }

    function extractModifiers(ev) {
        const m = [];
        if (ev.shiftKey) m.push('shift');
        if (ev.ctrlKey) m.push('control');
        if (ev.altKey) m.push('alt');
        if (ev.metaKey) m.push('meta');
        return m;
    }

    // Keep WCV bridge readiness & hubWindowId fresh in the background (no floating UI).
    async function syncBrowserBridgeGlobals() {
        if (document.hidden) return;
        try {
            const r = await fetch('/api/server/browser-status', { credentials: 'same-origin' });
            if (!r.ok) return;
            const d = await r.json();
            window.__AGY_WCV_BRIDGE_READY__ = Boolean(d.connected);
            if (d.hubWindowId) window.__AGY_HUB_WINDOW_ID__ = String(d.hubWindowId);
        } catch (_) {}
    }

    void syncBrowserBridgeGlobals();
    const bgSyncTimer = setInterval(syncBrowserBridgeGlobals, 15000);
    window.addEventListener('beforeunload', () => clearInterval(bgSyncTimer));

    // Mounts a real live Electron WebContentsView browser instance inside Antigravity's native side-panel pane.
    function mountServerBrowserPane(container, props) {
        if (!container) return () => {};
        container.replaceChildren();
        const dark = isDark();
        const borderCol = dark ? 'rgba(255,255,255,0.10)' : 'rgba(10,10,12,0.10)';
        const inputBg = dark ? 'rgba(255,255,255,0.06)' : 'rgba(10,10,12,0.04)';
        const mutedCol = dark ? '#a1a1aa' : '#52525b';
        const initialUrl = normalizeNavUrl(props?.inputs?.initialUrl || '');

        let disposed = false;
        let ws = null;
        let reconnectTimer = null;
        let connected = Boolean(window.__AGY_WCV_BRIDGE_READY__);
        let tabs = [];
        let activeTab = '';
        let openedInitial = false;
        let quality = 'auto';
        let remoteW = 1280;
        let remoteH = 800;
        let isLoading = false;
        let lastMoveAt = 0;
        let touchStartX = 0;
        let touchStartY = 0;
        let touchMoved = false;

        const root = el('div', 'display:flex;flex-direction:column;width:100%;height:100%;min-width:0;min-height:0;overflow:hidden;direction:ltr;font-family:system-ui,-apple-system,sans-serif;');

        // Compact native-matched address & navigation bar (height: 40px, matching Antigravity Desktop browser-bar)
        const navRow = el('div', `display:flex;align-items:center;gap:6px;height:40px;padding:4px 8px;box-sizing:border-box;border-bottom:1px solid ${borderCol};flex-shrink:0;`);
        const btnCss = `min-width:26px;height:26px;border:1px solid ${borderCol};background:transparent;color:inherit;border-radius:6px;cursor:pointer;font-size:12.5px;display:inline-flex;align-items:center;justify-content:center;flex-shrink:0;`;
        const backBtn = el('button', btnCss, '←', { type: 'button', title: 'Back' });
        const fwdBtn = el('button', btnCss, '→', { type: 'button', title: 'Forward' });
        const reloadBtn = el('button', btnCss, '↻', { type: 'button', title: 'Reload / Stop' });
        const urlInput = el('input', `flex:1 1 auto;min-width:0;height:28px;padding:0 10px;border-radius:7px;border:1px solid ${borderCol};background:${inputBg};color:inherit;font-size:12px;outline:none;`, null, {
            type: 'url',
            placeholder: 'Enter URL (https://... or http://localhost:3000)...',
            value: initialUrl || '',
        });
        const qualBtn = el('button', `${btnCss}padding:0 7px;font-size:11px;`, 'Auto', { type: 'button', title: 'Stream quality (Auto / Low / High)' });
        const newTabBtn = el('button', btnCss, '+', { type: 'button', title: 'New browser tab' });
        navRow.append(backBtn, fwdBtn, reloadBtn, urlInput, qualBtn, newTabBtn);

        // Sub-tab strip (shown automatically when multiple Electron/AI tabs exist)
        const tabRow = el('div', `display:none;align-items:center;gap:5px;padding:4px 8px;border-bottom:1px solid ${borderCol};overflow-x:auto;flex-shrink:0;scrollbar-width:none;`);

        // Optional mobile keyboard helper bar on narrow touch screens
        const isMob = typeof window.innerWidth === 'number' && window.innerWidth < 768;
        const mobileTypeRow = el('div', `display:${isMob ? 'flex' : 'none'};align-items:center;gap:6px;padding:5px 8px;border-bottom:1px solid ${borderCol};flex-shrink:0;`);
        const mobileTypeIn = el('input', `flex:1 1 auto;min-width:0;height:28px;padding:0 9px;border-radius:6px;border:1px solid ${borderCol};background:${inputBg};color:inherit;font-size:12px;`, null, { type: 'text', placeholder: 'Type text into page...' });
        const sendTxtBtn = el('button', 'height:28px;padding:0 10px;border-radius:6px;border:none;background:#2563eb;color:#fff;font-size:11.5px;font-weight:600;cursor:pointer;flex-shrink:0;', 'Send', { type: 'button' });
        mobileTypeRow.append(mobileTypeIn, sendTxtBtn);

        // Live WebContentsView frame viewport
        const canvasWrap = el('div', 'position:relative;flex:1 1 auto;min-height:0;width:100%;overflow:hidden;display:flex;align-items:center;justify-content:center;background:#09090b;');
        const canvas = el('canvas', 'width:100%;height:100%;object-fit:contain;display:none;outline:none;touch-action:none;cursor:default;', null, { tabindex: '0' });
        const ctx2d = typeof canvas.getContext === 'function' ? canvas.getContext('2d') : null;
        const emptyBox = el('div', 'display:flex;flex-direction:column;align-items:center;justify-content:center;text-align:center;padding:24px;width:100%;height:100%;box-sizing:border-box;');
        canvasWrap.append(canvas, emptyBox);

        root.append(navRow, tabRow, mobileTypeRow, canvasWrap);
        container.appendChild(root);

        function sendCmd(obj) {
            if (ws && ws.readyState === WebSocket.OPEN) {
                try { ws.send(JSON.stringify(obj)); } catch (_) {}
            }
        }

        function syncCanvasResize() {
            if (disposed || !canvasWrap) return;
            const r = canvasWrap.getBoundingClientRect();
            if (!r.width || !r.height) return;
            const w = Math.max(320, Math.min(1920, Math.round(r.width)));
            const h = Math.max(240, Math.min(1200, Math.round(r.height)));
            sendCmd({ type: 'resize', width: w, height: h });
        }

        function renderTabs() {
            tabRow.replaceChildren();
            if (!Array.isArray(tabs) || tabs.length <= 1) {
                tabRow.style.display = 'none';
                return;
            }
            tabRow.style.display = 'flex';
            for (const t of tabs) {
                const isAct = t.tabKey === activeTab;
                const bg = isAct ? (dark ? 'rgba(255,255,255,0.11)' : 'rgba(10,10,12,0.08)') : 'transparent';
                const item = el('div', `display:inline-flex;align-items:center;gap:5px;max-width:180px;padding:3px 7px;border-radius:6px;background:${bg};font-size:11px;cursor:pointer;flex-shrink:0;border:1px solid ${isAct ? 'rgba(59,130,246,0.45)' : 'transparent'};`);
                if (t.agentOwned) {
                    item.appendChild(el('span', 'padding:1px 4px;border-radius:4px;background:#2563eb;color:#fff;font-size:9px;font-weight:700;', 'AI'));
                }
                item.appendChild(el('span', 'overflow:hidden;text-overflow:ellipsis;white-space:nowrap;', t.title || t.url || 'Browser Tab'));
                const closeX = el('button', 'border:none;background:transparent;color:inherit;opacity:0.7;cursor:pointer;padding:0 2px;font-size:12px;line-height:1;', '×', { type: 'button', title: 'Close tab' });
                closeX.addEventListener('click', (ev) => {
                    ev.stopPropagation();
                    sendCmd({ type: 'close', tabKey: t.tabKey });
                });
                item.appendChild(closeX);
                item.addEventListener('click', () => {
                    activeTab = t.tabKey;
                    sendCmd({ type: 'select', tabKey: t.tabKey });
                    if (t.url) urlInput.value = t.url;
                    renderTabs();
                });
                tabRow.appendChild(item);
            }
        }

        function updateEmptyState() {
            const showCanvas = connected && Boolean(activeTab);
            canvas.style.display = showCanvas ? 'block' : 'none';
            emptyBox.style.display = showCanvas ? 'none' : 'flex';
            if (showCanvas) return;
            emptyBox.replaceChildren();
            if (!connected) {
                emptyBox.appendChild(el('div', 'font-weight:600;font-size:13.5px;margin-bottom:6px;color:#f4f4f5;', 'Connecting to Built-in Browser...'));
                emptyBox.appendChild(el('div', `font-size:12px;max-width:380px;line-height:1.5;color:${mutedCol};`,
                    'Waiting for the server Electron WebContentsView host stream. If Electron Browser Mode is disabled, enable --electron-browser=true in Server Mode.'));
            } else {
                emptyBox.appendChild(el('div', 'font-weight:600;font-size:13.5px;margin-bottom:6px;color:#f4f4f5;', 'Built-in Browser Ready'));
                emptyBox.appendChild(el('div', `font-size:12px;color:${mutedCol};margin-bottom:12px;`,
                    'Enter any URL above, open a new tab, or let the AI browser agent open pages here live.'));
                const openBtn = el('button', 'padding:7px 14px;border-radius:8px;border:none;background:#2563eb;color:#fff;font-size:12px;font-weight:600;cursor:pointer;', 'Open Google', { type: 'button' });
                openBtn.addEventListener('click', () => sendCmd({ type: 'open', url: initialUrl || 'https://www.google.com' }));
                emptyBox.appendChild(openBtn);
            }
        }

        async function drawBinaryFrame(buf) {
            if (disposed || !ctx2d || !buf || buf.byteLength <= 8) return;
            const dv = new DataView(buf);
            remoteW = dv.getUint32(0, false) || 1280;
            remoteH = dv.getUint32(4, false) || 800;
            const blob = new Blob([buf.slice(8)], { type: 'image/jpeg' });
            if (typeof createImageBitmap === 'function') {
                try {
                    const bmp = await createImageBitmap(blob);
                    if (disposed) { bmp.close(); return; }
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
                if (!disposed) {
                    if (canvas.width !== img.naturalWidth || canvas.height !== img.naturalHeight) {
                        canvas.width = img.naturalWidth;
                        canvas.height = img.naturalHeight;
                    }
                    ctx2d.drawImage(img, 0, 0);
                }
                URL.revokeObjectURL(objUrl);
            };
            img.onerror = () => URL.revokeObjectURL(objUrl);
            img.src = objUrl;
        }

        function mapCoords(clientX, clientY) {
            const r = canvas.getBoundingClientRect();
            if (!r.width || !r.height) return { x: 0, y: 0 };
            return {
                x: Math.max(0, Math.min(remoteW, Math.round((clientX - r.left) * (remoteW / r.width)))),
                y: Math.max(0, Math.min(remoteH, Math.round((clientY - r.top) * (remoteH / r.height)))),
            };
        }

        backBtn.addEventListener('click', () => sendCmd({ type: 'control', action: 'back' }));
        fwdBtn.addEventListener('click', () => sendCmd({ type: 'control', action: 'forward' }));
        reloadBtn.addEventListener('click', () => sendCmd({ type: 'control', action: isLoading ? 'stop' : 'reload' }));
        qualBtn.addEventListener('click', () => {
            quality = quality === 'auto' ? 'low' : (quality === 'low' ? 'high' : 'auto');
            qualBtn.textContent = quality === 'low' ? 'Low' : (quality === 'high' ? 'High' : 'Auto');
            sendCmd({ type: 'quality', quality });
        });
        newTabBtn.addEventListener('click', () => sendCmd({ type: 'open', url: 'https://www.google.com' }));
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

        function connectWS() {
            if (disposed || (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING))) return;
            const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
            // Dedicated /api/server/ path ensures reverse proxies like Nginx forward Upgrade/Connection headers cleanly.
            const sock = new WebSocket(`${proto}//${location.host}/api/server/browser-stream-ws`);
            sock.binaryType = 'arraybuffer';
            ws = sock;
            sock.onopen = () => {
                sendCmd({ type: 'quality', quality });
                syncCanvasResize();
            };
            sock.onmessage = (ev) => {
                if (disposed) return;
                if (ev.data instanceof ArrayBuffer) {
                    void drawBinaryFrame(ev.data);
                    return;
                }
                if (typeof ev.data !== 'string') return;
                try {
                    const msg = JSON.parse(ev.data);
                    if (msg.type === 'tabs' || msg.type === 'status') {
                        connected = Boolean(msg.connected);
                        window.__AGY_WCV_BRIDGE_READY__ = connected;
                        tabs = Array.isArray(msg.tabs) ? msg.tabs : [];
                        if (msg.activeTab !== undefined) activeTab = String(msg.activeTab || '');
                        if (connected && !activeTab && !openedInitial) {
                            openedInitial = true;
                            sendCmd({ type: 'open', url: initialUrl || 'https://www.google.com' });
                        } else if (connected && initialUrl && !openedInitial) {
                            openedInitial = true;
                            const hasMatch = tabs.some((t) => t && t.url === initialUrl);
                            if (!hasMatch) sendCmd({ type: 'open', url: initialUrl });
                        }
                        renderTabs();
                        updateEmptyState();
                    } else if (msg.type === 'meta') {
                        isLoading = Boolean(msg.loading);
                        if (document.activeElement !== urlInput && msg.url) urlInput.value = msg.url;
                        backBtn.disabled = !msg.canGoBack;
                        fwdBtn.disabled = !msg.canGoForward;
                        reloadBtn.textContent = isLoading ? '✕' : '↻';
                    }
                } catch (_) {}
            };
            sock.onclose = () => {
                if (ws === sock) ws = null;
                if (!disposed) {
                    clearTimeout(reconnectTimer);
                    reconnectTimer = setTimeout(connectWS, 2000);
                }
            };
        }

        const ro = typeof ResizeObserver === 'function' ? new ResizeObserver(() => syncCanvasResize()) : null;
        if (ro) ro.observe(canvasWrap);

        updateEmptyState();
        connectWS();

        return () => {
            disposed = true;
            clearTimeout(reconnectTimer);
            if (ro) ro.disconnect();
            if (ws) {
                try { ws.close(1000, 'pane unmounted'); } catch (_) {}
                ws = null;
            }
            container.replaceChildren();
        };
    }

    window.__AGY_MOUNT_SERVER_BROWSER_PANE__ = mountServerBrowserPane;
})();
