// Network Lab: Guided Network Stress Tester, Safe Loopback Chaos Simulator & Auto-Tuner (Pure-DOM, Zero innerHTML)

let netLabState = null;
let netLabLoading = false;
let netLabLoadedOnce = false;
let netLabBenchBusy = false;
let netLabChaosBusy = false;
let netLabTuningBusy = false;
let netLabPollTimer = null;
let netLabStageInfo = { step: 0, total: 4, stage: '' };

let netLabChaosDrawerOpen = false;
let netLabOptsDrawerOpen = false;
let netLabTuningDrawerOpen = false;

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
    samples: 4,
    timeoutSec: 10,
    streamBytesKB: 128,
    useChaos: false,
    includeH2Compare: true,
    includeChatProbe: true,
    includeLiveAIChat: false,
    includeStreamTest: true,
    includeWSProbe: true,
};

let netLabTuningDraft = null;

const NETLAB_FALLBACK_PRESETS = [
    {
        id: 'mobile_jitter',
        label: 'Mobile 4G Jitter',
        description: 'Moderate latency with fluctuating mobile spikes and occasional drops.',
        config: { preset: 'mobile_jitter', latencyMs: 350, jitterMs: 550, bandwidthKBps: 120, dropPreHeaderPct: 8, dropMidStreamPct: 5, blackoutMs: 0, wsDropEverySec: 25, autoStopMin: 10 },
    },
    {
        id: 'iran_weak_vpn',
        label: 'Weak VPN / Throttled',
        description: 'High latency, heavy jitter, tight bandwidth cap, and frequent VPN drops.',
        config: { preset: 'iran_weak_vpn', latencyMs: 700, jitterMs: 1100, bandwidthKBps: 45, dropPreHeaderPct: 18, dropMidStreamPct: 12, blackoutMs: 2500, wsDropEverySec: 15, autoStopMin: 10 },
    },
    {
        id: 'flapping_vpn',
        label: 'Flapping VPN / Handoff',
        description: 'Frequent early TCP resets (35%) and rapid WebSocket disconnects.',
        config: { preset: 'flapping_vpn', latencyMs: 250, jitterMs: 450, bandwidthKBps: 0, dropPreHeaderPct: 35, dropMidStreamPct: 15, blackoutMs: 0, wsDropEverySec: 10, autoStopMin: 10 },
    },
    {
        id: 'blackout_freeze',
        label: 'VPN Freeze / Blackout',
        description: 'Silent half-open 6s stalls where traffic freezes without closing the socket.',
        config: { preset: 'blackout_freeze', latencyMs: 400, jitterMs: 800, bandwidthKBps: 0, dropPreHeaderPct: 10, dropMidStreamPct: 0, blackoutMs: 6000, wsDropEverySec: 18, autoStopMin: 10 },
    },
    {
        id: 'midstream_drop',
        label: 'Mid-Stream SSE Drop',
        description: 'Connects cleanly, then aborts 45% of active AI streams mid-response.',
        config: { preset: 'midstream_drop', latencyMs: 180, jitterMs: 220, bandwidthKBps: 80, dropPreHeaderPct: 0, dropMidStreamPct: 45, blackoutMs: 0, wsDropEverySec: 0, autoStopMin: 10 },
    },
];

function stopNetLabPoll() {
    if (netLabPollTimer) {
        clearInterval(netLabPollTimer);
        netLabPollTimer = null;
    }
}

function updateNetLabProgressSlot() {
    const slot = document.getElementById('suite-netlab-progress-slot');
    if (!slot) return;
    if (!netLabBenchBusy) {
        slot.replaceChildren();
        return;
    }
    const total = Math.max(1, Number(netLabStageInfo.total || 4));
    const step = Math.max(1, Math.min(total, Number(netLabStageInfo.step || 1)));
    const pct = step >= total ? 92 : Math.round((step / total) * 85);
    const stageTxt = netLabStageInfo.stage || 'Running network stress probes...';
    slot.replaceChildren(domEl('div', {
        style: 'padding:10px 12px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);display:flex;flex-direction:column;gap:7px;',
    }, [
        domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;' }, [
            domEl('span', { text: stageTxt, style: 'font-size:12px;font-weight:600;color:var(--tb-fg);' }),
            domEl('span', { className: 'tb-badge sel', text: `Stage ${step} / ${total}` }),
        ]),
        domEl('div', { style: 'height:6px;border-radius:9999px;background:var(--tb-track);overflow:hidden;' }, [
            domEl('div', { style: `height:100%;width:${pct}%;background:var(--tb-primary);border-radius:9999px;transition:width .25s ease;` }),
        ]),
    ]));
}

function startNetLabProgressPoll() {
    stopNetLabPoll();
    netLabPollTimer = setInterval(async () => {
        if (!netLabBenchBusy) {
            stopNetLabPoll();
            return;
        }
        try {
            const res = await agyFetch(getRouterBase() + '/api/turbo/net-lab/state');
            if (!res.ok) return;
            const data = await res.json();
            if (data?.ok) {
                if (data.benchStage) {
                    netLabStageInfo = {
                        step: Number(data.benchStep || 1),
                        total: Number(data.benchStepsTotal || 4),
                        stage: String(data.benchStage || ''),
                    };
                    updateNetLabProgressSlot();
                }
            }
        } catch (_) {}
    }, 650);
}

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
                    if (data.chaos.applyToRouter) netLabChaosDrawerOpen = true;
                }
                if (!netLabTuningDraft && data.tuning) {
                    netLabTuningDraft = Object.assign({ resilientNetwork: Boolean(data.resilientNetwork) }, data.tuning);
                } else if (netLabTuningDraft) {
                    netLabTuningDraft.resilientNetwork = Boolean(data.resilientNetwork);
                }
            }
        }
    } catch (_) {}
    netLabLoading = false;
    if (forceRender) renderModalBody();
}

function makeLabSwitch(checked, disabled, ariaLabel, onToggle) {
    const sw = domEl('button', {
        className: 'tb-switch',
        type: 'button',
        disabled: Boolean(disabled),
        attrs: { role: 'switch', 'aria-checked': checked ? 'true' : 'false', 'aria-label': ariaLabel || '' },
    }, [domEl('span', { className: 'tb-switch-knob' })]);
    sw.addEventListener('click', () => {
        const next = sw.getAttribute('aria-checked') !== 'true';
        sw.setAttribute('aria-checked', next ? 'true' : 'false');
        onToggle(next);
    });
    return sw;
}

function makeLabToggleRow(title, desc, checked, disabled, onToggle) {
    return domEl('div', { className: 'tb-div-row', style: 'padding:8px 0;' }, [
        domEl('div', { style: 'display:flex;flex-direction:column;gap:2px;min-width:0;flex:1 1 200px;' }, [
            domEl('div', { text: title, style: 'font-size:12.5px;font-weight:600;color:var(--tb-fg);' }),
            desc ? domEl('div', { text: desc, style: 'font-size:11.5px;color:var(--tb-muted);line-height:1.38;' }) : null,
        ]),
        makeLabSwitch(checked, disabled, title, onToggle),
    ]);
}

