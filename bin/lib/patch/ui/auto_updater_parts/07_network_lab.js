// Network Lab: Safe Local Chaos Proxy Simulator, Stress Tester & Auto-Tuner UI (Pure-DOM, Zero innerHTML)

let netLabState = null;
let netLabLoading = false;
let netLabLoadedOnce = false;
let netLabBenchBusy = false;
let netLabChaosBusy = false;
let netLabTuningBusy = false;

let netLabChaosDraft = {
    preset: 'iran_weak_vpn',
    latencyMs: 700,
    jitterMs: 1100,
    bandwidthKBps: 45,
    dropPreHeaderPct: 18,
    dropMidStreamPct: 12,
    blackoutMs: 2500,
    wsDropEverySec: 15,
    autoStopMin: 10,
    applyToRouter: false,
};

let netLabBenchDraft = {
    samples: 5,
    timeoutSec: 10,
    streamBytesKB: 48,
    useChaos: false,
    includeH2Compare: true,
    includeStreamTest: true,
    includeWSProbe: true,
};

let netLabTuningDraft = null;

async function fetchNetLabState(forceRender) {
    if (netLabLoading) return;
    netLabLoading = true;
    try {
        const res = await agyFetch(getRouterBase() + '/api/turbo/net-lab/state');
        if (res.ok) {
            const data = await res.json();
            if (data && data.ok) {
                netLabState = data;
                netLabLoadedOnce = true;
                if (data.chaos?.running && data.chaos?.config) {
                    netLabChaosDraft = Object.assign({}, netLabChaosDraft, data.chaos.config);
                }
                if (!netLabTuningDraft && data.tuning) {
                    netLabTuningDraft = Object.assign({ resilientNetwork: Boolean(data.resilientNetwork) }, data.tuning);
                }
            }
        }
    } catch (_) {}
    netLabLoading = false;
    if (forceRender) renderModalBody();
}

function makeLabNumField(label, value, min, max, step, onChange, unit) {
    const inp = domEl('input', {
        className: 'tb-input',
        type: 'number',
        value: String(value ?? 0),
        style: 'width:100%;min-width:0;padding:5px 8px;font-size:12px;',
        attrs: { min: String(min), max: String(max), step: String(step || 1) },
    });
    inp.addEventListener('change', () => {
        let v = Number(inp.value);
        if (!Number.isFinite(v)) v = min;
        v = Math.max(min, Math.min(max, Math.round(v)));
        inp.value = String(v);
        onChange(v);
    });
    return domEl('label', { style: 'display:flex;flex-direction:column;gap:4px;font-size:11px;color:var(--tb-muted);min-width:0;' }, [
        domEl('span', { text: unit ? `${label} (${unit})` : label, style: 'font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;' }),
        inp,
    ]);
}

function makeLabCheck(label, checked, onChange) {
    const box = domEl('input', { type: 'checkbox', attrs: checked ? { checked: 'checked' } : {} });
    box.checked = Boolean(checked);
    box.addEventListener('change', () => onChange(Boolean(box.checked)));
    return domEl('label', { style: 'display:inline-flex;align-items:center;gap:6px;font-size:12px;cursor:pointer;user-select:none;' }, [
        box,
        domEl('span', { text: label }),
    ]);
}

function makeLabMetricTile(label, value, sub, tone) {
    const color = tone === 'ok' ? '#10b981' : (tone === 'warn' ? '#f59e0b' : (tone === 'err' ? '#ef4444' : 'var(--tb-fg)'));
    return domEl('div', {
        style: 'padding:8px 10px;border-radius:8px;border:1px solid var(--tb-border);background:var(--tb-card);display:flex;flex-direction:column;gap:2px;min-width:0;',
    }, [
        domEl('div', { text: label, style: 'font-size:10.5px;color:var(--tb-muted);font-weight:600;text-transform:uppercase;letter-spacing:0.02em;' }),
        domEl('div', { text: value, style: `font-size:14px;font-weight:700;color:${color};font-variant-numeric:tabular-nums;` }),
        sub ? domEl('div', { text: sub, style: 'font-size:10.5px;color:var(--tb-muted);' }) : null,
    ]);
}

