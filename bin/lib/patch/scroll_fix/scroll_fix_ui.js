/* Antigravity App 2.43.x & Server Mode Streaming Chat Scroll-Jump Fix (Standalone Removable Patch) */
(function (root) {
    'use strict';

    const BOTTOM_TOLERANCE_PX = 72;
    const MAX_TRACKED_CHATS = 250;
    const SCROLL_SAVE_ACTION = 'conversation/setConversationScrollPosition';
    const REATTACH_DELAYS_MS = [16, 80, 220, 500, 1000, 1800, 2600];
    const USER_INTENT_WINDOW_MS = 1200;
    const HEAL_COOLDOWN_MS = 80;
    const MAX_CONSECUTIVE_HEALS = 6;
    const VIEW_SELECTOR = '[data-testid="conversation-view"], [data-testid="subagent-tab-conversation"], [data-testid="side-question-tab-conversation"]';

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
        while (fiber && hops < 500) {
            hops++;
            const s = extractStoreFromFiber(fiber);
            if (s) return s;
            fiber = fiber.return;
        }
        // DFS downward (child before sibling) from #root/__reactContainer$ so <Provider>
        // near the root is found quickly even when outer sibling trees have hundreds of nodes.
        const stack = [start];
        const seen = new Set();
        let visited = 0;
        while (stack.length > 0 && visited < 4000) {
            const cur = stack.pop();
            if (!cur || seen.has(cur)) continue;
            seen.add(cur);
            visited++;
            const s = extractStoreFromFiber(cur);
            if (s) return s;
            if (cur.sibling) stack.push(cur.sibling);
            if (cur.child) stack.push(cur.child);
            if (cur.stateNode && cur.stateNode.current && !seen.has(cur.stateNode.current)) {
                stack.push(cur.stateNode.current);
            }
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

    function findNativeBottomButton(view, doc) {
        const sel = '[data-autoscroll-overlay-host] button.agy-scroll-bottom.bottom-4, button.agy-scroll-bottom.bottom-4';
        const scope = (view && typeof view.querySelector === 'function') ? view : doc;
        const btn = (scope && typeof scope.querySelector === 'function' ? scope.querySelector(sel) : null) ||
            (doc && typeof doc.querySelector === 'function' ? doc.querySelector(sel) : null);
        if (!btn || typeof btn.click !== 'function') return null;
        if (btn.classList && typeof btn.classList.contains === 'function' && btn.classList.contains('top-4')) return null;
        return btn;
    }

    function installStreamingScrollFix(win, doc) {
        win = win || (typeof window !== 'undefined' ? window : null);
        doc = doc || (win && win.document) || (typeof document !== 'undefined' ? document : null);
        if (!win || !doc) return null;
        if (win.__agyScrollFixInstalled) return win.__agyScrollFixInstalled;

        const wasFollowingByCid = new Map();
        const setFollowing = (cid, val) => {
            if (!cid || cid === 'conversation' || typeof val !== 'boolean') return;
            if (wasFollowingByCid.has(cid)) wasFollowingByCid.delete(cid);
            wasFollowingByCid.set(cid, val);
            if (wasFollowingByCid.size > MAX_TRACKED_CHATS) {
                const firstKey = wasFollowingByCid.keys().next().value;
                if (firstKey !== undefined) wasFollowingByCid.delete(firstKey);
            }
        };

        // Track every mounted conversation-view / subagent / side-question viewport.
        const trackedByVp = new Map();
        let lastActiveCid = '';
        let patchedStore = null;
        let unsubStore = null;
        let inSubSanitize = false;

        const hasRecentUserIntent = (rec) => {
            if (!rec) return false;
            const now = Date.now();
            return (now - (rec.lastUserUpAt || 0) < USER_INTENT_WINDOW_MS) ||
                (now - (rec.lastUserPointerAt || 0) < USER_INTENT_WINDOW_MS);
        };

        const engageNativeBottomFollow = (rec, vp) => {
            if (!rec || !vp || vp.isConnected === false) return false;
            const btn = findNativeBottomButton(rec.view, doc);
            if (btn) {
                btn.click();
                return true;
            }
            if (typeof vp.scrollTo === 'function') {
                try {
                    vp.scrollTo({ top: Number(vp.scrollHeight || 0), behavior: 'instant' });
                    return true;
                } catch (_) {}
            }
            return false;
        };

        // Auto-heal Antigravity YO's false auto-scroll detach during live streaming:
        // YO ignores XO (its own programmatic scrollTo) and never checks user input when
        // scrollHeight >= prevScrollHeight, so layout/markdown/thinking-block shifts with qa < 0
        // silently flip overflowAnchor 'none' -> 'auto' without any user wheel/touch/key input.
        const maybeHealFalseDetach = (cid, vp, rec) => {
            if (!cid || !vp || !rec || vp.isConnected === false) return false;
            if (rec.reattaching || rec.userDetached || hasRecentUserIntent(rec)) return false;
            if (wasFollowingByCid.get(cid) !== true) return false;
            if (hasActiveSearchJumpAnimation(doc)) return false;
            const anchor = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
            if (anchor !== 'auto') return false;
            const ch = Number(vp.clientHeight || 0);
            const sh = Number(vp.scrollHeight || 0);
            if (ch <= 0 || sh <= ch + 4) return false;
            const now = Date.now();
            if (now - (rec.lastHealAt || 0) < HEAL_COOLDOWN_MS) return true;
            if ((rec.consecutiveHeals || 0) >= MAX_CONSECUTIVE_HEALS) return false;
            rec.lastHealAt = now;
            rec.consecutiveHeals = (rec.consecutiveHeals || 0) + 1;
            const didEngage = engageNativeBottomFollow(rec, vp);
            if (didEngage) {
                // Re-verify on next frame in case V4b/YO flips anchor back before paint.
                if (rec.healTimer) { clearTimeout(rec.healTimer); rec.healTimer = null; }
                rec.healTimer = setTimeout(() => {
                    rec.healTimer = null;
                    if (!trackedByVp.has(vp) || vp.isConnected === false || rec.userDetached || hasRecentUserIntent(rec)) return;
                    const aNow = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
                    if (aNow === 'none') {
                        rec.consecutiveHeals = 0;
                        return;
                    }
                    const dNow = Number(vp.scrollHeight || 0) - Number(vp.scrollTop || 0) - Number(vp.clientHeight || 0);
                    if (aNow === 'auto' && dNow > 4 && (rec.consecutiveHeals || 0) < MAX_CONSECUTIVE_HEALS) {
                        rec.consecutiveHeals = (rec.consecutiveHeals || 0) + 1;
                        engageNativeBottomFollow(rec, vp);
                    }
                }, 120);
            }
            return didEngage;
        };

        const syncViewport = (cid, vp, rec, reason) => {
            if (!cid || cid === 'conversation' || !vp) return;
            const anchor = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
            const ch = Number(vp.clientHeight || 0);
            const sh = Number(vp.scrollHeight || 0);
            const st = Number(vp.scrollTop || 0);
            const dist = sh - st - ch;

            if (anchor === 'none') {
                rec && (rec.seenFollowingNone = true);
                rec && (rec.userDetached = false);
                rec && (rec.consecutiveHeals = 0);
                if (rec && rec.reattaching) {
                    if (rec.reattachCancel) { try { rec.reattachCancel(); } catch (_) {} }
                    rec.reattachCancel = null;
                    rec.reattaching = false;
                }
                setFollowing(cid, true);
                rec && (rec.lastScrollTop = st);
                return;
            }

            const following = isViewportFollowingBottom(vp);
            if (following === null) return;

            if (rec && rec.reattaching) {
                if (following === true) {
                    // Keep reattach active until overflowAnchor === 'none' so V4b's 2s timer cannot jump back.
                    setFollowing(cid, true);
                }
                rec.lastScrollTop = st;
                return;
            }

            // Detect user scroll-up from pointer/touch/scrollbar drag (scrollTop dropped right after pointer interaction).
            if (rec && rec.lastScrollTop !== null && st < rec.lastScrollTop - 2 && hasRecentUserIntent(rec)) {
                rec.userDetached = true;
                setFollowing(cid, false);
                rec.lastScrollTop = st;
                return;
            }

            // If we were actively following bottom (saw overflowAnchor='none') and it flipped to 'auto'
            // with NO user upward gesture, heal YO's false detach instead of losing auto-scroll.
            if (rec && anchor === 'auto' && rec.seenFollowingNone && wasFollowingByCid.get(cid) === true && !rec.userDetached && !hasRecentUserIntent(rec)) {
                if (maybeHealFalseDetach(cid, vp, rec)) {
                    rec.lastScrollTop = st;
                    return;
                }
            }

            // If user explicitly scrolled back down to the bottom while YO stayed stuck at overflowAnchor='auto'
            // (happens when content grows on the same frame as user's downward scroll), re-engage native auto-scroll.
            if (rec && anchor === 'auto' && reason === 'user_down' && sh > ch + 4 && dist <= BOTTOM_TOLERANCE_PX && !rec.userDetached) {
                rec.consecutiveHeals = 0;
                setFollowing(cid, true);
                engageNativeBottomFollow(rec, vp);
                rec.lastScrollTop = st;
                return;
            }

            if (following === false && rec && !rec.userDetached && anchor === 'auto' && !rec.seenFollowingNone) {
                rec.userDetached = true;
            }
            setFollowing(cid, following);
            if (rec) rec.lastScrollTop = st;
        };

        const sanitizeActionPayload = (payload) => {
            const cid = String(payload.cascadeId || payload.conversationId || payload.id || lastActiveCid || '').trim();
            if (!cid || cid === 'conversation') return null;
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
            if (rec) {
                rec.reattaching = true;
                rec.userDetached = false;
            }
            let canceled = false;
            const timers = [];
            let resizeObs = null;

            const onKeyDown = (e) => {
                const k = e && e.key;
                if (k === 'ArrowUp' || k === 'PageUp' || k === 'Home') onUserInput(e);
            };
            const onWheel = (e) => {
                if (e && typeof e.deltaY === 'number' && e.deltaY > 0) return;
                onUserInput(e);
            };
            const cancel = (fromUser) => {
                if (canceled) return;
                canceled = true;
                if (rec) rec.reattaching = false;
                for (let i = 0; i < timers.length; i++) clearTimeout(timers[i]);
                timers.length = 0;
                if (resizeObs) { try { resizeObs.disconnect(); } catch (_) {} resizeObs = null; }
                if (typeof vp.removeEventListener === 'function') {
                    try { vp.removeEventListener('wheel', onWheel); } catch (_) {}
                    for (const evName of ['touchstart', 'pointerdown']) {
                        try { vp.removeEventListener(evName, onUserInput); } catch (_) {}
                    }
                    try { vp.removeEventListener('keydown', onKeyDown); } catch (_) {}
                }
                if (fromUser) {
                    if (rec) {
                        rec.lastUserUpAt = Date.now();
                        rec.userDetached = true;
                    }
                    setFollowing(cid, false);
                }
            };
            const onUserInput = () => cancel(true);
            if (typeof vp.addEventListener === 'function') {
                try { vp.addEventListener('wheel', onWheel, { passive: true }); } catch (_) {}
                for (const evName of ['touchstart', 'pointerdown']) {
                    try { vp.addEventListener(evName, onUserInput, { passive: true, once: true }); } catch (_) {}
                }
                try { vp.addEventListener('keydown', onKeyDown, { passive: true }); } catch (_) {}
            }

            let clickAttempts = 0;
            const runCheck = (isLast) => {
                try {
                    if (canceled || vp.isConnected === false || !trackedByVp.has(vp)) return;
                    if (wasFollowingByCid.get(cid) !== true) { cancel(false); return; }
                    if (hasActiveSearchJumpAnimation(doc)) { cancel(false); return; }
                    const anchor = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
                    if (anchor === 'none') {
                        if (rec) rec.seenFollowingNone = true;
                        cancel(false);
                        return;
                    }
                    const ch = Number(vp.clientHeight || 0);
                    const sh = Number(vp.scrollHeight || 0);
                    const dist = sh - Number(vp.scrollTop || 0) - ch;
                    if (anchor === 'auto' && ch > 0 && sh > ch + 4 && dist > 4) {
                        const btn = findNativeBottomButton(view, doc);
                        if (btn) {
                            clickAttempts++;
                            btn.click();
                            // In real DOM, btn.click() triggers YO.forceScrollToBottom() -> overflowAnchor='none'.
                            // Keep timers alive if anchor is still 'auto' (e.g. V4b 2s restore still running),
                            // but stop after repeated attempts if followDisabled genuinely keeps anchor='auto'.
                            const postAnchor = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
                            if (postAnchor === 'none' || clickAttempts >= 4) {
                                cancel(false);
                                return;
                            }
                        }
                    }
                    if (isLast) cancel(false);
                } catch (_) {}
            };

            if (typeof win.ResizeObserver === 'function') {
                try {
                    resizeObs = new win.ResizeObserver(() => runCheck(false));
                    resizeObs.observe(vp);
                    if (vp.firstElementChild) resizeObs.observe(vp.firstElementChild);
                } catch (_) {}
            }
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
            if (rec.healTimer) { clearTimeout(rec.healTimer); rec.healTimer = null; }
            if (rec.downTimer) { clearTimeout(rec.downTimer); rec.downTimer = null; }
            if (rec.reattachCancel) { try { rec.reattachCancel(); } catch (_) {} }
            if (rec.attrObs) { try { rec.attrObs.disconnect(); } catch (_) {} }
            if (rec.resizeObs) { try { rec.resizeObs.disconnect(); } catch (_) {} }
            if (typeof vp.removeEventListener === 'function') {
                if (rec.scrollFn) { try { vp.removeEventListener('scroll', rec.scrollFn); } catch (_) {} }
                if (rec.wheelFn) { try { vp.removeEventListener('wheel', rec.wheelFn, true); } catch (_) {} }
                if (rec.touchStartFn) { try { vp.removeEventListener('touchstart', rec.touchStartFn, true); } catch (_) {} }
                if (rec.touchMoveFn) { try { vp.removeEventListener('touchmove', rec.touchMoveFn, true); } catch (_) {} }
                if (rec.pointerDownFn) { try { vp.removeEventListener('pointerdown', rec.pointerDownFn, true); } catch (_) {} }
                if (rec.keyDownFn) { try { vp.removeEventListener('keydown', rec.keyDownFn, true); } catch (_) {} }
            }
            trackedByVp.delete(vp);
        };

        const bindActiveConversation = () => {
            try {
                let views = [];
                if (typeof doc.querySelectorAll === 'function') {
                    views = Array.from(doc.querySelectorAll(VIEW_SELECTOR));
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
                    const rawCid = String((typeof view.getAttribute === 'function' ? view.getAttribute('data-cascade-id') : '') || (view.dataset && view.dataset.cascadeId) || '').trim();
                    const cid = rawCid && rawCid !== 'conversation' ? rawCid : '';
                    const vp = typeof view.querySelector === 'function' ? view.querySelector('[data-testid="autoscroll-viewport"]') : null;
                    if (!vp) continue;
                    liveVps.add(vp);
                    if (cid) lastActiveCid = cid;
                    const existing = trackedByVp.get(vp);
                    if (existing && existing.cid === cid) {
                        syncViewport(cid, vp, existing, 'rebind');
                        continue;
                    }
                    const prevFollowing = cid ? wasFollowingByCid.get(cid) : undefined;
                    if (existing) detachOne(vp);
                    const rec = {
                        cid,
                        view,
                        attrObs: null,
                        resizeObs: null,
                        scrollFn: null,
                        wheelFn: null,
                        touchStartFn: null,
                        touchMoveFn: null,
                        pointerDownFn: null,
                        keyDownFn: null,
                        reattachCancel: null,
                        reattaching: false,
                        userDetached: false,
                        seenFollowingNone: false,
                        lastUserUpAt: 0,
                        lastUserPointerAt: 0,
                        lastTouchY: null,
                        lastScrollTop: null,
                        lastHealAt: 0,
                        consecutiveHeals: 0,
                        healTimer: null,
                        downTimer: null,
                    };
                    if (typeof win.MutationObserver === 'function') {
                        rec.attrObs = new win.MutationObserver(() => syncViewport(rec.cid, vp, rec, 'attr'));
                        rec.attrObs.observe(vp, { attributes: true, attributeFilter: ['style'] });
                    }
                    if (typeof win.ResizeObserver === 'function') {
                        try {
                            rec.resizeObs = new win.ResizeObserver(() => {
                                if (!rec.cid || rec.reattaching || rec.userDetached || hasRecentUserIntent(rec)) return;
                                const a = String((vp.style && vp.style.overflowAnchor) || '').toLowerCase();
                                if (a === 'auto' && rec.seenFollowingNone && wasFollowingByCid.get(rec.cid) === true) {
                                    maybeHealFalseDetach(rec.cid, vp, rec);
                                }
                            });
                            if (vp.firstElementChild) rec.resizeObs.observe(vp.firstElementChild);
                        } catch (_) {}
                    }
                    rec.scrollFn = () => syncViewport(rec.cid, vp, rec, 'scroll');
                    rec.wheelFn = (e) => {
                        const dy = e && typeof e.deltaY === 'number' ? e.deltaY : -1;
                        if (dy < 0) {
                            rec.lastUserUpAt = Date.now();
                            rec.userDetached = true;
                            setFollowing(rec.cid, false);
                        } else if (dy > 0) {
                            rec.userDetached = false;
                            if (rec.downTimer) clearTimeout(rec.downTimer);
                            rec.downTimer = setTimeout(() => {
                                rec.downTimer = null;
                                if (trackedByVp.has(vp)) syncViewport(rec.cid, vp, rec, 'user_down');
                            }, 32);
                        }
                    };
                    rec.touchStartFn = (e) => {
                        rec.lastUserPointerAt = Date.now();
                        rec.lastTouchY = (e && e.touches && e.touches[0]) ? e.touches[0].clientY : null;
                    };
                    rec.touchMoveFn = (e) => {
                        const y = (e && e.touches && e.touches[0]) ? e.touches[0].clientY : null;
                        if (y !== null && rec.lastTouchY !== null) {
                            if (y - rec.lastTouchY > 6) {
                                // Swiping finger down scrolls viewport UP.
                                rec.lastUserUpAt = Date.now();
                                rec.userDetached = true;
                                setFollowing(rec.cid, false);
                            } else if (rec.lastTouchY - y > 6) {
                                rec.userDetached = false;
                            }
                            rec.lastTouchY = y;
                        }
                    };
                    rec.pointerDownFn = () => {
                        rec.lastUserPointerAt = Date.now();
                    };
                    rec.keyDownFn = (e) => {
                        const k = e && e.key;
                        if (k === 'ArrowUp' || k === 'PageUp' || k === 'Home' || (k === ' ' && e.shiftKey)) {
                            rec.lastUserUpAt = Date.now();
                            rec.userDetached = true;
                            setFollowing(rec.cid, false);
                        } else if (k === 'End') {
                            rec.userDetached = false;
                            setFollowing(rec.cid, true);
                        }
                    };
                    if (typeof vp.addEventListener === 'function') {
                        vp.addEventListener('scroll', rec.scrollFn, { passive: true });
                        vp.addEventListener('wheel', rec.wheelFn, { passive: true, capture: true });
                        vp.addEventListener('touchstart', rec.touchStartFn, { passive: true, capture: true });
                        vp.addEventListener('touchmove', rec.touchMoveFn, { passive: true, capture: true });
                        vp.addEventListener('pointerdown', rec.pointerDownFn, { passive: true, capture: true });
                        vp.addEventListener('keydown', rec.keyDownFn, { passive: true, capture: true });
                    }
                    trackedByVp.set(vp, rec);
                    if (prevFollowing === true) {
                        rec.seenFollowingNone = true;
                        rec.reattachCancel = triggerDomReattachFallback(cid, vp, view, rec);
                    } else {
                        syncViewport(cid, vp, rec, 'mount');
                    }
                }
                // Detach viewports that left the DOM (without overwriting last known following state).
                trackedByVp.forEach((_, vp) => {
                    if (!liveVps.has(vp) || vp.isConnected === false) detachOne(vp);
                });
            } catch (_) {}
        };

        // Track clicks on Antigravity's custom overlay scrollbar track so dragging the thumb
        // is always treated as intentional user scrolling, and lazily patch Redux store before switching chats.
        const onDocPointerDown = (e) => {
            if (!patchedStore) tryPatchStoreEarly(null);
            try {
                const target = e && e.target;
                const track = target && typeof target.closest === 'function'
                    ? target.closest('[data-overlay-scrollbar-track]')
                    : null;
                if (track) {
                    const now = Date.now();
                    trackedByVp.forEach((rec) => { rec.lastUserPointerAt = now; });
                }
            } catch (_) {}
        };
        if (typeof doc.addEventListener === 'function') {
            try { doc.addEventListener('pointerdown', onDocPointerDown, { passive: true, capture: true }); } catch (_) {}
        }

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
                if (typeof doc.removeEventListener === 'function') {
                    try { doc.removeEventListener('pointerdown', onDocPointerDown, true); } catch (_) {}
                }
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
