let rtlRemoteFontsCache = null;
let rtlFontsRefreshBusy = false;
let rtlFontAutoHandles = [];
let pricingCache = null;
let pricingBusy = false;
let pricingFetchPromise = null;
let pricingSearchVal = '';
let pricingEditModel = '';
let pricingEditDraft = null;
let pricingShowAdd = false;
let pricingAddDraft = { modelId: '', name: '', input: '2', output: '12', cacheRead: '0.2' };
let pricingDefDraft = null;

function destroyRtlFontAutocompletes() {
    while (rtlFontAutoHandles.length) {
        try { rtlFontAutoHandles.pop()?.destroy?.(); } catch (_) {}
    }
}

function renderRtlTab(turboState, nodes) {
    destroyRtlFontAutocompletes();
    const ctrl = window.__antigravityRtlController;
    const styles = window.__antigravityRtlStyles;
    const st = ctrl ? ctrl.getState() : (turboState?.rtlConfig || { isRTL: true, forceRTL: false, faFont: '', enFont: '', codeFont: '', lh: '1.6', fs: '16', fw: '' });
    if (lastTurboState && !lastTurboState.rtlConfig) lastTurboState.rtlConfig = { ...st };
    const getFontCatalog = () => {
        const c = ctrl?.getFonts ? ctrl.getFonts() : null;
        if (rtlRemoteFontsCache && Array.isArray(rtlRemoteFontsCache.all) && rtlRemoteFontsCache.all.length > 0) return rtlRemoteFontsCache;
        if (c && (Array.isArray(c) || (Array.isArray(c.all) && c.all.length > 0))) return c;
        return window.__AGY_RTL_FONTS__ || rtlRemoteFontsCache || { all: [], fa: [], en: [], code: [], weights: {} };
    };
    const triggerRefreshFonts = async (showNotice = false) => {
        if (rtlFontsRefreshBusy) return;
        rtlFontsRefreshBusy = true;
        try { ctrl?.refreshFonts?.(); } catch (_) {}
        try {
            const res = await agyFetch(getRouterBase() + '/api/turbo/rtl-fonts?refresh=1');
            const data = await res.json().catch(() => null);
            if (data?.ok && data.fonts) {
                rtlRemoteFontsCache = data.fonts;
                window.__AGY_RTL_FONTS__ = data.fonts;
                try { window.dispatchEvent(new CustomEvent('suite:rtl-fonts-updated', { detail: { fonts: data.fonts } })); } catch (_) {}
                if (showNotice) showToast(`Refreshed ${Array.isArray(data.fonts.all) ? data.fonts.all.length : 0} system fonts`, 'ok', 2400);
            }
        } catch (_) {} finally {
            rtlFontsRefreshBusy = false;
        }
    };
    if (!rtlRemoteFontsCache) {
        void triggerRefreshFonts(false);
    }

    const saveRtlPatch = async (patch) => {
        if (ctrl) {
            ctrl.update(patch, true);
        }
        const r = await postTurbo('rtl', patch).catch(() => null);
        if (r?.ok && lastTurboState) lastTurboState.rtlConfig = r.config;
        else if (r && r.ok === false) showToast(r.error || 'Could not save RTL settings', 'err');
        renderModalBody();
    };

    const makeSwitch = (checked, onClick) => {
        const sw = domEl('button', { className: 'tb-switch', type: 'button', attrs: { role: 'switch', 'aria-checked': checked ? 'true' : 'false' } }, [domEl('span', { className: 'tb-switch-knob' })]);
        sw.addEventListener('click', onClick);
        return sw;
    };

    const refFontsBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: '↻ Refresh Fonts', style: 'padding:4px 10px;font-size:12px;' });
    refFontsBtn.addEventListener('click', () => { void triggerRefreshFonts(true); });

    const card = domEl('div', { className: 'tb-card' }, [
        domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;' }, [
            domEl('div', { text: 'RTL Layout & Typography (Alt+R)', style: 'font-weight:700;' }),
            refFontsBtn,
        ]),
        domEl('div', { text: 'Live Persian/Arabic BiDi formatting and readable font overrides for chat, queued messages & artifacts.', style: 'font-size:13px;color:var(--tb-muted);' }),
        domEl('div', { className: 'tb-row' }, [
            domEl('div', {}, [
                domEl('div', { text: 'Enable RTL Mode', style: 'font-weight:600;' }),
                domEl('div', { text: 'Automatically apply RTL direction on Persian/Arabic text blocks', style: 'font-size:13px;color:var(--tb-muted);' }),
            ]),
            makeSwitch(st.isRTL !== false, () => saveRtlPatch({ isRTL: st.isRTL === false })),
        ]),
        domEl('div', { className: 'tb-row' }, [
            domEl('div', {}, [
                domEl('div', { text: 'Force RTL Direction', style: 'font-weight:600;' }),
                domEl('div', { text: 'Force whole messages RTL while keeping code & tables LTR', style: 'font-size:13px;color:var(--tb-muted);' }),
            ]),
            makeSwitch(Boolean(st.forceRTL), () => saveRtlPatch({ forceRTL: !st.forceRTL })),
        ]),
    ]);

    const addTextRow = (lbl, key, kind, ph) => {
        const curVal = Object.prototype.hasOwnProperty.call(rtlFontDrafts, key) ? rtlFontDrafts[key] : (st[key] || '');
        const inp = domEl('input', { className: 'tb-input', style: 'width:220px;', value: curVal, placeholder: ph, attrs: { 'data-tb-focus': `rtl-${key}` } });
        const commitFont = (val) => {
            const clean = String(val || '').trim();
            delete rtlFontDrafts[key];
            void saveRtlPatch({ [key]: clean });
            showToast(`Updated ${lbl}`, 'ok');
        };
        inp.addEventListener('focus', () => { void triggerRefreshFonts(false); });
        inp.addEventListener('input', () => { rtlFontDrafts[key] = inp.value; });
        inp.addEventListener('keydown', (e) => {
            if (e.key === 'Enter' && !e.defaultPrevented) {
                e.preventDefault();
                commitFont(inp.value);
            }
        });
        if (styles && typeof styles.attachFontAutocomplete === 'function') {
            const handle = styles.attachFontAutocomplete(document, inp, kind, getFontCatalog, (chosen) => commitFont(chosen), false);
            if (handle && typeof handle.destroy === 'function') rtlFontAutoHandles.push(handle);
        }
        const apply = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Apply' });
        apply.addEventListener('click', () => commitFont(inp.value));
        card.appendChild(domEl('div', { className: 'tb-row' }, [
            domEl('span', { text: lbl, style: 'font-weight:500;' }),
            domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;max-width:100%;flex:1;justify-content:flex-end;min-width:180px;' }, [inp, apply]),
        ]));
    };
    addTextRow('FA / AR Font', 'faFont', 'fa', 'Vazirmatn');
    addTextRow('EN Font', 'enFont', 'en', 'System Default');
    addTextRow('Code Font', 'codeFont', 'code', 'System Monospace');

    const addSelectRow = (lbl, key, opts) => {
        const sel = domEl('select', { className: 'tb-input', style: 'width:min(180px,100%);max-width:100%;' }, opts.map((o) => {
            const op = domEl('option', { value: o.value, text: o.label });
            if (String(st[key] || '') === String(o.value)) op.selected = true;
            return op;
        }));
        sel.addEventListener('change', () => { void saveRtlPatch({ [key]: sel.value }); showToast(`Updated ${lbl}`, 'ok'); });
        card.appendChild(domEl('div', { className: 'tb-row' }, [domEl('span', { text: lbl, style: 'font-weight:500;' }), sel]));
    };
    const fwOpts = styles && typeof styles.getAvailableWeights === 'function'
        ? styles.getAvailableWeights(getFontCatalog(), st.faFont || '')
        : (ctrl?.getWeightOptions ? ctrl.getWeightOptions() : [{ value: '', label: 'Auto' }, { value: '400', label: 'Regular (400)' }, { value: '500', label: 'Medium (500)' }]);
    const lhOpts = ctrl?.getLineHeightOptions ? ctrl.getLineHeightOptions() : [{ value: '1.5', label: '1.5' }, { value: '1.6', label: '1.6 (Default)' }, { value: '1.8', label: '1.8' }];
    const fsOpts = ctrl?.getFontSizeOptions ? ctrl.getFontSizeOptions() : [{ value: '14', label: '14px' }, { value: '15', label: '15px' }, { value: '16', label: '16px (Default)' }, { value: '18', label: '18px' }];
    addSelectRow('Font Weight', 'fw', fwOpts);
    addSelectRow('Line Height', 'lh', lhOpts);
    addSelectRow('Font Size', 'fs', fsOpts);
    nodes.push(card);
}

function renderFlagsAndUsageTab(turboState, nodes) {
    const fCtrl = window.__antigravityFlagsController;
    const catalog = fCtrl?.getCatalog ? fCtrl.getCatalog() : [];
    const fState = fCtrl?.getState ? fCtrl.getState() : { flags: {}, config: {}, pendingRestart: false };
    const usage = cliUsageData || turboState?.usageSummary;

    const shareTrigger = resolveShareOpener();
    const shareQuickBtn = shareTrigger ? domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Share Active Chat' }) : null;
    if (shareQuickBtn) shareQuickBtn.addEventListener('click', () => { shareTrigger(); });
    const openHeatBtn = (typeof window.__antigravitySuiteFeatures?.openUsageDashboardModal === 'function')
        ? domEl('button', { className: 'tb-btn', type: 'button', text: 'Open Full Usage' })
        : null;
    if (openHeatBtn) openHeatBtn.addEventListener('click', () => { closeTurboAndOpenUsage('all'); });
    const refUseBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: '↻ Refresh Usage' });
    refUseBtn.addEventListener('click', async () => {
        const r = await postTurbo('cli-action', { action: 'usage', args: { range: '7d' } });
        if (r.ok) { cliUsageData = r.data; renderModalBody(); }
    });

    const tot = usage?.totals || {};
    nodes.push(domEl('div', { className: 'tb-card' }, [
        domEl('div', { style: 'display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap;' }, [
            domEl('div', {}, [
                domEl('div', { text: 'Token Usage & Spend (7 Days)', style: 'font-weight:700;' }),
                domEl('div', { text: `Total Tokens: ${tot.totalTokens || 0} • Estimated Cost: $${Number(tot.costUsd || 0).toFixed(4)} • Calls: ${tot.calls || 0}`, style: 'font-size:13px;color:var(--tb-accent);font-weight:600;margin-top:3px;' }),
            ]),
            domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [shareQuickBtn, refUseBtn, openHeatBtn]),
        ]),
    ]));

    const expCard = domEl('div', { className: 'tb-card' }, [
        domEl('div', { style: 'display:flex;justify-content:space-between;align-items:center;gap:8px;' }, [
            domEl('div', {}, [
                domEl('div', { text: 'Experiment Flags & Performance Caps', style: 'font-weight:700;' }),
                domEl('div', { text: 'Consolidated live & boot settings saved to experiments.json.', style: 'font-size:13px;color:var(--tb-muted);' }),
            ]),
            fCtrl?.enableRecommended ? (() => {
                const b = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Enable All Safe' });
                b.addEventListener('click', () => { fCtrl.enableRecommended(); showToast('Enabled all recommended flags', 'ok'); renderModalBody(); });
                return b;
            })() : null,
        ]),
    ]);

    if (fState.pendingRestart && fCtrl?.relaunch) {
        const rb = domEl('button', { className: 'tb-btn warn', type: 'button', text: 'Restart Now' });
        rb.addEventListener('click', () => fCtrl.relaunch());
        expCard.appendChild(domEl('div', { className: 'tb-row' }, [
            domEl('span', { text: 'Boot flag changed — restart required to take effect', style: 'color:var(--tb-amber);font-weight:600;' }),
            rb,
        ]));
    }

    for (const it of catalog) {
        const on = Boolean(fState.flags[it.id]);
        const sw = domEl('button', { className: 'tb-switch', type: 'button', attrs: { role: 'switch', 'aria-checked': on ? 'true' : 'false' } }, [domEl('span', { className: 'tb-switch-knob' })]);
        sw.addEventListener('click', () => {
            fCtrl.setFlag(it.id, !fState.flags[it.id]);
            updateButtonVisual();
            renderModalBody();
        });
        expCard.appendChild(domEl('div', { className: 'tb-row' }, [
            domEl('div', { style: 'min-width:0;flex:1 1 220px;max-width:100%;' }, [
                domEl('div', { text: it.label + (it.requiresRestart ? ' (Restart)' : ''), style: 'font-weight:600;' }),
                it.description ? domEl('div', { text: it.description, style: 'font-size:13px;color:var(--tb-muted);' }) : null,
            ]),
            sw,
        ]));
    }
    nodes.push(expCard);
    renderPricingCard(nodes, fCtrl, fState);
}