function renderNetLabResultBlock(rep, curResilient, curTuning) {
    if (!rep || !rep.ok) return null;
    const rec = rep.recommendation || {};
    const score = Number(rec.score || 0);
    const grade = String(rec.grade || 'Unknown');
    const gradeColor = score >= 85 ? '#10b981' : (score >= 68 ? '#3b82f6' : (score >= 45 ? '#f59e0b' : '#ef4444'));

    const wrap = domEl('div', { style: 'display:flex;flex-direction:column;gap:10px;margin-top:6px;' });

    // Grade hero banner
    const applyRecBtn = domEl('button', {
        className: 'tb-btn',
        type: 'button',
        text: netLabTuningBusy ? 'Applying...' : 'Apply Recommended Settings',
    });
    applyRecBtn.disabled = netLabTuningBusy;
    applyRecBtn.addEventListener('click', async () => {
        netLabTuningBusy = true;
        renderModalBody();
        try {
            const r = await postTurbo('net-lab/tuning', {
                resilientNetwork: Boolean(rec.resilientNetwork),
                tuning: rec.recommendedTuning || {},
            });
            if (r?.ok) {
                netLabTuningDraft = Object.assign({ resilientNetwork: Boolean(r.resilientNetwork) }, r.tuning || {});
                showToast(`Applied ${grade} network tuning profile`, 'ok');
                await fetchNetLabState(false);
                await fetchCheck(false);
            } else {
                showToast(r?.error || 'Failed to apply recommended settings', 'err');
            }
        } finally {
            netLabTuningBusy = false;
            renderModalBody();
        }
    });

    wrap.appendChild(domEl('div', {
        style: `padding:10px 12px;border-radius:10px;border:1px solid ${gradeColor};background:var(--tb-bg);display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;`,
    }, [
        domEl('div', { style: 'display:flex;flex-direction:column;gap:2px;min-width:0;flex:1 1 220px;' }, [
            domEl('div', { style: 'display:flex;align-items:center;gap:8px;flex-wrap:wrap;' }, [
                domEl('span', { text: `${grade} (${score}/100)`, style: `font-weight:800;font-size:14px;color:${gradeColor};` }),
                domEl('span', { className: 'tb-badge', text: rep.routeLabel || 'Active Route' }),
                domEl('span', { text: `${rep.durationMs || 0}ms`, style: 'font-size:11px;color:var(--tb-muted);' }),
            ]),
            domEl('div', { text: rec.headline || '', style: 'font-size:12px;font-weight:600;' }),
        ]),
        applyRecBtn,
    ]));

    // Metrics grid
    const h2 = rep.http2 || {};
    const h1 = rep.http1 || {};
    const st = rep.stream || {};
    const ws = rep.websocket || {};
    const h2Tone = (h2.successRatePct || 0) >= 95 ? 'ok' : ((h2.successRatePct || 0) >= 70 ? 'warn' : 'err');
    const h1Tone = (h1.successRatePct || 0) >= 95 ? 'ok' : ((h1.successRatePct || 0) >= 70 ? 'warn' : 'err');
    const stTone = (st.midStreamDrops || 0) === 0 ? 'ok' : ((st.completed || 0) === (st.attempted || 0) ? 'warn' : 'err');

    wrap.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(132px,1fr));gap:8px;' }, [
        makeLabMetricTile('TCP Connect', `${h2.tcp?.p50Ms ?? 0}ms`, `p95 ${h2.tcp?.p95Ms ?? 0}ms · max ${h2.tcp?.maxMs ?? 0}ms`),
        makeLabMetricTile('TLS Handshake', `${h2.tls?.p50Ms ?? 0}ms`, `max ${h2.tls?.maxMs ?? 0}ms`),
        makeLabMetricTile('HTTP/2 TTFB', `${h2.ttfb?.p50Ms ?? 0}ms`, `ok ${h2.successRatePct ?? 0}% · jitter ${h2.ttfb?.jitterMs ?? 0}ms`, h2Tone),
        h1.samples > 0 ? makeLabMetricTile('HTTP/1.1 TTFB', `${h1.ttfb?.p50Ms ?? 0}ms`, `ok ${h1.successRatePct ?? 0}% · jitter ${h1.ttfb?.jitterMs ?? 0}ms`, h1Tone) : null,
        st.attempted > 0 ? makeLabMetricTile('SSE Stream', `${st.bandwidthKBps ?? 0} KB/s`, `ok ${st.completed}/${st.attempted} · drops ${st.midStreamDrops} (rec ${st.retryRecovered})`, stTone) : null,
        ws.tested ? makeLabMetricTile('WebSocket', `${ws.handshakeMs ?? 0}ms`, ws.simulatedDrops > 0 ? `reconn ${ws.reconnectMs}ms · ping ${ws.pingP50Ms}ms` : `ping ${ws.pingP50Ms}ms · jitter ${ws.pingJitterMs}ms`, ws.reconnectOk ? 'ok' : 'err') : null,
    ].filter(Boolean)));

    // Analysis findings
    if (Array.isArray(rec.findings) && rec.findings.length > 0) {
        const ul = domEl('ul', { style: 'margin:0;padding-left:18px;font-size:12px;line-height:1.55;display:flex;flex-direction:column;gap:3px;' });
        for (const f of rec.findings) {
            ul.appendChild(domEl('li', { text: f }));
        }
        wrap.appendChild(ul);
    }

    // Current vs Recommended diff pills
    const rt = rec.recommendedTuning || {};
    const ct = curTuning || {};
    const diffs = [
        ['Poor-Network', curResilient ? 'ON' : 'OFF', rec.resilientNetwork ? 'ON' : 'OFF'],
        ['Prefer HTTP/1.1', ct.preferHTTP1 ? 'ON' : 'OFF', rt.preferHTTP1 ? 'ON' : 'OFF'],
        ['Dial/TLS', `${ct.dialTimeoutSec || 15}s`, `${rt.dialTimeoutSec || 15}s`],
        ['Header', `${ct.headerTimeoutSec || 30}s`, `${rt.headerTimeoutSec || 30}s`],
        ['H2 Ping', `${ct.h2PingSec || 12}s`, `${rt.h2PingSec || 12}s`],
        ['Retries', `${ct.maxRetries || 2}x`, `${rt.maxRetries || 2}x`],
        ['SSE Keepalive', `${ct.sseKeepaliveSec || 18}s`, `${rt.sseKeepaliveSec || 18}s`],
        ['WS Grace', `${ct.wsGraceSec || 18}s`, `${rt.wsGraceSec || 18}s`],
    ];
    const diffRow = domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;align-items:center;' });
    for (const [k, curV, recV] of diffs) {
        const changed = curV !== recV;
        diffRow.appendChild(domEl('span', {
            className: changed ? 'tb-badge warn' : 'tb-badge',
            text: changed ? `${k}: ${curV} → ${recV}` : `${k}: ${recV}`,
        }));
    }
    wrap.appendChild(diffRow);
    return wrap;
}

