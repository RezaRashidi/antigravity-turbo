let mediaVoiceCfg = null;
let mediaVoiceByok = { gemini_key_installed: false, importable_count: 0 };
let mediaVoiceLoaded = false;
let mediaVoiceBusy = false;
let mediaVoiceDraft = { label: '', provider: 'gemini', api_key: '', base_url: '', budget_usd: '', daily_limit: '' };
let mediaVoiceTest = { section: 'tts', model: '', voice: '', style: '', text: 'سلام، این یک تست صدای فارسی از آنتی‌گرویتی است.', audioURL: null, imgURL: null, note: '', noteErr: false };

function revokeMediaTestURLs() {
    if (mediaVoiceTest.audioURL) { try { URL.revokeObjectURL(mediaVoiceTest.audioURL); } catch (_) {} mediaVoiceTest.audioURL = null; }
    if (mediaVoiceTest.imgURL) { try { URL.revokeObjectURL(mediaVoiceTest.imgURL); } catch (_) {} mediaVoiceTest.imgURL = null; }
}

async function fetchMediaVoiceData(force) {
    if (mediaVoiceBusy && !force) return;
    mediaVoiceBusy = true;
    try {
        const base = getRouterBase();
        const [cfgRes, byokRes] = await Promise.all([
            agyFetch(`${base}/api/media/config`).then((r) => r.json()).catch(() => null),
            agyFetch(`${base}/api/media/byok-status`).then((r) => r.json()).catch(() => null),
        ]);
        if (cfgRes?.ok) mediaVoiceCfg = cfgRes;
        if (byokRes?.ok) mediaVoiceByok = byokRes;
        mediaVoiceLoaded = true;
    } finally {
        mediaVoiceBusy = false;
    }
    if (activeTab === 'media_voice') renderModalBody();
}

async function mediaApiCall(path, method, bodyObj) {
    const base = getRouterBase();
    const opts = { method: method || 'GET', headers: { 'Content-Type': 'application/json' } };
    if (bodyObj !== undefined) opts.body = JSON.stringify(bodyObj);
    try {
        const resp = await agyFetch(`${base}${path}`, opts);
        return await resp.json().catch(() => ({ ok: false, error: `HTTP ${resp.status}` }));
    } catch (e) {
        return { ok: false, error: e?.message || 'network error' };
    }
}

