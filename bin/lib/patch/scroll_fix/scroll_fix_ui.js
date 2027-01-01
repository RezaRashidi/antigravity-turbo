/* Antigravity App 2.43.x & Server Mode Streaming Chat Scroll-Jump Fix (Standalone Removable Patch) */
(function (root) {
    'use strict';

    const BOTTOM_TOLERANCE_PX = 72;
    const MAX_TRACKED_CHATS = 250;
    const SCROLL_SAVE_ACTION = 'conversation/setConversationScrollPosition';
    const REATTACH_DELAYS_MS = [32, 140, 380, 800, 1400];

    function findReactFiber(el) {
        if (!el || typeof el !== 'object') return null;
        const keys = Object.keys(el);
        for (let i = 0; i < keys.length; i++) {
            const k = keys[i];
            if (k.startsWith('__reactFiber$') || k.startsWith('__reactContainer$') || k.startsWith('__reactInternalInstance$')) {
                return el[k];
            }
        }
        return null;
    }

    function extractStoreFromFiber(fiber) {
        const mp = fiber && fiber.memoizedProps;
        if (mp && typeof mp === 'object') {
            const s = (mp.value && mp.value.store) || mp.store;
            if (s && typeof s.dispatch === 'function' && typeof s.getState === 'function') {
                return s;
            }
        }
        const ms = fiber && fiber.memoizedState;
        if (ms && typeof ms === 'object') {
            const s = ms.element && ms.element.props && ms.element.props.store;
            if (s && typeof s.dispatch === 'function' && typeof s.getState === 'function') {
                return s;
            }
        }
        return null;
    }

    function findReduxStoreFromElement(el) {
        const start = findReactFiber(el);
        if (!start) return null;
        // First walk upward (fast path for mounted conversation-view elements).
        let fiber = start;
        let hops = 0;
        while (fiber && hops < 400) {
            hops++;
            const s = extractStoreFromFiber(fiber);
            if (s) return s;
            fiber = fiber.return;
        }
        // Also BFS downward from #root/__reactContainer$ so store is patched BEFORE any chat mounts.
        const queue = [start];
        const seen = new Set();
        let visited = 0;
        while (queue.length > 0 && visited < 220) {
            const cur = queue.shift();
            if (!cur || seen.has(cur)) continue;
            seen.add(cur);
            visited++;
            const s = extractStoreFromFiber(cur);
            if (s) return s;
            if (cur.stateNode && cur.stateNode.current && !seen.has(cur.stateNode.current)) {
                queue.push(cur.stateNode.current);
            }
            if (cur.child) queue.push(cur.child);
            if (cur.sibling) queue.push(cur.sibling);
        }
        return null;
    }

    function isViewportFollowingBottom(vp) {
        if (!vp || vp.isConnected === false) return null;
        const ch = Number(vp.clientHeight || 0);
        if (ch <= 0) return null;
        const anchor = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
        if (anchor === 'none') return true;
        const sh = Number(vp.scrollHeight || 0);
        const st = Number(vp.scrollTop || 0);
        const dist = sh - st - ch;
        if (anchor === 'auto') {
            // While restoring mid-chat scrollTop (initialAutoScroll=false), overflowAnchor is 'auto';
            // never misclassify an empty/loading viewport (sh <= ch) as bottom-following.
            if (sh <= ch + 4) return false;
            return dist <= 24;
        }
        if (sh <= ch + 4) return true;
        return dist <= BOTTOM_TOLERANCE_PX;
    }

    function hasActiveSearchJumpAnimation(doc) {
        try {
            const steps = doc.querySelectorAll('[data-testid="user-input-step"]');
            for (let i = 0; i < steps.length; i++) {
                if (typeof steps[i].getAnimations === 'function' && steps[i].getAnimations().length > 0) {
                    return true;
                }
            }
        } catch (_) {}
        return false;
    }

    function installStreamingScrollFix(win, doc) {
        win = win || (typeof window !== 'undefined' ? window : null);
        doc = doc || (win && win.document) || (typeof document !== 'undefined' ? document : null);
        if (!win || !doc) return null;
        if (win.__agyScrollFixInstalled) return win.__agyScrollFixInstalled;

        const wasFollowingByCid = new Map();
        const setFollowing = (cid, val) => {
            if (!cid || typeof val !== 'boolean') return;
            if (wasFollowingByCid.has(cid)) wasFollowingByCid.delete(cid);
            wasFollowingByCid.set(cid, val);
            if (wasFollowingByCid.size > MAX_TRACKED_CHATS) {
                const firstKey = wasFollowingByCid.keys().next().value;
                if (firstKey !== undefined) wasFollowingByCid.delete(firstKey);
            }
        };

        // Track every mounted conversation-view viewport (supports split-view & side panels).
        const trackedByVp = new Map(); // vp -> { cid, view, attrObs, scrollFn, reattachCancel }
        let lastActiveCid = '';
        let patchedStore = null;
        let unsubStore = null;
        let inSubSanitize = false;

        const syncViewport = (cid, vp, rec) => {
            if (!cid || !vp) return;
            const following = isViewportFollowingBottom(vp);
            if (following === null) return;
            if (rec && rec.reattaching) {
                if (following === true) {
                    if (rec.reattachCancel) { try { rec.reattachCancel(); } catch (_) {} }
                    rec.reattachCancel = null;
                    rec.reattaching = false;
                    setFollowing(cid, true);
                }
                return;
            }
            setFollowing(cid, following);
        };

        const sanitizeActionPayload = (payload) => {
            const cid = String(payload.cascadeId || payload.conversationId || payload.id || lastActiveCid || '').trim();
            if (!cid) return null;
            const trackedFollow = wasFollowingByCid.get(cid);
            // Rewrite whenever user was following bottom (both streaming AND idle-at-bottom so
            // new steps arriving while away never restore stale scrollTop via totalStepsLength mismatch).
            if (trackedFollow === true || (trackedFollow === undefined && payload.wasFollowingBottomAtIdle === true)) {
                if (payload.wasFollowingBottomAtIdle !== true || payload.firstStepIndex !== Number.MAX_SAFE_INTEGER) {
                    return Object.assign({}, payload, {
                        wasFollowingBottomAtIdle: true,
                        firstStepIndex: Number.MAX_SAFE_INTEGER,
                    });
                }
            }
            return null;
        };

        const patchReduxStore = (store) => {
            if (!store || typeof store.dispatch !== 'function' || typeof store.getState !== 'function') return;
            if (patchedStore === store) return;
            const origDispatch = store.__agyScrollFixOrigDispatch || store.dispatch.bind(store);
            if (!store.__agyScrollFixDispatchWrapped) {
                store.__agyScrollFixOrigDispatch = origDispatch;
                store.__agyScrollFixDispatchWrapped = true;
                try {
                    store.dispatch = function agyScrollFixDispatch(action) {
                        try {
                            if (action && action.type === SCROLL_SAVE_ACTION && action.payload && typeof action.payload === 'object') {
                                const fixedPayload = sanitizeActionPayload(action.payload);
                                if (fixedPayload) {
                                    return origDispatch(Object.assign({}, action, { payload: fixedPayload }));
                                }
                            }
                        } catch (_) {}
                        return origDispatch(action);
                    };
                } catch (_) {}
            }
            // Backup subscribe guard: even if an early-mounted component captured origDispatch
            // via useDispatch() before store.dispatch was wrapped, sanitize stale scrollPositions immediately.
            if (typeof store.subscribe === 'function' && !unsubStore) {
                unsubStore = store.subscribe(() => {
                    if (inSubSanitize) return;
                    try {
                        const st = store.getState();
                        const positions = st && st.conversation && st.conversation.scrollPositions;
                        if (!positions || typeof positions !== 'object') return;
                        wasFollowingByCid.forEach((isFollowing, cid) => {
                            if (isFollowing !== true) return;
                            const entry = positions[cid];
                            if (!entry || typeof entry !== 'object') return;
                            if (entry.firstStepIndex === Number.MAX_SAFE_INTEGER && entry.wasFollowingBottomAtIdle === true) return;
                            inSubSanitize = true;
                            try {
                                origDispatch({
                                    type: SCROLL_SAVE_ACTION,
                                    payload: Object.assign({}, entry, {
                                        cascadeId: cid,
                                        wasFollowingBottomAtIdle: true,
                                        firstStepIndex: Number.MAX_SAFE_INTEGER,
                                    }),
                                });
                            } finally {
                                inSubSanitize = false;
                            }
                        });
                    } catch (_) {}
                });
            }
            patchedStore = store;
        };

        const tryPatchStoreEarly = (hintEl) => {
            if (patchedStore) return true;
            const candidates = [];
            if (hintEl) candidates.push(hintEl);
            if (typeof doc.getElementById === 'function') {
                const rootEl = doc.getElementById('root');
                if (rootEl) {
                    candidates.push(rootEl);
                    if (rootEl.firstElementChild) candidates.push(rootEl.firstElementChild);
                }
            }
            for (let i = 0; i < candidates.length; i++) {
                const st = findReduxStoreFromElement(candidates[i]);
                if (st) {
                    patchReduxStore(st);
                    return true;
                }
            }
            return false;
        };

        const triggerDomReattachFallback = (cid, vp, view, rec) => {
            if (!cid || !vp || wasFollowingByCid.get(cid) !== true) return () => {};
            if (rec) rec.reattaching = true;
            let canceled = false;
            const timers = [];
            const onKeyDown = (e) => {
                const k = e && e.key;
                if (k === 'ArrowUp' || k === 'PageUp' || k === 'Home') onUserInput();
            };
            const cancel = (fromUser) => {
                if (canceled) return;
                canceled = true;
                if (rec) rec.reattaching = false;
                for (let i = 0; i < timers.length; i++) clearTimeout(timers[i]);
                timers.length = 0;
                if (typeof vp.removeEventListener === 'function') {
                    for (const evName of ['wheel', 'touchstart', 'pointerdown']) {
                        try { vp.removeEventListener(evName, onUserInput); } catch (_) {}
                    }
                    try { vp.removeEventListener('keydown', onKeyDown); } catch (_) {}
                }
                if (fromUser) syncViewport(cid, vp, rec);
            };
            const onUserInput = () => cancel(true);
            if (typeof vp.addEventListener === 'function') {
                for (const evName of ['wheel', 'touchstart', 'pointerdown']) {
                    try { vp.addEventListener(evName, onUserInput, { passive: true, once: true }); } catch (_) {}
                }
                try { vp.addEventListener('keydown', onKeyDown, { passive: true }); } catch (_) {}
            }
            const findBottomButton = () => {
                const sel = '[data-autoscroll-overlay-host] button.agy-scroll-bottom.bottom-4, button.agy-scroll-bottom.bottom-4';
                const scope = (view && typeof view.querySelector === 'function') ? view : doc;
                const btn = scope.querySelector(sel) || doc.querySelector(sel);
                if (!btn || typeof btn.click !== 'function') return null;
                if (btn.classList && typeof btn.classList.contains === 'function' && btn.classList.contains('top-4')) return null;
                return btn;
            };
            const runCheck = (isLast) => {
                try {
                    if (canceled || vp.isConnected === false || !trackedByVp.has(vp)) return;
                    if (wasFollowingByCid.get(cid) !== true) { cancel(false); return; }
                    if (hasActiveSearchJumpAnimation(doc)) { cancel(false); return; }
                    const anchor = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
                    if (anchor === 'none') { cancel(false); return; }
                    const dist = Number(vp.scrollHeight || 0) - Number(vp.scrollTop || 0) - Number(vp.clientHeight || 0);
                    if (anchor === 'auto' && dist > BOTTOM_TOLERANCE_PX) {
                        const btn = findBottomButton();
                        if (btn) {
                            btn.click();
                            cancel(false);
                            return;
                        }
                    }
                    if (isLast) cancel(false);
                } catch (_) {}
            };
            if (typeof win.requestAnimationFrame === 'function') {
                win.requestAnimationFrame(() => win.requestAnimationFrame(() => runCheck(false)));
            }
            for (let i = 0; i < REATTACH_DELAYS_MS.length; i++) {
                const isLast = i === REATTACH_DELAYS_MS.length - 1;
                timers.push(setTimeout(() => runCheck(isLast), REATTACH_DELAYS_MS[i]));
            }
            return () => cancel(false);
        };

        const detachOne = (vp) => {
            const rec = trackedByVp.get(vp);
            if (!rec) return;
            if (rec.reattachCancel) { try { rec.reattachCancel(); } catch (_) {} }
            if (rec.attrObs) { try { rec.attrObs.disconnect(); } catch (_) {} }
            if (rec.scrollFn && typeof vp.removeEventListener === 'function') {
                try { vp.removeEventListener('scroll', rec.scrollFn); } catch (_) {}
            }
            trackedByVp.delete(vp);
        };

        const bindActiveConversation = () => {
            try {
                let views = [];
                if (typeof doc.querySelectorAll === 'function') {
                    views = Array.from(doc.querySelectorAll('[data-testid="conversation-view"]'));
                }
                if (views.length === 0 && typeof doc.querySelector === 'function') {
                    const single = doc.querySelector('[data-testid="conversation-view"]');
                    if (single) views = [single];
                }
                tryPatchStoreEarly(views[0] || null);

                const liveVps = new Set();
                for (let i = 0; i < views.length; i++) {
                    const view = views[i];
                    if (!view) continue;
                    const cid = String((typeof view.getAttribute === 'function' ? view.getAttribute('data-cascade-id') : '') || (view.dataset && view.dataset.cascadeId) || '').trim();
                    const vp = typeof view.querySelector === 'function' ? view.querySelector('[data-testid="autoscroll-viewport"]') : null;
                    if (!vp) continue;
                    liveVps.add(vp);
                    if (cid) lastActiveCid = cid;
                    const existing = trackedByVp.get(vp);
                    if (existing && existing.cid === cid) {
                        syncViewport(cid, vp, existing);
                        continue;
                    }
                    const prevFollowing = cid ? wasFollowingByCid.get(cid) : undefined;
                    if (existing) detachOne(vp);
                    const rec = { cid, view, attrObs: null, scrollFn: null, reattachCancel: null, reattaching: false };
                    if (typeof win.MutationObserver === 'function') {
                        rec.attrObs = new win.MutationObserver(() => syncViewport(rec.cid, vp, rec));
                        rec.attrObs.observe(vp, { attributes: true, attributeFilter: ['style'] });
                    }
                    rec.scrollFn = () => syncViewport(rec.cid, vp, rec);
                    if (typeof vp.addEventListener === 'function') {
                        vp.addEventListener('scroll', rec.scrollFn, { passive: true });
                    }
                    trackedByVp.set(vp, rec);
                    if (prevFollowing === true) {
                        rec.reattachCancel = triggerDomReattachFallback(cid, vp, view, rec);
                    } else {
                        syncViewport(cid, vp, rec);
                    }
                }
                // Detach viewports that left the DOM (without overwriting last known following state).
                trackedByVp.forEach((_, vp) => {
                    if (!liveVps.has(vp) || vp.isConnected === false) detachOne(vp);
                });
            } catch (_) {}
        };

        // Early boot store-patch retries so store.dispatch is wrapped before the first chat mounts.
        const bootTimers = [];
        for (const ms of [30, 120, 350, 900, 2000]) {
            bootTimers.push(setTimeout(() => {
                if (!patchedStore) tryPatchStoreEarly(null);
            }, ms));
        }

        let domTimer = null;
        let rootObs = null;
        if (typeof win.MutationObserver === 'function' && (doc.body || doc.documentElement)) {
            rootObs = new win.MutationObserver(() => {
                if (domTimer) return;
                domTimer = setTimeout(() => {
                    domTimer = null;
                    bindActiveConversation();
                }, 16);
            });
            rootObs.observe(doc.body || doc.documentElement, {
                childList: true,
                subtree: true,
                attributes: true,
                attributeFilter: ['data-cascade-id'],
            });
        }
        bindActiveConversation();

        const api = {
            wasFollowingByCid,
            bindActiveConversation,
            patchReduxStore,
            isViewportFollowingBottom,
            dispose: () => {
                for (let i = 0; i < bootTimers.length; i++) clearTimeout(bootTimers[i]);
                bootTimers.length = 0;
                if (domTimer) { clearTimeout(domTimer); domTimer = null; }
                if (rootObs) { try { rootObs.disconnect(); } catch (_) {} rootObs = null; }
                if (unsubStore) { try { unsubStore(); } catch (_) {} unsubStore = null; }
                Array.from(trackedByVp.keys()).forEach(detachOne);
                delete win.__agyScrollFixInstalled;
            },
        };
        win.__agyScrollFixInstalled = api;
        return api;
    }

    if (root && typeof root === 'object') {
        root.__antigravityMountScrollFix = () => installStreamingScrollFix(root, root.document);
    }
    if (typeof module !== 'undefined' && module.exports) {
        module.exports = { installStreamingScrollFix, isViewportFollowingBottom, SCROLL_SAVE_ACTION };
    }
})(typeof window !== 'undefined' ? window : globalThis);