function loadPricingState(force = false) {
    if (pricingFetchPromise && !force) return pricingFetchPromise;
    pricingFetchPromise = agyFetch(getRouterBase() + '/api/usage/pricing')
        .then((r) => r.json())
        .then((data) => {
            if (data && data.ok) {
                pricingCache = data;
                const defRate = Array.isArray(data.fallback?.defaultRate) ? data.fallback.defaultRate : [2, 12, 0.2];
                pricingDefDraft = {
                    input: String(defRate[0] ?? 2),
                    output: String(defRate[1] ?? 12),
                    cacheRead: String(defRate[2] ?? 0.2),
                };
            }
            return data;
        })
        .catch(() => null)
        .finally(() => {
            pricingFetchPromise = null;
            renderModalBody();
        });
    return pricingFetchPromise;
}

async function postPricingMutation(payload, okMsg) {
    pricingBusy = true;
    renderModalBody();
    try {
        const res = await agyFetch(getRouterBase() + '/api/usage/pricing', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload),
        });
        const data = await res.json().catch(() => ({ ok: false, error: `HTTP ${res.status}` }));
        if (!res.ok || !data?.ok) {
            showToast(data?.error || 'Failed to update model pricing', 'err');
            return false;
        }
        pricingCache = data;
        const defRate = Array.isArray(data.fallback?.defaultRate) ? data.fallback.defaultRate : [2, 12, 0.2];
        pricingDefDraft = {
            input: String(defRate[0] ?? 2),
            output: String(defRate[1] ?? 12),
            cacheRead: String(defRate[2] ?? 0.2),
        };
        if (okMsg) showToast(okMsg, 'ok');
        return true;
    } catch (e) {
        showToast(e?.message || 'Pricing update request failed', 'err');
        return false;
    } finally {
        pricingBusy = false;
        renderModalBody();
    }
}

function parsePriceField(raw, label) {
    const n = Number(String(raw ?? '').replace(/^\$/, '').trim());
    if (!Number.isFinite(n) || n < 0 || n > 10000) {
        showToast(`Invalid ${label} price (must be 0..10000 USD/1M)`, 'err');
        return null;
    }
    return n;
}

function renderPricingCard(nodes, fCtrl, fState) {
    if (!pricingCache && !pricingFetchPromise) {
        void loadPricingState(false);
    }
    const card = domEl('div', { className: 'tb-card', attrs: { 'data-pricing-card': '1' } });
    const fbCfg = pricingCache?.fallback || { enabled: fState?.flags?.['enable-pricing-fallback'] !== false, defaultRate: [2, 12, 0.2], familyRules: [] };
    if (!pricingDefDraft) {
        const dr = Array.isArray(fbCfg.defaultRate) ? fbCfg.defaultRate : [2, 12, 0.2];
        pricingDefDraft = { input: String(dr[0] ?? 2), output: String(dr[1] ?? 12), cacheRead: String(dr[2] ?? 0.2) };
    }

    const refreshBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: '↻ Reload Prices', disabled: Boolean(pricingFetchPromise || pricingBusy), style: 'padding:5px 11px;font-size:12.5px;' });
    refreshBtn.addEventListener('click', () => { void loadPricingState(true); });
    const addBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: pricingShowAdd ? 'Close Add Model' : '+ Add Custom Model', style: 'padding:5px 11px;font-size:12.5px;' });
    addBtn.addEventListener('click', () => { pricingShowAdd = !pricingShowAdd; renderModalBody(); });

    card.appendChild(domEl('div', { className: 'tb-hdr' }, [
        domEl('div', {}, [
            domEl('div', { text: 'Model & Fallback Pricing (USD / 1M tokens)', style: 'font-weight:700;' }),
            domEl('div', { text: 'Configured defaults, family fallbacks, and per-model overrides stored in model_prices.json.', style: 'font-size:12.5px;color:var(--tb-muted);margin-top:2px;' }),
        ]),
        domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [addBtn, refreshBtn]),
    ]));

    // Default Fallback Rate controls
    const defIn = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingDefDraft.input, placeholder: '2.0', attrs: { 'data-tb-focus': 'price-def-in' } });
    const defOut = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingDefDraft.output, placeholder: '12.0', attrs: { 'data-tb-focus': 'price-def-out' } });
    const defCache = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingDefDraft.cacheRead, placeholder: '0.2', attrs: { 'data-tb-focus': 'price-def-cache' } });
    defIn.addEventListener('input', () => { pricingDefDraft.input = defIn.value; });
    defOut.addEventListener('input', () => { pricingDefDraft.output = defOut.value; });
    defCache.addEventListener('input', () => { pricingDefDraft.cacheRead = defCache.value; });

    const saveDefBtn = domEl('button', { className: 'tb-btn', type: 'button', text: 'Save Fallback', disabled: pricingBusy });
    saveDefBtn.addEventListener('click', async () => {
        const vi = parsePriceField(pricingDefDraft.input, 'Input'); if (vi === null) return;
        const vo = parsePriceField(pricingDefDraft.output, 'Output'); if (vo === null) return;
        const vc = parsePriceField(pricingDefDraft.cacheRead, 'Cache Read'); if (vc === null) return;
        await postPricingMutation({ action: 'set-default', defaultRate: [vi, vo, vc], fallbackEnabled: Boolean(fState?.flags?.['enable-pricing-fallback'] !== false) }, `Saved fallback rate ($${vi} / $${vo} / $${vc})`);
    });
    const resetDefBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Reset Fallback', disabled: pricingBusy });
    resetDefBtn.addEventListener('click', async () => {
        await postPricingMutation({ action: 'reset-default' }, 'Reset default fallback pricing');
    });

    card.appendChild(domEl('div', { style: 'padding:10px;border:1px solid var(--tb-border);border-radius:10px;background:var(--tb-sub);display:flex;flex-direction:column;gap:8px;' }, [
        domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;' }, [
            domEl('span', { text: `Default Unlisted Fallback (${fState?.flags?.['enable-pricing-fallback'] === false ? 'OFF' : 'ON'})`, style: 'font-weight:600;font-size:13px;' }),
            domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [saveDefBtn, resetDefBtn]),
        ]),
        domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:8px;' }, [
            domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Input ($/1M)' }), defIn]),
            domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Output ($/1M)' }), defOut]),
            domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Cache Read ($/1M)' }), defCache]),
        ]),
        Array.isArray(fbCfg.familyRules) && fbCfg.familyRules.length
            ? domEl('div', { style: 'font-size:11.5px;color:var(--tb-muted);line-height:1.4;' }, [
                domEl('span', { text: 'Family fallbacks: ' + fbCfg.familyRules.map((r) => `${(r.match || []).slice(0, 2).join('/')} ($${Array.isArray(r.rate) ? r.rate.join('/') : ''})`).join(' · ') }),
            ])
            : null,
    ]));

    if (pricingShowAdd) {
        const aId = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingAddDraft.modelId, placeholder: 'my-custom-model', attrs: { 'data-tb-focus': 'price-add-id' } });
        const aName = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingAddDraft.name, placeholder: 'Display Name (optional)', attrs: { 'data-tb-focus': 'price-add-name' } });
        const aIn = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingAddDraft.input, placeholder: '2.0', attrs: { 'data-tb-focus': 'price-add-in' } });
        const aOut = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingAddDraft.output, placeholder: '12.0', attrs: { 'data-tb-focus': 'price-add-out' } });
        const aCache = domEl('input', { className: 'tb-input', style: 'width:100%;', value: pricingAddDraft.cacheRead, placeholder: '0.2', attrs: { 'data-tb-focus': 'price-add-cache' } });
        aId.addEventListener('input', () => { pricingAddDraft.modelId = aId.value; });
        aName.addEventListener('input', () => { pricingAddDraft.name = aName.value; });
        aIn.addEventListener('input', () => { pricingAddDraft.input = aIn.value; });
        aOut.addEventListener('input', () => { pricingAddDraft.output = aOut.value; });
        aCache.addEventListener('input', () => { pricingAddDraft.cacheRead = aCache.value; });
        const aSave = domEl('button', { className: 'tb-btn', type: 'button', text: 'Save Custom Model', disabled: pricingBusy });
        aSave.addEventListener('click', async () => {
            const mid = String(pricingAddDraft.modelId || '').trim().toLowerCase();
            if (!mid) { showToast('Model ID is required', 'err'); return; }
            const vi = parsePriceField(pricingAddDraft.input, 'Input'); if (vi === null) return;
            const vo = parsePriceField(pricingAddDraft.output, 'Output'); if (vo === null) return;
            const vc = parsePriceField(pricingAddDraft.cacheRead, 'Cache Read'); if (vc === null) return;
            const ok = await postPricingMutation({
                action: 'set-model', modelId: mid, name: pricingAddDraft.name.trim(),
                input: vi, output: vo, cacheRead: vc,
            }, `Saved pricing for ${mid}`);
            if (ok) {
                pricingShowAdd = false;
                pricingAddDraft = { modelId: '', name: '', input: '2', output: '12', cacheRead: '0.2' };
                renderModalBody();
            }
        });
        card.appendChild(domEl('div', { style: 'padding:10px;border:1px solid var(--tb-accent);border-radius:10px;background:var(--tb-sub);display:flex;flex-direction:column;gap:8px;' }, [
            domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(130px,1fr));gap:8px;' }, [
                domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Model ID' }), aId]),
                domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Display Name' }), aName]),
                domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Input ($)' }), aIn]),
                domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Output ($)' }), aOut]),
                domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Cache ($)' }), aCache]),
            ]),
            domEl('div', { style: 'display:flex;justify-content:flex-end;' }, [aSave]),
        ]));
    }

    const searchIn = domEl('input', {
        className: 'tb-input',
        style: 'width:100%;',
        value: pricingSearchVal,
        placeholder: 'Search models by ID or name (e.g. opus, sonnet, gemini, gpt-5, orchestrator)...',
        attrs: { 'data-tb-focus': 'price-search-in' },
    });
    const listBox = domEl('div', { className: 'tb-model-list', style: 'max-height:280px;' });
    const renderPriceRows = () => {
        listBox.replaceChildren();
        const modelsMap = pricingCache?.models || {};
        const customMap = pricingCache?.customKeys || {};
        const q = String(pricingSearchVal || '').trim().toLowerCase();
        const keys = Object.keys(modelsMap).sort((a, b) => {
            const ac = customMap[a] ? 0 : 1;
            const bc = customMap[b] ? 0 : 1;
            return ac !== bc ? ac - bc : a.localeCompare(b);
        }).filter((k) => !q || k.includes(q) || String(modelsMap[k]?.name || '').toLowerCase().includes(q));
        if (!keys.length) {
            listBox.appendChild(domEl('div', { text: pricingCache ? 'No models match filter.' : 'Loading model catalog...', style: 'padding:8px;color:var(--tb-muted);font-size:13px;' }));
            return;
        }
        for (const k of keys.slice(0, 80)) {
            const r = modelsMap[k] || {};
            const isCustom = Boolean(customMap[k]);
            const isEditing = pricingEditModel === k;
            const row = domEl('div', { className: 'tb-model-row', style: 'flex-direction:column;align-items:stretch;cursor:default;gap:6px;', attrs: { 'data-price-model': k } });
            const editBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: isEditing ? 'Cancel' : 'Edit', style: 'padding:3px 9px;font-size:12px;' });
            editBtn.addEventListener('click', () => {
                if (isEditing) { pricingEditModel = ''; pricingEditDraft = null; }
                else {
                    pricingEditModel = k;
                    pricingEditDraft = { name: r.name || k, input: String(r.input ?? 0), output: String(r.output ?? 0), cacheRead: String(r.cacheRead ?? 0) };
                }
                renderPriceRows();
            });
            const resetBtn = isCustom ? domEl('button', { className: 'tb-btn warn', type: 'button', text: 'Reset', disabled: pricingBusy, style: 'padding:3px 9px;font-size:12px;' }) : null;
            if (resetBtn) {
                resetBtn.addEventListener('click', async () => {
                    const ok = await postPricingMutation({ action: 'reset-model', modelId: k }, `Reset override for ${k}`);
                    if (ok && pricingEditModel === k) { pricingEditModel = ''; pricingEditDraft = null; }
                });
            }
            row.appendChild(domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;' }, [
                domEl('div', { style: 'min-width:0;flex:1 1 220px;max-width:100%;' }, [
                    domEl('div', { style: 'display:flex;align-items:center;gap:6px;flex-wrap:wrap;' }, [
                        domEl('span', { text: r.name || k, style: 'font-weight:600;font-size:13px;' }),
                        domEl('span', { text: k, style: 'font-family:monospace;font-size:11.5px;color:var(--tb-muted);' }),
                        isCustom ? domEl('span', { className: 'tb-badge sel', text: 'Custom', style: 'font-size:10.5px;padding:1px 7px;' }) : null,
                    ]),
                ]),
                domEl('div', { style: 'display:flex;align-items:center;gap:6px;flex-wrap:wrap;' }, [
                    domEl('span', { text: `$${r.input ?? 0} in · $${r.output ?? 0} out · $${r.cacheRead ?? 0} cache`, style: 'font-size:12px;color:var(--tb-muted);font-variant-numeric:tabular-nums;' }),
                    resetBtn,
                    editBtn,
                ]),
            ]));
            if (isEditing && pricingEditDraft) {
                const eIn = domEl('input', { className: 'tb-input', style: 'width:100%;padding:5px 8px;font-size:12px;', value: pricingEditDraft.input });
                const eOut = domEl('input', { className: 'tb-input', style: 'width:100%;padding:5px 8px;font-size:12px;', value: pricingEditDraft.output });
                const eCache = domEl('input', { className: 'tb-input', style: 'width:100%;padding:5px 8px;font-size:12px;', value: pricingEditDraft.cacheRead });
                eIn.addEventListener('input', () => { pricingEditDraft.input = eIn.value; });
                eOut.addEventListener('input', () => { pricingEditDraft.output = eOut.value; });
                eCache.addEventListener('input', () => { pricingEditDraft.cacheRead = eCache.value; });
                const eSave = domEl('button', { className: 'tb-btn', type: 'button', text: 'Save', disabled: pricingBusy, style: 'padding:4px 10px;font-size:12px;' });
                eSave.addEventListener('click', async () => {
                    const vi = parsePriceField(pricingEditDraft.input, 'Input'); if (vi === null) return;
                    const vo = parsePriceField(pricingEditDraft.output, 'Output'); if (vo === null) return;
                    const vc = parsePriceField(pricingEditDraft.cacheRead, 'Cache Read'); if (vc === null) return;
                    const ok = await postPricingMutation({
                        action: 'set-model', modelId: k, name: pricingEditDraft.name || r.name || k,
                        input: vi, output: vo, cacheRead: vc,
                    }, `Updated ${k} pricing`);
                    if (ok) { pricingEditModel = ''; pricingEditDraft = null; }
                });
                row.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(min(96px,100%),1fr));gap:6px;align-items:end;padding-top:4px;border-top:1px dashed var(--tb-border);' }, [
                    domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Input ($)' }), eIn]),
                    domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Output ($)' }), eOut]),
                    domEl('div', { className: 'tb-field' }, [domEl('span', { className: 'tb-field-lbl', text: 'Cache ($)' }), eCache]),
                    eSave,
                ]));
            }
            listBox.appendChild(row);
        }
    };
    searchIn.addEventListener('input', () => { pricingSearchVal = searchIn.value; renderPriceRows(); });
    renderPriceRows();
    card.appendChild(searchIn);
    card.appendChild(listBox);
    nodes.push(card);
}

