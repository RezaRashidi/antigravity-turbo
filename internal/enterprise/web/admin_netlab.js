(function () {
  'use strict';

  const NS = window.__agyEntAdmin;
  const {
    state,
    el,
    api,
    setMsg,
    stopNetLabTimer,
    render,
  } = NS;

  function syncNetLabTimer() {
    stopNetLabTimer();
    if (!state.authed || state.tab !== 'network') return;
    if (!state.netlabState || !state.netlabState.running) return;

    state.netlabPollTimer = setInterval(async () => {
      if (!state.authed || state.tab !== 'network') {
        stopNetLabTimer();
        return;
      }
      const r = await api('/enterprise/api/admin/netlab/state', 'GET');
      if (r.data && r.data.ok) {
        state.netlabState = r.data;
        if (!r.data.running) {
          stopNetLabTimer();
          state.netlabBusy = false;
        }
        render();
      }
    }, 1000);
  }

  function gradeBadgeClass(grade) {
    const g = String(grade || '').toLowerCase();
    if (g === 'excellent') return 'ok';
    if (g === 'good') return 'accent';
    if (g === 'unstable') return 'warn';
    return 'err';
  }

  function metricCard(title, val, sub, badgeTxt, badgeCls) {
    return el('div', { className: 'ent-netlab-card' }, [
      el('div', { className: 'ent-row ent-between' }, [
        el('span', { className: 'ent-netlab-title', text: title }),
        badgeTxt ? el('span', { className: 'ent-badge ' + (badgeCls || ''), text: badgeTxt }) : null,
      ]),
      el('div', { className: 'ent-netlab-val', text: val }),
      sub ? el('div', { className: 'ent-netlab-sub', text: sub }) : null,
    ]);
  }

  function renderNetLabSection() {
    const nl = state.netlabState || {};
    const d = state.netlabDraft;
    const running = Boolean(nl.running);
    const presets = Array.isArray(nl.presets) ? nl.presets : [];
    const curTuning = nl.tuning || {};
    const curResilient = Boolean(nl.resilient_network);

    const routeSel = el('select', {
      className: 'ent-select ent-full',
      disabled: running,
      onChange: (e) => { d.route_source = e.target.value; render(); },
    }, [
      ['active', `Active Live Transport (${nl.proxy_summary || state.proxy.summary || 'direct'})`],
      ['draft', `Draft Form Transport (${state.proxyDraft.mode === 'direct' ? 'direct' : (state.proxyDraft.mode === 'dns' ? ('dns://' + (state.proxyDraft.dnsPrimary || '?')) : (state.proxyDraft.mode + '://' + (state.proxyDraft.host || '?') + ':' + (state.proxyDraft.port || '?')))})`],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (d.route_source === v) o.selected = true;
      return o;
    }));

    const samplesIn = el('input', {
      className: 'ent-input ent-full', type: 'number', min: '2', max: '12', value: String(d.samples || 5), disabled: running,
      onInput: (e) => { d.samples = Math.max(2, Math.min(12, Number(e.target.value) || 5)); },
    });
    const timeoutIn = el('input', {
      className: 'ent-input ent-full', type: 'number', min: '2', max: '25', value: String(d.timeoutSec || 10), disabled: running,
      onInput: (e) => { d.timeoutSec = Math.max(2, Math.min(25, Number(e.target.value) || 10)); },
    });
    const streamKBIn = el('input', {
      className: 'ent-input ent-full', type: 'number', min: '16', max: '512', value: String(d.streamBytesKB || 128), disabled: running,
      onInput: (e) => { d.streamBytesKB = Math.max(16, Math.min(512, Number(e.target.value) || 128)); },
    });

    const mkChk = (label, key) => el('label', { className: 'ent-row' }, [
      el('input', {
        type: 'checkbox',
        className: 'ent-chk',
        checked: Boolean(d[key]),
        disabled: running,
        onChange: (e) => { d[key] = e.target.checked; render(); },
      }),
      label,
    ]);

    const presetSel = el('select', {
      className: 'ent-select',
      disabled: running || !d.useChaos,
      onChange: (e) => { d.chaosPreset = e.target.value; render(); },
    }, (presets.length ? presets : [{ id: 'iran_weak_vpn', label: 'Weak VPN / Throttled' }]).map((p) => {
      const o = el('option', { value: p.id, text: `${p.label}${p.description ? ' — ' + p.description : ''}` });
      if (d.chaosPreset === p.id) o.selected = true;
      return o;
    }));

    const startBench = async () => {
      const chosenPreset = presets.find((p) => p.id === d.chaosPreset);
      const chaosCfg = chosenPreset && chosenPreset.config ? Object.assign({}, chosenPreset.config, { applyToRouter: false }) : { preset: d.chaosPreset, applyToRouter: false };
      const payload = {
        route_source: d.route_source || 'active',
        bench: {
          samples: Number(d.samples || 5),
          timeoutSec: Number(d.timeoutSec || 10),
          streamBytesKB: Number(d.streamBytesKB || 128),
          includeH2Compare: Boolean(d.includeH2Compare),
          includeChatProbe: Boolean(d.includeChatProbe),
          includeStreamTest: Boolean(d.includeStreamTest),
          includeWSProbe: Boolean(d.includeWSProbe),
          includeLiveAIChat: Boolean(d.includeLiveAIChat),
          useChaos: Boolean(d.useChaos),
          chaos: chaosCfg,
        },
      };
      if (d.route_source === 'draft') {
        if (state.proxyDraft.mode === 'dns') {
          payload.proxy = {
            mode: 'dns',
            dns_servers: [state.proxyDraft.dnsPrimary, state.proxyDraft.dnsSecondary]
              .map((s) => String(s || '').trim())
              .filter(Boolean),
            dns_bootstrap: String(state.proxyDraft.dnsBootstrap || '').trim(),
            dns_prefer_ipv4: state.proxyDraft.dnsPreferIPv4 !== false,
          };
        } else if (state.proxyDraft.mode === 'hosts') {
          payload.proxy = {
            mode: 'hosts',
            host_ip: String(state.proxyDraft.hostIP || '').trim(),
            host_rules: String(state.proxyDraft.hostRulesText || '').split('\n').map((s) => s.trim()).filter(Boolean),
          };
        } else {
          payload.proxy = {
            mode: state.proxyDraft.mode,
            host: state.proxyDraft.host.trim(),
            port: Number(state.proxyDraft.port || 0),
            username: state.proxyDraft.username.trim(),
            password: state.proxyDraft.password,
            clear_password: Boolean(state.proxyDraft.clearPassword),
          };
        }
      }
      state.netlabBusy = true;
      render();
      const r = await api('/enterprise/api/admin/netlab/run', 'POST', payload);
      state.netlabBusy = false;
      if (r.data && r.data.ok) {
        if (!state.netlabState) state.netlabState = {};
        state.netlabState.running = true;
        state.netlabState.step = 1;
        state.netlabState.steps_total = 4;
        state.netlabState.stage = 'Starting multi-stage network stress test...';
        render();
        syncNetLabTimer();
      } else {
        setMsg((r.data && r.data.error) || 'Failed to start network benchmark', true);
      }
    };

    const cancelBench = async () => {
      await api('/enterprise/api/admin/netlab/cancel', 'POST', {});
      stopNetLabTimer();
      const r = await api('/enterprise/api/admin/netlab/state', 'GET');
      if (r.data && r.data.ok) state.netlabState = r.data;
      setMsg('Network stress test canceled.', false);
    };

    let progressEl = null;
    if (running) {
      const pct = Math.max(8, Math.min(95, Math.round(((nl.step || 1) / Math.max(1, nl.steps_total || 4)) * 100)));
      progressEl = el('div', { className: 'ent-manage-sec ent-col' }, [
        el('div', { className: 'ent-row ent-between' }, [
          el('strong', { text: `Stage ${nl.step || 1} / ${nl.steps_total || 4}` }),
          el('span', { className: 'ent-muted', text: nl.stage || 'Running probes...' }),
        ]),
        el('progress', { className: 'ent-progress ok', max: 100, value: pct }),
      ]);
    }

    let reportEl = null;
    const last = nl.last_result;
    if (last && last.report) {
      const rep = last.report;
      const dns = rep.dns || {};
      const h2 = rep.http2 || {};
      const h1 = rep.http1 || {};
      const chat = rep.chatProbe || {};
      const stream = rep.stream || {};
      const ws = rep.websocket || {};
      const rec = rep.recommendation || {};
      const recTun = rec.recommendedTuning || {};
      const pxChk = last.proxy_check || {};

      const dnsBadge = dns.dnsPoisoned ? ['DNS POISONED', 'err'] : (dns.fakeIpDetected ? ['FAKE-IP POOL', 'warn'] : ['CLEAN DNS', 'ok']);
      const dnsVal = dns.realIp || dns.systemIp || '-';
      const dnsSubParts = [
        dns.systemIp ? `OS: ${dns.systemIp}` : '',
        dns.realIp ? `${dns.dohProvider || 'DoH'}: ${dns.realIp} (${dns.dohMs || 0}ms)` : (dns.dohError ? `DoH err: ${dns.dohError}` : ''),
        dns.estimatedRealRttMs ? `Est. Real RTT ~${dns.estimatedRealRttMs}ms` : '',
      ].filter(Boolean);

      const tcpVal = h2.tcpLocalHop ? `Local Hop (${h2.tcp ? h2.tcp.p50Ms : 0}ms)` : `${h2.tcp ? h2.tcp.p50Ms : 0} ms`;
      const tcpSub = h2.tcpLocalHop
        ? `Est. Real RTT ~${h2.estimatedRttMs || 0}ms · TLS p50 ${h2.tls ? h2.tls.p50Ms : 0}ms (p95 ${h2.tls ? h2.tls.p95Ms : 0}ms)`
        : `p95 ${h2.tcp ? h2.tcp.p95Ms : 0}ms · TLS p50 ${h2.tls ? h2.tls.p50Ms : 0}ms (p95 ${h2.tls ? h2.tls.p95Ms : 0}ms)`;

      const cards = [
        metricCard(
          'DNS & Real IP (DoH)',
          dnsVal,
          dnsSubParts.join(' · ') || dns.targetHost || '',
          dnsBadge[0],
          dnsBadge[1],
        ),
        metricCard(
          'Google OAuth & CloudCode',
          pxChk.ok ? 'Reachable' : (h2.geoBlocked ? 'HTTP 403 Blocked' : (h2.succeeded > 0 ? 'Partial' : 'Unreachable')),
          `OAuth ${pxChk.oauth_reachable ? 'OK (' + pxChk.oauth_status + ')' : (pxChk.oauth_error || '-')} · CloudCode ${pxChk.cloudcode_reachable ? 'OK (' + pxChk.cloudcode_status + ')' : (pxChk.cloudcode_error || '-')}`,
          pxChk.ok ? 'OK' : (h2.geoBlocked ? '403' : 'CHECK'),
          pxChk.ok ? 'ok' : 'err',
        ),
        metricCard('TCP & TLS Handshake', tcpVal, tcpSub),
        metricCard(
          'HTTP/2 TTFB',
          `${h2.ttfb ? h2.ttfb.p50Ms : 0} ms`,
          `ok ${h2.successRatePct || 0}% · warm ${h2.warmTtfb ? h2.warmTtfb.p50Ms : 0}ms · jitter ${h2.ttfb ? h2.ttfb.jitterMs : 0}ms · ${h2.negotiatedProto || 'H2'}`,
          h2.h2Downgraded ? 'DOWNGRADED' : `${h2.successRatePct || 0}%`,
          h2.h2Downgraded ? 'warn' : (h2.successRatePct === 100 ? 'ok' : 'err'),
        ),
        h1.samples > 0 ? metricCard(
          'HTTP/1.1 TTFB',
          `${h1.ttfb ? h1.ttfb.p50Ms : 0} ms`,
          `ok ${h1.successRatePct || 0}% · warm ${h1.warmTtfb ? h1.warmTtfb.p50Ms : 0}ms · p95 ${h1.ttfb ? h1.ttfb.p95Ms : 0}ms · jitter ${h1.ttfb ? h1.ttfb.jitterMs : 0}ms`,
          `${h1.successRatePct || 0}%`,
          h1.successRatePct === 100 ? 'ok' : 'warn',
        ) : null,
        chat.tested ? metricCard(
          '12 KB Chat POST (MTU)',
          chat.postOk ? `${chat.postUploadMs || 0} ms` : 'FAILED',
          chat.postOk
            ? `HTTP ${chat.postStatus} (${chat.postProto || 'H2'})${chat.liveAiRequested ? (chat.liveAiCompleted ? ` · Live AI TTFT ${chat.liveAiTtftMs}ms (${chat.liveAiTokPerSec} tok/s)` : ` · Live AI: ${chat.liveAiError || 'skipped'}`) : ''}`
            : (chat.postError || 'Upload stalled (possible MTU/DPI issue)'),
          chat.mtuSuspected ? 'MTU?' : (chat.postOk ? 'OK' : 'FAIL'),
          chat.postOk ? 'ok' : 'err',
        ) : null,
        stream.attempted > 0 ? metricCard(
          `Stream (${stream.mode || 'probe'})`,
          `${Number(stream.bandwidthKBps || 0).toFixed(1)} KB/s`,
          `ok ${stream.completed || 0}/${stream.attempted || 0} · jitter ${stream.chunkJitterMs || 0}ms · drops ${stream.midStreamDrops || 0} (rec ${stream.retryRecovered || 0})${stream.targetHost ? ' · ' + stream.targetHost : ''}`,
        ) : null,
        ws.tested ? metricCard(
          `WebSocket (${ws.mode || 'probe'})`,
          ws.reachable ? `${ws.pingP50Ms || 0} ms ping` : 'Unavailable',
          ws.reachable
            ? `hs ${ws.handshakeMs || 0}ms · reconn ${ws.reconnectMs || 0}ms · jitter ${ws.pingJitterMs || 0}ms`
            : (ws.skippedReason || ws.error || 'Blocked by proxy'),
          ws.reachable ? (ws.reconnectOk ? 'OK' : 'DROP') : 'SKIP',
          ws.reachable && ws.reconnectOk ? 'ok' : 'warn',
        ) : null,
      ].filter(Boolean);

      const diffItem = (label, curVal, nextVal) => {
        const changed = String(curVal) !== String(nextVal);
        return el('div', { className: 'ent-tuning-item' + (changed ? ' changed' : '') }, [
          el('div', { className: 'ent-netlab-title', text: label }),
          el('div', { className: 'ent-mono', text: changed ? `${curVal} → ${nextVal}` : String(curVal) }),
        ]);
      };

      const tunePwIn = el('input', { className: 'ent-input', type: 'password', placeholder: 'Admin Password (step-up)', autocomplete: 'current-password' });
      const tuneTotpIn = el('input', { className: 'ent-input', placeholder: 'Current 2FA TOTP code', autocomplete: 'one-time-code' });

      const applyTuning = async (reset) => {
        const payload = reset
          ? { reset: true }
          : { resilient_network: Boolean(rec.resilientNetwork), tuning: recTun };
        if (tunePwIn.value) payload.step_up_password = tunePwIn.value;
        if (state.adminTotpEnabled && tuneTotpIn.value.trim()) payload.step_up_totp = tuneTotpIn.value.trim();
        const r = await api('/enterprise/api/admin/netlab/tuning', 'POST', payload);
        if (r.data && r.data.ok) {
          if (state.netlabState) {
            state.netlabState.resilient_network = r.data.resilient_network;
            state.netlabState.tuning = r.data.tuning;
          }
          setMsg(reset ? 'Network transport tuning reset to defaults (applied live).' : 'Recommended network tuning saved & applied live to Enterprise upstream pool.', false);
        } else {
          setMsg((r.data && r.data.error) || 'Failed to apply network tuning', true);
        }
      };

      reportEl = el('div', { className: 'ent-col' }, [
        el('div', { className: 'ent-manage-sec ent-col' }, [
          el('div', { className: 'ent-row ent-between' }, [
            el('div', { className: 'ent-row' }, [
              el('span', { className: 'ent-badge ' + gradeBadgeClass(rec.grade), text: `${rec.grade || 'N/A'} (${rec.score ?? 0}/100)` }),
              el('strong', { text: rec.headline || 'Benchmark complete' }),
            ]),
            el('span', { className: 'ent-muted', text: `Route: ${rep.routeLabel || last.proxy_summary || 'direct'} · ${(rep.durationMs / 1000).toFixed(1)}s` }),
          ]),
          last.error ? el('div', { className: 'ent-msg err', text: last.error }) : null,
          el('div', { className: 'ent-netlab-grid' }, cards),
        ]),
        el('div', { className: 'ent-manage-sec ent-col' }, [
          el('strong', { text: 'Auto-Diagnosis & Recommended Upstream Transport Tuning' }),
          Array.isArray(rec.findings) && rec.findings.length
            ? el('ul', { className: 'ent-findings-list' }, rec.findings.map((f) => el('li', { text: f })))
            : null,
          el('div', { className: 'ent-tuning-grid' }, [
            diffItem('Resilient Mode', curResilient ? 'ON' : 'OFF', rec.resilientNetwork ? 'ON' : 'OFF'),
            diffItem('Prefer HTTP/1.1', curTuning.preferHTTP1 ? 'ON' : 'OFF', recTun.preferHTTP1 ? 'ON' : 'OFF'),
            diffItem('Dial Timeout', `${curTuning.dialTimeoutSec || 15}s`, `${recTun.dialTimeoutSec || 15}s`),
            diffItem('TLS Timeout', `${curTuning.tlsTimeoutSec || 15}s`, `${recTun.tlsTimeoutSec || 15}s`),
            diffItem('Header Timeout', `${curTuning.headerTimeoutSec || 30}s`, `${recTun.headerTimeoutSec || 30}s`),
            diffItem('H2 Idle / Ping', `${curTuning.h2IdleSec || 20}s / ${curTuning.h2PingSec || 12}s`, `${recTun.h2IdleSec || 20}s / ${recTun.h2PingSec || 12}s`),
          ]),
          el('div', { className: 'ent-row' }, [
            tunePwIn,
            state.adminTotpEnabled ? tuneTotpIn : null,
            el('button', { className: 'ent-btn sm', text: 'Apply Recommended Tuning Live', onClick: () => applyTuning(false) }),
            el('button', { className: 'ent-btn sm secondary', text: 'Reset Defaults', onClick: () => applyTuning(true) }),
          ]),
        ]),
      ]);
    }

    return el('div', { className: 'ent-card ent-col' }, [
      el('div', { className: 'ent-row ent-between' }, [
        el('div', { className: 'ent-row' }, [
          el('h3', { text: 'Network Stress Tester & Auto-Analyzer' }),
          el('span', { className: 'ent-badge ' + (curResilient ? 'warn' : 'ok'), text: curResilient ? 'RESILIENT TUNING ON' : 'STANDARD TUNING' }),
          curTuning.preferHTTP1 ? el('span', { className: 'ent-badge accent', text: 'HTTP/1.1' }) : null,
        ]),
        el('span', { className: 'ent-muted', text: `Dial ${curTuning.dialTimeoutSec || 15}s · TLS ${curTuning.tlsTimeoutSec || 15}s · H2 ${curTuning.h2IdleSec || 20}s/${curTuning.h2PingSec || 12}s` }),
      ]),
      el('div', { className: 'ent-muted', text: 'Measures Encrypted DNS (DoH) & Fake-IP pools, Google OAuth/CloudCode reachability, TCP/TLS handshakes, HTTP/2 vs HTTP/1.1 cold & warm TTFB, 12 KB chat POST MTU health, stream throughput, and WebSocket stability without interrupting live users.' }),
      el('div', { className: 'ent-grid2' }, [
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Target Route to Test' }), routeSel]),
        el('div', { className: 'ent-grid3' }, [
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Samples' }), samplesIn]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Timeout (s)' }), timeoutIn]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Stream (KB)' }), streamKBIn]),
        ]),
      ]),
      el('div', { className: 'ent-row' }, [
        mkChk('Compare HTTP/1.1', 'includeH2Compare'),
        mkChk('12 KB Chat POST (MTU)', 'includeChatProbe'),
        mkChk('Stream Speed', 'includeStreamTest'),
        mkChk('WebSocket', 'includeWSProbe'),
        mkChk('Live Pool AI Turn (uses 1 tiny pool turn)', 'includeLiveAIChat'),
      ]),
      el('div', { className: 'ent-row' }, [
        mkChk('Simulate Bad Network (Chaos — isolated to this test only)', 'useChaos'),
        d.useChaos ? presetSel : null,
      ]),
      el('div', { className: 'ent-row' }, [
        el('button', {
          className: 'ent-btn',
          disabled: running || state.netlabBusy,
          text: running ? 'Running Network Tests...' : 'Run Network Stress Test',
          onClick: startBench,
        }),
        running ? el('button', { className: 'ent-btn danger', text: 'Cancel Test', onClick: cancelBench }) : null,
      ]),
      progressEl,
      reportEl,
    ]);
  }

  NS.renderNetLabSection = renderNetLabSection;
  NS.syncNetLabTimer = syncNetLabTimer;
})();