function makeLabNumField(label, value, min, max, step, onChange, unit, desc) {
    const inp = domEl('input', {
        className: 'tb-input',
        type: 'number',
        value: String(value ?? 0),
        style: 'width:100%;min-width:0;padding:5px 8px;font-size:12px;',
        attrs: { min: String(min), max: String(max), step: String(step || 1), 'aria-label': label },
    });
    inp.addEventListener('change', () => {
        let v = Number(inp.value);
        if (!Number.isFinite(v)) v = min;
        v = Math.max(min, Math.min(max, Math.round(v)));
        inp.value = String(v);
        onChange(v);
    });
    return domEl('label', {
        style: 'padding:8px 10px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);display:flex;flex-direction:column;gap:5px;min-width:0;',
    }, [
        domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:6px;' }, [
            domEl('span', { text: label, style: 'font-size:11.5px;font-weight:600;color:var(--tb-fg);' }),
            unit ? domEl('span', { text: unit, style: 'font-size:10.5px;color:var(--tb-muted);font-weight:500;' }) : null,
        ]),
        inp,
        desc ? domEl('span', { text: desc, style: 'font-size:10.5px;color:var(--tb-muted);line-height:1.35;' }) : null,
    ]);
}

function makeLabDrawerHeader(title, subtitle, badges, isOpen, onToggle) {
    const btn = domEl('button', {
        type: 'button',
        style: 'width:100%;text-align:left;padding:9px 11px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);cursor:pointer;display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;color:var(--tb-fg);',
        attrs: { 'aria-expanded': isOpen ? 'true' : 'false' },
    }, [
        domEl('div', { style: 'display:flex;align-items:center;gap:8px;min-width:0;flex:1 1 180px;' }, [
            domEl('span', { text: isOpen ? '▾' : '▸', style: 'font-size:12px;color:var(--tb-muted);width:12px;text-align:center;flex-shrink:0;' }),
            domEl('div', { style: 'display:flex;flex-direction:column;gap:1px;min-width:0;' }, [
                domEl('span', { text: title, style: 'font-size:12.5px;font-weight:600;' }),
                subtitle ? domEl('span', { text: subtitle, style: 'font-size:11px;color:var(--tb-muted);line-height:1.3;' }) : null,
            ]),
        ]),
        badges && badges.length > 0
            ? domEl('div', { style: 'display:flex;gap:5px;flex-wrap:wrap;align-items:center;' }, badges)
            : null,
    ]);
    btn.addEventListener('click', onToggle);
    return btn;
}

function makeLabMetricTile(label, value, sub, desc, tone) {
    const color = tone === 'ok' ? 'var(--tb-green)' : (tone === 'warn' ? 'var(--tb-amber)' : (tone === 'err' ? 'var(--tb-red)' : 'var(--tb-fg)'));
    const dotColor = tone === 'ok' ? 'var(--tb-green)' : (tone === 'warn' ? 'var(--tb-amber)' : (tone === 'err' ? 'var(--tb-red)' : 'var(--tb-muted)'));
    return domEl('div', {
        style: 'padding:10px 11px;border-radius:10px;border:1px solid var(--tb-border);background:var(--tb-sub);display:flex;flex-direction:column;gap:4px;min-width:0;',
    }, [
        domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:6px;' }, [
            domEl('span', { text: label, style: 'font-size:11px;color:var(--tb-muted);font-weight:600;text-transform:uppercase;letter-spacing:0.03em;' }),
            domEl('span', { style: `width:7px;height:7px;border-radius:50%;background:${dotColor};flex-shrink:0;` }),
        ]),
        domEl('div', { text: value, style: `font-size:16px;font-weight:700;color:${color};font-variant-numeric:tabular-nums;line-height:1.2;` }),
        sub ? domEl('div', { text: sub, style: 'font-size:11px;color:var(--tb-fg);opacity:0.86;font-variant-numeric:tabular-nums;' }) : null,
        desc ? domEl('div', { text: desc, style: 'font-size:10.5px;color:var(--tb-muted);line-height:1.35;margin-top:1px;' }) : null,
    ]);
}

function formatChaosPresetChips(cfg) {
    const chips = [];
    if (cfg?.latencyMs > 0) chips.push(`${cfg.latencyMs}ms`);
    if (cfg?.jitterMs > 0) chips.push(`±${cfg.jitterMs}ms jitter`);
    if (cfg?.bandwidthKBps > 0) chips.push(`${cfg.bandwidthKBps} KB/s`);
    const pre = Number(cfg?.dropPreHeaderPct || 0);
    const mid = Number(cfg?.dropMidStreamPct || 0);
    if (pre > 0 || mid > 0) chips.push(`${pre}%/${mid}% drop`);
    if (cfg?.blackoutMs > 0) chips.push(`${(cfg.blackoutMs / 1000).toFixed(1).replace(/\.0$/, '')}s freeze`);
    return chips.length ? chips : ['0ms baseline'];
}

function buildTuningDiffRows(curResilient, curTuning, rec) {
    const rt = rec?.recommendedTuning || {};
    const ct = curTuning || {};
    return [
        ['Poor-Network', curResilient ? 'ON' : 'OFF', rec?.resilientNetwork ? 'ON' : 'OFF'],
        ['Prefer HTTP/1.1', ct.preferHTTP1 ? 'ON' : 'OFF', rt.preferHTTP1 ? 'ON' : 'OFF'],
        ['Dial/TLS', `${ct.dialTimeoutSec || 15}s`, `${rt.dialTimeoutSec || 15}s`],
        ['Header', `${ct.headerTimeoutSec || 30}s`, `${rt.headerTimeoutSec || 30}s`],
        ['H2 Ping', `${ct.h2PingSec || 12}s`, `${rt.h2PingSec || 12}s`],
        ['Retries', `${ct.maxRetries || 2}x`, `${rt.maxRetries || 2}x`],
        ['SSE Keepalive', `${ct.sseKeepaliveSec || 18}s`, `${rt.sseKeepaliveSec || 18}s`],
        ['WS Grace', `${ct.wsGraceSec || 18}s`, `${rt.wsGraceSec || 18}s`],
    ];
}