function renderBackupsTab(turboState, nodes) {
    const manifest = Array.isArray(turboState?.backupManifest) && turboState.backupManifest.length
        ? turboState.backupManifest
        : [
            { id: 'all', label: 'All Data (Full Snapshot)', summary: 'Chats + Accounts + Proxy/Flags + IDE Settings + Gemini Config', paths: [] },
            { id: 'history', label: 'Chat History Only', summary: 'Conversations, Brain artifacts & Annotations', paths: [] },
            { id: 'suite', label: 'Suite Configs & Accounts', summary: 'Accounts JSON, proxy_config, experiments, rtl_config, paths.conf', paths: [] },
            { id: 'app', label: 'App Profile Data', summary: 'Antigravity Electron app settings folder', paths: [] },
            { id: 'ide', label: 'IDE Settings', summary: 'Antigravity IDE settings.json & keybindings.json', paths: [] },
        ];
    const chosen = manifest.find((m) => m.id === selectedBackupCat) || manifest[0];

    const lblIn = domEl('input', { className: 'tb-input', style: 'flex:1;', value: backupLabelVal, placeholder: 'Optional label (default: manual)', attrs: { 'data-tb-focus': 'backup-label-in' } });
    lblIn.addEventListener('input', () => { backupLabelVal = lblIn.value; });
    const createBtn = domEl('button', { className: 'tb-btn', type: 'button', text: `Create ${chosen.id.toUpperCase()} Backup` });
    createBtn.addEventListener('click', async () => {
        createBtn.disabled = true;
        const r = await postTurbo('cli-action', { action: 'backups-create', args: { category: chosen.id, label: lblIn.value.trim() || 'manual' } });
        createBtn.disabled = false;
        showToast(r.ok ? (r.output || 'Backup archive created') : (r.error || 'Backup failed'), r.ok ? 'ok' : 'err');
        const lr = await postTurbo('cli-action', { action: 'backups-list' });
        if (lr.ok) cliBackups = lr.backups || [];
        renderModalBody();
    });
    const listBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: '↻ Refresh List' });
    listBtn.addEventListener('click', async () => {
        const lr = await postTurbo('cli-action', { action: 'backups-list' });
        if (lr.ok) cliBackups = lr.backups || [];
        showToast(`Found ${cliBackups.length} backup archive(s)`, 'ok');
        renderModalBody();
    });

    const radioGrid = domEl('div', { className: 'tb-grid2' });
    for (const cat of manifest) {
        const rc = domEl('button', {
            type: 'button',
            className: `tb-radio-card${chosen.id === cat.id ? ' selected' : ''}`,
        }, [
            domEl('div', { text: cat.label, style: 'font-weight:700;font-size:13px;' }),
            domEl('div', { text: cat.summary, style: 'font-size:11.5px;color:var(--tb-muted);line-height:1.35;' }),
        ]);
        rc.addEventListener('click', () => { selectedBackupCat = cat.id; renderModalBody(); });
        radioGrid.appendChild(rc);
    }

    nodes.push(domEl('div', { className: 'tb-card' }, [
        domEl('div', { text: 'Create Safety Backup Archive', style: 'font-weight:700;' }),
        radioGrid,
        chosen.paths?.length ? domEl('div', { text: 'Includes: ' + chosen.paths.join('  •  '), style: 'font-size:12.5px;color:var(--tb-muted);overflow-wrap:anywhere;padding:7px 9px;border-radius:8px;background:var(--tb-sub);' }) : null,
        domEl('div', { style: 'display:flex;gap:8px;align-items:center;flex-wrap:wrap;' }, [lblIn, createBtn, listBtn]),
    ]));

    const archCard = domEl('div', { className: 'tb-card' }, [
        domEl('div', { text: `Saved Archives (${cliBackups.length})`, style: 'font-weight:700;' }),
    ]);
    if (!cliBackups.length) {
        archCard.appendChild(domEl('div', { text: 'Click "Refresh List" to scan ~/.config/antigravity/backups', style: 'color:var(--tb-muted);font-size:13px;' }));
    } else {
        for (const bk of cliBackups.slice(0, 10)) {
            const kb = Math.max(1, Math.round(Number(bk.size || 0) / 1024));
            const restBtn = confirmTwiceBtn('restore:' + bk.path, 'Restore', 'Confirm Restore?', 'tb-btn sec', async () => {
                const r = await postTurbo('cli-action', { action: 'backups-restore', args: { file: bk.path } });
                showToast(r.ok ? `Restored ${bk.name}` : (r.error || 'Restore failed'), r.ok ? 'ok' : 'err');
            });
            archCard.appendChild(domEl('div', { className: 'tb-row' }, [
                domEl('div', {}, [
                    domEl('div', { text: `[${bk.category || 'all'}] ${bk.name}`, style: 'font-weight:600;' }),
                    domEl('div', { text: `${kb} KB • ${bk.modTime || bk.mtime || ''}`, style: 'font-size:13px;color:var(--tb-muted);' }),
                ]),
                restBtn,
            ]));
        }
    }
    nodes.push(archCard);

    const cleanDlBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Clean Download Cache (Safe)' });
    cleanDlBtn.addEventListener('click', async () => {
        const r = await postTurbo('cli-action', { action: 'clean-cache' });
        showToast(r.ok ? (r.output || 'Cleaned cached archives') : (r.error || r.output || 'Failed to clean cache'), r.ok ? 'ok' : 'err');
    });
    const dangerApp = confirmTwiceBtn('clean:app', 'Clean App Cache', 'Confirm Clean App?', 'tb-btn danger', async () => {
        const r = await postTurbo('cli-action', { action: 'clean-data', args: { scope: 'app', confirm: true } });
        showToast(r.ok ? 'Cleaned App cache' : (r.error || 'Failed'), r.ok ? 'ok' : 'err');
    });
    const dangerHist = confirmTwiceBtn('clean:history', 'Clean History', 'Confirm Wipe History?', 'tb-btn danger', async () => {
        const r = await postTurbo('cli-action', { action: 'clean-data', args: { scope: 'history', confirm: true } });
        showToast(r.ok ? 'Cleaned chat history' : (r.error || 'Failed'), r.ok ? 'ok' : 'err');
    });
    nodes.push(domEl('div', { className: 'tb-card' }, [
        domEl('div', { text: 'Cache & Data Maintenance', style: 'font-weight:700;' }),
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [cleanDlBtn, dangerApp, dangerHist]),
    ]));
}

