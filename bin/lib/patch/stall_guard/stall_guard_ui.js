/**
 * Auto-Recover Stuck Working/Thinking (0-token) & Stall Guard UI.
 * Pure DOM builders (Trusted Types safe, DOM-only).
 */
(function (root) {
    'use strict';

    const _C = root.__AntigravitySuiteUICommon || {};
    const {
        getRouterBase,
        agyExpFetch,
        scope: _suiteFeaturesScope,
        registerUiAttachCallback,
        el,
        isDarkSurface,
        showActionToast,
        getComposerDraft,
        insertAndSendPrompt,
        detectActiveCascadeId,
        setExpSnapshot,
        isExpFlagEnabled,
        getExpConfigValue,
    } = _C;

    function evaluateStallRecoveryState(ctx) {
        const now = Number(ctx.now || Date.now());
        if (!ctx.enabled || !(ctx.timeoutMs > 0) || !ctx.isWorking || ctx.suppressed || ctx.hidden) {
            return { action: 'idle', reason: 'inactive', idleMs: 0 };
        }
        if (ctx.stallLoopDetected) {
            return { action: 'circuit_open', reason: 'stall_loop_circuit_breaker', idleMs: 0 };
        }
        if (ctx.hasPendingApproval) {
            return { action: 'blocked_approval', reason: 'pending_approval', idleMs: 0 };
        }
        if (ctx.hasAliveSubagent) {
            return { action: 'blocked_subagent', reason: 'alive_subagent', idleMs: 0 };
        }
        // Any active streaming chunk (output or thinking) arriving within 35s proves the model is alive.
        if (ctx.isStreaming && ctx.lastChunkAtMs > 0 && (now - ctx.lastChunkAtMs) < 35000) {
            return { action: 'wait', reason: 'streaming_output', idleMs: 0 };
        }
        // Recent transcript writes (e.g. long command/tool execution) prove the agent is still making progress.
        if (ctx.lastTranscriptMtimeMs > 0 && (now - ctx.lastTranscriptMtimeMs) < 45000) {
            return { action: 'wait', reason: 'transcript_active', idleMs: 0 };
        }
        const effectiveProgressAt = Math.max(
            Number(ctx.lastProgressAtMs || 0),
            Number(ctx.lastChunkAtMs || 0),
            Number(ctx.lastTranscriptMtimeMs || 0)
        );
        const idleMs = Math.max(0, now - effectiveProgressAt);
        let effectiveTimeoutMs = ctx.timeoutMs;
        if (ctx.isStreaming) {
            const thinkMs = Number(ctx.thinkingTimeoutMs || 0);
            const extMs = Number(ctx.watchdogExtendedMs || 0);
            if (thinkMs > 0) effectiveTimeoutMs = Math.max(effectiveTimeoutMs, thinkMs + 25000);
            if (extMs > 0) effectiveTimeoutMs = Math.max(effectiveTimeoutMs, extMs + 15000);
        }
        const routerAbortReason = String(ctx.routerAbortReason || '');
        const routerAbortAtMs = Number(ctx.routerAbortAtMs || 0);
        const postRouterStuck = Boolean(
            !ctx.isStreaming &&
            /^(zero_token_stall|stream_idle_stall|thinking_stall_cap|thinking_loop_detected|thinking_stall_watchdog|stream_idle_timeout|repetitive_thought_loop)$/.test(routerAbortReason) &&
            routerAbortAtMs > 0 &&
            (now - routerAbortAtMs) >= 10000 &&
            effectiveProgressAt <= (routerAbortAtMs + 1000)
        );
        if (idleMs < effectiveTimeoutMs && !postRouterStuck) {
            return { action: 'wait', reason: 'progress_within_window', idleMs };
        }
        const maxAttempts = Number(ctx.maxAttempts || 2);
        if (Number(ctx.recoveryAttempts || 0) >= maxAttempts) {
            return { action: 'max_attempts', reason: 'max_attempts_reached', idleMs };
        }
        if (ctx.networkOffline) {
            return { action: 'wait_network', reason: ctx.networkDiagState || 'network_offline', idleMs };
        }
        if (ctx.hasDraft) {
            return { action: 'blocked_draft', reason: 'user_draft_present', idleMs };
        }
        return { action: 'trigger', reason: postRouterStuck ? routerAbortReason : 'working_stall', idleMs };
    }

    function installAppWebSocketResilience() {
        if (typeof window === 'undefined' || window.__AGY_WS_RESILIENCE_INSTALLED__) return;
        const NativeWS = window.WebSocket;
        if (typeof NativeWS !== 'function') return;
        window.__AGY_WS_RESILIENCE_INSTALLED__ = true;

        const isTargetWS = (urlStr) => /\/connect-websocket(?:[/?#]|$)|\/voice\/ws(?:[/?#]|$)/i.test(String(urlStr || ''));
        const getGraceMs = () => {
            const custom = Number(globalThis.__SUITE_WS_GRACE_MS || 0);
            if (custom >= 5000 && custom <= 120000) return custom;
            return globalThis.__SUITE_RESILIENT_NETWORK ? 45000 : 18000;
        };

        // Protect occ's 4s no-cors priming fetch on /connect-websocket from aborting WS redials on high-jitter links.
        if (typeof window.fetch === 'function' && !window.__AGY_WS_PRIMING_PATCHED__) {
            window.__AGY_WS_PRIMING_PATCHED__ = true;
            const origFetch = window.fetch.bind(window);
            window.fetch = function resilientFetch(input, init) {
                const reqUrl = typeof input === 'string' ? input : (input && input.url ? String(input.url) : '');
                if (/\/connect-websocket(?:[/?#]|$)/i.test(reqUrl) && init && init.mode === 'no-cors') {
                    const retryInit = { ...init };
                    try {
                        if (typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout === 'function') {
                            retryInit.signal = AbortSignal.timeout(globalThis.__SUITE_RESILIENT_NETWORK ? 15000 : 10000);
                        } else {
                            delete retryInit.signal;
                        }
                    } catch (_) {
                        delete retryInit.signal;
                    }
                    return origFetch(input, retryInit).catch(() => origFetch(input, { credentials: 'include', mode: 'no-cors' }));
                }
                return origFetch(input, init);
            };
        }

        let pillEl = null;
        const setReconnectPill = (text) => {
            try {
                if (!document.body) return;
                if (!text) {
                    if (pillEl) { pillEl.remove(); pillEl = null; }
                    return;
                }
                if (!pillEl) {
                    pillEl = el('div', 'position:fixed;bottom:max(12px,env(safe-area-inset-bottom,12px));left:12px;z-index:2147483644;padding:6px 11px;border-radius:999px;background:rgba(15,23,42,0.92);color:#fbbf24;border:1px solid rgba(251,191,36,0.45);font:600 11.5px/1.3 system-ui,-apple-system,sans-serif;pointer-events:none;box-shadow:0 6px 20px rgba(0,0,0,0.35);direction:ltr;');
                    document.body.appendChild(pillEl);
                }
                pillEl.textContent = text;
            } catch (_) {}
        };

        class ResilientAppWebSocket {
            constructor(url, protocols) {
                if (!isTargetWS(url)) {
                    return protocols !== undefined ? new NativeWS(url, protocols) : new NativeWS(url);
                }
                this._url = String(url);
                this._protocols = protocols;
                this._binaryType = 'blob';
                this._readyState = NativeWS.CONNECTING;
                this._listeners = { open: new Set(), message: new Set(), error: new Set(), close: new Set() };
                this._sendQueue = [];
                this._queueBytes = 0;
                this._openedOnce = false;
                this._userClosed = false;
                this._reconnecting = false;
                this._reconnectStart = 0;
                this._reconnectAttempt = 0;
                this._reconnectTimer = null;
                this._inner = null;
                this.onopen = null;
                this.onmessage = null;
                this.onerror = null;
                this.onclose = null;
                this._onOnline = () => {
                    if (this._reconnecting && !this._userClosed) {
                        clearTimeout(this._reconnectTimer);
                        this._dial(true);
                    }
                };
                if (typeof window.addEventListener === 'function') {
                    window.addEventListener('online', this._onOnline);
                }
                this._dial(false);
            }
            get url() { return this._inner ? this._inner.url : this._url; }
            get readyState() { return this._readyState; }
            get bufferedAmount() { return (this._inner ? this._inner.bufferedAmount : 0) + this._queueBytes; }
            get extensions() { return this._inner ? this._inner.extensions : ''; }
            get protocol() { return this._inner ? this._inner.protocol : ''; }
            get binaryType() { return this._binaryType; }
            set binaryType(v) { this._binaryType = v; if (this._inner) this._inner.binaryType = v; }

            addEventListener(type, fn) { if (this._listeners[type] && typeof fn === 'function') this._listeners[type].add(fn); }
            removeEventListener(type, fn) { if (this._listeners[type]) this._listeners[type].delete(fn); }
            dispatchEvent(ev) { this._emit(ev.type, ev); return true; }

            _emit(type, ev) {
                const prop = this['on' + type];
                if (typeof prop === 'function') { try { prop.call(this, ev); } catch (_) {} }
                for (const fn of [...(this._listeners[type] || [])]) {
                    try { fn.call(this, ev); } catch (_) {}
                }
            }

            _cleanupOnline() {
                if (typeof window.removeEventListener === 'function') {
                    window.removeEventListener('online', this._onOnline);
                }
            }

            _dial(isReconnect) {
                if (this._userClosed) return;
                let ws;
                try {
                    ws = this._protocols !== undefined ? new NativeWS(this._url, this._protocols) : new NativeWS(this._url);
                } catch (err) {
                    if (isReconnect) { this._scheduleReconnect(1006, 'redial failed'); return; }
                    throw err;
                }
                ws.binaryType = this._binaryType;
                this._inner = ws;
                ws.onopen = (ev) => {
                    if (this._inner !== ws) { try { ws.close(); } catch (_) {} return; }
                    this._reconnecting = false;
                    this._reconnectAttempt = 0;
                    setReconnectPill('');
                    this._readyState = NativeWS.OPEN;
                    const flush = this._sendQueue.splice(0, this._sendQueue.length);
                    this._queueBytes = 0;
                    for (const item of flush) {
                        try { ws.send(item); } catch (_) {}
                    }
                    if (!this._openedOnce) {
                        this._openedOnce = true;
                        this._emit('open', ev);
                    }
                };
                ws.onmessage = (ev) => {
                    if (this._inner !== ws) return;
                    this._emit('message', ev);
                };
                ws.onerror = (ev) => {
                    if (this._inner !== ws) return;
                    if (!this._openedOnce && !this._reconnecting) {
                        this._emit('error', ev);
                    }
                };
                ws.onclose = (ev) => {
                    if (this._inner !== ws) return;
                    const code = ev && typeof ev.code === 'number' ? ev.code : 1006;
                    const intentional = this._userClosed || code === 1000 || code === 1001 || code === 1008 || code === 4401 || code === 4403;
                    if (!intentional && this._openedOnce && /\/connect-websocket/i.test(this._url)) {
                        this._scheduleReconnect(code, ev?.reason || '');
                        return;
                    }
                    this._readyState = NativeWS.CLOSED;
                    setReconnectPill('');
                    this._cleanupOnline();
                    this._emit('close', ev);
                };
            }

            _scheduleReconnect(code, reason) {
                const now = Date.now();
                if (!this._reconnecting) {
                    this._reconnecting = true;
                    this._reconnectStart = now;
                    this._reconnectAttempt = 0;
                }
                const elapsed = now - this._reconnectStart;
                if (elapsed >= getGraceMs()) {
                    this._reconnecting = false;
                    this._readyState = NativeWS.CLOSED;
                    setReconnectPill('');
                    this._cleanupOnline();
                    this._emit('close', typeof CloseEvent === 'function'
                        ? new CloseEvent('close', { code, reason: reason || 'reconnect grace expired', wasClean: false })
                        : { type: 'close', code, reason: reason || 'reconnect grace expired', wasClean: false });
                    return;
                }
                const base = Math.min(5000, 600 * Math.pow(1.7, this._reconnectAttempt));
                const delay = Math.round(base + Math.random() * 350);
                this._reconnectAttempt += 1;
                setReconnectPill(`Reconnecting socket (${Math.max(1, Math.round(elapsed / 1000))}s)...`);
                clearTimeout(this._reconnectTimer);
                this._reconnectTimer = setTimeout(() => this._dial(true), delay);
            }

            send(data) {
                if (this._inner && this._inner.readyState === NativeWS.OPEN) {
                    this._inner.send(data);
                    return;
                }
                if (this._reconnecting && !this._userClosed) {
                    // Answer occ's 5s liveness ping locally while actively reconnecting so activeStreams stay alive.
                    if (typeof data === 'string' && data.includes('"ping"')) {
                        try {
                            const parsed = JSON.parse(data);
                            if (parsed && parsed.type === 'ping' && parsed.streamId) {
                                const pong = JSON.stringify({ streamId: parsed.streamId, type: 'pong' });
                                setTimeout(() => this._emit('message', { type: 'message', data: pong }), 25);
                                return;
                            }
                        } catch (_) {}
                    }
                    const sz = typeof data === 'string' ? data.length : (data?.byteLength || 0);
                    if (this._sendQueue.length < 128 && this._queueBytes + sz <= 2 * 1024 * 1024) {
                        this._sendQueue.push(data);
                        this._queueBytes += sz;
                    }
                    return;
                }
                if (this._inner) this._inner.send(data);
            }

            close(code, reason) {
                this._userClosed = true;
                this._reconnecting = false;
                clearTimeout(this._reconnectTimer);
                setReconnectPill('');
                this._cleanupOnline();
                this._readyState = NativeWS.CLOSING;
                if (this._inner) {
                    try { this._inner.close(code, reason); } catch (_) {}
                }
                this._readyState = NativeWS.CLOSED;
            }
        }
        ResilientAppWebSocket.CONNECTING = NativeWS.CONNECTING;
        ResilientAppWebSocket.OPEN = NativeWS.OPEN;
        ResilientAppWebSocket.CLOSING = NativeWS.CLOSING;
        ResilientAppWebSocket.CLOSED = NativeWS.CLOSED;
        window.WebSocket = ResilientAppWebSocket;
    }

    function mountStallAutoRecover(isEnabledFn, getTimeoutSecFn) {
        if (window.__SUITE_STALL_RECOVER_MOUNTED__) return;
        window.__SUITE_STALL_RECOVER_MOUNTED__ = true;

        const enabledCheck = typeof isEnabledFn === 'function' ? isEnabledFn : () => globalThis.__SUITE_AUTO_RECOVER_STALL !== false;
        const timeoutSecCheck = typeof getTimeoutSecFn === 'function'
            ? getTimeoutSecFn
            : () => Number(globalThis.__SUITE_WORKING_STALL_TIMEOUT_SEC !== undefined ? globalThis.__SUITE_WORKING_STALL_TIMEOUT_SEC : 90);

        let latestUsage = null;
        let lastUsagePollAt = 0;
        let lastCid = '';
        let lastDomSig = '';
        let lastProgressAtMs = Date.now();
        let routerAbortAtMs = 0;
        let lastSeenAbortReason = '';
        let recoveryAttempts = 0;
        let suppressedForTurn = false;
        let busyRecovering = false;
        let waitingForNetwork = false;
        let lastProxyHealth = null;
        let lastProxyPollAt = 0;
        let bannerEl = null;
        let countdownTid = null;
        let countdownSec = 0;
        let lastCooldownAt = 0;

        let monitorTid = null;
        const isScopeDisposed = () => Boolean(_suiteFeaturesScope.isDisposed || _suiteFeaturesScope._disposed);
        function stopIdleMonitor() {
            if (monitorTid) {
                clearInterval(monitorTid);
                monitorTid = null;
            }
        }
        function ensureActiveMonitor() {
            if (isScopeDisposed() || monitorTid || document.hidden) return;
            const snap = readDomWorkingSnapshot();
            if (!snap.isWorking && !latestUsage?.isStreaming) return;
            monitorTid = setInterval(() => {
                if (!document.hidden) void tickCheck();
            }, 2500);
        }

        function ingestUsageSnapshot(u) {
            if (!u || typeof u !== 'object') return;
            latestUsage = u;
            lastUsagePollAt = Date.now();
            if (u.isStreaming) ensureActiveMonitor();
            if (u.lastAbortReason && u.lastAbortReason !== lastSeenAbortReason && !u.isStreaming) {
                lastSeenAbortReason = u.lastAbortReason;
                routerAbortAtMs = Date.now();
                ensureActiveMonitor();
            } else if (u.isStreaming && Number(u.liveOutputTokens || 0) > 0) {
                routerAbortAtMs = 0;
                lastSeenAbortReason = '';
                recoveryAttempts = 0;
            }
        }

        _suiteFeaturesScope.on(window, 'suite:usage-active', (ev) => {
            if (ev && ev.detail) ingestUsageSnapshot(ev.detail);
        });

        function removeBanner() {
            if (countdownTid) { clearInterval(countdownTid); countdownTid = null; }
            if (bannerEl) { bannerEl.remove(); bannerEl = null; }
        }

        function findActiveView() {
            return (
                document.querySelector('[data-testid="conversation-view"]:not([hidden])') ||
                document.querySelector('[data-testid="conversation-view"]') ||
                document
            );
        }

        function readDomWorkingSnapshot() {
            const view = findActiveView();
            const sendBtn =
                view.querySelector('[data-testid="chat-composer-send-wrapper"] button') ||
                document.querySelector('[data-testid="chat-composer-send-wrapper"] button');
            const btnLabel = (sendBtn?.getAttribute?.('aria-label') || sendBtn?.title || sendBtn?.textContent || '').toLowerCase();
            const hasStopBtn = Boolean(sendBtn && /(stop|cancel|abort)/.test(btnLabel) && !sendBtn.disabled);

            const responses = view.querySelectorAll ? view.querySelectorAll('[data-testid="agent-response"]') : [];
            const tail = responses.length ? responses[responses.length - 1] : null;
            const h6 = tail ? tail.querySelector(':scope > h6') : null;
            const hasWorkingH6 = Boolean(h6 && /agent working/i.test(h6.textContent || ''));

            let hasPendingApproval = Boolean(view.querySelector && view.querySelector('textarea[data-testid="ask-question-writein"]'));
            if (!hasPendingApproval && tail && tail.querySelectorAll) {
                for (const b of tail.querySelectorAll('button')) {
                    if (b.disabled) continue;
                    const txt = (b.getAttribute?.('aria-label') || b.textContent || '').trim();
                    if (/^(allow|accept|proceed|approve|run command|always allow|reject|deny|submit)$/i.test(txt)) {
                        hasPendingApproval = true;
                        break;
                    }
                }
            }
            if (!hasPendingApproval && view.querySelectorAll) {
                const cards = view.querySelectorAll('[data-testid="turn-cards-container"]');
                const lastCard = cards.length ? cards[cards.length - 1] : null;
                if (lastCard && lastCard.querySelectorAll) {
                    for (const b of lastCard.querySelectorAll('button')) {
                        if (b.disabled) continue;
                        const txt = (b.getAttribute?.('aria-label') || b.textContent || '').trim();
                        if (/^(allow|accept|proceed|approve|run command|always allow|reject|deny|submit)$/i.test(txt)) {
                            hasPendingApproval = true;
                            break;
                        }
                    }
                }
            }

            const stepsCount = tail ? (tail.querySelectorAll('[data-step-rows] > *').length || 0) : 0;
            const tailTextLen = tail ? ((tail.textContent || '').length) : 0;
            const sig = `${responses.length}|${stepsCount}|${tailTextLen}|${hasWorkingH6 ? 1 : 0}`;
            return {
                isWorking: hasStopBtn || hasWorkingH6,
                stopBtn: hasStopBtn ? sendBtn : null,
                hasPendingApproval,
                sig,
                tailTextLen,
            };
        }

        async function executeStopAndContinue(triggerBtn) {
            if (busyRecovering) return;
            busyRecovering = true;
            removeBanner();
            recoveryAttempts += 1;
            lastCooldownAt = Date.now();
            const cid = detectActiveCascadeId(triggerBtn);
            try {
                if (cid) {
                    await agyExpFetch(`${getRouterBase()}/api/usage/abort-stream`, {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        body: JSON.stringify({ cascadeId: cid }),
                    }).catch(() => {});
                }
                const snap1 = readDomWorkingSnapshot();
                if (snap1.stopBtn && typeof snap1.stopBtn.click === 'function') {
                    snap1.stopBtn.click();
                }
                const waitDeadline = Date.now() + 4500;
                while (Date.now() < waitDeadline) {
                    await new Promise((r) => setTimeout(r, 180));
                    if (!readDomWorkingSnapshot().stopBtn) break;
                }
                if (getComposerDraft().length > 0) {
                    showActionToast('Recovery stopped stuck turn; draft preserved (not sent).');
                    return;
                }
                const sent = insertAndSendPrompt('Continue.', null, () => {
                    showActionToast(`Auto-resumed stuck chat (${recoveryAttempts}/2)`);
                }, { statusMessage: 'Resuming...' });
                if (!sent) {
                    showActionToast('Stopped stuck turn (click Send manually if needed).');
                }
                lastProgressAtMs = Date.now();
                routerAbortAtMs = 0;
            } finally {
                busyRecovering = false;
            }
        }

        function showCountdownToast(reasonLabel, idleMs, startSig, startChunkAtMs) {
            if (bannerEl) return;
            const secStalled = Math.round((idleMs || 0) / 1000);
            countdownSec = 5;
            const baselineSig = String(startSig || '');
            const baselineChunkAt = Number(startChunkAtMs || 0);
            const dark = isDarkSurface(document.body);
            bannerEl = el(
                'div',
                `position:fixed;bottom:max(14px,env(safe-area-inset-bottom,14px));right:12px;max-width:calc(100vw - 24px);box-sizing:border-box;z-index:2147483645;display:flex;align-items:center;flex-wrap:wrap;gap:8px;padding:8px 12px;border-radius:10px;background:${dark ? 'rgba(24,24,27,0.96)' : '#ffffff'};color:${dark ? '#f4f4f5' : '#18181b'};border:1px solid rgba(245,158,11,0.55);box-shadow:0 12px 30px rgba(0,0,0,0.42);font-size:12px;direction:ltr;`
            );
            const msgEl = el('span', 'font-weight:500;', `Stalled (${secStalled > 0 ? secStalled + 's' : reasonLabel}) — Auto-resuming in ${countdownSec}s`);
            const nowBtn = el('button', 'min-height:34px;padding:4px 12px;border-radius:6px;border:none;background:#f59e0b;color:#18181b;font-weight:600;font-size:11.5px;cursor:pointer;touch-action:manipulation;', 'Now', { type: 'button' });
            const cancelBtn = el('button', 'min-height:34px;padding:4px 12px;border-radius:6px;border:1px solid rgba(148,163,184,0.35);background:transparent;color:inherit;font-size:11.5px;cursor:pointer;touch-action:manipulation;', 'Cancel', { type: 'button' });
            nowBtn.addEventListener('click', () => { void executeStopAndContinue(nowBtn); });
            cancelBtn.addEventListener('click', () => {
                suppressedForTurn = true;
                removeBanner();
            });
            bannerEl.appendChild(msgEl);
            bannerEl.appendChild(nowBtn);
            bannerEl.appendChild(cancelBtn);
            (document.body || document.documentElement).appendChild(bannerEl);

            countdownTid = setInterval(() => {
                if (document.hidden || busyRecovering) return;
                const snap = readDomWorkingSnapshot();
                const resumedDom = Boolean(baselineSig && snap.sig !== baselineSig);
                const resumedStream = Number(latestUsage?.lastChunkAtMs || 0) > baselineChunkAt;
                const subAlive = Boolean(latestUsage?.hasAliveSubagent);
                if (!snap.isWorking || snap.hasPendingApproval || getComposerDraft().length > 0 || resumedDom || resumedStream || subAlive) {
                    if (resumedDom || resumedStream) lastProgressAtMs = Date.now();
                    removeBanner();
                    return;
                }
                countdownSec -= 1;
                if (countdownSec <= 0) {
                    void executeStopAndContinue(nowBtn);
                } else {
                    msgEl.textContent = `Stalled (${secStalled > 0 ? secStalled + 's' : reasonLabel}) — Auto-resuming in ${countdownSec}s`;
                }
            }, 1000);
        }

        const buildEvalCtx = (domSnap, u, nowMs) => ({
            enabled: Boolean(enabledCheck()),
            timeoutMs: Math.max(0, Number(timeoutSecCheck() || 0)) * 1000,
            thinkingTimeoutMs: Math.max(0, Number(globalThis.__SUITE_THINKING_STALL_TIMEOUT_SEC !== undefined ? globalThis.__SUITE_THINKING_STALL_TIMEOUT_SEC : 100)) * 1000,
            watchdogExtendedMs: Number(u?.watchdogExtendedMs || 0),
            stallLoopDetected: Boolean(u?.stallLoopDetected),
            isWorking: domSnap.isWorking,
            hasPendingApproval: domSnap.hasPendingApproval,
            hasAliveSubagent: Boolean(u?.hasAliveSubagent),
            hasDraft: getComposerDraft().length > 0,
            hidden: Boolean(document.hidden),
            isStreaming: Boolean(u?.isStreaming),
            liveOutputTokens: Number(u?.liveOutputTokens || 0),
            lastChunkAtMs: Number(u?.lastChunkAtMs || 0),
            lastTranscriptMtimeMs: Number(u?.lastTranscriptMtimeMs || 0),
            lastProgressAtMs,
            routerAbortAtMs,
            routerAbortReason: u?.lastAbortReason || '',
            recoveryAttempts,
            maxAttempts: 2,
            networkOffline: Boolean(lastProxyHealth && lastProxyHealth.vpnStatus === 'vpn_disconnected'),
            networkDiagState: String(lastProxyHealth?.diagState || ''),
            suppressed: suppressedForTurn,
            now: nowMs,
        });

        async function fetchProxyHealthSnapshot(forcePoll) {
            const now = Date.now();
            if (!forcePoll && lastProxyHealth && (now - lastProxyPollAt) < 5000) return lastProxyHealth;
            try {
                const r = await agyExpFetch(`${getRouterBase()}/api/multi-account/proxy-status`);
                if (r.ok) {
                    lastProxyHealth = await r.json();
                    lastProxyPollAt = Date.now();
                    if (lastProxyHealth && lastProxyHealth.config) {
                        globalThis.__SUITE_RESILIENT_NETWORK = Boolean(lastProxyHealth.config.resilientNetwork);
                        const wgs = Number(lastProxyHealth.config.tuning?.wsGraceSec || 0);
                        globalThis.__SUITE_WS_GRACE_MS = (wgs >= 5 && wgs <= 120) ? (wgs * 1000) : 0;
                    }
                    return lastProxyHealth;
                }
            } catch (_) {}
            return lastProxyHealth;
        }

        async function fetchActiveUsageSnapshot(cid) {
            if (!cid) return null;
            try {
                const r = await agyExpFetch(`${getRouterBase()}/api/usage/active?cascadeId=${encodeURIComponent(cid)}`);
                if (r.ok) {
                    const u = await r.json();
                    ingestUsageSnapshot(u);
                    return u;
                }
            } catch (_) {}
            return null;
        }

        async function tickCheck() {
            if (isScopeDisposed() || busyRecovering || document.hidden) return;
            const cid = detectActiveCascadeId() || '';
            if (cid && cid !== lastCid) {
                lastCid = cid;
                lastDomSig = '';
                lastProgressAtMs = Date.now();
                routerAbortAtMs = 0;
                lastSeenAbortReason = '';
                recoveryAttempts = 0;
                suppressedForTurn = false;
                removeBanner();
            }

            const snap = readDomWorkingSnapshot();
            if (!snap.isWorking) {
                if (snap.sig !== lastDomSig && snap.tailTextLen > 0) {
                    recoveryAttempts = 0;
                }
                lastDomSig = snap.sig;
                lastProgressAtMs = Date.now();
                suppressedForTurn = false;
                removeBanner();
                if (!latestUsage?.isStreaming) stopIdleMonitor();
                return;
            }

            if (snap.sig !== lastDomSig) {
                lastDomSig = snap.sig;
                lastProgressAtMs = Date.now();
            }

            const now = Date.now();
            if ((now - lastCooldownAt) < 30000) return;

            // Independent standalone poll when telemetry patch is absent
            if (cid && (!latestUsage || (now - lastUsagePollAt) > 6000)) {
                await fetchActiveUsageSnapshot(cid);
                if (isScopeDisposed()) return;
            }

            let u = latestUsage && (!latestUsage.cascadeId || !cid || latestUsage.cascadeId === cid) ? latestUsage : null;
            if (waitingForNetwork) {
                const pNet = await fetchProxyHealthSnapshot(true);
                if (isScopeDisposed()) return;
                if (!pNet || pNet.vpnStatus !== 'ok') return;
                waitingForNetwork = false;
                if (cid) {
                    const freshU = await fetchActiveUsageSnapshot(cid);
                    if (freshU) u = freshU;
                    if (isScopeDisposed()) return;
                }
                const postNetSnap = readDomWorkingSnapshot();
                const postNetVerdict = evaluateStallRecoveryState(buildEvalCtx(postNetSnap, u, Date.now()));
                if (postNetVerdict.action === 'trigger') {
                    showCountdownToast(postNetVerdict.reason, postNetVerdict.idleMs, postNetSnap.sig, Number(u?.lastChunkAtMs || 0));
                }
                return;
            }
            const preVerdict = evaluateStallRecoveryState(buildEvalCtx(snap, u, Date.now()));
            if (preVerdict.action !== 'trigger' && preVerdict.action !== 'wait_network') return;

            await fetchProxyHealthSnapshot(true);
            if (cid) {
                const fresh = await fetchActiveUsageSnapshot(cid);
                if (fresh) u = fresh;
                if (isScopeDisposed()) return;
            }
            const verifiedSnap = readDomWorkingSnapshot();
            const verified = buildEvalCtx(verifiedSnap, u, Date.now());
            const verdict = evaluateStallRecoveryState(verified);
            if (verdict.action === 'wait_network') {
                if (!waitingForNetwork) {
                    waitingForNetwork = true;
                    const sum = lastProxyHealth?.diagSummary || 'Waiting for network / VPN recovery';
                    showActionToast(`Auto-resume paused (${sum})`, 5000);
                }
                return;
            }
            if (verdict.action === 'trigger') {
                showCountdownToast(verdict.reason, verdict.idleMs, verifiedSnap.sig, Number(u?.lastChunkAtMs || 0));
            }
        }

        registerUiAttachCallback(ensureActiveMonitor);
        if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
            _suiteFeaturesScope.on(window, 'online', () => {
                if (waitingForNetwork) {
                    void tickCheck();
                }
            });
        }
        if (typeof document !== 'undefined') {
            _suiteFeaturesScope.on(document, 'visibilitychange', () => {
                if (document.hidden) stopIdleMonitor();
                else ensureActiveMonitor();
            });
        }
        _suiteFeaturesScope.add(() => {
            stopIdleMonitor();
            removeBanner();
            window.__SUITE_STALL_RECOVER_MOUNTED__ = false;
        });
        ensureActiveMonitor();
    }

    const exportsObj = {
        evaluateStallRecoveryState,
        mountStallAutoRecover,
    };
    root.__antigravitySuiteFeatures = Object.assign(root.__antigravitySuiteFeatures || {}, exportsObj);
    root.__antigravityStallGuard = exportsObj;
    root.__antigravityMountStallGuard = function mountStallGuardModule(payload) {
        if (payload && typeof setExpSnapshot === 'function') setExpSnapshot(payload);
        installAppWebSocketResilience();
        if (root.__AGY_STALL_GUARD_LOADED__) return;
        root.__AGY_STALL_GUARD_LOADED__ = true;
        mountStallAutoRecover(
            () => (typeof isExpFlagEnabled === 'function' ? isExpFlagEnabled('enable-auto-recover-stall', true) : true),
            () => Number(typeof getExpConfigValue === 'function' ? getExpConfigValue('workingStallTimeoutSec', 90) : 90)
        );
    };
})(typeof window !== 'undefined' ? window : globalThis);