function renderNetworkLabSection(nodes, proxyCfg) {
    if (!netLabLoadedOnce && !netLabLoading) {
        void fetchNetLabState(true);
    }
    const chaosSt = netLabState?.chaos || { running: false };
    const presets = Array.isArray(netLabState?.presets) ? netLabState.presets : [];
    const curRes = netLabState ? Boolean(netLabState.resilientNetwork) : Boolean(proxyCfg?.resilientNetwork);
    const curTun = netLabTuningDraft || netLabState?.tuning || {
        resilientNetwork: curRes,
        dialTimeoutSec: curRes ? 25 : 15,
        tlsTimeoutSec: curRes ? 25 : 15,
        headerTimeoutSec: curRes ? 55 : 30,
        h2IdleSec: curRes ? 30 : 20,
        h2PingSec: curRes ? 15 : 12,
        maxRetries: curRes ? 3 : 2,
        wsGraceSec: curRes ? 45 : 18,
        sseKeepaliveSec: 18,
        preferHTTP1: false,
    };
    if (!netLabTuningDraft) {
        netLabTuningDraft = Object.assign({ resilientNetwork: curRes }, curTun);
    }

    // 1. Safe Local Chaos Simulator Card (No sudo, Antigravity-only)
    const chaosCard = domEl('div', { className: 'tb-card' });
    chaosCard.appendChild(domEl('div', { style: 'display:flex;justify-content:space-between;align-items:center;gap:8px;flex-wrap:wrap;' }, [
        domEl('div', {}, [
            domEl('div', { text: 'Bad-Internet Chaos Simulator (No sudo · Safe Loopback)', style: 'font-weight:700;font-size:13.5px;' }),
            domEl('div', { text: 'Simulates high latency, jitter, bandwidth cap, VPN stalls, and pre-header / mid-stream drops on 127.0.0.1 only without touching OS networking.', style: 'font-size:11.5px;color:var(--tb-muted);' }),
        ]),
        domEl('span', {
            className: chaosSt.running ? (chaosSt.applyToRouter ? 'tb-badge err' : 'tb-badge warn') : 'tb-badge',
            text: chaosSt.running
                ? (chaosSt.applyToRouter ? `LIVE ON ANTIGRAVITY (${chaosSt.remainingSec || 0}s left)` : `RUNNING (${chaosSt.listenUrl || '127.0.0.1'})`)
                : 'IDLE',
        }),
    ]));

    if (presets.length > 0) {
        const pRow = domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' });
        for (const p of presets) {
            const active = netLabChaosDraft.preset === p.id;
            const pb = domEl('button', {
                className: active ? 'tb-btn' : 'tb-btn sec',
                type: 'button',
                text: p.label,
                attrs: { title: p.description || '' },
            });
            pb.addEventListener('click', () => {
                netLabChaosDraft = Object.assign({}, netLabChaosDraft, p.config, { preset: p.id, applyToRouter: netLabChaosDraft.applyToRouter });
                netLabBenchDraft.useChaos = p.id !== 'normal';
                renderModalBody();
            });
            pRow.appendChild(pb);
        }
        chaosCard.appendChild(pRow);
    }

    chaosCard.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(130px,1fr));gap:8px;' }, [
        makeLabNumField('Latency', netLabChaosDraft.latencyMs, 0, 5000, 50, (v) => { netLabChaosDraft.latencyMs = v; netLabChaosDraft.preset = 'custom'; }, 'ms'),
        makeLabNumField('Jitter', netLabChaosDraft.jitterMs, 0, 3000, 50, (v) => { netLabChaosDraft.jitterMs = v; netLabChaosDraft.preset = 'custom'; }, 'ms'),
        makeLabNumField('Bandwidth Cap', netLabChaosDraft.bandwidthKBps, 0, 4096, 16, (v) => { netLabChaosDraft.bandwidthKBps = v; netLabChaosDraft.preset = 'custom'; }, 'KB/s, 0=off'),
        makeLabNumField('Pre-Header Drop', netLabChaosDraft.dropPreHeaderPct, 0, 90, 5, (v) => { netLabChaosDraft.dropPreHeaderPct = v; netLabChaosDraft.preset = 'custom'; }, '%'),
        makeLabNumField('Mid-Stream Drop', netLabChaosDraft.dropMidStreamPct, 0, 90, 5, (v) => { netLabChaosDraft.dropMidStreamPct = v; netLabChaosDraft.preset = 'custom'; }, '%'),
        makeLabNumField('Blackout Stall', netLabChaosDraft.blackoutMs, 0, 20000, 500, (v) => { netLabChaosDraft.blackoutMs = v; netLabChaosDraft.preset = 'custom'; }, 'ms'),
        makeLabNumField('WS Drop Every', netLabChaosDraft.wsDropEverySec, 0, 120, 5, (v) => { netLabChaosDraft.wsDropEverySec = v; netLabChaosDraft.preset = 'custom'; }, 'sec'),
        makeLabNumField('Auto-Stop', netLabChaosDraft.autoStopMin, 1, 15, 1, (v) => { netLabChaosDraft.autoStopMin = v; }, 'min'),
    ]));

    const applyRouterChk = makeLabCheck('Apply live to Antigravity chats temporarily (auto-restores on Stop / timeout)', netLabChaosDraft.applyToRouter, (v) => {
        netLabChaosDraft.applyToRouter = v;
    });

    const startChaosBtn = domEl('button', { className: 'tb-btn', type: 'button', text: chaosSt.running ? 'Update Chaos Proxy' : 'Start Chaos Proxy' });
    startChaosBtn.disabled = netLabChaosBusy;
    startChaosBtn.addEventListener('click', async () => {
        netLabChaosBusy = true;
        renderModalBody();
        try {
            const r = await postTurbo('net-lab/chaos', { action: 'start', config: netLabChaosDraft });
            if (r?.ok) {
                if (netLabState) netLabState.chaos = r.chaos;
                showToast(r.chaos?.applyToRouter
                    ? `Chaos proxy LIVE on Antigravity (${r.chaos.listenUrl}) — auto-stops in ${netLabChaosDraft.autoStopMin}m`
                    : `Chaos proxy started on ${r.chaos?.listenUrl || '127.0.0.1'} (benchmark-safe)`, 'ok');
                await fetchNetLabState(false);
            } else {
                showToast(r?.error || 'Failed to start Chaos proxy', 'err');
            }
        } finally {
            netLabChaosBusy = false;
            renderModalBody();
        }
    });

    const stopChaosBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Stop & Restore Normal' });
    stopChaosBtn.disabled = netLabChaosBusy || !chaosSt.running;
    stopChaosBtn.addEventListener('click', async () => {
        netLabChaosBusy = true;
        renderModalBody();
        try {
            const r = await postTurbo('net-lab/chaos', { action: 'stop' });
            if (r?.ok) {
                if (netLabState) netLabState.chaos = r.chaos;
                showToast('Chaos simulator stopped — normal proxy route restored', 'ok');
                await fetchNetLabState(false);
            }
        } finally {
            netLabChaosBusy = false;
            renderModalBody();
        }
    });

    chaosCard.appendChild(domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;' }, [
        applyRouterChk,
        domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [startChaosBtn, stopChaosBtn]),
    ]));

    if (chaosSt.running) {
        chaosCard.appendChild(domEl('div', { style: 'font-size:11.5px;color:var(--tb-muted);display:flex;gap:12px;flex-wrap:wrap;' }, [
            domEl('span', { text: `Proxy: ${chaosSt.listenUrl}` }),
            domEl('span', { text: `Upstream: ${chaosSt.upstreamLabel || 'auto'}` }),
            domEl('span', { text: `Conns: ${chaosSt.totalConns || 0}` }),
            domEl('span', { text: `Pre-drops: ${chaosSt.droppedPre || 0}` }),
            domEl('span', { text: `Mid-drops: ${chaosSt.droppedMid || 0}` }),
            domEl('span', { text: `Blackouts: ${chaosSt.blackouts || 0}` }),
        ]));
    }
    nodes.push(chaosCard);

    // 2. Full Network Stress Tester & Auto-Analyzer Card
    const benchCard = domEl('div', { className: 'tb-card' });
    benchCard.appendChild(domEl('div', { text: 'Network Stress Tester & Auto-Analyzer', style: 'font-weight:700;font-size:13.5px;' }));
    benchCard.appendChild(domEl('div', { text: 'Measures TCP, TLS, HTTP/2 vs HTTP/1.1 TTFB, jitter, packet drops, SSE streaming endurance, and WebSocket reconnect speed — then recommends exact optimal settings.', style: 'font-size:11.5px;color:var(--tb-muted);' }));

    benchCard.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(120px,1fr));gap:8px;' }, [
        makeLabNumField('Samples', netLabBenchDraft.samples, 2, 12, 1, (v) => { netLabBenchDraft.samples = v; }),
        makeLabNumField('Timeout', netLabBenchDraft.timeoutSec, 2, 25, 1, (v) => { netLabBenchDraft.timeoutSec = v; }, 'sec'),
        makeLabNumField('Stream Size', netLabBenchDraft.streamBytesKB, 8, 256, 8, (v) => { netLabBenchDraft.streamBytesKB = v; }, 'KB'),
    ]));

    benchCard.appendChild(domEl('div', { style: 'display:flex;gap:14px;flex-wrap:wrap;align-items:center;' }, [
        makeLabCheck('Run through Chaos Simulator settings above', netLabBenchDraft.useChaos, (v) => { netLabBenchDraft.useChaos = v; }),
        makeLabCheck('Compare HTTP/2 vs HTTP/1.1', netLabBenchDraft.includeH2Compare, (v) => { netLabBenchDraft.includeH2Compare = v; }),
        makeLabCheck('SSE Stream Endurance', netLabBenchDraft.includeStreamTest, (v) => { netLabBenchDraft.includeStreamTest = v; }),
        makeLabCheck('WebSocket Reconnect Probe', netLabBenchDraft.includeWSProbe, (v) => { netLabBenchDraft.includeWSProbe = v; }),
    ]));

    const runBenchBtn = domEl('button', {
        className: 'tb-btn',
        type: 'button',
        text: netLabBenchBusy ? 'Running Multi-Stage Benchmark...' : 'Run Network Stress Test & Analyze',
    });
    runBenchBtn.disabled = netLabBenchBusy;
    runBenchBtn.addEventListener('click', async () => {
        netLabBenchBusy = true;
        renderModalBody();
        try {
            const payload = Object.assign({}, netLabBenchDraft, { chaos: netLabChaosDraft });
            const r = await postTurbo('net-lab/run', payload);
            if (r?.ok) {
                if (!netLabState) netLabState = { ok: true };
                netLabState.lastResult = r;
                showToast(`Network analysis complete: ${r.recommendation?.grade || 'Done'} (${r.recommendation?.score ?? 0}/100)`, 'ok');
            } else {
                showToast(r?.error || 'Network benchmark failed', 'err');
            }
        } finally {
            netLabBenchBusy = false;
            renderModalBody();
        }
    });
    benchCard.appendChild(domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [runBenchBtn]));

    const resBlock = renderNetLabResultBlock(netLabState?.lastResult, curRes, netLabState?.tuning || curTun);
    if (resBlock) benchCard.appendChild(resBlock);
    nodes.push(benchCard);

    // 3. Advanced Resilience Tuning Card (All knobs editable & live-applied)
    const tunCard = domEl('div', { className: 'tb-card' });
    tunCard.appendChild(domEl('div', { text: 'Advanced Resilience Tuning (All Parameters)', style: 'font-weight:700;font-size:13.5px;' }));
    tunCard.appendChild(domEl('div', { text: 'Fine-tune every timeout, retry budget, HTTP/2 vs HTTP/1.1 mode, SSE keepalive, and WebSocket reconnect grace window.', style: 'font-size:11.5px;color:var(--tb-muted);' }));

    tunCard.appendChild(domEl('div', { style: 'display:flex;gap:16px;flex-wrap:wrap;align-items:center;' }, [
        makeLabCheck('Poor-Network Mode', Boolean(netLabTuningDraft.resilientNetwork), (v) => { netLabTuningDraft.resilientNetwork = v; }),
        makeLabCheck('Prefer HTTP/1.1 (avoid HTTP/2 RST_STREAM on flaky proxies)', Boolean(netLabTuningDraft.preferHTTP1), (v) => { netLabTuningDraft.preferHTTP1 = v; }),
    ]));

    tunCard.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(125px,1fr));gap:8px;' }, [
        makeLabNumField('Dial Timeout', netLabTuningDraft.dialTimeoutSec, 5, 45, 1, (v) => { netLabTuningDraft.dialTimeoutSec = v; }, 's'),
        makeLabNumField('TLS Handshake', netLabTuningDraft.tlsTimeoutSec, 5, 45, 1, (v) => { netLabTuningDraft.tlsTimeoutSec = v; }, 's'),
        makeLabNumField('Header Timeout', netLabTuningDraft.headerTimeoutSec, 10, 120, 5, (v) => { netLabTuningDraft.headerTimeoutSec = v; }, 's'),
        makeLabNumField('H2 Read Idle', netLabTuningDraft.h2IdleSec, 10, 60, 5, (v) => { netLabTuningDraft.h2IdleSec = v; }, 's'),
        makeLabNumField('H2 Ping Timeout', netLabTuningDraft.h2PingSec, 5, 30, 1, (v) => { netLabTuningDraft.h2PingSec = v; }, 's'),
        makeLabNumField('Max Retries', netLabTuningDraft.maxRetries, 1, 5, 1, (v) => { netLabTuningDraft.maxRetries = v; }, 'x'),
        makeLabNumField('SSE Keepalive', netLabTuningDraft.sseKeepaliveSec, 5, 45, 1, (v) => { netLabTuningDraft.sseKeepaliveSec = v; }, 's'),
        makeLabNumField('WS Grace Window', netLabTuningDraft.wsGraceSec, 5, 120, 5, (v) => { netLabTuningDraft.wsGraceSec = v; }, 's'),
    ]));

    const saveTunBtn = domEl('button', { className: 'tb-btn', type: 'button', text: netLabTuningBusy ? 'Saving...' : 'Save Tuning' });
    saveTunBtn.disabled = netLabTuningBusy;
    saveTunBtn.addEventListener('click', async () => {
        netLabTuningBusy = true;
        renderModalBody();
        try {
            const r = await postTurbo('net-lab/tuning', {
                resilientNetwork: Boolean(netLabTuningDraft.resilientNetwork),
                tuning: netLabTuningDraft,
            });
            if (r?.ok) {
                netLabTuningDraft = Object.assign({ resilientNetwork: Boolean(r.resilientNetwork) }, r.tuning || {});
                showToast('Saved custom network resilience tuning', 'ok');
                await fetchNetLabState(false);
                await fetchCheck(false);
            } else {
                showToast(r?.error || 'Failed to save tuning', 'err');
            }
        } finally {
            netLabTuningBusy = false;
            renderModalBody();
        }
    });

    const resetTunBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Reset Defaults' });
    resetTunBtn.disabled = netLabTuningBusy;
    resetTunBtn.addEventListener('click', async () => {
        netLabTuningBusy = true;
        renderModalBody();
        try {
            const r = await postTurbo('net-lab/tuning', { reset: true });
            if (r?.ok) {
                netLabTuningDraft = Object.assign({ resilientNetwork: false }, r.tuning || {});
                showToast('Reset network resilience tuning to defaults', 'ok');
                await fetchNetLabState(false);
                await fetchCheck(false);
            }
        } finally {
            netLabTuningBusy = false;
            renderModalBody();
        }
    });

    tunCard.appendChild(domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [saveTunBtn, resetTunBtn]));
    nodes.push(tunCard);
}