function renderNetworkTab(turboState, nodes) {
    const net = turboState?.net || { tunActive: false, tunNames: [], candidates: [] };
    const cfg = turboState?.proxyConfig || { mode: 'auto', url: '' };
    const pst = turboState?.proxyStatus || null;
    const isWin = String(turboState?.turbo?.os || '').toLowerCase() === 'windows';
    const savedMode = cfg.mode === 'tun' ? 'direct' : String(cfg.mode || 'auto').toLowerCase();
    const uiMode = proxyModeDraft || savedMode;
    const isDNSView = uiMode === 'dns';
    const isHostsView = uiMode === 'hosts';
    const displayMode = cfg.mode === 'tun'
        ? 'DIRECT (TUN)'
        : (savedMode === 'dns'
            ? `CUSTOM DNS (${cfg.dns_summary || 'configured'})`
            : (savedMode === 'hosts'
                ? `HOST IP (${cfg.hosts_summary || cfg.host_ip || 'configured'})`
                : String(cfg.mode || 'auto').toUpperCase()));
    const diagState = String(pst?.diagState || '');
    const entScope = String(pst?.enterpriseScope || '');
    const isEntDirect = entScope === 'lan' || entScope === 'domain';
    const isDown = pst?.vpnStatus === 'vpn_disconnected' && entScope !== 'lan';
    const healthText = isEntDirect
        ? (entScope === 'lan'
            ? `Enterprise Hub Direct (LAN: ${pst?.targetHost || 'direct'})`
            : (isDown
                ? `Enterprise Hub Direct unreachable (${pst?.targetHost || 'domain'}: ${pst?.lastError || 'error'})`
                : `Enterprise Hub Direct (${pst?.targetHost || 'domain'})`))
        : (isDown
            ? (pst?.diagSummary || `Disconnected (${pst?.lastError || 'unreachable'})`)
            : (pst?.vpnStatus === 'ok' ? 'Connected' : (net.tunActive ? `TUN Detected (${(net.tunNames || []).join(', ')})` : 'Not probed yet')));
    const healthColor = isDown
        ? (diagState === 'local_network_down' || diagState === 'internet_down' ? 'var(--tb-amber, #f59e0b)' : 'var(--tb-red, #ef4444)')
        : ((isEntDirect || pst?.vpnStatus === 'ok') ? 'var(--tb-green)' : '');
    const card = domEl('div', { className: 'tb-card' }, [
        domEl('div', { style: 'display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:8px;' }, [
            domEl('span', { text: isEntDirect ? `Enterprise Hub Direct • Fallback Outbound: ${displayMode}` : `Outbound Mode: ${displayMode}`, style: 'font-weight:700;font-size:13.5px;' }),
            domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;align-items:center;' }, [
                domEl('span', { className: 'tb-badge', text: healthText, style: healthColor ? `color:${healthColor};` : '' }),
                domEl('span', { className: 'tb-badge', text: net.tunActive ? `TUN (${(net.tunNames || []).join(', ')})` : 'No TUN', style: (net.tunActive && !isDown) ? 'color:var(--tb-green);' : '' }),
            ]),
        ]),
        isEntDirect ? domEl('div', {
            style: 'font-size:12px;color:var(--tb-muted);',
            text: `Active Enterprise Hub (${pst?.targetHost || entScope}) connects directly with no VPN or proxy required. Outbound proxy/DNS settings below apply only to personal Google accounts and international endpoints.`,
        }) : null,
    ]);
    const modesRow = domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' });
    const urlIn = domEl('input', { className: 'tb-input', style: 'flex:1 1 200px;min-width:0;max-width:100%;', value: proxyUrlDraft !== null ? proxyUrlDraft : (cfg.url || ''), placeholder: 'http://127.0.0.1:2070 or socks5://127.0.0.1:1080', attrs: { 'data-tb-focus': 'proxy-url-in' } });
    urlIn.addEventListener('input', () => { proxyUrlDraft = urlIn.value; });
    const rewriteSchemeForMode = (raw, mode) => {
        const s = String(raw || '').trim();
        if (!s || mode === 'auto' || mode === 'direct' || mode === 'dns' || mode === 'hosts') return '';
        const hasScheme = /^[a-z][a-z0-9+.-]*:\/\//i.test(s);
        if (!hasScheme) return `${mode === 'socks5' ? 'socks5' : 'http'}://${s}`;
        if (mode === 'socks5') return s.replace(/^[a-z][a-z0-9+.-]*:\/\//i, 'socks5://');
        if (mode === 'http' && /^socks[45]?h?:\/\//i.test(s)) return s.replace(/^[a-z][a-z0-9+.-]*:\/\//i, 'http://');
        return s;
    };
    const modeBtns = [];
    const setNetBusy = (busy) => {
        for (const mb of modeBtns) mb.disabled = busy;
        saveBtn.disabled = busy;
        scanBtn.disabled = busy;
    };
    const handleProxyResult = async (r, okMsg) => {
        if (!r || !r.ok) {
            showToast(r?.error || 'Failed to update proxy', 'err');
            await fetchCheck(false);
            return;
        }
        if (r.probeResult && r.probeResult.ok === false) {
            showToast(`${okMsg} (probe failed: ${r.probeResult.error || 'unreachable'})`, 'warn', 4500);
        } else {
            showToast(okMsg, 'ok');
        }
        await fetchCheck(false);
    };
    for (const m of ['auto', 'direct', 'dns', 'hosts', 'http', 'socks5']) {
        const isActive = m === 'direct' ? (uiMode === 'direct') : (uiMode === m);
        const label = m === 'direct' ? 'DIRECT (INC. TUN)' : (m === 'dns' ? 'CUSTOM DNS' : (m === 'hosts' ? 'HOST IP' : m.toUpperCase()));
        const b = domEl('button', { className: isActive ? 'tb-btn' : 'tb-btn sec', type: 'button', text: label });
        modeBtns.push(b);
        b.addEventListener('click', async () => {
            if (m === 'dns' || m === 'hosts') {
                proxyModeDraft = m;
                renderModalBody();
                return;
            }
            const sendUrl = rewriteSchemeForMode(urlIn.value, m);
            if ((m === 'http' || m === 'socks5') && !sendUrl) {
                proxyModeDraft = null;
                renderModalBody();
                showToast(`Enter a ${m.toUpperCase()} proxy URL first`, 'warn');
                const liveUrlIn = document.querySelector('[data-tb-focus="proxy-url-in"]');
                if (liveUrlIn && typeof liveUrlIn.focus === 'function') liveUrlIn.focus();
                return;
            }
            proxyModeDraft = null;
            proxyUrlDraft = null;
            dnsTestResult = null;
            urlIn.value = sendUrl;
            setNetBusy(true);
            try {
                const r = await postTurbo('proxy', { mode: m, protocol: m === 'socks5' ? 'socks5' : (m === 'http' ? 'http' : ''), url: sendUrl });
                await handleProxyResult(r, `Outbound mode set to ${label}`);
            } finally {
                setNetBusy(false);
            }
        });
        modesRow.appendChild(b);
    }
    const saveBtn = domEl('button', { className: 'tb-btn', type: 'button', text: 'Save URL' });
    saveBtn.addEventListener('click', async () => {
        const raw = urlIn.value.trim();
        if (!raw) {
            showToast('Enter a proxy URL or switch to DIRECT / AUTO / CUSTOM DNS', 'warn');
            urlIn.focus();
            return;
        }
        const nextMode = /^socks/i.test(raw)
            ? 'socks5'
            : ((savedMode === 'direct' || savedMode === 'auto' || savedMode === 'dns' || savedMode === 'hosts') ? 'http' : savedMode);
        proxyModeDraft = null;
        proxyUrlDraft = null;
        setNetBusy(true);
        try {
            const r = await postTurbo('proxy', { mode: nextMode, url: raw });
            await handleProxyResult(r, 'Saved proxy URL');
        } finally {
            setNetBusy(false);
        }
    });
    const scanBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Scan Ports' });
    scanBtn.addEventListener('click', async () => {
        setNetBusy(true);
        try {
            const r = await postTurbo('cli-action', { action: 'net-probe' });
            await fetchCheck(false);
            showToast(r?.ok ? 'Scanned local VPN/proxy ports' : (r?.error || 'Port scan failed'), r?.ok ? 'ok' : 'err');
        } finally {
            setNetBusy(false);
        }
    });
    card.appendChild(modesRow);

    if (isDNSView) {
        const savedSrvs = Array.isArray(cfg.dns_servers) ? cfg.dns_servers : [];
        const curPrimary = dnsPrimaryDraft !== null ? dnsPrimaryDraft : (savedSrvs[0] || '');
        const curSecondary = dnsSecondaryDraft !== null ? dnsSecondaryDraft : (savedSrvs[1] || '');
        const curBootstrap = dnsBootstrapDraft !== null ? dnsBootstrapDraft : (cfg.dns_bootstrap || '');
        const curPreferV4 = dnsPreferIPv4Draft !== null ? dnsPreferIPv4Draft : (cfg.dns_prefer_ipv4 !== false);
        const presets = (Array.isArray(cfg.dns_presets) && cfg.dns_presets.length > 0) ? cfg.dns_presets : [
            { id: 'shecan_udp', label: 'Shecan (UDP)', dns_servers: ['178.22.122.100', '185.51.200.2'], dns_prefer_ipv4: true },
            { id: 'shecan_doh', label: 'Shecan (DoH)', dns_servers: ['https://free.shecan.ir/dns-query'], dns_bootstrap: '178.22.122.100', dns_prefer_ipv4: true },
            { id: 'electro_udp', label: 'Electro (UDP)', dns_servers: ['78.157.42.100', '78.157.42.101'], dns_prefer_ipv4: true },
            { id: 'cloudflare_doh', label: 'Cloudflare (DoH)', dns_servers: ['https://cloudflare-dns.com/dns-query'], dns_bootstrap: '1.1.1.1', dns_prefer_ipv4: true },
            { id: 'cloudflare_dot', label: 'Cloudflare (DoT)', dns_servers: ['tls://1.1.1.1:853', 'tls://1.0.0.1:853'], dns_prefer_ipv4: true },
            { id: 'adguard_doq', label: 'AdGuard (DoQ)', dns_servers: ['quic://dns.adguard-dns.com:853'], dns_bootstrap: '94.140.14.14', dns_prefer_ipv4: true },
        ];
        const dnsPrimaryIn = domEl('input', {
            className: 'tb-input', style: 'width:100%;',
            value: curPrimary,
            placeholder: 'Primary DNS: 178.22.122.100 · https://... · h3://... · tls://... · quic://... · sdns://...',
            attrs: { 'data-tb-focus': 'dns-primary-in' },
        });
        dnsPrimaryIn.addEventListener('input', () => { dnsPrimaryDraft = dnsPrimaryIn.value; });
        const dnsSecondaryIn = domEl('input', {
            className: 'tb-input', style: 'width:100%;',
            value: curSecondary,
            placeholder: 'Secondary / Failover DNS (optional, e.g. 185.51.200.2 or tcp://178.22.122.100:53)',
            attrs: { 'data-tb-focus': 'dns-secondary-in' },
        });
        dnsSecondaryIn.addEventListener('input', () => { dnsSecondaryDraft = dnsSecondaryIn.value; });
        const dnsBootstrapIn = domEl('input', {
            className: 'tb-input', style: 'width:100%;',
            value: curBootstrap,
            placeholder: 'Bootstrap DNS IP (optional for DoH/DoT/DoQ hostnames, e.g. 178.22.122.100 or 1.1.1.1)',
            attrs: { 'data-tb-focus': 'dns-bootstrap-in' },
        });
        dnsBootstrapIn.addEventListener('input', () => { dnsBootstrapDraft = dnsBootstrapIn.value; });
        const preferV4Chk = domEl('input', { type: 'checkbox' });
        preferV4Chk.checked = Boolean(curPreferV4);
        preferV4Chk.addEventListener('change', () => { dnsPreferIPv4Draft = preferV4Chk.checked; });

        const presetWrap = domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' });
        for (const p of presets) {
            const pb = domEl('button', { className: 'tb-btn sec', type: 'button', text: p.label, style: 'padding:4px 9px;font-size:12px;' });
            pb.addEventListener('click', () => {
                const srvs = Array.isArray(p.dns_servers) ? p.dns_servers : (Array.isArray(p.servers) ? p.servers : []);
                const pref = p.dns_prefer_ipv4 !== undefined ? p.dns_prefer_ipv4 : p.prefer_ipv4;
                dnsPrimaryDraft = srvs[0] || '';
                dnsSecondaryDraft = srvs[1] || '';
                dnsBootstrapDraft = p.dns_bootstrap || p.bootstrap || '';
                dnsPreferIPv4Draft = pref !== false;
                dnsTestResult = null;
                showToast(`Loaded ${p.label} — click Test DNS or Save & Apply DNS`, 'ok');
                renderModalBody();
            });
            presetWrap.appendChild(pb);
        }

        const buildDNSPayload = () => ({
            mode: 'dns',
            dns_servers: [dnsPrimaryIn.value, dnsSecondaryIn.value].map((s) => String(s || '').trim()).filter(Boolean),
            dns_bootstrap: String(dnsBootstrapIn.value || '').trim(),
            dns_prefer_ipv4: Boolean(preferV4Chk.checked),
        });

        const saveDnsBtn = domEl('button', { className: 'tb-btn', type: 'button', text: 'Save & Apply DNS', disabled: dnsTestBusy });
        saveDnsBtn.addEventListener('click', async () => {
            const payload = buildDNSPayload();
            if (!payload.dns_servers.length) {
                showToast('Enter at least one DNS server or select a preset', 'warn');
                dnsPrimaryIn.focus();
                return;
            }
            setNetBusy(true);
            saveDnsBtn.disabled = true;
            try {
                const r = await postTurbo('proxy', payload);
                if (r?.ok) {
                    proxyModeDraft = null;
                    dnsPrimaryDraft = null;
                    dnsSecondaryDraft = null;
                    dnsBootstrapDraft = null;
                    dnsPreferIPv4Draft = null;
                }
                await handleProxyResult(r, `Custom DNS active (${payload.dns_servers[0]})`);
            } finally {
                setNetBusy(false);
                saveDnsBtn.disabled = false;
            }
        });

        const testDnsBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: dnsTestBusy ? 'Testing DNS...' : 'Test DNS', disabled: dnsTestBusy });
        testDnsBtn.addEventListener('click', async () => {
            const payload = buildDNSPayload();
            if (!payload.dns_servers.length) {
                showToast('Enter at least one DNS server first', 'warn');
                dnsPrimaryIn.focus();
                return;
            }
            dnsTestBusy = true;
            dnsTestResult = null;
            renderModalBody();
            try {
                const res = await agyFetch(getRouterBase() + '/api/multi-account/proxy-test', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload),
                });
                dnsTestResult = await res.json().catch(() => ({ ok: false, error: 'Invalid response' }));
                showToast(dnsTestResult?.ok ? `DNS reachable (${dnsTestResult.latencyMs || 0}ms)` : (dnsTestResult?.error || 'DNS test failed'), dnsTestResult?.ok ? 'ok' : 'err');
            } catch (err) {
                dnsTestResult = { ok: false, error: String(err?.message || err || 'DNS test failed') };
                showToast(dnsTestResult.error, 'err');
            } finally {
                dnsTestBusy = false;
                renderModalBody();
            }
        });

        const dnsBox = domEl('div', { style: 'display:flex;flex-direction:column;gap:8px;padding-top:4px;' }, [
            domEl('div', { text: 'Anti-Sanction & Encrypted DNS (UDP · TCP · DoH · DoH3 · DoT · DoQ · DNSCrypt) — Enterprise Hub always connects directly.', style: 'font-size:12px;color:var(--tb-muted);' }),
            presetWrap,
            dnsPrimaryIn,
            dnsSecondaryIn,
            dnsBootstrapIn,
            domEl('label', { style: 'display:flex;align-items:center;gap:6px;font-size:12.5px;cursor:pointer;' }, [preferV4Chk, domEl('span', { text: 'Prefer IPv4 (A records) — recommended for anti-sanction SNI proxies' })]),
            domEl('div', { style: 'font-size:11.5px;line-height:1.45;color:var(--tb-muted);padding:8px 10px;border:1px solid var(--tb-border);border-radius:8px;' }, [
                domEl('div', { text: 'DNS Verification Guide (click Test DNS):', style: 'font-weight:700;margin-bottom:3px;color:var(--tb-fg);' }),
                domEl('div', { text: '• SNI Proxy ✓ (Shecan 178.22.122.*/185.51.200.*, Electro 78.157.42.*, or custom SNI IP) = Anti-sanction DNS active.' }),
                domEl('div', { text: '• Direct Google ⚠ (142.250.*/172.217.*/216.58.*) = Not rewritten by DNS (may return HTTP 403 without VPN).' }),
                domEl('div', { text: '• ISP Sinkhole ✕ (10.10.34.34–36) = Blocked by ISP — use DoH/DoT/DoQ or another anti-sanction DNS.' }),
            ]),
            domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [saveDnsBtn, testDnsBtn]),
        ]);
        if (dnsTestResult) {
            const probes = Array.isArray(dnsTestResult.dnsProbes) ? dnsTestResult.dnsProbes : [];
            const probeTxt = probes.map((pr) => {
                const ips = (pr.ips && pr.ips.length) ? pr.ips.join(', ') : (pr.error || 'fail');
                const tag = pr.route_kind === 'sni_proxy' ? '[SNI Proxy ✓]' : (pr.route_kind === 'google_direct' ? '[Direct Google ⚠]' : (pr.route_kind === 'sinkhole' ? '[ISP Sinkhole ✕]' : (pr.route_kind === 'custom_host' ? '[Custom Host ✓]' : '[Error ✕]')));
                return `${pr.host} → ${ips} ${tag}${pr.route_hint ? ' · ' + pr.route_hint : ''} (${pr.latency_ms || 0}ms${pr.protocol ? ' · ' + pr.protocol : ''})`;
            }).join('\n');
            dnsBox.appendChild(domEl('pre', {
                className: 'tb-pre',
                style: `color:${dnsTestResult.ok ? 'var(--tb-green)' : 'var(--tb-red, #ef4444)'};`,
                text: `${dnsTestResult.ok ? '✓ Connected' : '✕ Failed'} via ${dnsTestResult.redactedProxy || 'DNS'} (${dnsTestResult.latencyMs || 0}ms${dnsTestResult.dnsLatencyMs ? `, DNS ${dnsTestResult.dnsLatencyMs}ms` : ''})${dnsTestResult.statusCode ? ` · HTTP ${dnsTestResult.statusCode}` : ''}${dnsTestResult.error ? `\nError: ${dnsTestResult.error}` : ''}${probeTxt ? '\n' + probeTxt : ''}`,
            }));
        }
        card.appendChild(dnsBox);
    } else if (isHostsView) {
        const curHostIP = hostIPDraft !== null ? hostIPDraft : (cfg.host_ip || '');
        const savedRules = Array.isArray(cfg.host_rules) ? cfg.host_rules.join('\n') : '';
        const curHostRules = hostRulesDraft !== null ? hostRulesDraft : savedRules;
        const defPatterns = Array.isArray(cfg.default_host_patterns) && cfg.default_host_patterns.length
            ? cfg.default_host_patterns.join(', ')
            : '*.googleapis.com, accounts.google.com, *.gvt1.com, dl.google.com, *.googleusercontent.com, github.com, api.github.com, *.githubusercontent.com';
        const hostIPIn = domEl('input', {
            className: 'tb-input', style: 'width:100%;',
            value: curHostIP,
            placeholder: 'Target SNI-Proxy IP (e.g. 203.0.113.10 — maps all Google/Antigravity domains except Enterprise Hub)',
            attrs: { 'data-tb-focus': 'host-ip-in' },
        });
        hostIPIn.addEventListener('input', () => { hostIPDraft = hostIPIn.value; });
        const hostRulesIn = domEl('textarea', {
            className: 'tb-input', style: 'width:100%;min-height:68px;font-family:monospace;font-size:12px;',
            value: curHostRules,
            placeholder: 'Optional per-domain overrides (/etc/hosts "IP domain" or "domain=IP", one per line)',
            attrs: { 'data-tb-focus': 'host-rules-in' },
        });
        hostRulesIn.addEventListener('input', () => { hostRulesDraft = hostRulesIn.value; });
        const buildHostsPayload = () => ({
            mode: 'hosts',
            host_ip: String(hostIPIn.value || '').trim(),
            host_rules: String(hostRulesIn.value || '').split('\n').map((s) => s.trim()).filter(Boolean),
        });
        const saveHostsBtn = domEl('button', { className: 'tb-btn', type: 'button', text: 'Save & Apply Host IP', disabled: hostTestBusy });
        saveHostsBtn.addEventListener('click', async () => {
            const payload = buildHostsPayload();
            if (!payload.host_ip && !payload.host_rules.length) {
                showToast('Enter a target SNI-Proxy IP or at least one host rule', 'warn');
                hostIPIn.focus();
                return;
            }
            setNetBusy(true);
            saveHostsBtn.disabled = true;
            try {
                const r = await postTurbo('proxy', payload);
                if (r?.ok) {
                    proxyModeDraft = null;
                    hostIPDraft = null;
                    hostRulesDraft = null;
                }
                await handleProxyResult(r, `Custom Host IP active (${payload.host_ip || 'rules'})`);
            } finally {
                setNetBusy(false);
                saveHostsBtn.disabled = false;
            }
        });
        const testHostsBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: hostTestBusy ? 'Testing Host IP...' : 'Test Host IP', disabled: hostTestBusy });
        testHostsBtn.addEventListener('click', async () => {
            const payload = buildHostsPayload();
            if (!payload.host_ip && !payload.host_rules.length) {
                showToast('Enter a target SNI-Proxy IP or rule first', 'warn');
                hostIPIn.focus();
                return;
            }
            hostTestBusy = true;
            hostTestResult = null;
            renderModalBody();
            try {
                const res = await agyFetch(getRouterBase() + '/api/multi-account/proxy-test', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload),
                });
                hostTestResult = await res.json().catch(() => ({ ok: false, error: 'Invalid response' }));
                showToast(hostTestResult?.ok ? `Host IP reachable (${hostTestResult.latencyMs || 0}ms)` : (hostTestResult?.error || 'Host IP test failed'), hostTestResult?.ok ? 'ok' : 'err');
            } catch (err) {
                hostTestResult = { ok: false, error: String(err?.message || err || 'Host IP test failed') };
                showToast(hostTestResult.error, 'err');
            } finally {
                hostTestBusy = false;
                renderModalBody();
            }
        });
        const hostsBox = domEl('div', { style: 'display:flex;flex-direction:column;gap:8px;padding-top:4px;' }, [
            domEl('div', { text: 'Custom Host / SNI IP Override — Applies to Google/Antigravity/GitHub only; Enterprise Hub ALWAYS connects directly.', style: 'font-size:12px;color:var(--tb-muted);' }),
            domEl('div', { text: `Default mapped domains: ${defPatterns}`, style: 'font-size:11.5px;color:var(--tb-muted);font-family:monospace;' }),
            hostIPIn,
            hostRulesIn,
            domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [saveHostsBtn, testHostsBtn]),
        ]);
        if (hostTestResult) {
            const probes = Array.isArray(hostTestResult.dnsProbes) ? hostTestResult.dnsProbes : [];
            const probeTxt = probes.map((pr) => `${pr.host} → ${(pr.ips && pr.ips.length) ? pr.ips.join(', ') : (pr.error || 'fail')} [${pr.route_hint || pr.route_kind || 'Hosts/SNI'}]`).join('\n');
            hostsBox.appendChild(domEl('pre', {
                className: 'tb-pre',
                style: `color:${hostTestResult.ok ? 'var(--tb-green)' : 'var(--tb-red, #ef4444)'};`,
                text: `${hostTestResult.ok ? '✓ Connected' : '✕ Failed'} via ${hostTestResult.redactedProxy || 'hosts'} (${hostTestResult.latencyMs || 0}ms)${hostTestResult.statusCode ? ` · HTTP ${hostTestResult.statusCode}` : ''}${hostTestResult.error ? `\nError: ${hostTestResult.error}` : ''}${probeTxt ? '\n' + probeTxt : ''}`,
            }));
        }
        card.appendChild(hostsBox);
    } else {
        card.appendChild(domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [urlIn, saveBtn, scanBtn]));
        if (Array.isArray(net.candidates) && net.candidates.length > 0) {
            for (const c of net.candidates.slice(0, 16)) {
                const useBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Use' });
                useBtn.addEventListener('click', async () => {
                    proxyModeDraft = null;
                    await postTurbo('proxy', { mode: c.url.startsWith('socks') ? 'socks5' : 'http', url: c.url });
                    showToast(`Selected proxy ${c.url}`, 'ok');
                    await fetchCheck(false);
                });
                card.appendChild(domEl('div', { className: 'tb-div-row' }, [
                    domEl('span', { text: `${c.label || c.url} (${c.source || ''})`, style: 'font-size:13px;' }),
                    useBtn,
                ]));
            }
        }
    }
    nodes.push(card);

    if (typeof renderNetworkLabSection === 'function') {
        renderNetworkLabSection(nodes, cfg);
    }

    // Network & AI Speed Benchmark Card
    const latBtn = domEl('button', { className: 'tb-btn', type: 'button', text: 'Latency Bench (Proxy vs Direct)' });
    latBtn.addEventListener('click', async () => {
        latBtn.disabled = true;
        benchOutputText = 'Running Google endpoint latency benchmark...';
        renderModalBody();
        const r = await postTurbo('cli-action', { action: 'latency-bench' });
        latBtn.disabled = false;
        benchOutputText = r.ok ? (r.output || 'Done') : (r.error || 'Benchmark failed');
        showToast(r.ok ? 'Latency benchmark complete' : benchOutputText, r.ok ? 'ok' : 'err');
        renderModalBody();
    });
    const fullBenchBtn = !isWin ? domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Full AI Speed Benchmark (Linux)' }) : null;
    if (fullBenchBtn) {
        fullBenchBtn.addEventListener('click', async () => {
            fullBenchBtn.disabled = true;
            benchOutputText = 'Running full AI speed benchmark (TTFT, Context, LS)...';
            renderModalBody();
            const r = await postTurbo('cli-action', { action: 'benchmark' });
            fullBenchBtn.disabled = false;
            benchOutputText = r.ok ? (r.output || 'Complete') : (r.error || 'Benchmark failed');
            showToast(r.ok ? 'Full AI benchmark complete' : benchOutputText, r.ok ? 'ok' : 'err');
            renderModalBody();
        });
    }
    nodes.push(domEl('div', { className: 'tb-card' }, [
        domEl('div', { text: 'Network & AI Speed Benchmark', style: 'font-weight:700;font-size:13.5px;' }),
        domEl('div', { text: 'Test endpoint RTT through your active proxy/direct connection or measure full AI TTFT speed.', style: 'font-size:11.5px;color:var(--tb-muted);' }),
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [latBtn, fullBenchBtn]),
        benchOutputText ? domEl('pre', { className: 'tb-pre', text: benchOutputText }) : null,
    ]));
}