function renderNetLabResultBlock(rep, curResilient, curTuning) {
    if (!rep || !rep.ok) {
        return domEl('div', {
            style: 'padding:12px 14px;border-radius:10px;background:var(--tb-sub);border:1px dashed var(--tb-border);display:flex;flex-direction:column;gap:6px;',
        }, [
            domEl('div', { text: 'What this test measures & recommends', style: 'font-size:12px;font-weight:600;color:var(--tb-fg);' }),
            domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:8px;font-size:11.5px;color:var(--tb-muted);line-height:1.4;' }, [
                domEl('div', { text: '1. Encrypted DNS (DoH) & Fake-IP: Resolves Google\'s real IP over HTTPS DoH and catches synthetic Fake-IP pools (e.g. 192.19.x / 198.18.x) & DNS poisoning.' }),
                domEl('div', { text: '2. Handshake & Chat-Shaped POST: Measures cold & warm HTTP/2 vs HTTP/1.1 TTFB, silent H2 downgrades, HTTP 403 geo-blocks, and a 12 KB chat POST (MTU/DPI check).' }),
                domEl('div', { text: '3. Real Stream, WebSocket & Auto-Tune: Tests real VPN stream throughput, WSS reconnect speed, scores your link (0–100), and applies optimal settings in 1 click.' }),
            ]),
        ]);
    }

    const rec = rep.recommendation || {};
    const score = Math.max(0, Math.min(100, Number(rec.score || 0)));
    const grade = String(rec.grade || 'Unknown');
    const gradeVar = score >= 85 ? 'var(--tb-green)' : (score >= 68 ? 'var(--tb-accent)' : (score >= 45 ? 'var(--tb-amber)' : 'var(--tb-red)'));
    const gradeBadgeCls = score >= 85 ? 'tb-badge ok' : (score >= 68 ? 'tb-badge sel' : (score >= 45 ? 'tb-badge warn' : 'tb-badge err'));
    const diffs = buildTuningDiffRows(curResilient, curTuning, rec);
    const changedCount = diffs.filter(([, curV, recV]) => curV !== recV).length;

    const wrap = domEl('div', { style: 'display:flex;flex-direction:column;gap:12px;margin-top:4px;' });

    // Hero Score Card + 1-Click Apply
    const applyRecBtn = domEl('button', {
        className: changedCount > 0 ? 'tb-btn' : 'tb-btn sec',
        type: 'button',
        text: netLabTuningBusy ? 'Applying...' : (changedCount > 0 ? `Apply Recommended Settings (${changedCount})` : 'Settings Already Optimal'),
        disabled: netLabTuningBusy,
    });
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

    const durSec = ((Number(rep.durationMs || 0)) / 1000).toFixed(1);
    wrap.appendChild(domEl('div', {
        style: `padding:12px 14px;border-radius:12px;border:1px solid var(--tb-border);background:var(--tb-sub);display:flex;flex-direction:column;gap:9px;`,
    }, [
        domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;' }, [
            domEl('div', { style: 'display:flex;flex-direction:column;gap:4px;min-width:0;flex:1 1 240px;' }, [
                domEl('div', { style: 'display:flex;align-items:center;gap:7px;flex-wrap:wrap;' }, [
                    domEl('span', { text: `${score}/100`, style: `font-size:18px;font-weight:800;color:${gradeVar};font-variant-numeric:tabular-nums;` }),
                    domEl('span', { className: gradeBadgeCls, text: grade }),
                    domEl('span', { className: 'tb-badge', text: rep.routeLabel || 'Active Route' }),
                    domEl('span', { text: `Completed in ${durSec}s`, style: 'font-size:11px;color:var(--tb-muted);' }),
                ]),
                domEl('div', { text: rec.headline || '', style: 'font-size:12.5px;font-weight:600;color:var(--tb-fg);line-height:1.35;' }),
            ]),
            applyRecBtn,
        ]),
        domEl('div', { style: 'height:7px;border-radius:9999px;background:var(--tb-track);overflow:hidden;' }, [
            domEl('div', { style: `height:100%;width:${Math.max(4, score)}%;background:${gradeVar};border-radius:9999px;` }),
        ]),
    ]));

    // DNS & Real IP (Encrypted DoH) Diagnostic Banner
    const dns = rep.dns || {};
    if (dns.systemIp || dns.realIp || dns.fakeIpDetected || dns.dnsPoisoned || dns.dohError) {
        const dnsBadge = dns.dnsPoisoned
            ? domEl('span', { className: 'tb-badge err', text: 'DNS Poisoned' })
            : (dns.fakeIpDetected
                ? domEl('span', { className: 'tb-badge warn', text: 'Fake-IP Detected' })
                : (dns.localProxyHop
                    ? domEl('span', { className: 'tb-badge sel', text: 'Local Proxy Hop' })
                    : domEl('span', { className: 'tb-badge ok', text: 'Real Public DNS' })));
        const dnsDetailChips = [
            dns.systemIp ? domEl('span', { className: 'tb-badge', text: `System DNS: ${dns.systemIp}` }) : null,
            dns.realIp
                ? domEl('span', { className: 'tb-badge ok', text: `Real IP (${dns.dohProvider || 'DoH'}): ${dns.realIp} (${dns.dohMs ?? 0}ms)` })
                : (dns.dohError ? domEl('span', { className: 'tb-badge warn', text: `DoH: ${dns.dohError}` }) : null),
            dns.estimatedRealRttMs > 0
                ? domEl('span', { className: 'tb-badge sel', text: `Est. Real RTT ~${dns.estimatedRealRttMs}ms` })
                : null,
        ].filter(Boolean);
        const dnsChildren = [
            domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;' }, [
                domEl('span', { text: `DNS & Real IP (${dns.targetHost || 'daily-cloudcode-pa.googleapis.com'})`, style: 'font-size:11.5px;font-weight:700;color:var(--tb-fg);' }),
                dnsBadge,
            ]),
            domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;align-items:center;' }, dnsDetailChips),
        ];
        if (Array.isArray(dns.fakeIpReasons) && dns.fakeIpReasons.length > 0) {
            dnsChildren.push(domEl('div', {
                text: dns.fakeIpReasons.join(' · '),
                style: 'font-size:11px;color:var(--tb-muted);line-height:1.4;',
            }));
        }
        wrap.appendChild(domEl('div', {
            style: 'padding:10px 12px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);display:flex;flex-direction:column;gap:6px;',
            attrs: { 'data-netlab-dns-card': '1' },
        }, dnsChildren));
    }

    // Explained Metrics Grid
    const h2 = rep.http2 || {};
    const h1 = rep.http1 || {};
    const chat = rep.chatProbe || {};
    const st = rep.stream || {};
    const ws = rep.websocket || {};
    const h2Tone = h2.geoBlocked ? 'err' : ((h2.successRatePct || 0) >= 95 && !h2.h2Downgraded && (h2.ttfb?.p50Ms || 0) < 600 ? 'ok' : ((h2.successRatePct || 0) >= 70 ? 'warn' : 'err'));
    const h1Tone = h1.geoBlocked ? 'err' : ((h1.successRatePct || 0) >= 95 && (h1.ttfb?.p50Ms || 0) < 600 ? 'ok' : ((h1.successRatePct || 0) >= 70 ? 'warn' : 'err'));
    const isLocalTcpHop = Boolean(h2.tcpLocalHop || (dns.fakeIpDetected && (h2.tcp?.p50Ms || 0) <= 5));
    const tcpTone = isLocalTcpHop ? 'neutral' : ((h2.tcp?.p50Ms || 0) <= 150 ? 'ok' : ((h2.tcp?.p50Ms || 0) <= 400 ? 'warn' : 'err'));
    const tlsTone = (h2.tls?.p50Ms || 0) <= 250 ? 'ok' : ((h2.tls?.p50Ms || 0) <= 550 ? 'warn' : 'err');
    const chatTone = chat.geoBlocked || chat.mtuSuspected || (chat.tested && !chat.postOk) ? 'err' : ((chat.postUploadMs || 0) >= 2000 ? 'warn' : 'ok');
    const stIsReal = st.mode === 'real_vpn';
    const stFailed = st.completed === 0 && Boolean(st.error);
    const stTone = stFailed ? 'err' : ((st.midStreamDrops || 0) > 0 || (stIsReal && (st.bandwidthKBps || 0) > 0 && st.bandwidthKBps < 80) ? 'warn' : 'ok');
    const wsIsReal = ws.mode === 'real_vpn';
    const wsTone = !ws.reachable ? 'warn' : (!ws.reconnectOk ? 'err' : ((ws.pingJitterMs || 0) > 150 || (ws.reconnectMs || 0) > 1200 ? 'warn' : 'ok'));

    const h2WarmPart = h2.warmTtfb?.p50Ms > 0 ? ` · warm ${h2.warmTtfb.p50Ms}ms` : '';
    const h2ProtoTag = h2.h2Downgraded ? ` · DOWNGRADED (${h2.negotiatedProto || 'HTTP/1.1'})` : (h2.negotiatedProto ? ` · ${h2.negotiatedProto}` : '');
    const h1WarmPart = h1.warmTtfb?.p50Ms > 0 ? ` · warm ${h1.warmTtfb.p50Ms}ms` : '';
    const estRtt = (h2.warmTtfb?.p50Ms > 0 ? h2.warmTtfb.p50Ms : 0) || h2.estimatedRttMs || dns.estimatedRealRttMs || 0;
    const estRttSource = h2.warmTtfb?.p50Ms > 0 ? 'warm keep-alive' : 'TLS/2';
    const realRttTone = estRtt <= 180 ? 'ok' : (estRtt <= 350 ? 'warn' : 'err');

    const chatVal = chat.geoBlocked
        ? '403 Geo-Blocked'
        : (chat.postOk
            ? `${chat.postUploadMs ?? 0} ms`
            : (chat.mtuSuspected ? 'MTU / Upload Fail' : 'POST Failed'));
    const chatSubParts = [
        `${Math.round((chat.postBytes || 12288) / 1024)} KB POST`,
        chat.postStatus ? `HTTP ${chat.postStatus}` : (chat.postError || 'no reply'),
    ];
    if (chat.liveAiCompleted) {
        chatSubParts.push(`AI TTFT ${chat.liveAiTtftMs}ms (${chat.liveAiTokPerSec} tok/s)`);
    } else if (chat.liveAiRequested && chat.liveAiError) {
        chatSubParts.push(`AI: ${chat.liveAiError}`);
    }

    const stLabel = stIsReal ? 'Stream (Real VPN)' : 'Stream (Chaos Lab)';
    const wsLabel = wsIsReal ? 'WebSocket (Real VPN)' : 'WebSocket (Chaos Lab)';

    wrap.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(165px,1fr));gap:8px;' }, [
        makeLabMetricTile(
            isLocalTcpHop ? 'Real RTT (Est.)' : 'TCP Connect',
            isLocalTcpHop
                ? (estRtt > 0 ? `~${estRtt} ms` : `Local Hop (${h2.tcp?.p50Ms ?? 0}ms)`)
                : `${h2.tcp?.p50Ms ?? 0} ms`,
            isLocalTcpHop
                ? `via ${estRttSource} · local TCP hop ${h2.tcp?.p50Ms ?? 0}ms (Fake-IP/proxy)`
                : `p95 ${h2.tcp?.p95Ms ?? 0}ms · max ${h2.tcp?.maxMs ?? 0}ms`,
            isLocalTcpHop
                ? 'Local VPN/Fake-IP answers TCP in ~1ms before reaching Google; Real RTT reflects true distance.'
                : 'Socket connect time (<150ms good; 0–1ms via local proxy hop).',
            isLocalTcpHop ? (estRtt > 0 ? realRttTone : 'neutral') : tcpTone,
        ),
        makeLabMetricTile(
            'TLS Handshake',
            `${h2.tls?.p50Ms ?? 0} ms`,
            `p95 ${h2.tls?.p95Ms ?? 0}ms · max ${h2.tls?.maxMs ?? 0}ms`,
            'HTTPS encryption setup to Google (<250ms good; >550ms raises TLS timeout).',
            tlsTone,
        ),
        makeLabMetricTile(
            'HTTP/2 TTFB',
            h2.geoBlocked ? '403 Geo-Blocked' : `${h2.ttfb?.p50Ms ?? 0} ms`,
            `ok ${h2.successRatePct ?? 0}%${h2WarmPart} · jitter ${h2.ttfb?.jitterMs ?? 0}ms${h2ProtoTag}`,
            'First response byte over HTTP/2 — primary protocol used by AI chats.',
            h2Tone,
        ),
        h1.samples > 0 ? makeLabMetricTile(
            'HTTP/1.1 TTFB',
            h1.geoBlocked ? '403 Geo-Blocked' : `${h1.ttfb?.p50Ms ?? 0} ms`,
            `ok ${h1.successRatePct ?? 0}%${h1WarmPart} · p95 ${h1.ttfb?.p95Ms ?? 0}ms · jitter ${h1.ttfb?.jitterMs ?? 0}ms`,
            'Fallback check: if faster or steadier than HTTP/2, Prefer HTTP/1.1 is suggested.',
            h1Tone,
        ) : null,
        chat.tested ? makeLabMetricTile(
            'Chat POST (MTU)',
            chatVal,
            chatSubParts.join(' · '),
            'Sends a realistic 12 KB JSON chat payload to expose TUN MTU blackholes & DPI stalls.',
            chatTone,
        ) : null,
        st.attempted > 0 ? makeLabMetricTile(
            stLabel,
            stFailed ? 'Stream Failed' : `${st.bandwidthKBps ?? 0} KB/s`,
            stFailed
                ? (st.error || '0 completed')
                : `ok ${st.completed}/${st.attempted} · jitter ${st.chunkJitterMs ?? 0}ms · drops ${st.midStreamDrops}${st.targetHost ? ` · ${st.targetHost}` : ''}`,
            stIsReal
                ? 'Real sustained download throughput & chunk jitter through your active VPN/proxy.'
                : 'Chunked AI stream throughput & automatic retry survival through Chaos Lab.',
            stTone,
        ) : null,
        ws.tested ? makeLabMetricTile(
            wsLabel,
            !ws.reachable
                ? 'Blocked / Skipped'
                : (ws.simulatedDrops > 0 ? `${ws.reconnectMs ?? 0} ms reconn` : `${ws.pingP50Ms ?? 0} ms ping`),
            !ws.reachable
                ? (ws.skippedReason || ws.error || 'WSS echo unreachable via active proxy')
                : `hs ${ws.handshakeMs ?? 0}ms · reconn ${ws.reconnectMs ?? 0}ms · jitter ${ws.pingJitterMs ?? 0}ms${ws.targetHost ? ` · ${ws.targetHost}` : ''}`,
            wsIsReal
                ? 'Real external WSS handshake, echo ping jitter & reconnect latency through your VPN.'
                : 'Realtime UI & voice socket stability + reconnect speed under Chaos drops.',
            wsTone,
        ) : null,
    ].filter(Boolean)));

    // Diagnosis Findings Box
    if (Array.isArray(rec.findings) && rec.findings.length > 0) {
        const ul = domEl('ul', { style: 'margin:0;padding-left:18px;font-size:12px;line-height:1.5;display:flex;flex-direction:column;gap:4px;color:var(--tb-fg);' });
        for (const f of rec.findings) {
            ul.appendChild(domEl('li', { text: f }));
        }
        wrap.appendChild(domEl('div', {
            style: 'padding:10px 12px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);display:flex;flex-direction:column;gap:6px;',
        }, [
            domEl('div', { text: 'Auto-Diagnosis — Why these settings were chosen', style: 'font-size:11.5px;font-weight:700;color:var(--tb-muted);text-transform:uppercase;letter-spacing:0.03em;' }),
            ul,
        ]));
    }

    // Current vs Recommended Comparison Pills
    const diffRow = domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;align-items:center;' });
    for (const [k, curV, recV] of diffs) {
        const changed = curV !== recV;
        diffRow.appendChild(domEl('span', {
            className: changed ? 'tb-badge warn' : 'tb-badge ok',
            text: changed ? `${k}: ${curV} → ${recV}` : `${k}: ${recV}`,
        }));
    }
    wrap.appendChild(domEl('div', { style: 'display:flex;flex-direction:column;gap:5px;' }, [
        domEl('div', {
            text: changedCount > 0
                ? `Recommended changes (${changedCount} updated, highlighted in amber):`
                : 'Active tuning already matches all recommended values:',
            style: 'font-size:11.5px;color:var(--tb-muted);font-weight:500;',
        }),
        diffRow,
    ]));
    return wrap;
}

