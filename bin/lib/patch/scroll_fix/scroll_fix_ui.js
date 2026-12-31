/* Antigravity App 2.43.x Streaming Chat Switch Scroll-Jump Fix (Standalone Removable Patch) */
(function (root) {
    'use strict';

    const BOTTOM_TOLERANCE_PX = 72;
    const MAX_TRACKED_CHATS = 250;
    const SCROLL_SAVE_ACTION = 'conversation/setConversationScrollPosition';

    function findReactFiber(el) {
        if (!el || typeof el !== 'object') return null;
        const keys = Object.keys(el);
        for (let i = 0; i < keys.length; i++) {
            const k = keys[i];
            if (k.startsWith('__reactFiber$') || k.startsWith('__reactInternalInstance$')) {
                return el[k];
            }
        }
        return null;
    }

    function findReduxStoreFromElement(el) {
        let fiber = findReactFiber(el);
        let hops = 0;
        while (fiber && hops < 160) {
            hops++;
            const mp = fiber.memoizedProps;
            if (mp && typeof mp === 'object') {
                const s = (mp.value && mp.value.store) || mp.store;
                if (s && typeof s.dispatch === 'function' && typeof s.getState === 'function') {
                    return s;
                }
            }
            fiber = fiber.return;
        }
        return null;
    }

    function isViewportFollowingBottom(vp) {
        if (!vp) return false;
        const anchor = String(vp.style && vp.style.overflowAnchor || '').toLowerCase();
        if (anchor === 'none') return true;
        const sh = Number(vp.scrollHeight || 0);
        const st = Number(vp.scrollTop || 0);
        const ch = Number(vp.clientHeight || 0);
        if (sh <= ch + 4) return true;
        const dist = sh - st - ch;
        if (anchor === 'auto') {
            return dist <= 24;
        }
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
            if (!cid) return;
            if (wasFollowingByCid.has(cid)) wasFollowingByCid.delete(cid);
            wasFollowingByCid.set(cid, Boolean(val));
            if (wasFollowingByCid.size > MAX_TRACKED_CHATS) {
                const firstKey = wasFollowingByCid.keys().next().value;
                if (firstKey !== undefined) wasFollowingByCid.delete(firstKey);
            }
        };

        let activeCid = '';
        let activeVp = null;
        let vpAttrObs = null;
        let vpScrollHandler = null;
        let patchedStore = null;

        const syncCurrentViewport = () => {
            if (!activeCid || !activeVp) return;
            setFollowing(activeCid, isViewportFollowingBottom(activeVp));
        };

        const patchReduxStore = (store) => {
            if (!store || store.__agyScrollFixDispatchWrapped || typeof store.dispatch !== 'function') return;
            const origDispatch = store.dispatch.bind(store);
            store.__agyScrollFixDispatchWrapped = true;
            store.dispatch = function agyScrollFixDispatch(action) {
                try {
                    if (action && action.type === SCROLL_SAVE_ACTION && action.payload && typeof action.payload === 'object') {
                        syncCurrentViewport();
                        const payload = action.payload;
                        const cid = String(payload.cascadeId || payload.conversationId || payload.id || activeCid || '').trim();
                        if (cid && wasFollowingByCid.get(cid) === true && payload.wasFollowingBottomAtIdle === false) {
                            const fixedAction = Object.assign({}, action, {
                                payload: Object.assign({}, payload, {
                                    wasFollowingBottomAtIdle: true,
                                    firstStepIndex: Number.MAX_SAFE_INTEGER,
                                }),
                            });
                            return origDispatch(fixedAction);
                        }
                    }
                } catch (_) {}
                return origDispatch(action);
            };
            patchedStore = store;
        };

        const triggerDomReattachFallback = (cid, vp) => {
            if (!cid || !vp || wasFollowingByCid.get(cid) !== true) return;
            const runCheck = () => {
                try {
                    if (!vp.isConnected || activeVp !== vp) return;
                    if (wasFollowingByCid.get(cid) !== true) return;
                    if (hasActiveSearchJumpAnimation(doc)) return;
                    const anchor = String(vp.style && vp.style.overflowAnchor || '').toLowerCase();
                    const dist = Number(vp.scrollHeight || 0) - Number(vp.scrollTop || 0) - Number(vp.clientHeight || 0);
                    if (anchor === 'auto' && dist > BOTTOM_TOLERANCE_PX) {
                        const btn = doc.querySelector('[data-autoscroll-overlay-host] button.agy-scroll-bottom.bottom-4, button.agy-scroll-bottom');
                        if (btn && typeof btn.click === 'function') {
                            btn.click();
                        }
                    }
                } catch (_) {}
            };
            if (typeof win.requestAnimationFrame === 'function') {
                win.requestAnimationFrame(() => win.requestAnimationFrame(runCheck));
            } else {
                setTimeout(runCheck, 40);
            }
        };

        const detachViewport = () => {
            syncCurrentViewport();
            if (vpAttrObs) {
                try { vpAttrObs.disconnect(); } catch (_) {}
                vpAttrObs = null;
            }
            if (activeVp && vpScrollHandler && typeof activeVp.removeEventListener === 'function') {
                try { activeVp.removeEventListener('scroll', vpScrollHandler); } catch (_) {}
            }
            vpScrollHandler = null;
            activeVp = null;
        };

        const bindActiveConversation = () => {
            try {
                const view = doc.querySelector('[data-testid="conversation-view"]');
                if (!view) {
                    if (activeVp) detachViewport();
                    return;
                }
                const cid = String(view.getAttribute('data-cascade-id') || view.dataset?.cascadeId || '').trim();
                if (!patchedStore) {
                    const st = findReduxStoreFromElement(view);
                    if (st) patchReduxStore(st);
                }
                const vp = view.querySelector('[data-testid="autoscroll-viewport"]');
                if (!vp) return;
                if (vp === activeVp && cid === activeCid) {
                    syncCurrentViewport();
                    return;
                }
                const prevFollowing = cid ? wasFollowingByCid.get(cid) : undefined;
                detachViewport();
                activeCid = cid;
                activeVp = vp;
                if (typeof win.MutationObserver === 'function') {
                    vpAttrObs = new win.MutationObserver(syncCurrentViewport);
                    vpAttrObs.observe(vp, { attributes: true, attributeFilter: ['style'] });
                }
                vpScrollHandler = () => syncCurrentViewport();
                if (typeof vp.addEventListener === 'function') {
                    vp.addEventListener('scroll', vpScrollHandler, { passive: true });
                }
                if (prevFollowing === true) {
                    // Keep tracked following intent until native mount finishes; fallback clicks scroll-bottom if Redux changed.
                    triggerDomReattachFallback(cid, vp);
                } else {
                    syncCurrentViewport();
                }
            } catch (_) {}
        };

        let domTimer = null;
        let rootObs = null;
        if (typeof win.MutationObserver === 'function' && (doc.body || doc.documentElement)) {
            rootObs = new win.MutationObserver(() => {
                if (domTimer) return;
                domTimer = setTimeout(() => {
                    domTimer = null;
                    bindActiveConversation();
                }, 60);
            });
            rootObs.observe(doc.body || doc.documentElement, { childList: true, subtree: true });
        }
        bindActiveConversation();

        const api = {
            wasFollowingByCid,
            bindActiveConversation,
            patchReduxStore,
            isViewportFollowingBottom,
            dispose: () => {
                if (domTimer) { clearTimeout(domTimer); domTimer = null; }
                if (rootObs) { try { rootObs.disconnect(); } catch (_) {} rootObs = null; }
                detachViewport();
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