function renderErrorsTab(nodes) {
    const searchIn = domEl('input', { className: 'tb-input', style: 'flex:1 1 180px;min-width:0;max-width:100%;', value: errSearchQuery, placeholder: 'Filter by Error ID (ERR-...), Corr ID (CORR-...), Cascade ID, or account/model...', attrs: { 'data-tb-focus': 'errors-search' } });
    searchIn.addEventListener('input', () => { errSearchQuery = searchIn.value; });
    const catSelect = domEl('select', { className: 'tb-input', style: 'max-width:100%;min-width:0;flex:0 1 210px;' }, [
        ['no_spam', 'Hide Spam (No security_block)'],
        ['all', 'All Categories'],
        ['http_error', 'http_error'],
        ['routing_decision', 'routing_decision'],
        ['catalog_shrink', 'catalog_shrink'],
        ['stall', 'stall (Watchdog)'],
        ['proxy_error', 'proxy_error'],
        ['oauth_flow', 'oauth_flow'],
        ['eligibility_diag', 'eligibility_diag'],
        ['gateway_error', 'gateway_error'],
        ['patch_error', 'patch_error'],
        ['updater_error', 'updater_error'],
        ['startup', 'startup'],
        ['security_block', 'security_block'],
    ].map(([val, lbl]) => {
        const opt = domEl('option', { value: val, text: lbl });
        if (errCategoryFilter === val) opt.selected = true;
        return opt;
    }));
    catSelect.addEventListener('change', () => { errCategoryFilter = catSelect.value; void fetchErrors(false); });
    const findBtn = domEl('button', { className: 'tb-btn', type: 'button', text: 'Search' });
    findBtn.addEventListener('click', () => { errSearchQuery = searchIn.value.trim(); void fetchErrors(false); });
    const clrBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Clear' });
    clrBtn.addEventListener('click', () => { errSearchQuery = ''; errCategoryFilter = 'no_spam'; void fetchErrors(false); });
    const refBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: '↻ Refresh' });
    refBtn.addEventListener('click', () => { void fetchErrors(true); });
    const daemonLogBtn = domEl('button', { className: errIncludeDaemon ? 'tb-btn' : 'tb-btn sec', type: 'button', text: errIncludeDaemon ? 'Log: Daemon' : 'Log: App/IDE' });
    daemonLogBtn.addEventListener('click', () => { errIncludeDaemon = !errIncludeDaemon; void fetchErrors(false); });
    const isVerbose = String(lastTurboState?.daemonLogLevel || 'info').toLowerCase() === 'debug';
    const verboseBtn = domEl('button', { className: isVerbose ? 'tb-btn' : 'tb-btn sec', type: 'button', text: isVerbose ? 'Verbose Daemon Log: ON' : 'Verbose Daemon Log: OFF' });
    verboseBtn.addEventListener('click', async () => {
        verboseBtn.disabled = true;
        const r = await postTurbo('cli-action', { action: 'verbose-log', level: isVerbose ? 'info' : 'debug' });
        verboseBtn.disabled = false;
        showToast(r.ok ? `Daemon log level: ${r.level}` : (r.error || 'Failed updating log level'), r.ok ? 'ok' : 'err');
        await fetchCheck(false);
    });
    const exportBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: diagBundleBusy ? 'Exporting Bundle...' : 'Export Diagnostics Bundle', disabled: diagBundleBusy });
    exportBtn.addEventListener('click', () => { diagBundleConfirm = !diagBundleConfirm; renderModalBody(); });
    const autoBtn = domEl('button', { className: errAutoEnabled ? 'tb-btn' : 'tb-btn sec', type: 'button', text: errAutoEnabled ? 'Auto 5s: ON' : 'Auto 5s: OFF' });
    autoBtn.addEventListener('click', () => {
        errAutoEnabled = !errAutoEnabled;
        if (errAutoTimer) { clearInterval(errAutoTimer); errAutoTimer = null; }
        if (errAutoEnabled) errAutoTimer = setInterval(() => {
            if (!document.hidden && activeTab === 'errors' && document.getElementById('suite-turbo-modal-backdrop')) {
                void fetchErrors(false, true);
            }
        }, 5000);
        renderModalBody();
    });
    searchIn.addEventListener('keydown', (e) => { if (e.key === 'Enter') { errSearchQuery = searchIn.value.trim(); void fetchErrors(false); } });

    const listChildren = [
        domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [searchIn, catSelect, findBtn, clrBtn, refBtn, autoBtn]),
        domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [daemonLogBtn, verboseBtn, exportBtn]),
    ];
    if (diagBundleConfirm) {
        const confirmGoBtn = domEl('button', { className: 'tb-btn', type: 'button', text: diagBundleBusy ? 'Packaging...' : 'Confirm Privacy & Export ZIP', disabled: diagBundleBusy });
        confirmGoBtn.addEventListener('click', async () => {
            diagBundleBusy = true;
            renderModalBody();
            try {
                const data = await postTurbo('diagnostics-bundle', {});
                diagBundleConfirm = false;
                if (data?.ok) {
                    diagBundleResult = data;
                    showToast(`Diagnostics zip saved (${Math.round((data.sizeBytes || 0) / 1024)} KB)`, 'ok', 4500);
                } else {
                    const errTxt = data?.error || 'Bundle export failed';
                    diagBundleResult = { error: errTxt };
                    showToast(errTxt, 'err', 6000);
                }
            } catch (e) {
                const errTxt = `Bundle export failed: ${e?.message || 'network'}`;
                diagBundleResult = { error: errTxt };
                showToast(errTxt, 'err', 6000);
            } finally {
                diagBundleBusy = false;
                renderModalBody();
            }
        });
        const cancelExpBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Cancel' });
        cancelExpBtn.addEventListener('click', () => { diagBundleConfirm = false; renderModalBody(); });
        listChildren.push(domEl('div', { className: 'tb-row', style: 'flex-direction:column;align-items:flex-start;gap:6px;' }, [
            domEl('div', { text: 'Privacy Check: Includes 7d redacted errors, daemon/App/IDE log tails, net-probe, and masked accounts (zero OAuth tokens or raw emails).', style: 'font-size:12.5px;color:var(--tb-muted);' }),
            domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [confirmGoBtn, cancelExpBtn]),
        ]));
    }
    if (diagBundleResult?.path) {
        const copyPathBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Copy ZIP Path' });
        copyPathBtn.addEventListener('click', async () => {
            const copyFn = window.__AntigravitySuiteUICommon?.copyTextSafe;
            const ok = copyFn ? await copyFn(diagBundleResult.path) : await navigator.clipboard?.writeText(diagBundleResult.path).then(() => true).catch(() => false);
            if (ok) showToast('Copied diagnostics bundle path', 'ok', 2500);
        });
        listChildren.push(domEl('div', { className: 'tb-row', style: 'justify-content:space-between;gap:8px;flex-wrap:wrap;' }, [
            domEl('span', { text: `Saved: ${diagBundleResult.path} (${diagBundleResult.errorCount || 0} errors, ${Math.round((diagBundleResult.sizeBytes || 0) / 1024)} KB)`, style: 'font-size:12.5px;overflow-wrap:anywhere;' }),
            copyPathBtn,
        ]));
    } else if (diagBundleResult?.error) {
        listChildren.push(domEl('div', { className: 'tb-row', style: 'color:var(--tb-red);font-size:12.5px;overflow-wrap:anywhere;', text: diagBundleResult.error }));
    }
    const listCard = domEl('div', { className: 'tb-card' }, listChildren);
    if (!errResults.length) {
        listCard.appendChild(domEl('div', { text: 'No matching errors found. Click ↻ Refresh to reload latest logs.', style: 'color:var(--tb-muted);font-size:13px;' }));
    } else {
        for (const er of errResults.slice(0, 15)) {
            const chainTxt = (er.requestedAccount && er.actualAccount && er.requestedAccount !== er.actualAccount)
                ? `${er.requestedAccount} -> ${er.actualAccount}`
                : (er.account || 'N/A');
            const copyBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Copy' });
            copyBtn.addEventListener('click', async () => {
                const copyFn = window.__AntigravitySuiteUICommon?.copyTextSafe;
                const txt = JSON.stringify(er, null, 2);
                const ok = copyFn ? await copyFn(txt) : await navigator.clipboard?.writeText(txt).then(() => true).catch(() => false);
                if (ok) showToast(`Copied ${er.errorId || 'error entry'}`, 'ok', 2500);
            });
            const errIdBadge = domEl('button', {
                type: 'button',
                text: er.errorId || 'ERR-LEGACY',
                style: 'background:none;border:none;padding:2px;cursor:pointer;font-weight:700;color:var(--tb-red);font-family:monospace;font-size:12.5px;text-decoration:underline;',
                attrs: { title: 'Click to copy Error ID' },
            });
            errIdBadge.addEventListener('click', async () => {
                const idVal = er.errorId || '';
                if (!idVal) return;
                const copyFn = window.__AntigravitySuiteUICommon?.copyTextSafe;
                const ok = copyFn ? await copyFn(idVal) : await navigator.clipboard?.writeText(idVal).then(() => true).catch(() => false);
                if (ok) showToast(`Copied Error ID ${idVal}`, 'ok', 2200);
            });
            const catBadge = er.category === 'empty_model_output' ? 'EMPTY OUTPUT' : (er.statusCode === 403 ? '403 VERIFY' : (er.statusCode ? `HTTP ${er.statusCode}` : (er.category || 'EVENT')));
            const metaBadges = [
                errIdBadge,
                domEl('span', { className: 'tb-badge', text: catBadge, style: 'color:var(--tb-red);' }),
                er.category ? domEl('span', { className: 'tb-badge', text: er.category }) : null,
                er.repeated > 1 ? domEl('span', { className: 'tb-badge', text: `×${er.repeated}` }) : null,
                er.corrId ? domEl('span', { className: 'tb-badge', text: er.corrId }) : null,
                domEl('span', { className: 'tb-badge', text: er.model || 'unknown' }),
                domEl('span', { text: er.localTime || er.ts || '', style: 'font-size:13px;color:var(--tb-red);' }),
            ];
            listCard.appendChild(domEl('div', { className: 'tb-row', style: 'align-items:flex-start;background:rgba(242,139,130,0.12);border-color:rgba(242,139,130,0.55);' }, [
                domEl('div', { style: 'display:flex;flex-direction:column;gap:3px;min-width:0;flex:1 1 220px;max-width:100%;' }, [
                    domEl('div', { style: 'display:flex;align-items:center;gap:6px;flex-wrap:wrap;' }, metaBadges),
                    domEl('div', { text: `[${chainTxt}] ${er.error || ''}`, style: 'font-size:12.5px;color:var(--tb-red);overflow-wrap:anywhere;' }),
                ]),
                copyBtn,
            ]));
        }
    }
    nodes.push(listCard);
    if (errLogTail) {
        nodes.push(domEl('div', { className: 'tb-card' }, [
            domEl('div', { text: errIncludeDaemon ? 'Live Daemon Log Tail' : 'Live Logs Tail', style: 'font-weight:700;' }),
            domEl('pre', { className: 'tb-pre', text: errLogTail }),
        ]));
    }
}