function renderNetworkLabSection(nodes, proxyCfg) {
    if (!netLabLoadedOnce && !netLabLoading) {
        void fetchNetLabState(true);
    }
    const chaosSt = netLabState?.chaos || { running: false };
    const allPresets = (Array.isArray(netLabState?.presets) && netLabState.presets.length > 0)
        ? netLabState.presets
        : NETLAB_FALLBACK_PRESETS;
    const chaosPresets = allPresets.filter((p) => p.id !== 'normal');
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

    // 1. PRIMARY CARD: Guided Network Stress Tester & Auto-Analyzer
    const mainCard = domEl('div', { className: 'tb-card', attrs: { 'data-netlab-card': '1' } });
    mainCard.appendChild(domEl('div', { style: 'display:flex;justify-content:space-between;align-items:flex-start;gap:10px;flex-wrap:wrap;' }, [
        domEl('div', { style: 'display:flex;flex-direction:column;gap:2px;min-width:0;flex:1 1 240px;' }, [
            domEl('div', { text: 'Network Stress Tester & Auto-Analyzer', style: 'font-weight:700;font-size:14px;' }),
            domEl('div', {
                text: 'Test your live connection or simulate bad VPN conditions safely on 127.0.0.1 (no sudo, no OS changes), then auto-tune Antigravity in one click.',
                style: 'font-size:12px;color:var(--tb-muted);line-height:1.4;',
            }),
        ]),
        chaosSt.running
            ? domEl('span', {
                className: chaosSt.applyToRouter ? 'tb-badge err' : 'tb-badge warn',
                text: chaosSt.applyToRouter ? `LIVE CHAOS (${chaosSt.remainingSec || 0}s left)` : 'CHAOS READY',
            })
            : domEl('span', { className: 'tb-badge ok', text: 'Safe Loopback Lab' }),
    ]));

    // Unified Single Poor-Network Mode Control (Synced immediately with backend & tuning draft)
    const poorNetBox = domEl('div', {
        style: 'padding:4px 12px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);',
        attrs: { 'data-netlab-poor-network-toggle': '1' },
    }, [
        makeLabToggleRow(
            `Poor-Network Mode (${curRes ? 'ON' : 'OFF'})`,
            'Raises timeouts, pre-header retries & WebSocket reconnect patience for slow, high-jitter, or filtered VPN links.',
            curRes,
            netLabTuningBusy,
            async (nextVal) => {
                netLabTuningBusy = true;
                if (netLabTuningDraft) netLabTuningDraft.resilientNetwork = nextVal;
                renderModalBody();
                try {
                    const r = await postTurbo('net-lab/tuning', {
                        resilientNetwork: nextVal,
                        tuning: netLabTuningDraft || curTun,
                    });
                    if (r?.ok) {
                        if (!netLabState) netLabState = { ok: true };
                        netLabState.resilientNetwork = Boolean(r.resilientNetwork);
                        netLabState.tuning = r.tuning || netLabState.tuning;
                        netLabTuningDraft = Object.assign({ resilientNetwork: Boolean(r.resilientNetwork) }, r.tuning || {});
                        showToast(nextVal
                            ? 'Poor-Network Mode enabled (patient retries, extended timeouts & WS grace)'
                            : 'Poor-Network Mode disabled', 'ok');
                        await fetchNetLabState(false);
                        await fetchCheck(false);
                    } else {
                        showToast(r?.error || 'Failed to toggle Poor-Network Mode', 'err');
                    }
                } finally {
                    netLabTuningBusy = false;
                    renderModalBody();
                }
            },
        ),
    ]);
    mainCard.appendChild(poorNetBox);

    // Step 1: Route Mode Segmented Switch (Real Network vs Chaos Simulator)
    const realModeBtn = domEl('button', {
        className: `tb-seg-btn${!netLabBenchDraft.useChaos ? ' active' : ''}`,
        type: 'button',
        text: 'Real Network / Active VPN',
        attrs: { 'data-netlab-mode': 'real' },
    });
    const chaosModeBtn = domEl('button', {
        className: `tb-seg-btn${netLabBenchDraft.useChaos ? ' active' : ''}`,
        type: 'button',
        text: 'Simulate Bad Internet (Chaos Lab)',
        attrs: { 'data-netlab-mode': 'chaos' },
    });
    realModeBtn.addEventListener('click', () => {
        if (!netLabBenchDraft.useChaos) return;
        netLabBenchDraft.useChaos = false;
        renderModalBody();
    });
    chaosModeBtn.addEventListener('click', () => {
        if (netLabBenchDraft.useChaos) return;
        netLabBenchDraft.useChaos = true;
        if (netLabChaosDraft.preset === 'normal') {
            const defP = chaosPresets.find((p) => p.id === 'iran_weak_vpn') || chaosPresets[0];
            if (defP) netLabChaosDraft = Object.assign({}, netLabChaosDraft, defP.config, { preset: defP.id });
        }
        renderModalBody();
    });

    mainCard.appendChild(domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-top:2px;' }, [
        domEl('span', { text: '1. Choose what to test', style: 'font-size:12px;font-weight:600;color:var(--tb-fg);' }),
        domEl('div', { className: 'tb-seg' }, [realModeBtn, chaosModeBtn]),
    ]));

    mainCard.appendChild(domEl('div', {
        className: netLabBenchDraft.useChaos ? 'tb-note' : 'tb-note ok',
        text: netLabBenchDraft.useChaos
            ? 'Chaos Lab routes only this benchmark through an isolated 127.0.0.1 proxy to test how Antigravity survives bad VPNs — your other apps and proxy.json stay untouched.'
            : 'Measures your real active route (Direct / System / Custom Proxy) directly against Google CloudCode with zero added delay.',
    }));

    // Chaos Scenario Preset Grid + Collapsible Fine-Tune & Live Drawer
    if (netLabBenchDraft.useChaos) {
        const presetGrid = domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(185px,1fr));gap:8px;' });
        for (const p of chaosPresets) {
            const selected = netLabChaosDraft.preset === p.id;
            const chips = formatChaosPresetChips(p.config);
            const cardBtn = domEl('button', {
                className: `tb-radio-card${selected ? ' selected' : ''}`,
                type: 'button',
                attrs: { 'data-chaos-preset': p.id },
            }, [
                domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:6px;width:100%;' }, [
                    domEl('span', { text: p.label, style: 'font-size:12.5px;font-weight:600;' }),
                    selected ? domEl('span', { className: 'tb-badge sel', text: 'Selected' }) : null,
                ]),
                domEl('div', { text: p.description || '', style: 'font-size:11px;color:var(--tb-muted);line-height:1.35;' }),
                domEl('div', { style: 'display:flex;gap:4px;flex-wrap:wrap;margin-top:3px;' }, chips.map((c) => domEl('span', { className: 'tb-badge', text: c }))),
            ]);
            cardBtn.addEventListener('click', () => {
                netLabChaosDraft = Object.assign({}, netLabChaosDraft, p.config, { preset: p.id, applyToRouter: netLabChaosDraft.applyToRouter });
                netLabBenchDraft.useChaos = true;
                renderModalBody();
            });
            presetGrid.appendChild(cardBtn);
        }
        mainCard.appendChild(presetGrid);

        // Collapsible Chaos Parameter Customization & Live Antigravity Mode
        const chaosSummaryBadges = formatChaosPresetChips(netLabChaosDraft).slice(0, 3).map((c) => domEl('span', { className: 'tb-badge', text: c }));
        if (chaosSt.running) {
            chaosSummaryBadges.unshift(domEl('span', {
                className: chaosSt.applyToRouter ? 'tb-badge err' : 'tb-badge warn',
                text: chaosSt.applyToRouter ? `Live ${chaosSt.remainingSec || 0}s` : 'Proxy ON',
            }));
        }
        mainCard.appendChild(makeLabDrawerHeader(
            'Customize Chaos Parameters & Live Chat Mode',
            'Fine-tune exact latency, jitter, packet drops, or apply live to Antigravity chats with auto-stop.',
            chaosSummaryBadges,
            netLabChaosDrawerOpen,
            () => { netLabChaosDrawerOpen = !netLabChaosDrawerOpen; renderModalBody(); },
        ));

        if (netLabChaosDrawerOpen) {
            const chaosCustomWrap = domEl('div', { style: 'display:flex;flex-direction:column;gap:10px;padding:2px 0 4px;' });
            chaosCustomWrap.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(175px,1fr));gap:8px;' }, [
                makeLabNumField('Latency', netLabChaosDraft.latencyMs, 0, 5000, 50, (v) => { netLabChaosDraft.latencyMs = v; netLabChaosDraft.preset = 'custom'; }, 'ms', 'Fixed delay added to every connection (e.g. 500–900ms on distant VPNs).'),
                makeLabNumField('Jitter', netLabChaosDraft.jitterMs, 0, 3000, 50, (v) => { netLabChaosDraft.jitterMs = v; netLabChaosDraft.preset = 'custom'; }, 'ms', 'Random latency swing; high jitter causes stalls and ping timeouts.'),
                makeLabNumField('Bandwidth Cap', netLabChaosDraft.bandwidthKBps, 0, 4096, 16, (v) => { netLabChaosDraft.bandwidthKBps = v; netLabChaosDraft.preset = 'custom'; }, 'KB/s (0=off)', 'Download speed throttle; try 30–60 KB/s for congested links.'),
                makeLabNumField('Pre-Header Drop', netLabChaosDraft.dropPreHeaderPct, 0, 90, 5, (v) => { netLabChaosDraft.dropPreHeaderPct = v; netLabChaosDraft.preset = 'custom'; }, '%', 'Chance of early TCP reset before headers — tests auto-retry recovery.'),
                makeLabNumField('Mid-Stream Drop', netLabChaosDraft.dropMidStreamPct, 0, 90, 5, (v) => { netLabChaosDraft.dropMidStreamPct = v; netLabChaosDraft.preset = 'custom'; }, '%', 'Chance of aborting an active SSE stream mid-response.'),
                makeLabNumField('Blackout Stall', netLabChaosDraft.blackoutMs, 0, 20000, 500, (v) => { netLabChaosDraft.blackoutMs = v; netLabChaosDraft.preset = 'custom'; }, 'ms', 'Silent half-open freeze where no data flows — tests Header & WS grace.'),
                makeLabNumField('WS Drop Interval', netLabChaosDraft.wsDropEverySec, 0, 120, 5, (v) => { netLabChaosDraft.wsDropEverySec = v; netLabChaosDraft.preset = 'custom'; }, 'sec', 'Forces WebSocket drops during probe to verify fast reconnect.'),
                makeLabNumField('Auto-Stop Timer', netLabChaosDraft.autoStopMin, 1, 15, 1, (v) => { netLabChaosDraft.autoStopMin = v; }, 'min', 'Safety cutoff: live Chaos Proxy automatically turns off after this time.'),
            ]));

            const startChaosBtn = domEl('button', { className: 'tb-btn', type: 'button', text: chaosSt.running ? 'Update Live Chaos Proxy' : 'Start Live Chaos Proxy', disabled: netLabChaosBusy });
            startChaosBtn.addEventListener('click', async () => {
                netLabChaosBusy = true;
                renderModalBody();
                try {
                    const r = await postTurbo('net-lab/chaos', { action: 'start', config: netLabChaosDraft });
                    if (r?.ok) {
                        if (netLabState) netLabState.chaos = r.chaos;
                        showToast(r.chaos?.applyToRouter
                            ? `Live Chaos ON (${r.chaos.listenUrl}) — auto-restores in ${netLabChaosDraft.autoStopMin}m`
                            : `Chaos proxy listening on ${r.chaos?.listenUrl || '127.0.0.1'} (benchmark-only)`, 'ok');
                        await fetchNetLabState(false);
                    } else {
                        showToast(r?.error || 'Failed to start Chaos proxy', 'err');
                    }
                } finally {
                    netLabChaosBusy = false;
                    renderModalBody();
                }
            });

            const stopChaosBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Stop & Restore Normal', disabled: netLabChaosBusy || !chaosSt.running });
            stopChaosBtn.addEventListener('click', async () => {
                netLabChaosBusy = true;
                renderModalBody();
                try {
                    const r = await postTurbo('net-lab/chaos', { action: 'stop' });
                    if (r?.ok) {
                        if (netLabState) netLabState.chaos = r.chaos;
                        showToast('Chaos simulator stopped — normal route restored', 'ok');
                        await fetchNetLabState(false);
                    }
                } finally {
                    netLabChaosBusy = false;
                    renderModalBody();
                }
            });

            const liveBox = domEl('div', { style: 'padding:10px 12px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);display:flex;flex-direction:column;gap:8px;' }, [
                makeLabToggleRow(
                    'Apply live to real Antigravity chats temporarily',
                    'Routes real chat traffic through 127.0.0.1 Chaos Proxy in memory only (never modifies proxy.json; auto-stops when timer expires).',
                    Boolean(netLabChaosDraft.applyToRouter),
                    netLabChaosBusy,
                    (v) => { netLabChaosDraft.applyToRouter = v; },
                ),
                domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;align-items:center;' }, [startChaosBtn, stopChaosBtn]),
            ]);

            if (chaosSt.running) {
                liveBox.appendChild(domEl('div', { style: 'display:flex;gap:6px;flex-wrap:wrap;' }, [
                    domEl('span', { className: 'tb-badge', text: `Proxy: ${chaosSt.listenUrl}` }),
                    domEl('span', { className: 'tb-badge', text: `Conns: ${chaosSt.totalConns || 0}` }),
                    domEl('span', { className: 'tb-badge warn', text: `Pre-drops: ${chaosSt.droppedPre || 0}` }),
                    domEl('span', { className: 'tb-badge warn', text: `Mid-drops: ${chaosSt.droppedMid || 0}` }),
                    domEl('span', { className: 'tb-badge', text: `Blackouts: ${chaosSt.blackouts || 0}` }),
                ]));
            }
            chaosCustomWrap.appendChild(liveBox);
            mainCard.appendChild(chaosCustomWrap);
        }
    }

    // Collapsible Test Options Drawer
    const optsBadges = [
        domEl('span', { className: 'tb-badge', text: `${netLabBenchDraft.samples} samples` }),
        domEl('span', { className: 'tb-badge', text: `${netLabBenchDraft.timeoutSec}s timeout` }),
    ];
    if (netLabBenchDraft.includeH2Compare) optsBadges.push(domEl('span', { className: 'tb-badge', text: 'H2 vs H1' }));
    if (netLabBenchDraft.includeChatProbe) optsBadges.push(domEl('span', { className: 'tb-badge', text: '12KB POST' }));
    if (netLabBenchDraft.includeLiveAIChat) optsBadges.push(domEl('span', { className: 'tb-badge sel', text: 'Live AI' }));
    if (netLabBenchDraft.includeStreamTest) optsBadges.push(domEl('span', { className: 'tb-badge', text: `Stream ${netLabBenchDraft.streamBytesKB}KB` }));
    if (netLabBenchDraft.includeWSProbe) optsBadges.push(domEl('span', { className: 'tb-badge', text: 'WS Probe' }));

    mainCard.appendChild(makeLabDrawerHeader(
        'Test Options',
        'Adjust probe sample count, timeout, stream size, chat MTU check, and optional live AI turn.',
        optsBadges,
        netLabOptsDrawerOpen,
        () => { netLabOptsDrawerOpen = !netLabOptsDrawerOpen; renderModalBody(); },
    ));

    if (netLabOptsDrawerOpen) {
        mainCard.appendChild(domEl('div', { style: 'display:flex;flex-direction:column;gap:8px;padding:2px 0 4px;' }, [
            domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:8px;' }, [
                makeLabNumField('Samples per Protocol', netLabBenchDraft.samples, 2, 12, 1, (v) => { netLabBenchDraft.samples = v; }, 'probes', 'More samples improve p95 & jitter accuracy; 4–5 is fast and reliable.'),
                makeLabNumField('Per-Sample Timeout', netLabBenchDraft.timeoutSec, 2, 25, 1, (v) => { netLabBenchDraft.timeoutSec = v; }, 'sec', 'Max wait per HTTP probe before counting it as a failed drop.'),
                makeLabNumField('Stream Payload Size', netLabBenchDraft.streamBytesKB, 16, 512, 16, (v) => { netLabBenchDraft.streamBytesKB = v; }, 'KB', 'Data size streamed per throughput attempt (128 KB is ideal for Real VPN).'),
            ]),
            domEl('div', { style: 'padding:4px 10px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);' }, [
                makeLabToggleRow('Compare HTTP/2 vs HTTP/1.1', 'Checks whether your VPN/DPI drops or downgrades HTTP/2 compared to HTTP/1.1.', Boolean(netLabBenchDraft.includeH2Compare), false, (v) => { netLabBenchDraft.includeH2Compare = v; }),
                makeLabToggleRow('12 KB Chat-Shaped POST (MTU/DPI Check)', 'Sends a realistic 12 KB JSON POST (0 quota) to catch TUN MTU blackholes & upload stalls.', Boolean(netLabBenchDraft.includeChatProbe), false, (v) => { netLabBenchDraft.includeChatProbe = v; }),
                makeLabToggleRow('Include Live AI Chat Stream Probe (~30 tokens)', 'Optional (OFF by default): sends 1 tiny streaming prompt via your active account to measure real AI TTFT & tok/s.', Boolean(netLabBenchDraft.includeLiveAIChat), false, (v) => { netLabBenchDraft.includeLiveAIChat = v; }),
                makeLabToggleRow('Sustained Stream Throughput Test', 'Measures real VPN download speed, chunk jitter, and drop recovery.', Boolean(netLabBenchDraft.includeStreamTest), false, (v) => { netLabBenchDraft.includeStreamTest = v; }),
                makeLabToggleRow('WebSocket Reconnect Probe', 'Measures real WSS handshake, ping jitter, and reconnect recovery speed.', Boolean(netLabBenchDraft.includeWSProbe), false, (v) => { netLabBenchDraft.includeWSProbe = v; }),
            ]),
        ]));
    }

    // Step 2: Primary Action Bar + Live Progress Slot
    const runBenchBtn = domEl('button', {
        className: 'tb-btn',
        type: 'button',
        text: netLabBenchBusy
            ? 'Running Network Analysis...'
            : (netLabBenchDraft.useChaos ? 'Run Chaos Stress Test & Analyze' : 'Run Network Test & Analyze'),
        disabled: netLabBenchBusy,
        style: 'padding:8px 16px;font-size:12.5px;font-weight:600;',
        attrs: { 'data-netlab-run': '1' },
    });
    runBenchBtn.addEventListener('click', async () => {
        netLabBenchBusy = true;
        netLabStageInfo = { step: 1, total: 4, stage: 'Resolving Encrypted DNS (DoH) & checking for Fake-IP pools...' };
        renderModalBody();
        updateNetLabProgressSlot();
        startNetLabProgressPoll();
        try {
            const payload = Object.assign({}, netLabBenchDraft, { chaos: netLabChaosDraft });
            const r = await postTurbo('net-lab/run', payload);
            if (r?.ok) {
                if (!netLabState) netLabState = { ok: true };
                netLabState.lastResult = r;
                showToast(`Analysis complete: ${r.recommendation?.grade || 'Done'} (${r.recommendation?.score ?? 0}/100)`, 'ok');
            } else {
                showToast(r?.error || 'Network test failed', 'err');
            }
        } finally {
            stopNetLabPoll();
            netLabBenchBusy = false;
            renderModalBody();
        }
    });

    mainCard.appendChild(domEl('div', { style: 'display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;padding-top:2px;' }, [
        domEl('span', { text: '2. Run test & review recommendation', style: 'font-size:12px;font-weight:600;color:var(--tb-fg);' }),
        runBenchBtn,
    ]));

    const progSlot = domEl('div', { id: 'suite-netlab-progress-slot' });
    mainCard.appendChild(progSlot);
    if (netLabBenchBusy) {
        setTimeout(updateNetLabProgressSlot, 0);
    }

    // Step 3: Results Dashboard or Guide
    mainCard.appendChild(renderNetLabResultBlock(netLabState?.lastResult, curRes, netLabState?.tuning || curTun));
    nodes.push(mainCard);

    // 2. SECONDARY COLLAPSIBLE CARD: Advanced Resilience Tuning (Manual Override)
    const tunCard = domEl('div', { className: 'tb-card', attrs: { 'data-netlab-tuning-card': '1' } });
    const tunBadges = [
        domEl('span', { className: netLabTuningDraft.resilientNetwork ? 'tb-badge sel' : 'tb-badge', text: `Poor-Net: ${netLabTuningDraft.resilientNetwork ? 'ON' : 'OFF'}` }),
        domEl('span', { className: netLabTuningDraft.preferHTTP1 ? 'tb-badge warn' : 'tb-badge', text: `HTTP/1.1: ${netLabTuningDraft.preferHTTP1 ? 'ON' : 'OFF'}` }),
        domEl('span', { className: 'tb-badge', text: `Retries: ${netLabTuningDraft.maxRetries || 2}x` }),
        domEl('span', { className: 'tb-badge', text: `WS Grace: ${netLabTuningDraft.wsGraceSec || 18}s` }),
    ];

    tunCard.appendChild(makeLabDrawerHeader(
        'Advanced Resilience Tuning (Manual Override)',
        'Manually edit every timeout, retry budget, HTTP/2 ping, SSE keepalive, and WebSocket grace window.',
        tunBadges,
        netLabTuningDrawerOpen,
        () => { netLabTuningDrawerOpen = !netLabTuningDrawerOpen; renderModalBody(); },
    ));

    if (netLabTuningDrawerOpen) {
        const tunWrap = domEl('div', { style: 'display:flex;flex-direction:column;gap:10px;padding-top:4px;' });
        tunWrap.appendChild(domEl('div', { style: 'padding:4px 10px;border-radius:10px;background:var(--tb-sub);border:1px solid var(--tb-border);' }, [
            makeLabToggleRow(
                'Prefer HTTP/1.1 over HTTP/2',
                'Disables HTTP/2 multiplexing to avoid RST_STREAM resets on restrictive proxies or DPI filters.',
                Boolean(netLabTuningDraft.preferHTTP1),
                netLabTuningBusy,
                (v) => { netLabTuningDraft.preferHTTP1 = v; },
            ),
        ]));

        tunWrap.appendChild(domEl('div', { style: 'display:grid;grid-template-columns:repeat(auto-fit,minmax(175px,1fr));gap:8px;' }, [
            makeLabNumField('Dial Timeout', netLabTuningDraft.dialTimeoutSec, 5, 45, 1, (v) => { netLabTuningDraft.dialTimeoutSec = v; }, 'sec', 'Max wait to open TCP/proxy socket before failing over.'),
            makeLabNumField('TLS Handshake', netLabTuningDraft.tlsTimeoutSec, 5, 45, 1, (v) => { netLabTuningDraft.tlsTimeoutSec = v; }, 'sec', 'Max wait for HTTPS TLS negotiation across slow VPN hops.'),
            makeLabNumField('Header Timeout', netLabTuningDraft.headerTimeoutSec, 10, 120, 5, (v) => { netLabTuningDraft.headerTimeoutSec = v; }, 'sec', 'Max wait for AI response headers before declaring a stall.'),
            makeLabNumField('H2 Read Idle', netLabTuningDraft.h2IdleSec, 10, 60, 5, (v) => { netLabTuningDraft.h2IdleSec = v; }, 'sec', 'Idle time before HTTP/2 sends a health ping to catch dead sockets.'),
            makeLabNumField('H2 Ping Timeout', netLabTuningDraft.h2PingSec, 5, 30, 1, (v) => { netLabTuningDraft.h2PingSec = v; }, 'sec', 'How long to wait for an HTTP/2 ping reply before recycling.'),
            makeLabNumField('Max Retries', netLabTuningDraft.maxRetries, 1, 5, 1, (v) => { netLabTuningDraft.maxRetries = v; }, 'attempts', 'Pre-first-byte retry budget when requests drop early.'),
            makeLabNumField('SSE Keepalive', netLabTuningDraft.sseKeepaliveSec, 5, 45, 1, (v) => { netLabTuningDraft.sseKeepaliveSec = v; }, 'sec', 'Heartbeat cadence keeping chunked streams alive through NAT/proxies.'),
            makeLabNumField('WS Grace Window', netLabTuningDraft.wsGraceSec, 5, 120, 5, (v) => { netLabTuningDraft.wsGraceSec = v; }, 'sec', 'Reconnect patience before surfacing an offline error to the UI.'),
        ]));

        const saveTunBtn = domEl('button', { className: 'tb-btn', type: 'button', text: netLabTuningBusy ? 'Saving...' : 'Save Custom Tuning', disabled: netLabTuningBusy });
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

        const resetTunBtn = domEl('button', { className: 'tb-btn sec', type: 'button', text: 'Reset Defaults', disabled: netLabTuningBusy });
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

        tunWrap.appendChild(domEl('div', { style: 'display:flex;gap:8px;flex-wrap:wrap;' }, [saveTunBtn, resetTunBtn]));
        tunCard.appendChild(tunWrap);
    }
    nodes.push(tunCard);
}