function renderMediaVoiceTab(turboState, nodes) {
    const active = renderAddonPatchGuard(turboState, 'media_voice', 'Media & Voice Studio', nodes);
    if (!mediaVoiceLoaded && !mediaVoiceBusy) {
        void fetchMediaVoiceData(true);
    }
    const cfg = mediaVoiceCfg || { lb_strategy: 'sticky_session', sticky_ttl_minutes: 60, keys: [], sections: {}, voices: ['Kore'] };
    const dis = !active;

    // 1. Load Balancing & Optional One-Time BYOK Import Card
    const lbSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;min-width:150px;' });
    [['sticky_session', 'Sticky Session'], ['round_robin', 'Round Robin'], ['least_used', 'Least Used']].forEach(([v, lbl]) => {
        const opt = domEl('option', { value: v, text: lbl });
        if ((cfg.lb_strategy || 'sticky_session') === v) opt.selected = true;
        lbSel.appendChild(opt);
    });
    const ttlIn = domEl('input', { className: 'tb-input', type: 'number', value: String(cfg.sticky_ttl_minutes || 60), disabled: dis, style: 'width:76px;', attrs: { min: '1', max: '1440', title: 'Sticky session TTL in minutes' } });
    const saveLbBtn = domEl('button', { className: 'tb-btn', type: 'button', disabled: dis, text: 'Save LB' });
    saveLbBtn.addEventListener('click', async () => {
        saveLbBtn.disabled = true;
        const r = await mediaApiCall('/api/media/config', 'PUT', { lb_strategy: lbSel.value, sticky_ttl_minutes: Number(ttlIn.value) || 60 });
        saveLbBtn.disabled = false;
        if (r?.ok) { await fetchMediaVoiceData(true); showToast('Saved media load-balancing strategy', 'ok'); }
        else showToast(r?.error || 'Could not save LB settings', 'err');
    });
    const refreshBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: '↻ Refresh' });
    refreshBtn.addEventListener('click', () => { void fetchMediaVoiceData(true); });

    const lbActions = [
        domEl('span', { text: 'Strategy:', style: 'font-size:12px;color:var(--tb-muted);' }),
        lbSel,
        domEl('span', { text: 'TTL(m):', style: 'font-size:12px;color:var(--tb-muted);' }),
        ttlIn,
        saveLbBtn,
        refreshBtn,
    ];
    const lbCardNodes = [
        domEl('div', { text: 'Multi-Key Load Balancing & Failover', style: 'font-weight:700;font-size:13.5px;' }),
        domEl('div', { text: 'Standalone pool of API keys for Gemini TTS, Lyria Music (v1beta), and Image models. Fails over automatically on 429, auth errors, or budget caps.', style: 'font-size:11.5px;color:var(--tb-muted);' }),
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;align-items:center;' }, lbActions),
    ];
    if (mediaVoiceByok?.gemini_key_installed) {
        const impBtn = domEl('button', {
            className: 'tb-btn sec',
            type: 'button',
            disabled: dis || !(mediaVoiceByok.importable_count > 0),
            text: `Import from Gemini BYOK (${mediaVoiceByok.importable_count || 0})`,
        });
        impBtn.addEventListener('click', async () => {
            impBtn.disabled = true;
            const r = await mediaApiCall('/api/media/keys/import-byok', 'POST', {});
            impBtn.disabled = false;
            if (r?.ok) { await fetchMediaVoiceData(true); showToast(`Imported ${r.added || 0} key(s), skipped ${r.skipped || 0}`, 'ok'); }
            else showToast(r?.error || 'Import failed', 'err');
        });
        lbCardNodes.push(domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;align-items:center;' }, [
            impBtn,
            domEl('span', { text: 'One-time copy from gemini_key patch (no live dependency).', style: 'font-size:11.5px;color:var(--tb-muted);' }),
        ]));
    }
    const billingLinks = domEl('div', { style: 'display:flex;gap:10px;flex-wrap:wrap;align-items:center;font-size:11.5px;color:var(--tb-muted);' }, [
        domEl('span', { text: 'Official Google Quota/Balance (no public API):' }),
    ]);
    for (const [lbl, url] of [
        ['Rate Limits', 'https://aistudio.google.com/rate-limit'],
        ['Billing', 'https://aistudio.google.com/billing'],
        ['Usage', 'https://aistudio.google.com/usage'],
    ]) {
        const a = domEl('a', { text: lbl, attrs: { href: url, target: '_blank', rel: 'noopener noreferrer' }, style: 'color:var(--tb-accent);text-decoration:underline;' });
        billingLinks.appendChild(a);
    }
    lbCardNodes.push(billingLinks);
    nodes.push(domEl('div', { className: 'tb-card' }, lbCardNodes));

    // 2. Add Key Card
    const lblIn = domEl('input', { className: 'tb-input', value: mediaVoiceDraft.label, placeholder: 'Label (e.g. Gemini Media 1)', disabled: dis, style: 'flex:1 1 150px;min-width:130px;', attrs: { 'data-tb-focus': 'mv-key-label' } });
    lblIn.addEventListener('input', () => { mediaVoiceDraft.label = lblIn.value; });
    const provSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;' });
    [['gemini', 'Gemini'], ['openai', 'OpenAI'], ['custom', 'Custom']].forEach(([v, t]) => {
        const o = domEl('option', { value: v, text: t });
        if (mediaVoiceDraft.provider === v) o.selected = true;
        provSel.appendChild(o);
    });
    provSel.addEventListener('change', () => { mediaVoiceDraft.provider = provSel.value; });
    const keyIn = domEl('input', { className: 'tb-input', type: 'password', value: mediaVoiceDraft.api_key, placeholder: 'API Key (stored 0600 locally)', disabled: dis, style: 'flex:2 1 210px;min-width:170px;', attrs: { 'data-tb-focus': 'mv-key-val' } });
    keyIn.addEventListener('input', () => { mediaVoiceDraft.api_key = keyIn.value; });
    const budIn = domEl('input', { className: 'tb-input', type: 'number', value: mediaVoiceDraft.budget_usd, placeholder: 'Budget $', disabled: dis, style: 'width:90px;', attrs: { step: '0.5', min: '0', 'data-tb-focus': 'mv-key-bud' } });
    budIn.addEventListener('input', () => { mediaVoiceDraft.budget_usd = budIn.value; });
    const limIn = domEl('input', { className: 'tb-input', type: 'number', value: mediaVoiceDraft.daily_limit, placeholder: 'Req/day', disabled: dis, style: 'width:86px;', attrs: { min: '0', 'data-tb-focus': 'mv-key-lim' } });
    limIn.addEventListener('input', () => { mediaVoiceDraft.daily_limit = limIn.value; });
    const addKeyBtn = domEl('button', { className: 'tb-btn', type: 'button', disabled: dis, text: 'Add Key' });
    addKeyBtn.addEventListener('click', async () => {
        if (!mediaVoiceDraft.api_key.trim()) { showToast('API key is required', 'err'); return; }
        addKeyBtn.disabled = true;
        const r = await mediaApiCall('/api/media/keys', 'POST', {
            label: mediaVoiceDraft.label.trim(),
            provider: mediaVoiceDraft.provider,
            api_key: mediaVoiceDraft.api_key.trim(),
            manual_budget_usd: Number(mediaVoiceDraft.budget_usd) || 0,
            daily_req_limit: Number(mediaVoiceDraft.daily_limit) || 0,
        });
        addKeyBtn.disabled = false;
        if (r?.ok) {
            mediaVoiceDraft = { label: '', provider: mediaVoiceDraft.provider, api_key: '', base_url: '', budget_usd: '', daily_limit: '' };
            await fetchMediaVoiceData(true);
            showToast('Added media API key', 'ok');
        } else {
            showToast(r?.error || 'Could not add key', 'err');
        }
    });
    nodes.push(domEl('div', { className: 'tb-card' }, [
        domEl('div', { text: 'Add Media API Key', style: 'font-weight:700;font-size:13.5px;' }),
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [lblIn, provSel, keyIn]),
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;align-items:center;' }, [
            domEl('span', { text: 'Optional caps:', style: 'font-size:11.5px;color:var(--tb-muted);' }),
            budIn,
            limIn,
            addKeyBtn,
        ]),
    ]));

    // 3. Configured Keys List (4-layer quota/tier visibility)
    const keys = cfg.keys || [];
    if (!keys.length) {
        nodes.push(domEl('div', { className: 'tb-card' }, [
            domEl('div', { text: 'No media API keys configured yet. Add a Gemini API key above (or import once if the gemini_key patch is installed).', style: 'font-size:12px;color:var(--tb-muted);' }),
        ]));
    }
    for (const k of keys) {
        const u = k.usage || {};
        const stTxt = u.status || 'healthy';
        const stColor = stTxt === 'healthy' ? 'var(--tb-green, #34a853)' : ((stTxt === 'invalid_key' || stTxt === 'budget_reached') ? 'var(--tb-red)' : '#f59e0b');
        const tierTxt = `Tier: ${k.effective_tier || 'unknown'} (est.)`;
        const budPart = k.manual_budget_usd > 0 ? ` / $${Number(k.manual_budget_usd).toFixed(2)} cap` : '';
        const limPart = k.daily_req_limit > 0 ? ` / ${k.daily_req_limit}` : '';
        const quotaPart = u.last_quota_id ? `  •  ${u.last_quota_id}` : '';
        const togBtn = domEl('button', { className: 'tb-btn sec', type: 'button', disabled: dis, text: k.enabled ? 'Disable' : 'Enable' });
        togBtn.addEventListener('click', async () => {
            await mediaApiCall('/api/media/keys', 'PUT', { id: k.id, provider: k.provider, enabled: !k.enabled, manual_budget_usd: k.manual_budget_usd, daily_req_limit: k.daily_req_limit, tier_hint: k.tier_hint });
            await fetchMediaVoiceData(true);
        });
        const tstBtn = domEl('button', { className: 'tb-btn sec', type: 'button', disabled: dis, text: 'Test' });
        tstBtn.addEventListener('click', async () => {
            tstBtn.disabled = true;
            const r = await mediaApiCall('/api/media/keys/test', 'POST', { id: k.id });
            tstBtn.disabled = false;
            await fetchMediaVoiceData(true);
            showToast(r?.ok ? `Key OK (${r.models_count} models)` : (r?.error || 'Key test failed'), r?.ok ? 'ok' : 'err');
        });
        const rmBtn = confirmTwiceBtn(`mv-rm:${k.id}`, 'Remove', 'Confirm?', 'tb-btn sec', async () => {
            await mediaApiCall(`/api/media/keys?id=${encodeURIComponent(k.id)}`, 'DELETE');
            await fetchMediaVoiceData(true);
            showToast(`Removed ${k.label}`, 'ok');
        });
        if (!rmBtn.classList.contains('warn')) rmBtn.style.color = 'var(--tb-red)';
        nodes.push(domEl('div', { className: 'tb-card' }, [
            domEl('div', { style: 'display:flex;justify-content:space-between;align-items:flex-start;gap:10px;flex-wrap:wrap;' }, [
                domEl('div', { style: 'flex:1 1 250px;min-width:200px;' }, [
                    domEl('div', { style: 'display:flex;align-items:center;gap:6px;flex-wrap:wrap;' }, [
                        domEl('span', { text: `${k.label} (${k.provider})`, style: 'font-weight:700;font-size:13px;' }),
                        domEl('span', { className: 'tb-badge', text: k.key_masked }),
                        domEl('span', { className: 'tb-badge', text: tierTxt }),
                        domEl('span', { className: 'tb-badge', text: stTxt + (k.cooldown_sec > 0 ? ` (${k.cooldown_sec}s)` : ''), style: `color:${stColor};` }),
                    ]),
                    domEl('div', {
                        text: `Today: ${u.daily_reqs || 0}${limPart} req  •  est $${Number(u.daily_est_usd || 0).toFixed(4)}  |  Total: ${u.total_reqs || 0} req  •  est $${Number(u.total_est_usd || 0).toFixed(4)}${budPart}${quotaPart}`,
                        style: 'font-size:11.5px;color:var(--tb-muted);margin-top:4px;overflow-wrap:anywhere;',
                    }),
                    (u.model_quotas && Object.keys(u.model_quotas).length) ? domEl('div', {
                        text: 'Model cooldowns: ' + Object.entries(u.model_quotas).map(([mid, mq]) => `${mid} (${mq.last_quota_id || mq.status || 'limited'})`).join(', '),
                        style: 'font-size:11px;color:#f59e0b;margin-top:2px;overflow-wrap:anywhere;',
                    }) : null,
                    u.last_error ? domEl('div', { text: u.last_error, style: 'font-size:11px;color:var(--tb-red);margin-top:3px;overflow-wrap:anywhere;' }) : null,
                ]),
                domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;align-items:center;' }, [togBtn, tstBtn, rmBtn]),
            ]),
        ]));
    }

    // 4. Sections & Models Card (TTS ON, Music ON, Image OFF by default)
    const discBtn = domEl('button', { className: 'tb-btn sec', type: 'button', disabled: dis, text: '↻ Discover Live Models' });
    discBtn.addEventListener('click', async () => {
        discBtn.disabled = true;
        const r = await mediaApiCall('/api/media/discover', 'POST', {});
        discBtn.disabled = false;
        if (r?.ok) { await fetchMediaVoiceData(true); showToast(`Discovered ${r.added || 0} new media model(s)`, 'ok'); }
        else showToast(r?.error || 'Discovery failed', 'err');
    });
    const secChildren = [
        domEl('div', { style: 'display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap;' }, [
            domEl('div', {}, [
                domEl('div', { text: 'Sections & Models', style: 'font-weight:700;font-size:13.5px;' }),
                domEl('div', { text: 'Disable whole sections (e.g. Image Generation) or toggle individual models. Kept separate from the chat model picker.', style: 'font-size:11.5px;color:var(--tb-muted);' }),
            ]),
            discBtn,
        ]),
    ];
    const secTitles = { tts: 'Speech / TTS', music: 'Music (Lyria v1beta)', image: 'Image Generation' };
    for (const secID of ['tts', 'music', 'image']) {
        const sec = (cfg.sections || {})[secID];
        if (!sec) continue;
        const saveSec = async () => {
            const patch = {}; patch[secID] = sec;
            const r = await mediaApiCall('/api/media/config', 'PUT', { sections: patch });
            if (r?.ok) await fetchMediaVoiceData(true);
            else showToast(r?.error || 'Save failed', 'err');
        };
        const secChk = domEl('input', { type: 'checkbox', checked: Boolean(sec.enabled), disabled: dis });
        secChk.addEventListener('change', () => { sec.enabled = secChk.checked; void saveSec(); });
        const defSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;min-width:170px;' });
        for (const m of (sec.models || [])) {
            const o = domEl('option', { value: m.id, text: m.id });
            if (sec.default_model === m.id) o.selected = true;
            defSel.appendChild(o);
        }
        defSel.addEventListener('change', () => { sec.default_model = defSel.value; void saveSec(); });
        const hdrItems = [
            domEl('label', { style: 'display:inline-flex;align-items:center;gap:6px;font-weight:700;font-size:12.5px;cursor:pointer;' }, [secChk, secTitles[secID]]),
            domEl('span', { text: 'Default:', style: 'font-size:11.5px;color:var(--tb-muted);' }),
            defSel,
        ];
        if (secID === 'tts') {
            const vSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;' });
            for (const v of (cfg.voices || ['Kore'])) {
                const o = domEl('option', { value: v, text: v });
                if (sec.default_voice === v) o.selected = true;
                vSel.appendChild(o);
            }
            vSel.addEventListener('change', () => { sec.default_voice = vSel.value; void saveSec(); });
            hdrItems.push(domEl('span', { text: 'Voice:', style: 'font-size:11.5px;color:var(--tb-muted);' }), vSel);
        }
        const mRows = [domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;align-items:center;margin-bottom:4px;' }, hdrItems)];
        for (const m of (sec.models || [])) {
            const mc = domEl('input', { type: 'checkbox', checked: Boolean(m.enabled), disabled: dis });
            mc.addEventListener('change', () => { m.enabled = mc.checked; void saveSec(); });
            mRows.push(domEl('div', { style: 'display:flex;align-items:center;gap:6px;flex-wrap:wrap;padding:2px 0 2px 18px;font-size:12px;' }, [
                mc,
                domEl('span', { text: m.id, style: 'font-family:monospace;font-size:11.5px;' }),
                m.legacy ? domEl('span', { className: 'tb-badge', text: 'legacy', style: 'color:#f59e0b;' }) : null,
                m.notes ? domEl('span', { text: m.notes, style: 'font-size:11px;color:var(--tb-muted);' }) : null,
            ]));
        }
        secChildren.push(domEl('div', { className: 'tb-row', style: 'flex-direction:column;align-items:stretch;gap:4px;' }, mRows));
    }
    nodes.push(domEl('div', { className: 'tb-card' }, secChildren));

    // 5. Quick Test Card
    const activeTestSec = (cfg.sections || {})[mediaVoiceTest.section] || {};
    const enabledTestModels = (activeTestSec.models || []).filter((m) => m.enabled);
    if (mediaVoiceTest.model && !enabledTestModels.some((m) => m.id === mediaVoiceTest.model)) {
        mediaVoiceTest.model = '';
    }
    const testSecSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;' });
    [['tts', 'TTS Speech'], ['music', 'Lyria Music'], ['image', 'Image']].forEach(([v, t]) => {
        const o = domEl('option', { value: v, text: t });
        if (mediaVoiceTest.section === v) o.selected = true;
        testSecSel.appendChild(o);
    });
    testSecSel.addEventListener('change', () => {
        mediaVoiceTest.section = testSecSel.value;
        mediaVoiceTest.model = '';
        renderModalBody();
    });
    const testModSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;min-width:165px;' });
    const defModOpt = domEl('option', { value: '', text: `Default (${activeTestSec.default_model || 'auto'})` });
    if (!mediaVoiceTest.model) defModOpt.selected = true;
    testModSel.appendChild(defModOpt);
    for (const m of enabledTestModels) {
        const o = domEl('option', { value: m.id, text: m.id });
        if (mediaVoiceTest.model === m.id) o.selected = true;
        testModSel.appendChild(o);
    }
    testModSel.addEventListener('change', () => { mediaVoiceTest.model = testModSel.value; });

    const testCtrlRow = [testSecSel, testModSel];
    let testStyleIn = null;
    if (mediaVoiceTest.section === 'tts') {
        const testVoiceSel = domEl('select', { className: 'tb-input', disabled: dis, style: 'width:auto;', attrs: { 'data-tb-focus': 'mv-test-voice' } });
        const defVoiceOpt = domEl('option', { value: '', text: `Default (${activeTestSec.default_voice || 'Kore'})` });
        if (!mediaVoiceTest.voice) defVoiceOpt.selected = true;
        testVoiceSel.appendChild(defVoiceOpt);
        for (const v of (cfg.voices || ['Kore'])) {
            const o = domEl('option', { value: v, text: v });
            if (mediaVoiceTest.voice === v) o.selected = true;
            testVoiceSel.appendChild(o);
        }
        testVoiceSel.addEventListener('change', () => { mediaVoiceTest.voice = testVoiceSel.value; });
        testCtrlRow.push(testVoiceSel);
        testStyleIn = domEl('input', {
            type: 'text',
            className: 'tb-input',
            value: mediaVoiceTest.style,
            placeholder: 'Optional style / tone (e.g. cheerful, calm, whisper)',
            disabled: dis,
            style: 'width:100%;',
            attrs: { 'data-tb-focus': 'mv-test-style' },
        });
        testStyleIn.addEventListener('input', () => { mediaVoiceTest.style = testStyleIn.value; });
    }

    const testTa = domEl('textarea', { className: 'tb-input', value: mediaVoiceTest.text, disabled: dis, style: 'width:100%;min-height:60px;resize:vertical;', attrs: { 'data-tb-focus': 'mv-test-text' } });
    testTa.addEventListener('input', () => { mediaVoiceTest.text = testTa.value; });
    const runTestBtn = domEl('button', { className: 'tb-btn', type: 'button', disabled: dis, text: 'Generate Sample' });
    testCtrlRow.push(runTestBtn);
    runTestBtn.addEventListener('click', async () => {
        revokeMediaTestURLs();
        mediaVoiceTest.note = 'Generating...'; mediaVoiceTest.noteErr = false;
        renderModalBody();
        const payload = { text: mediaVoiceTest.text, prompt: mediaVoiceTest.text };
        if (mediaVoiceTest.model) payload.model = mediaVoiceTest.model;
        if (mediaVoiceTest.section === 'tts') {
            if (mediaVoiceTest.voice) payload.voice = mediaVoiceTest.voice;
            const st = (mediaVoiceTest.style || '').trim();
            if (st) payload.style = st;
        }
        const r = await mediaApiCall(`/api/media/${mediaVoiceTest.section}/generate`, 'POST', payload);
        if (!r?.ok) {
            mediaVoiceTest.note = r?.error || 'Generation failed';
            mediaVoiceTest.noteErr = true;
            renderModalBody();
            return;
        }
        const res = r.result || {};
        if (res.data_b64) {
            try {
                const bin = atob(res.data_b64);
                const arr = new Uint8Array(bin.length);
                for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
                const blob = new Blob([arr], { type: res.mime_type || 'application/octet-stream' });
                const u = URL.createObjectURL(blob);
                if ((res.mime_type || '').startsWith('image/')) mediaVoiceTest.imgURL = u;
                else mediaVoiceTest.audioURL = u;
            } catch (_) {}
        }
        const voiceMeta = res.voice ? `  •  voice: ${res.voice}` : '';
        mediaVoiceTest.note = `Generated via ${res.key_label || res.key_id || 'key'}  •  ${res.model || ''}${voiceMeta}  •  est $${Number(res.est_usd || 0).toFixed(4)}`;
        mediaVoiceTest.noteErr = false;
        void fetchMediaVoiceData(true);
    });
    const testNodes = [
        domEl('div', { text: 'Quick Test', style: 'font-weight:700;font-size:13.5px;' }),
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;align-items:center;' }, testCtrlRow),
    ];
    if (testStyleIn) testNodes.push(testStyleIn);
    testNodes.push(testTa);
    if (mediaVoiceTest.note) {
        testNodes.push(domEl('div', { text: mediaVoiceTest.note, style: `font-size:11.5px;color:${mediaVoiceTest.noteErr ? 'var(--tb-red)' : 'var(--tb-muted)'};overflow-wrap:anywhere;` }));
    }
    if (mediaVoiceTest.audioURL) {
        const au = domEl('audio', { attrs: { controls: 'true', src: mediaVoiceTest.audioURL }, style: 'width:100%;margin-top:4px;' });
        testNodes.push(au);
    }
    if (mediaVoiceTest.imgURL) {
        const im = domEl('img', { attrs: { src: mediaVoiceTest.imgURL, alt: 'Generated preview' }, style: 'max-width:100%;border-radius:8px;margin-top:4px;' });
        testNodes.push(im);
    }
    nodes.push(domEl('div', { className: 'tb-card' }, testNodes));
}