let lastModalPollSig = '';
function computeModalPollSig(isDark) {
    const curTgt = getViewTarget();
    const st = getTargetStatus(curTgt);
    const suSt = getSelfUpdateStatus();
    const accSig = (lastAccState?.accounts || []).map((a) => `${a.email || ''}:${a.license_status || ''}:${a.is_primary ? 1 : 0}:${(a.quotas || []).length}`).join(',');
    return [
        activeTab,
        curTgt,
        isDark ? '1' : '0',
        lastInfo?.currentVersion || '',
        lastInfo?.latestVersion || '',
        lastTurboState?.turbo?.version || '',
        lastTurboState?.turbo?.latestVersion || '',
        lastTurboState?.turbo?.updateAvailable ? '1' : '0',
        suSt?.stage || '',
        suSt?.progress || '',
        suSt?.updating ? '1' : '0',
        suSt?.error || '',
        serverReconnectState?.active ? '1' : '0',
        serverReconnectState?.attempt || 0,
        serverReconnectState?.error || '',
        st?.stage || '',
        st?.progress || '',
        st?.updating ? '1' : '0',
        st?.message || '',
        st?.error || '',
        lastAccState?.active_default || '',
        lastAccState?.active_app || '',
        lastAccState?.active_ide || '',
        accSig,
        errResults?.length || 0,
        errResults?.[0]?.errorId || '',
        errLogTail?.length || 0,
        errCategoryFilter,
        errIncludeDaemon ? '1' : '0',
        diagBundleConfirm ? '1' : '0',
        diagBundleBusy ? '1' : '0',
        diagBundleResult?.path || '',
        lastTurboState?.daemonLogLevel || '',
        lastShareSummary?.total || 0,
        lastShareSummary?.serverEnabled ? '1' : '0',
        (lastTurboState?.patches?.app || []).map((p) => `${p.id}:${p.installed}:${p.outdated}`).join(','),
        (lastTurboState?.patches?.ide || []).map((p) => `${p.id}:${p.installed}:${p.outdated}`).join(','),
    ].join('|');
}

