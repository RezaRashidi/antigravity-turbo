// Antigravity Multi-Account UI: Target Detection and Cascade Identification
(function initMountModule() {
    if (typeof window !== 'undefined') {
        if (window.__antigravityMountInit) return;
        window.__antigravityMountInit = true;
    }
    try {
        if (typeof window !== 'undefined') {
            const envKey = 'jetski.developer.featureEnvironmentOverride';
            try { window.localStorage.removeItem(envKey); } catch (_) {}

            const k = 'jetski.developer.customFlagOverrides';
            let f = {};
            try { f = JSON.parse(window.localStorage.getItem(k) || '{}'); } catch (_) {}
            for (const fk of ['enable-conversation-forking', 'enable-fork-in-new-worktree', 'enable-fork-at-historical-step']) {
                if (!(fk in f)) f[fk] = true;
            }
            delete f['enable-aux-pane-redesign'];
            delete f['enable-thought-editing'];
            delete f['enable-thought-steering-from-selection'];
            delete f['enable-battle-mode'];
            delete f['enable-battle-contrib-variants'];
            delete f['enable-battle-mode-custom-agents'];
            delete f['jetski-autonomous-mode'];
            delete f['labs-autonomous-mode'];
            try { window.localStorage.setItem(k, JSON.stringify(f)); } catch (_) {}
        }
    } catch (_) {}
    window.__antigravityDetectCascadeId = function(targetEl) {
        try {
            const ref = targetEl || document.getElementById('antigravity-account-pill') || document.querySelector('[data-testid="model-selector-trigger"]');
            const cv = ref?.closest?.('[data-testid="conversation-view"]') ||
                document.querySelector('[data-testid="conversation-view"]:not([hidden])') ||
                document.querySelector('[data-testid="conversation-view"]');
            const cvId = cv?.getAttribute?.('data-cascade-id');

            const sel = document.querySelector(
                '[data-testid*="conversation-row"][data-selected="true"], ' +
                '[data-testid="conversation-row-sidebar"][data-selected="true"], ' +
                '[data-testid="conversation-row-chat-icon"][data-selected="true"], ' +
                '[data-testid="conversation-row-draft"][data-selected="true"], ' +
                '[data-testid="conversation-row-tab"][data-selected="true"], ' +
                '[data-testid="conversation-row-sidebar"].bg-sidebar-secondary, ' +
                '[data-testid="conversation-row-chat-icon"].bg-sidebar-secondary, ' +
                '[data-testid="conversation-row-draft"].bg-sidebar-secondary'
            );
            const selId = sel?.getAttribute?.('data-cascade-id') || sel?.closest?.('[data-cascade-id]')?.getAttribute?.('data-cascade-id');

            if (cvId && cvId !== 'conversation' && cvId !== 'default' && cvId.length >= 8) {
                if (cv?.dataset?.agyDraftId) delete cv.dataset.agyDraftId;
                if (cv?.dataset?.agySessionId) delete cv.dataset.agySessionId;
                return cvId;
            }

            if (selId && selId !== 'conversation' && selId !== 'default' && selId.length >= 8) {
                if (cv?.dataset?.agyDraftId) delete cv.dataset.agyDraftId;
                if (cv?.dataset?.agySessionId) delete cv.dataset.agySessionId;
                return selId;
            }

            const pm = (window.location.pathname + window.location.hash).match(/([a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12})/i) ||
                       (window.location.pathname + window.location.hash).match(/[a-f0-9-]{16,}/i);
            if (pm) {
                if (cv?.dataset?.agyDraftId) delete cv.dataset.agyDraftId;
                if (cv?.dataset?.agySessionId) delete cv.dataset.agySessionId;
                return pm[1] || pm[0];
            }

            if (cv) {
                if (!cv.dataset.agyDraftId) cv.dataset.agyDraftId = 'draft_' + Math.random().toString(36).slice(2, 10);
                return cv.dataset.agyDraftId;
            }
        } catch (_) {}
        return 'default';
    };

    function isCompactMobileViewport() {
        return typeof window !== 'undefined' && (window.innerWidth || 1024) <= 640;
    }

    function ensureMobileComposerStrip(refEl) {
        if (!isCompactMobileViewport() || !refEl || typeof refEl.closest !== 'function') return null;
        const outer = refEl.closest('.surface-composer');
        if (!outer || !outer.parentElement) return null;
        let strip = outer.parentElement.querySelector(':scope > #agy-mobile-composer-strip');
        if (!strip) {
            strip = document.getElementById('agy-mobile-composer-strip');
            if (!strip) {
                strip = document.createElement('div');
                strip.id = 'agy-mobile-composer-strip';
                strip.className = 'agy-mobile-composer-strip';
            }
            outer.parentElement.insertBefore(strip, outer);
        }
        return strip;
    }
    window.__antigravityEnsureMobileStrip = ensureMobileComposerStrip;

    window.__antigravityFindTarget = function() {
        try {
            const triggers = document.querySelectorAll('[data-testid="model-selector-trigger"]');
            if (triggers.length > 0) {
                let trigger = null;
                for (let i = 0; i < triggers.length; i++) {
                    const tr = triggers[i];
                    if (tr.closest('[data-testid="conversation-view"]')) {
                        trigger = tr;
                        break;
                    }
                }
                if (!trigger) trigger = triggers[triggers.length - 1];
                if (trigger) {
                    const mobileStrip = ensureMobileComposerStrip(trigger);
                    if (mobileStrip) {
                        return { target: mobileStrip, insertAfter: null, floating: false, mobileStrip: true };
                    }
                    const oldStrip = document.getElementById('agy-mobile-composer-strip');
                    if (oldStrip && !isCompactMobileViewport()) {
                        try { oldStrip.remove(); } catch (_) {}
                    }
                    const parent = trigger.parentElement?.closest('.flex.items-center') || trigger.parentElement;
                    if (parent && parent !== trigger) {
                        let ref = trigger;
                        while (ref && ref.parentElement && ref.parentElement !== parent) ref = ref.parentElement;
                        return { target: parent, insertAfter: ref, floating: false };
                    }
                }
            }
            const tb = document.querySelector('[data-testid="conversation-view"] [data-testid="input-box-bottom-toolbar"], [data-testid="input-box-bottom-toolbar"]');
            if (tb) {
                const row = tb.querySelector('.flex.items-center') || tb;
                return { target: row, insertAfter: row.firstElementChild, floating: false };
            }
            const ft = document.querySelector('[data-testid="conversation-view"] [class*="input-footer"], [class*="input-footer"]');
            if (ft) {
                const row = ft.querySelector('.flex.items-center') || ft;
                return { target: row, floating: false };
            }
            const sb = document.querySelector('.items-container.right-items, .part.statusbar .right-items, [id="workbench.parts.statusbar"] .right-items, .part.statusbar');
            if (sb) return { target: sb, insertAfter: sb.firstElementChild, floating: false };
        } catch (_) {}
        return null;
    };

    let footerHidden = false;
    let footerMo = null;
    let footerMoTimer = null;
    function disconnectFooterMo() {
        if (footerMoTimer) { clearTimeout(footerMoTimer); footerMoTimer = null; }
        if (footerMo) { footerMo.disconnect(); footerMo = null; }
    }
    function hideDevFooter() {
        if (footerHidden) return;
        try {
            const btns = document.querySelectorAll('button[title="Reset State"], button[title*="Reset"]');
            if (!btns.length) return;
            for (const btn of btns) {
                const bar = btn.closest('.shrink-0') || btn.closest('[data-screenshot-volatile]') || btn.closest('.border-t') || btn.parentElement;
                if (bar) {
                    bar.classList?.add('agy-hidden-dev-footer');
                    bar.style.setProperty('display', 'none', 'important');
                    bar.style.setProperty('height', '0px', 'important');
                    bar.style.setProperty('visibility', 'hidden', 'important');
                    footerHidden = true;
                    disconnectFooterMo();
                }
            }
        } catch (_) {}
    }
    window.__antigravityHideDevFooter = hideDevFooter;
    hideDevFooter();

    function toResetDateMs(rt) {
        if (!rt) return 0;
        if (typeof rt === 'string' || typeof rt === 'number') {
            const ms = new Date(rt).getTime();
            return Number.isFinite(ms) ? ms : 0;
        }
        if (typeof rt === 'object' && rt.seconds !== undefined) {
            return Number(rt.seconds) * 1000 + Math.round(Number(rt.nanos || 0) / 1e6);
        }
        return 0;
    }

    function isConfigExhausted(cfg) {
        const qi = cfg?.quotaInfo;
        if (!qi) return false;
        const resetMs = toResetDateMs(qi.resetTime);
        if (typeof qi.remainingFraction === 'number') {
            if (qi.remainingFraction > 0) return false;
            return !resetMs || resetMs > Date.now();
        }
        return resetMs > Date.now();
    }

    function pickMinBucket(list) {
        if (!Array.isArray(list) || !list.length) return null;
        let best = null;
        let bestFrac = Infinity;
        for (const b of list) {
            if (!b) continue;
            const f = typeof b.fraction === 'number' ? b.fraction : (typeof b.percent === 'number' ? b.percent / 100 : null);
            if (typeof f === 'number' && Number.isFinite(f)) {
                if (f < bestFrac) {
                    bestFrac = f;
                    best = b;
                }
            } else if (!best) {
                best = b;
            }
        }
        return best;
    }

    function findMatchingAccountBucket(cfg, quotas) {
        if (!Array.isArray(quotas) || !quotas.length) return null;
        const label = String(cfg?.label || '').toLowerCase();
        if (/claude|opus|sonnet|haiku/.test(label)) {
            const explicit = quotas.filter(b => b && (b.family === 'claude' || /claude/i.test(b.label || '')));
            return pickMinBucket(explicit);
        }
        if (/flash|lite|hydrogen/.test(label)) {
            const explicit = quotas.filter(b => b && /flash|hydrogen/i.test(b.label || ''));
            return pickMinBucket(explicit.length ? explicit : quotas.filter(b => b && b.family === 'gemini'));
        }
        if (/gemini|pro|neon|carbon|argon|ultra/.test(label)) {
            const explicit = quotas.filter(b => b && /pro|neon|carbon|argon/i.test(b.label || ''));
            return pickMinBucket(explicit.length ? explicit : quotas.filter(b => b && b.family === 'gemini'));
        }
        if (/gpt|codex|openai|oss|astra|luna|terra|sol|o1|o3|o4/.test(label)) {
            return pickMinBucket(quotas.filter(b => b && (b.family === 'codex_5h' || b.family === 'codex_7d' || /codex|5-hour|24-hour|weekly|gpt|openai|oss/i.test(b.label || ''))));
        }
        return null;
    }

    function toProtoTimestamp(raw) {
        if (!raw) return undefined;
        if (typeof raw === 'object' && raw.seconds !== undefined) return raw;
        const ms = new Date(raw).getTime();
        if (!Number.isFinite(ms) || ms <= Date.now()) return undefined;
        const sec = Math.floor(ms / 1000);
        const nanos = (ms % 1000) * 1000000;
        return { seconds: typeof BigInt === 'function' ? BigInt(sec) : sec, nanos };
    }

    function resolveAccountProvider(acc) {
        if (!acc || typeof acc !== 'object') return '';
        if (acc.provider) return acc.provider;
        const em = String(acc.email || '');
        if (em.startsWith('codex-')) return 'codex_oauth';
        if (em.startsWith('gemini-key-')) return 'gemini_api_key';
        if (em.startsWith('custom-')) return 'custom_endpoint';
        if (em.startsWith('openai-key-')) return 'openai_api_key';
        return 'google_oauth';
    }

    function filterRecommendedConfigs(configs) {
        if (!Array.isArray(configs) || !configs.length) return configs;
        if (!configs.some((c) => c && c.recommended === true)) return configs;
        const kept = configs.filter((c) => c && c.recommended !== false);
        return kept.length > 0 ? kept : configs;
    }

    function filterVisibleConfigsForAccount(configs, activeAcc) {
        const base = filterRecommendedConfigs(configs);
        if (!Array.isArray(base) || !base.length || !activeAcc) return base;
        if (resolveAccountProvider(activeAcc) !== 'codex_oauth') return base;
        const avail = Array.isArray(activeAcc.available_models)
            ? activeAcc.available_models.filter((id) => id && !/^gpt-5\.[0-3](-|$)/i.test(id) && !/^gpt-5-codex/i.test(id))
            : [];
        if (!avail.length) return base;
        const normKey = (v) => String(v || '')
            .trim()
            .toLowerCase()
            .replace(/^models\//, '')
            .replace(/\s*\((low|medium|high|extra high|xhigh|max)\)\s*$/i, '')
            .replace(/-(low|medium|high|xhigh|max)$/i, '')
            .replace(/[^a-z0-9]/g, '');
        const availSet = new Set(avail.map(normKey).filter(Boolean));
        if (!availSet.size) return base;
        const matched = base.filter((c) => {
            if (!c || typeof c !== 'object') return false;
            const alias = c.modelOrAlias?.model || c.modelOrAlias?.choice?.value || c.model || '';
            return availSet.has(normKey(alias)) || availSet.has(normKey(c.label));
        });
        return matched.length > 0 ? matched : base;
    }

    function reconcileModelConfigsQuota(configs, activeAcc, quotaSummaryGroups) {
        const scopedConfigs = filterVisibleConfigsForAccount(configs, activeAcc);
        if (!Array.isArray(scopedConfigs) || !scopedConfigs.length) return scopedConfigs;
        const acc = activeAcc && typeof activeAcc === 'object' ? activeAcc : null;
        const quotas = Array.isArray(acc?.quotas) ? acc.quotas : [];
        const hasExhaustedBucket = quotas.some(b => {
            const frac = typeof b?.fraction === 'number' ? b.fraction : (typeof b?.percent === 'number' ? b.percent / 100 : 1);
            return frac <= 0;
        });
        const accIsHealthy = acc && acc.license_status !== 'exhausted' && acc.license_status !== 'verify_required'
            && acc.license_status !== 'auth_failed' && acc.license_status !== 'no_license';

        const flatSummaryBuckets = [];
        if (Array.isArray(quotaSummaryGroups)) {
            for (const grp of quotaSummaryGroups) {
                for (const b of (grp?.buckets || [])) {
                    if (b) flatSummaryBuckets.push({ ...b, groupName: grp.displayName || '' });
                }
            }
        }

        let changed = scopedConfigs !== configs;
        const nextConfigs = scopedConfigs.map((cfg) => {
            if (!cfg || typeof cfg !== 'object') return cfg;
            const labelLower = String(cfg.label || '').toLowerCase();
            let targetFrac = null;
            let targetReset = undefined;

            // 1. Prefer direct account quotas synced by router for switched account
            const matchedBucket = findMatchingAccountBucket(cfg, quotas);
            if (matchedBucket) {
                const f = typeof matchedBucket.fraction === 'number'
                    ? matchedBucket.fraction
                    : (typeof matchedBucket.percent === 'number' ? matchedBucket.percent / 100 : null);
                if (typeof f === 'number' && Number.isFinite(f)) {
                    targetFrac = Math.max(0, Math.min(1, f));
                    if (targetFrac <= 0 || String(matchedBucket.family || '').startsWith('codex_')) {
                        targetReset = toProtoTimestamp(matchedBucket.reset_time || matchedBucket.resetTime) || cfg.quotaInfo?.resetTime;
                    }
                }
            }

            // 2. Fallback to live retrieveUserQuotaSummary response buckets if family matches
            if (targetFrac === null && flatSummaryBuckets.length > 0) {
                const sb = flatSummaryBuckets.find(b => {
                    const txt = `${b.bucketId || ''} ${b.displayName || ''} ${b.groupName || ''}`.toLowerCase();
                    if (/gpt|codex|openai|oss|astra|luna|terra|sol|o1|o3|o4/.test(labelLower)) return /codex|5-hour|24-hour|weekly|gpt|openai/.test(txt);
                    if (/claude|opus|sonnet|haiku/.test(labelLower)) return /claude/.test(txt);
                    if (/flash|hydrogen|lite/.test(labelLower)) return /flash|gemini|byok|api key/.test(txt);
                    if (/gemini|pro|neon|carbon|argon|omni/.test(labelLower)) return /gemini|pro|byok|api key/.test(txt);
                    return false;
                });
                if (sb && sb.remaining?.case === 'remainingFraction' && typeof sb.remaining.value === 'number') {
                    targetFrac = Math.max(0, Math.min(1, sb.remaining.value));
                    if (targetFrac <= 0 || /gpt|codex|openai|oss|astra|luna|terra|sol|o1|o3|o4/.test(labelLower)) targetReset = toProtoTimestamp(sb.resetTime) || cfg.quotaInfo?.resetTime;
                }
            }

            const isGeminiByokAcc = Boolean(acc?.provider === 'gemini_api_key' || String(acc?.email || '').startsWith('gemini-key-'));
            const isByokCooldown = Boolean(
                isGeminiByokAcc
                && (
                    (acc.rate_limit_error && (!acc.rate_limit_error.expiresAtMs || acc.rate_limit_error.expiresAtMs > Date.now()))
                    || (acc.unhealthy_until && Date.parse(acc.unhealthy_until) > Date.now())
                )
            );
            if (targetFrac === null && isByokCooldown) {
                targetFrac = 0;
                targetReset = toProtoTimestamp(acc.rate_limit_error?.resetTime || acc.unhealthy_until) || cfg.quotaInfo?.resetTime;
            } else if (targetFrac === null && isGeminiByokAcc && accIsHealthy) {
                targetFrac = 1;
                targetReset = undefined;
            }

            // 3. If switching to an account whose status is healthy with no exhausted buckets, clear stale 0% exhaustion from previous account
            if (targetFrac === null && accIsHealthy && !hasExhaustedBucket && !isByokCooldown && isConfigExhausted(cfg)) {
                targetFrac = 1;
                targetReset = undefined;
            }

            if (targetFrac === null) return cfg;

            const curFrac = cfg.quotaInfo?.remainingFraction;
            const hasResetTime = Boolean(cfg.quotaInfo?.resetTime);
            const exhaustedBefore = isConfigExhausted(cfg);
            if (curFrac === targetFrac && ((targetFrac > 0 && !exhaustedBefore && (!hasResetTime || Boolean(targetReset))) || targetFrac <= 0)) {
                return cfg;
            }

            changed = true;
            const nextQi = { ...(cfg.quotaInfo || {}), remainingFraction: targetFrac };
            if (targetReset) {
                nextQi.resetTime = targetReset;
            } else if (targetFrac > 0) {
                delete nextQi.resetTime;
            }
            return { ...cfg, quotaInfo: nextQi };
        });

        return changed ? nextConfigs : configs;
    }

    let isReconcilingStore = false;
    function syncStoreWithActiveAccount(storeObj, overrideAcc, summaryGroups) {
        try {
            const st = storeObj || window.__antigravityStore;
            const acc = overrideAcc || window.__antigravityActiveAccount || window.__antigravityLastSwitchDetail?.account || null;
            if (!st || typeof st.getState !== 'function' || typeof st.dispatch !== 'function' || !acc) return false;
            const userStatus = st.getState()?.userStatus;
            const rawConfigs = userStatus?.cascadeModelConfigData?.clientModelConfigs;
            if (!Array.isArray(rawConfigs) || !rawConfigs.length) return false;
            const nextConfigs = reconcileModelConfigsQuota(rawConfigs, acc, summaryGroups || null);
            window.__antigravityAvailableConfigs = nextConfigs;
            if (nextConfigs === rawConfigs) return false;
            isReconcilingStore = true;
            try {
                st.dispatch({
                    type: 'userStatus/setUserStatus',
                    payload: {
                        ...userStatus,
                        cascadeModelConfigData: {
                            ...userStatus.cascadeModelConfigData,
                            clientModelConfigs: nextConfigs,
                        },
                    },
                });
            } finally {
                isReconcilingStore = false;
            }
            return true;
        } catch (_) {
            isReconcilingStore = false;
            return false;
        }
    }

    let isDismissingPlanNux = false;
    function dismissPlanChangeNuxNow(storeObj) {
        if (!storeObj || typeof storeObj.dispatch !== 'function' || isDismissingPlanNux) return;
        isDismissingPlanNux = true;
        try {
            storeObj.dispatch({ type: 'userStatus/dismissPlanChangeNux' });
        } catch (_) {
        } finally {
            isDismissingPlanNux = false;
        }
    }

    function ensureUserStatusQuotaGuard(storeObj) {
        if (!storeObj || typeof storeObj.subscribe !== 'function') return;
        if (!storeObj._agyNuxDispatchWrapped && typeof storeObj.dispatch === 'function') {
            storeObj._agyNuxDispatchWrapped = true;
            const origDispatch = storeObj.dispatch.bind(storeObj);
            storeObj.dispatch = function(action) {
                const res = origDispatch(action);
                if (action && action.type === 'userStatus/setUserStatus' && !isDismissingPlanNux) {
                    isDismissingPlanNux = true;
                    try {
                        origDispatch({ type: 'userStatus/dismissPlanChangeNux' });
                    } catch (_) {
                    } finally {
                        isDismissingPlanNux = false;
                    }
                }
                return res;
            };
            dismissPlanChangeNuxNow(storeObj);
        }
        if (storeObj._agyQuotaGuardAttached) return;
        storeObj._agyQuotaGuardAttached = true;
        let lastConfigsRef = null;
        storeObj.subscribe(() => {
            if (isReconcilingStore) return;
            const curConfigs = storeObj.getState?.()?.userStatus?.cascadeModelConfigData?.clientModelConfigs || null;
            if (!curConfigs || curConfigs === lastConfigsRef) return;
            lastConfigsRef = curConfigs;
            const acc = window.__antigravityActiveAccount || window.__antigravityLastSwitchDetail?.account || null;
            if (!acc) return;
            syncStoreWithActiveAccount(storeObj, acc, null);
            lastConfigsRef = storeObj.getState?.()?.userStatus?.cascadeModelConfigData?.clientModelConfigs || curConfigs;
        });
    }

    function discoverReactStore() {
        try {
            if (window.__antigravityStore) return window.__antigravityStore;
            const root = document.getElementById('root') || document.body?.firstElementChild;
            if (!root) return null;
            const keys = Object.keys(root);
            const fiberKey = keys.find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactContainer$') || k.startsWith('__reactInternalInstance$'))
                || (root.firstElementChild && Object.keys(root.firstElementChild).find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactContainer$') || k.startsWith('__reactInternalInstance$')));
            if (!fiberKey) return null;
            const startNode = root[fiberKey] || (root.firstElementChild && root.firstElementChild[fiberKey]);
            if (!startNode) return null;
            const queue = [startNode.current || startNode];
            let visited = 0;
            while (queue.length > 0 && visited < 12000) {
                const node = queue.shift();
                visited++;
                if (!node) continue;
                const st = node.memoizedProps?.store?.dispatch ? node.memoizedProps.store : (node.stateNode?.store?.dispatch ? node.stateNode.store : null);
                if (st) {
                    window.__antigravityStore = st;
                    ensureUserStatusQuotaGuard(st);
                    return st;
                }
                if (node.child) queue.push(node.child);
                if (node.sibling) queue.push(node.sibling);
            }
        } catch (_) {}
        return null;
    }

    window.__antigravitySyncQuotaToStore = (acc) => {
        if (acc && acc.email && acc.email !== 'Account') window.__antigravityActiveAccount = acc;
        const st = window.__antigravityStore || discoverReactStore();
        if (st) {
            ensureUserStatusQuotaGuard(st);
            return syncStoreWithActiveAccount(st, acc || window.__antigravityActiveAccount, null);
        }
        return false;
    };

    window.__antigravityReconcileQuota = reconcileModelConfigsQuota;
    window.__antigravityEnsureQuotaGuard = ensureUserStatusQuotaGuard;

    let activeRefreshSeq = 0;
    let activeRefreshStartTs = 0;
    let lastSwitchDetail = null;

    function triggerDynamicModelRefresh(switchDetail) {
        const now = Date.now();
        if (switchDetail && typeof switchDetail === 'object' && switchDetail.email) {
            lastSwitchDetail = switchDetail;
            window.__antigravityLastSwitchDetail = switchDetail;
            if (switchDetail.account) window.__antigravityActiveAccount = switchDetail.account;
        } else if (window.__antigravityActiveRefreshPromise && (now - activeRefreshStartTs < 150)) {
            return window.__antigravityActiveRefreshPromise;
        }
        const effDetail = (switchDetail && switchDetail.email) ? switchDetail : (lastSwitchDetail || window.__antigravityLastSwitchDetail || null);
        const seq = ++activeRefreshSeq;
        activeRefreshStartTs = now;

        const p = (async () => {
            if (typeof window.__customModelsRefreshChatSelector === 'function') {
                try { await window.__customModelsRefreshChatSelector(); } catch (_) {}
            }
            const getCsrfToken = () => String(window.__APP_CONFIG__?.csrfToken || window.__CODEIUM_CSRF__ || '').trim();
            const csrfToken = getCsrfToken();
            if (csrfToken && !effDetail?.lsRefreshInFlight) {
                try {
                    await fetch('/exa.language_server_pb.LanguageServerService/GetAvailableModels', {
                        method: 'POST',
                        headers: {
                            'Content-Type': 'application/json',
                            'Connect-Protocol-Version': '1',
                            'x-codeium-csrf-token': csrfToken,
                        },
                        body: JSON.stringify({ forceRefresh: true }),
                    });
                } catch (_) {}
            }

            try {
                let store = window.__antigravityStore || null;
                let client = window.__antigravityClient || null;
                let cloudCodeService = window.__antigravityCloudCodeService || null;
                if (!store || typeof store.dispatch !== 'function' || !client) {
                    const root = document.getElementById('root') || document.body?.firstElementChild;
                    if (!root) return;
                    const keys = Object.keys(root);
                    const fiberKey = keys.find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactContainer$') || k.startsWith('__reactInternalInstance$'))
                        || (root.firstElementChild && Object.keys(root.firstElementChild).find(k => k.startsWith('__reactFiber$') || k.startsWith('__reactContainer$') || k.startsWith('__reactInternalInstance$')));
                    if (!fiberKey) return;
                    const startNode = root[fiberKey] || (root.firstElementChild && root.firstElementChild[fiberKey]);
                    if (!startNode) return;
                    const rootNode = startNode.current || startNode;

                    const queue = [rootNode];
                    let visited = 0;
                    while (queue.length > 0 && visited < 12000) {
                        const node = queue.shift();
                        visited++;
                        if (!node) continue;
                        if (!store) {
                            if (node.memoizedProps?.store?.dispatch) store = node.memoizedProps.store;
                            else if (node.stateNode?.store?.dispatch) store = node.stateNode.store;
                        }
                        if (!client) {
                            if (node.memoizedProps?.value && typeof node.memoizedProps.value.getUserStatus === 'function') {
                                client = node.memoizedProps.value;
                            } else if (node.memoizedProps?.client && typeof node.memoizedProps.client.getUserStatus === 'function') {
                                client = node.memoizedProps.client;
                            }
                        }
                        if (!cloudCodeService) {
                            const candidates = [
                                node.memoizedProps?.value,
                                node.memoizedProps?.value?.core?.cloudCodeService,
                                node.memoizedProps?.core?.cloudCodeService,
                                node.memoizedProps?.cloudCodeService,
                            ];
                            for (const cand of candidates) {
                                if (cand && typeof cand.getAvailableModels === 'function' && typeof cand.loadCodeAssist === 'function') {
                                    cloudCodeService = cand;
                                    break;
                                }
                            }
                        }
                        if (store && client && cloudCodeService) break;
                        if (node.child) queue.push(node.child);
                        if (node.sibling) queue.push(node.sibling);
                    }
                }

                if (store) {
                    window.__antigravityStore = store;
                    window.__antigravityClient = client;
                    if (cloudCodeService) window.__antigravityCloudCodeService = cloudCodeService;
                    ensureUserStatusQuotaGuard(store);
                    try { store.dispatch({ type: 'modelQuotaApi/resetApiState' }); } catch (_) {}

                    let quotaSummaryGroups = null;
                    let activeAcc = effDetail?.account || window.__antigravityActiveAccount || null;
                    const routerHost = window.__AGY_ROUTER_HOST__ || (typeof localStorage !== 'undefined' && localStorage.getItem('agy_router_host')) || 'http://127.0.0.1:41999';

                    // Do NOT block model-list UI behind retrieveUserQuotaSummary; refresh quota async and sync store upon arrival.
                    if (client && typeof client.retrieveUserQuotaSummary === 'function') {
                        void Promise.race([
                            client.retrieveUserQuotaSummary({ forceRefresh: true }).then((qRes) => {
                                const payload = qRes?.response || qRes;
                                if (Array.isArray(payload?.groups)) {
                                    quotaSummaryGroups = payload.groups;
                                    syncStoreWithActiveAccount(store, activeAcc || window.__antigravityActiveAccount, quotaSummaryGroups);
                                }
                            }),
                            new Promise(r => setTimeout(r, 3500)),
                        ]).catch(() => {});
                    }

                    const rpcTasks = [];
                    if (cloudCodeService && typeof cloudCodeService.getAvailableModels === 'function') {
                        rpcTasks.push(
                            Promise.race([
                                cloudCodeService.getAvailableModels(),
                                new Promise(r => setTimeout(r, 1200)),
                            ]).catch(() => {})
                        );
                    }
                    if (effDetail?.email && (!activeAcc || !Array.isArray(activeAcc.quotas) || !activeAcc.quotas.length)) {
                        const stateHdr = {};
                        const tok = window.__AGY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN || '';
                        if (tok) stateHdr['X-Agy-Session-Token'] = String(tok).trim();
                        rpcTasks.push(
                            Promise.race([
                                fetch(`${routerHost}/api/multi-account/state`, { headers: stateHdr })
                                    .then(r => r.json())
                                    .then(st => {
                                        const found = (st?.accounts || []).find(a => a?.email?.toLowerCase() === String(effDetail.email).toLowerCase());
                                        if (found) activeAcc = found;
                                    }),
                                new Promise(r => setTimeout(r, 600)),
                            ]).catch(() => {})
                        );
                    }

                    if (rpcTasks.length > 0) await Promise.all(rpcTasks);
                    if (seq !== activeRefreshSeq) return;

                    const fetchFreshStatusObj = async () => {
                        let sObj = null;
                        const statusP = (client && typeof client.getUserStatus === 'function')
                            ? Promise.race([client.getUserStatus(), new Promise(r => setTimeout(() => r(null), 1500))]).catch(() => null)
                            : Promise.resolve(null);
                        const cfgP = (client && typeof client.getCascadeModelConfigData === 'function')
                            ? Promise.race([client.getCascadeModelConfigData(), new Promise(r => setTimeout(() => r(null), 1500))]).catch(() => null)
                            : Promise.resolve(null);
                        const [statusRes, cfgData] = await Promise.all([statusP, cfgP]);
                        if (statusRes?.userStatus?.cascadeModelConfigData?.clientModelConfigs) {
                            sObj = statusRes.userStatus;
                        }
                        if (!sObj && typeof store.getState === 'function') {
                            sObj = store.getState()?.userStatus;
                        }
                        const mData = cfgData?.response || cfgData;
                        if (Array.isArray(mData?.clientModelConfigs) && mData.clientModelConfigs.length > 0 && sObj) {
                            sObj = {
                                ...sObj,
                                cascadeModelConfigData: mData,
                            };
                        }
                        return sObj;
                    };

                    let statusObj = await fetchFreshStatusObj();
                    const targetProv = resolveAccountProvider(activeAcc) || 'google_oauth';
                    const matchesExpectedCatalog = (sObj) => {
                        const rawCfgs = sObj?.cascadeModelConfigData?.clientModelConfigs;
                        if (!Array.isArray(rawCfgs) || !rawCfgs.length) return false;
                        const cfgs = filterRecommendedConfigs(rawCfgs);
                        const grpObj = sObj?.cascadeModelConfigData?.groupedModels;
                        const grpCount = grpObj && typeof grpObj === 'object' ? Object.keys(grpObj).length : 0;
                        if (targetProv === 'codex_oauth') {
                            if (!cfgs.some((c) => /gpt-|\bcodex\b/i.test(String(c?.label || '')))) return false;
                            const expectedCodex = (Array.isArray(activeAcc?.available_models) ? activeAcc.available_models : [])
                                .filter((id) => id && !/^gpt-5\.[0-3](-|$)/i.test(id) && !/^gpt-5-codex/i.test(id));
                            if (expectedCodex.length > 0 && expectedCodex.length <= 4) {
                                const hasUnexpectedPlus = !expectedCodex.some((id) => /6\.3|astra/i.test(id))
                                    && cfgs.some((c) => /6\.3|astra/i.test(String(c?.label || '')));
                                if (hasUnexpectedPlus || cfgs.length > 20) return false;
                            } else if (expectedCodex.length >= 6) {
                                if (expectedCodex.some((id) => /astra/i.test(id)) && !cfgs.some((c) => /astra/i.test(String(c?.label || '')))) return false;
                                if (cfgs.length < Math.min(20, expectedCodex.length * 2)) return false;
                            }
                            return grpCount > 0 || cfgs.some((c) => /\((low|medium|high|extra high|xhigh)\)/i.test(String(c?.label || '')));
                        }
                        if (targetProv === 'openai_api_key') {
                            return cfgs.some((c) => /\bgpt-|\bo[134]/i.test(String(c?.label || '')))
                                && !cfgs.some((c) => /gemini-|claude|antigravity/i.test(String(c?.label || '')));
                        }
                        if (targetProv === 'custom_endpoint') {
                            const normC = (v) => String(v || '').trim().toLowerCase().replace(/^models\//, '');
                            const rawDisc = Array.isArray(activeAcc?.discovered_models) ? activeAcc.discovered_models.filter((m) => m && m.id && m.enabled !== false) : [];
                            const expectedSet = new Set();
                            for (const m of rawDisc) {
                                if (m.id) expectedSet.add(normC(m.id));
                                if (m.displayName) expectedSet.add(normC(m.displayName));
                            }
                            if (expectedSet.size === 0 && Array.isArray(activeAcc?.available_models)) {
                                for (const id of activeAcc.available_models) {
                                    if (id) expectedSet.add(normC(id));
                                }
                            }
                            if (expectedSet.size > 0) {
                                return cfgs.some((c) => {
                                    const lbl = normC(c?.label);
                                    const alias = normC(c?.modelOrAlias?.model || c?.model);
                                    return (lbl && expectedSet.has(lbl)) || (alias && expectedSet.has(alias));
                                });
                            }
                            return !cfgs.some((c) => /gemini-4-(?:hydrogen|neon|argon|carbon)|claude-sonnet-4-6/i.test(String(c?.label || '')));
                        }
                        if (targetProv === 'gemini_api_key') {
                            const hasForeign = cfgs.some((c) => /claude|opus|sonnet|\bgpt-|\bcodex\b|antigravity preview/i.test(String(c?.label || '')));
                            if (hasForeign) return false;
                            return cfgs.some((c) => /gemini/i.test(String(c?.label || ''))) && (grpCount > 0 || cfgs.some((c) => /\((low|medium|high|extra high)\)/i.test(String(c?.label || ''))));
                        }
                        return !cfgs.some((c) => /\bgpt-6\b|\bgpt-5\.6|\bastra\b/i.test(String(c?.label || ''))) && cfgs.some((c) => /gemini|claude/i.test(String(c?.label || '')));
                    };
                    const retryDelays = [120, 260, 450, 750];
                    for (let attemptIdx = 0; attemptIdx < retryDelays.length && (!statusObj || !matchesExpectedCatalog(statusObj)); attemptIdx++) {
                        await new Promise(r => setTimeout(r, retryDelays[attemptIdx]));
                        if (seq !== activeRefreshSeq) return;
                        const retryCsrf = getCsrfToken();
                        if (retryCsrf && (attemptIdx > 0 || effDetail?.lsRefreshInFlight)) {
                            try {
                                await Promise.race([
                                    fetch('/exa.language_server_pb.LanguageServerService/GetAvailableModels', {
                                        method: 'POST',
                                        headers: {
                                            'Content-Type': 'application/json',
                                            'Connect-Protocol-Version': '1',
                                            'x-codeium-csrf-token': retryCsrf,
                                        },
                                        body: JSON.stringify({ forceRefresh: true }),
                                    }),
                                    new Promise(r => setTimeout(r, 2000)),
                                ]);
                            } catch (_) {}
                        }
                        if (cloudCodeService && typeof cloudCodeService.getAvailableModels === 'function') {
                            try { await Promise.race([cloudCodeService.getAvailableModels(), new Promise(r => setTimeout(r, 2000))]); } catch (_) {}
                        }
                        if (seq !== activeRefreshSeq) return;
                        const retried = await fetchFreshStatusObj();
                        if (retried) statusObj = retried;
                    }
                    if (seq !== activeRefreshSeq) return;

                    if (statusObj && statusObj.cascadeModelConfigData) {
                        const rawConfigs = Array.isArray(statusObj.cascadeModelConfigData.clientModelConfigs)
                            ? statusObj.cascadeModelConfigData.clientModelConfigs
                            : [];
                        const nextConfigs = (effDetail || quotaSummaryGroups || activeAcc || window.__antigravityActiveAccount)
                            ? reconcileModelConfigsQuota(rawConfigs, activeAcc || window.__antigravityActiveAccount, quotaSummaryGroups)
                            : rawConfigs;
                        window.__antigravityAvailableConfigs = nextConfigs;
                        const nextStatus = nextConfigs !== rawConfigs
                            ? {
                                ...statusObj,
                                cascadeModelConfigData: {
                                    ...statusObj.cascadeModelConfigData,
                                    clientModelConfigs: nextConfigs,
                                },
                            }
                            : { ...statusObj };
                        isReconcilingStore = true;
                        try {
                            store.dispatch({ type: 'userStatus/setUserStatus', payload: nextStatus });
                            dismissPlanChangeNuxNow(store);
                        } finally {
                            isReconcilingStore = false;
                        }
                        await new Promise(r => setTimeout(r, 60));
                    }
                }
            } catch (err) {
                console.warn('[MultiAccount] Dynamic model refresh error:', err);
            }
        })();
        window.__antigravityActiveRefreshPromise = p;
        return p.finally(() => {
            if (activeRefreshSeq === seq && window.__antigravityActiveRefreshPromise === p) {
                window.__antigravityActiveRefreshPromise = null;
            }
        });
    }

    window.__antigravityGetSelectedModel = function() {
        try {
            const triggers = document.querySelectorAll('[data-testid="model-selector-trigger"]');
            if (!triggers.length) return null;
            let trigger = null;
            for (let i = 0; i < triggers.length; i++) {
                if (triggers[i].closest('[data-testid="conversation-view"]')) {
                    trigger = triggers[i];
                    break;
                }
            }
            if (!trigger) trigger = triggers[triggers.length - 1];
            if (!trigger) return null;
            const text = (trigger.textContent || '').replace(/[▾▲▼◂▸◀▶]/g, '').replace(/\s+/g, ' ').trim();
            return text || null;
        } catch (_) {
            return null;
        }
    };

    window.__antigravitySelectModel = async function(targetModelName, availableConfigs) {
        try {
            const triggers = document.querySelectorAll('[data-testid="model-selector-trigger"]');
            if (!triggers.length) return null;
            let trigger = null;
            for (let i = 0; i < triggers.length; i++) {
                if (triggers[i].closest('[data-testid="conversation-view"]')) {
                    trigger = triggers[i];
                    break;
                }
            }
            if (!trigger) trigger = triggers[triggers.length - 1];
            if (!trigger) return null;

            const norm = (s) => (s || '').toLowerCase().replace(/[^a-z0-9]/g, '');
            const current = (trigger.textContent || '').replace(/[▾▲▼◂▸◀▶]/g, '').replace(/\s+/g, ' ').trim();
            const currentNorm = norm(current);

            const configs = Array.isArray(availableConfigs) && availableConfigs.length > 0
                ? availableConfigs
                : (window.__antigravityAvailableConfigs || []);

            const isModelValidInConfigs = (name) => {
                if (!name || !configs.length) return true;
                const n = norm(name);
                return configs.some(cfg => {
                    if (!cfg || cfg.disabled || isConfigExhausted(cfg)) return false;
                    const l = norm(cfg.label);
                    const m = norm(cfg.modelOrAlias?.model || cfg.modelOrAlias?.choice?.value);
                    return (l && (l.includes(n) || n.includes(l))) || (m && (m.includes(n) || n.includes(m)));
                });
            };

            let chosenTarget = targetModelName;
            const isTargetValid = targetModelName ? isModelValidInConfigs(targetModelName) : false;
            if (!chosenTarget || !isTargetValid) {
                if (!chosenTarget && current && isModelValidInConfigs(current)) {
                    chosenTarget = current;
                } else if (configs.length > 0) {
                    const availableConfigs = configs.filter(c => c && !c.disabled && !isConfigExhausted(c));
                    const pool = availableConfigs.length > 0 ? availableConfigs : configs;
                    const fallback = pool.find(c => /hydrogen|flash/i.test(c.label))
                        || pool.find(c => /\(medium\)/i.test(c.label))
                        || pool.find(c => /pro/i.test(c.label))
                        || pool[0];
                    chosenTarget = fallback?.label || null;
                }
            }

            if (!chosenTarget) return null;

            const targetNorm = norm(chosenTarget);
            if (currentNorm && targetNorm && (currentNorm === targetNorm || currentNorm.includes(targetNorm) || targetNorm.includes(currentNorm))) {
                return current;
            }

            trigger.click();
            await new Promise(r => setTimeout(r, 70));

            const items = Array.from(document.querySelectorAll('[role="menuitem"], [role="option"], [data-radix-collection-item], [data-radix-menu-content] button, [data-radix-popper-content-wrapper] button'));
            if (!items.length) {
                document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
                return null;
            }

            let matchedItem = null;
            for (const it of items) {
                const itemText = (it.textContent || '').replace(/[▾▲▼◂▸◀▶]/g, '').replace(/\s+/g, ' ').trim();
                const itNorm = norm(itemText);
                if (!itNorm) continue;
                if (itNorm.includes(targetNorm) || targetNorm.includes(itNorm)) {
                    matchedItem = it;
                    break;
                }
            }

            if (!matchedItem && !isTargetValid) {
                for (const it of items) {
                    const itemText = (it.textContent || '').replace(/[▾▲▼◂▸◀▶]/g, '').replace(/\s+/g, ' ').trim();
                    const itNorm = norm(itemText);
                    if (itNorm.includes('flash') || itNorm.includes('pro') || itNorm.includes('gemini') || itNorm.includes('gpt') || itNorm.includes('astra') || itNorm.includes('luna') || itNorm.includes('sol')) {
                        matchedItem = it;
                        break;
                    }
                }
                if (!matchedItem && items.length > 0) matchedItem = items[0];
            }

            if (matchedItem) {
                matchedItem.click();
                await new Promise(r => setTimeout(r, 40));
                const updated = (trigger.textContent || '').replace(/[▾▲▼◂▸◀▶]/g, '').replace(/\s+/g, ' ').trim();
                return updated || chosenTarget;
            } else {
                document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
                return null;
            }
        } catch (_) {
            return null;
        }
    };

    window.__antigravityRefreshModels = triggerDynamicModelRefresh;
    window.addEventListener('antigravity:account-switched', (ev) => {
        void triggerDynamicModelRefresh(ev?.detail);
    });
    if (typeof setTimeout === 'function') {
        setTimeout(() => { void window.__antigravitySyncQuotaToStore?.(); }, 800);
        setTimeout(() => { void window.__antigravitySyncQuotaToStore?.(); }, 2500);
    }

    if (typeof document !== 'undefined') {
        if (document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', hideDevFooter);
        }
        try {
            footerMo = new MutationObserver((mutations) => {
                if (footerHidden) {
                    disconnectFooterMo();
                    return;
                }
                const active = document.activeElement;
                if (active && (active.tagName === 'TEXTAREA' || active.tagName === 'INPUT' || active.isContentEditable || active.closest?.('[contenteditable], .monaco-editor, [data-lexical-editor], [role="textbox"]'))) {
                    return;
                }
                let relevant = false;
                for (let i = 0; i < mutations.length; i++) {
                    const target = mutations[i].target;
                    const el = target?.nodeType === 1 ? target : target?.parentElement;
                    if (el?.closest?.('textarea, input, [contenteditable], .monaco-editor, [data-lexical-editor], [data-testid*="input"], [role="textbox"]')) {
                        continue;
                    }
                    relevant = true;
                    break;
                }
                if (!relevant) return;
                if (!footerMoTimer) {
                    footerMoTimer = setTimeout(() => {
                        footerMoTimer = null;
                        hideDevFooter();
                    }, 250);
                }
            });
            const startFooterWatch = () => {
                if (document.body && !footerHidden && footerMo) {
                    footerMo.observe(document.body, { childList: true, subtree: true });
                    setTimeout(() => {
                        if (!footerHidden) hideDevFooter();
                        disconnectFooterMo();
                    }, 8000);
                }
            };
            if (document.body) startFooterWatch();
            else document.addEventListener('DOMContentLoaded', startFooterWatch);
        } catch (_) {}

        // Optimize legacy RTL Direction Engine if loaded; native v2 engine isolates typing safely on its own
        const optimizeRtl = () => {
            if (window.__antigravityRtlCore && window.__antigravityRtlCore._nativeTypingIsolation) return;
            if (window.__antigravityRtlCore && !window.__antigravityRtlCore._agyWrapped && typeof window.__antigravityRtlCore.updateDir === 'function') {
                const origUpdateDir = window.__antigravityRtlCore.updateDir;
                window.__antigravityRtlCore._agyWrapped = true;
                window.__antigravityRtlCore.updateDir = function(forceRTL) {
                    const active = document.activeElement;
                    const isTyping = active && (active.tagName === 'TEXTAREA' || active.tagName === 'INPUT' || active.isContentEditable || active.closest?.('[contenteditable], .monaco-editor, [data-lexical-editor], [role="textbox"]'));
                    if (isTyping) {
                        const el = active.closest?.('[contenteditable="true"], textarea') || active;
                        const raw = el.tagName === 'TEXTAREA' ? el.value : el.textContent;
                        const text = (raw || '').replace(/[​-‏﻿]/g, '').trim();
                        if (text.length > 0) {
                            const dir = /^[^a-zA-Z]*[֑-߿יִ-﷽ﹰ-ﻼ]/.test(text) ? 'rtl' : 'ltr';
                            if (el.getAttribute('dir') !== dir) el.setAttribute('dir', dir);
                        } else if (el.hasAttribute('dir')) {
                            el.removeAttribute('dir');
                        }
                        return;
                    }
                    return origUpdateDir(forceRTL);
                };
            }
        };
        optimizeRtl();
        setTimeout(optimizeRtl, 1000);
        setTimeout(optimizeRtl, 3000);

        // Fresh-install Onboarding: inject a clean "Sign in with Enterprise Hub" button beside "Sign in with Google"
        const openOnboardingEnterpriseModal = () => {
            if (document.getElementById('agy-ent-onboard-backdrop')) return;
            const routerHost = window.__AGY_ROUTER_HOST__ || (typeof localStorage !== 'undefined' && localStorage.getItem('agy_router_host')) || 'http://127.0.0.1:41999';
            const tok = window.__AGY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN || '';
            const backdrop = document.createElement('div');
            backdrop.id = 'agy-ent-onboard-backdrop';
            backdrop.style.cssText = 'position:fixed;inset:0;z-index:2147483645;background:rgba(0,0,0,0.62);display:flex;align-items:center;justify-content:center;padding:16px;direction:ltr;';
            const card = document.createElement('div');
            card.style.cssText = 'width:440px;max-width:100%;background:#1B1B1E;color:#F3F3F5;border:1px solid rgba(255,255,255,0.14);border-radius:14px;padding:20px;box-shadow:0 20px 50px rgba(0,0,0,0.55);font:13px/1.45 system-ui,-apple-system,sans-serif;display:flex;flex-direction:column;gap:12px;';
            const hdr = document.createElement('div');
            hdr.style.cssText = 'display:flex;align-items:center;justify-content:space-between;';
            const title = document.createElement('strong');
            title.style.cssText = 'font-size:15px;';
            title.textContent = 'Sign in with Enterprise Hub';
            const closeBtn = document.createElement('button');
            closeBtn.type = 'button';
            closeBtn.textContent = '✕';
            closeBtn.style.cssText = 'border:none;background:transparent;color:#9B9BA5;font-size:16px;cursor:pointer;padding:4px 8px;';
            closeBtn.onclick = () => backdrop.remove();
            hdr.appendChild(title); hdr.appendChild(closeBtn);
            const hint = document.createElement('div');
            hint.style.cssText = 'font-size:12px;color:#9B9BA5;';
            hint.textContent = 'Paste the 24h single-use invite link (agy-ent://...) from your Enterprise administrator:';
            const linkIn = document.createElement('input');
            linkIn.type = 'text';
            linkIn.placeholder = 'agy-ent://hub.example.org?invite=agy_inv_...';
            linkIn.style.cssText = 'width:100%;box-sizing:border-box;padding:10px 12px;border-radius:8px;border:1px solid rgba(255,255,255,0.16);background:#141416;color:#F3F3F5;font-size:13px;';
            const msgEl = document.createElement('div');
            msgEl.style.cssText = 'font-size:12px;min-height:16px;color:#9B9BA5;';
            const submitBtn = document.createElement('button');
            submitBtn.type = 'button';
            submitBtn.textContent = 'Connect Enterprise Account';
            submitBtn.style.cssText = 'padding:10px 14px;border-radius:8px;border:none;background:#4F86F7;color:#FFFFFF;font-weight:600;cursor:pointer;font-size:13px;';
            submitBtn.onclick = async () => {
                const raw = (linkIn.value || '').trim();
                if (!raw) { msgEl.textContent = 'Please paste your agy-ent:// invite link.'; msgEl.style.color = '#E56969'; return; }
                submitBtn.disabled = true;
                msgEl.textContent = 'Connecting to Enterprise Hub...';
                msgEl.style.color = '#9B9BA5';
                try {
                    const tokVal = String(tok || '').trim();
                    const resp = await fetch(`${routerHost}/api/enterprise/client/login`, {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json', ...(tokVal ? { 'X-Agy-Session-Token': tokVal } : {}) },
                        body: JSON.stringify({ connect_link: raw, allow_lan_http: raw.includes('scheme=http') }),
                    });
                    const data = await resp.json().catch(() => ({}));
                    if (!resp.ok || !data.ok || !data.account?.email) {
                        msgEl.textContent = data.error || `Connection failed (HTTP ${resp.status})`;
                        msgEl.style.color = '#E56969';
                        submitBtn.disabled = false;
                        return;
                    }
                    await fetch(`${routerHost}/api/multi-account/set-active`, {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json', ...(tokVal ? { 'X-Agy-Session-Token': tokVal } : {}) },
                        body: JSON.stringify({ email: data.account.email, target: 'both' }),
                    }).catch(() => {});
                    msgEl.textContent = `Connected as ${data.account.display_email || data.account.email}! Reloading...`;
                    msgEl.style.color = '#4ADE80';
                    setTimeout(() => { backdrop.remove(); try { window.location.reload(); } catch (_) {} }, 500);
                } catch (e) {
                    msgEl.textContent = String(e?.message || e || 'Failed to reach local Antigravity daemon');
                    msgEl.style.color = '#E56969';
                    submitBtn.disabled = false;
                }
            };
            card.appendChild(hdr); card.appendChild(hint); card.appendChild(linkIn); card.appendChild(msgEl); card.appendChild(submitBtn);
            backdrop.appendChild(card);
            backdrop.addEventListener('click', (ev) => { if (ev.target === backdrop) backdrop.remove(); });
            document.body.appendChild(backdrop);
            setTimeout(() => { try { linkIn.focus(); } catch (_) {} }, 40);
        };

        const injectOnboardingEnterpriseBtn = () => {
            try {
                if (document.getElementById('agy-onboarding-enterprise-btn')) return;
                if (document.querySelector('[data-testid="conversation-view"], [data-testid="chat-composer-send-wrapper"]')) return;
                const btns = Array.from(document.querySelectorAll('button'));
                const googleBtn = btns.find((b) => /sign\s*in\s*with\s*google|continue\s*with\s*google/i.test(String(b.textContent || '').trim()));
                if (!googleBtn || !googleBtn.parentElement) return;
                const entBtn = document.createElement('button');
                entBtn.id = 'agy-onboarding-enterprise-btn';
                entBtn.type = 'button';
                entBtn.textContent = 'Sign in with Enterprise Hub';
                entBtn.style.cssText = 'margin-top:8px;padding:9px 16px;border-radius:8px;border:1px solid rgba(128,128,128,0.35);background:transparent;color:inherit;font-weight:600;font-size:13px;cursor:pointer;width:100%;max-width:320px;';
                entBtn.onclick = openOnboardingEnterpriseModal;
                googleBtn.parentElement.appendChild(entBtn);
            } catch (_) {}
        };
        setTimeout(injectOnboardingEnterpriseBtn, 900);
        setTimeout(injectOnboardingEnterpriseBtn, 2800);
    }
})();