function renderModalBody(opts = {}) {
    const sheet = document.getElementById('suite-turbo-modal-sheet');
    const body = document.getElementById('suite-turbo-modal-body');
    if (!body || !sheet) return;
    const isDark = detectIsDarkTheme();
    const pollSig = computeModalPollSig(isDark);
    if (opts && opts.fromPoll && pollSig === lastModalPollSig && body.childElementCount > 0) {
        return;
    }
    lastModalPollSig = pollSig;
    destroyRtlFontAutocompletes();
    sheet.classList.toggle('tb-dark', isDark);
    sheet.classList.toggle('tb-light', !isDark);

    const navRow = document.getElementById('suite-turbo-nav');
    if (navRow) {
        const appOutCnt = (lastTurboState?.patches?.app || []).filter((p) => p.installed && p.outdated).length;
        const ideOutCnt = (lastTurboState?.patches?.ide || []).filter((p) => p.installed && p.outdated).length;
        const totOutCnt = appOutCnt + ideOutCnt;
        navRow.querySelectorAll('.tb-nav-btn').forEach((b) => {
            const tid = b.getAttribute('data-tab');
            b.classList.toggle('active', tid === activeTab);
            if (tid === 'patches') b.textContent = totOutCnt > 0 ? `Patches & Updates (${totOutCnt})` : 'Patches & Updates';
        });
    }
    const segRow = document.getElementById('suite-turbo-target-seg');
    if (segRow) segRow.querySelectorAll('.tb-seg-btn').forEach((b) => b.classList.toggle('active', b.getAttribute('data-tgt') === getViewTarget()));

    const tabMetaMap = {
        control: ['Control Center', 'System health, server updates, and shared controls.'],
        patches: ['Patches & Updates', 'Inspect, apply, or verify suite binary patches.'],
        accounts: ['Accounts & Quotas', 'Manage Google accounts, failover, and workload distribution.'],
        models: ['Custom Models', 'Configure external OpenAI/Anthropic/Gemini compatible endpoints.'],
        codex: ['OpenAI Codex', 'Manage ChatGPT Codex OAuth & CLI imported sessions.'],
        gemini_key: ['Gemini Key', 'Manage paid Google Gemini API keys for fallback routing.'],
        media_voice: ['Media & Voice', 'Standalone Gemini TTS, Lyria Music (v1beta), and Image models with multi-key load balancing.'],
        enterprise: ['Enterprise Hub', 'Connect to your organization Antigravity Enterprise Hub server with personal Gemini & Claude quotas.'],
        rtl: ['RTL & Reading', 'Configure right-to-left typography and font preferences.'],
        flags: ['Flags & Usage', 'Feature flags, model pricing, and usage telemetry.'],
        backups: ['Backups & Data', 'Manage local patch backups and configuration snapshots.'],
        network: ['Network & Proxy', 'Configure Anti-Sanction / Custom DNS, SOCKS5/HTTP proxy, and reachability checks.'],
        errors: ['Errors & Traffic', 'Live error diagnostics, request logs, and trace IDs.'],
    };
    const [tabTitle, tabSub] = tabMetaMap[activeTab] || ['Control Center', 'Antigravity Suite settings.'];
    const titleEl = document.getElementById('suite-turbo-page-title');
    if (titleEl) titleEl.textContent = tabTitle;
    const subEl = document.getElementById('suite-turbo-page-sub');
    if (subEl) subEl.textContent = tabSub;

    const prevBodyScroll = body.scrollTop;
    const actEl = document.activeElement;
    const focusKey = actEl && body.contains(actEl) ? (actEl.getAttribute('data-tb-focus') || '') : '';
    const selStart = focusKey && typeof actEl.selectionStart === 'number' ? actEl.selectionStart : null;
    const selEnd = focusKey && typeof actEl.selectionEnd === 'number' ? actEl.selectionEnd : null;
    const info = lastInfo || { target: getViewTarget(), currentVersion: 'Unknown', latestVersion: 'Unknown' };
    const nodes = [];
    if (activeTab === 'control') renderControlCenterTab(info, lastTurboState, nodes);
    else if (activeTab === 'accounts') renderAccountsTab(lastTurboState, nodes);
    else if (activeTab === 'models') renderCustomModelsTab(lastTurboState, nodes);
    else if (activeTab === 'codex') renderCodexTab(lastTurboState, nodes);
    else if (activeTab === 'gemini_key') renderGeminiKeyTab(lastTurboState, nodes);
    else if (activeTab === 'media_voice') renderMediaVoiceTab(lastTurboState, nodes);
    else if (activeTab === 'enterprise') renderEnterpriseTab(lastTurboState, nodes);
    else if (activeTab === 'patches') renderPatchesAndUpdatesTab(info, lastTurboState, nodes);
    else if (activeTab === 'rtl') renderRtlTab(lastTurboState, nodes);
    else if (activeTab === 'flags') renderFlagsAndUsageTab(lastTurboState, nodes);
    else if (activeTab === 'backups') renderBackupsTab(lastTurboState, nodes);
    else if (activeTab === 'network') renderNetworkTab(lastTurboState, nodes);
    else renderErrorsTab(nodes);
    body.replaceChildren(...nodes);
    body.scrollTop = scrollResetPending ? 0 : prevBodyScroll;
    scrollResetPending = false;
    if (focusKey) {
        const safeFocusKey = (typeof CSS !== 'undefined' && typeof CSS.escape === 'function')
            ? CSS.escape(focusKey)
            : focusKey.replace(/["\\]/g, '\\$&');
        const nextEl = body.querySelector(`[data-tb-focus="${safeFocusKey}"]`);
        if (nextEl && typeof nextEl.focus === 'function') {
            nextEl.focus({ preventScroll: true });
            if (selStart !== null && typeof nextEl.setSelectionRange === 'function') {
                try { nextEl.setSelectionRange(selStart, selEnd ?? selStart); } catch (_) {}
            }
        }
    }
    renderToastSlot();
}

function openUpdaterModal() {
    markBadgeSeen();
    updateButtonVisual();
    ensureStyles();
    const existingBd = document.getElementById('suite-turbo-modal-backdrop');
    if (existingBd) {
        if (!existingBd.classList.contains('tb-closing')) return;
        existingBd.remove();
    }
    if (!viewTarget) viewTarget = detectTarget();

    const seg = domEl('div', { id: 'suite-turbo-target-seg', className: 'tb-seg' });
    for (const [k, lbl] of [['app', 'App'], ['ide', 'IDE']]) {
        const sb = domEl('button', { className: `tb-seg-btn${getViewTarget() === k ? ' active' : ''}`, type: 'button', text: lbl, attrs: { 'data-tgt': k } });
        sb.addEventListener('click', () => { viewTarget = k; renderModalBody(); void fetchCheck(false); });
        seg.appendChild(sb);
    }

    const modalScope = (typeof window !== 'undefined' && window.__AntigravityRuntimeTS?.DisposableScope)
        ? new window.__AntigravityRuntimeTS.DisposableScope()
        : null;
    const prevBodyOverflow = document.body?.style?.overflow || '';
    if (document.body?.style) document.body.style.overflow = 'hidden';
    const closeBtn = domEl('button', { className: 'tb-close-icon-btn', type: 'button', text: '✕', attrs: { 'aria-label': 'Close settings', title: 'Close' } });
    const closeModal = () => {
        const bdEl = document.getElementById('suite-turbo-modal-backdrop');
        if (!bdEl || bdEl.classList.contains('tb-closing')) return;
        if (document.body?.style) document.body.style.overflow = prevBodyOverflow;
        destroyRtlFontAutocompletes();
        stopCodexOAuthPoll();
        stopSelfUpdatePoll();
        if (typeof stopNetLabPoll === 'function') stopNetLabPoll();
        revokeMediaTestURLs();
        if (errAutoTimer) { clearInterval(errAutoTimer); errAutoTimer = null; errAutoEnabled = false; }
        proxyModeDraft = null;
        dnsPrimaryDraft = null;
        dnsSecondaryDraft = null;
        dnsBootstrapDraft = null;
        dnsPreferIPv4Draft = null;
        dnsTestResult = null;
        lastModalPollSig = '';
        if (modalScope) modalScope.dispose();
        else if (modalEscapeHandler) { window.removeEventListener('keydown', modalEscapeHandler); modalEscapeHandler = null; }
        bdEl.classList.add('tb-closing');
        setTimeout(() => { if (bdEl.isConnected) bdEl.remove(); }, 135);
    };
    closeBtn.addEventListener('click', closeModal);
    modalEscapeHandler = (ev) => { if (ev.key === 'Escape') closeModal(); };
    if (modalScope) modalScope.on(window, 'keydown', modalEscapeHandler);
    else window.addEventListener('keydown', modalEscapeHandler);

    const sections = [
        ['Settings', [
            ['control', 'Control Center'],
            ['patches', 'Patches & Updates'],
            ['accounts', 'Accounts & Quotas'],
            ['rtl', 'RTL & Reading'],
            ['flags', 'Flags & Usage'],
        ]],
        ['Providers', [
            ['models', 'Custom Models'],
            ['codex', 'OpenAI Codex'],
            ['gemini_key', 'Gemini Key'],
            ['media_voice', 'Media & Voice'],
            ['enterprise', 'Enterprise Hub'],
        ]],
        ['System', [
            ['backups', 'Backups & Data'],
            ['network', 'Network & Proxy'],
            ['errors', 'Errors & Traffic'],
        ]],
    ];
    const nav = domEl('div', { id: 'suite-turbo-nav', className: 'tb-sidebar' }, [
        domEl('div', { className: 'tb-side-top' }, [
            domEl('span', { className: 'tb-side-brand', text: 'Settings' }),
            seg,
        ]),
    ]);
    for (const [secTitle, tabs] of sections) {
        nav.appendChild(domEl('div', { className: 'tb-nav-sec', text: secTitle }));
        for (const [id, lbl] of tabs) {
            const tb = domEl('button', { className: `tb-nav-btn${activeTab === id ? ' active' : ''}`, type: 'button', text: lbl, attrs: { 'data-tab': id } });
            tb.addEventListener('click', () => {
                activeTab = id;
                scrollResetPending = true;
                try { tb.scrollIntoView({ inline: 'center', block: 'nearest' }); } catch (_) {}
                renderModalBody();
                if (id === 'errors') void fetchErrors(false);
                if (id === 'media_voice') void fetchMediaVoiceData(true);
                if (id === 'backups' && !cliBackups.length) {
                    void postTurbo('cli-action', { action: 'backups-list' }).then((lr) => { if (lr.ok) { cliBackups = lr.backups || []; renderModalBody(); } });
                }
            });
            nav.appendChild(tb);
        }
    }
    nav.appendChild(domEl('div', { className: 'tb-side-foot' }, [
        makeGithubLinkEl('★ Star on GitHub'),
        domEl('span', { style: 'font-size:11px;color:var(--tb-muted);', text: 'Turbo' }),
    ]));

    const isDark = detectIsDarkTheme();
    const sheet = domEl('div', {
        id: 'suite-turbo-modal-sheet',
        className: isDark ? 'tb-dark' : 'tb-light',
        attrs: { role: 'dialog', 'aria-modal': 'true', tabindex: '-1' },
    }, [
        domEl('div', { className: 'tb-split' }, [
            nav,
            domEl('div', { className: 'tb-main' }, [
                domEl('div', { className: 'tb-page-hdr' }, [
                    domEl('div', { style: 'min-width:0;flex:1;' }, [
                        domEl('div', { id: 'suite-turbo-page-title', className: 'tb-page-title', text: 'Control Center' }),
                        domEl('div', { id: 'suite-turbo-page-sub', className: 'tb-page-sub', text: 'System health, server updates, and shared controls.' }),
                    ]),
                    closeBtn,
                ]),
                domEl('div', { id: 'suite-turbo-toast-slot' }),
                domEl('div', { id: 'suite-turbo-modal-body', className: 'tb-body' }),
            ]),
        ]),
    ]);

    const backdrop = domEl('div', { id: 'suite-turbo-modal-backdrop' }, [sheet]);
    backdrop.addEventListener('click', (e) => { if (e.target === backdrop) closeModal(); });
    document.body.appendChild(backdrop);
    renderModalBody();
    try { sheet.focus({ preventScroll: true }); } catch (_) {}
    void fetchCheck(false);
    void fetchShareSummary().then((s) => { if (s && activeTab === 'control') renderModalBody(); });
}

const _updaterLifecycleScope = (typeof window !== 'undefined' && window.__AntigravityRuntimeTS?.DisposableScope)
    ? new window.__AntigravityRuntimeTS.DisposableScope()
    : null;

function startLifecycle() {
    getOrMountButton();
    const floatingFallbackTimer = setTimeout(() => {
        _turboFloatingFallbackAllowed = true;
        getOrMountButton();
    }, 4000);
    if (_updaterLifecycleScope) _updaterLifecycleScope.add(() => clearTimeout(floatingFallbackTimer));
    if (_updaterLifecycleScope) _updaterLifecycleScope.add(() => stopFloatingMigrateTimer());
    void fetchCheck(false);
    if (!pollTimer) {
        pollTimer = setInterval(() => { if (!document.hidden) void fetchCheck(false); }, 6 * 3600 * 1000);
        if (_updaterLifecycleScope) _updaterLifecycleScope.add(() => { if (pollTimer) { clearInterval(pollTimer); pollTimer = null; } });
    }
    const onFlagsUpd = () => updateButtonVisual();
    const onRtlUpd = () => { if (activeTab === 'rtl') renderModalBody(); };
    const onVisChange = () => { if (!document.hidden) getOrMountButton(); };
    const onOpenTab = (ev) => {
        const reqTab = ev?.detail?.tab;
        if (reqTab) activeTab = String(reqTab);
        if (ev?.detail?.endpointId) cmManagingEndpointId = String(ev.detail.endpointId);
        openUpdaterModal();
        renderModalBody();
        if (activeTab === 'models') void loadCustomModelsData();
    };
    if (_updaterLifecycleScope) {
        _updaterLifecycleScope.on(window, 'suite:flags-updated', onFlagsUpd);
        _updaterLifecycleScope.on(window, 'suite:rtl-updated', onRtlUpd);
        _updaterLifecycleScope.on(window, 'antigravity:open-turbo-tab', onOpenTab);
        _updaterLifecycleScope.on(document, 'visibilitychange', onVisChange);
        window.addEventListener('pagehide', () => {
            stopFastPoll();
            stopCodexOAuthPoll();
            stopSelfUpdateTimers();
            stopFloatingMigrateTimer();
            if (typeof stopNetLabPoll === 'function') stopNetLabPoll();
            _updaterLifecycleScope.dispose();
        }, { once: true });
    } else {
        window.addEventListener('suite:flags-updated', onFlagsUpd);
        window.addEventListener('suite:rtl-updated', onRtlUpd);
        window.addEventListener('antigravity:open-turbo-tab', onOpenTab);
        document.addEventListener('visibilitychange', onVisChange);
        window.addEventListener('pagehide', () => { stopFloatingMigrateTimer(); }, { once: true });
    }
    if (typeof MutationObserver === 'function' && (document.body || document.documentElement) && !mountObs) {
        mountObs = new MutationObserver(() => {
            if (document.hidden || mountDebounce) return;
            const curBtn = document.getElementById('suite-turbo-topbar-btn');
            const curWrap = document.getElementById('suite-turbo-topbar-wrapper');
            const slot = curWrap?.dataset?.agyMountSlot || '';
            if (curBtn?.isConnected && curWrap && !curWrap.classList.contains('suite-turbo-floating') && slot !== 'left' && slot !== 'right-reserve') return;
            mountDebounce = setTimeout(() => { mountDebounce = null; getOrMountButton(); }, 250);
        });
        mountObs.observe(document.body || document.documentElement, { childList: true, subtree: true });
        if (_updaterLifecycleScope) _updaterLifecycleScope.add(() => { if (mountObs) { mountObs.disconnect(); mountObs = null; } });
    }
}

if (typeof window !== 'undefined' && typeof document !== 'undefined' && !window.__antigravityAutoUpdaterUiInit && !isGuestOrRemote) {
    window.__antigravityAutoUpdaterUiInit = true;
    const openTurboModal = openUpdaterModal;
    window.__antigravityOpenUpdaterModal = openTurboModal;
    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', startLifecycle, { once: true });
    } else {
        startLifecycle();
    }
}
