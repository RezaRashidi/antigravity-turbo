(function () {
  'use strict';

  const NS = window.__agyEntAdmin;
  const {
    app,
    state,
    el,
    api,
    copyText,
    statCard,
    fmtTok,
    fmtM,
    fmtDateTime,
    setMsg,
    syncRouteHash,
    stopLogTimer,
    stopUsageTurnsTimer,
    stopAllPollTimers,
    turnRowKey,
    buildUsageQueryParams,
    buildAuditQueryParams,
    fetchUsageSummary,
    fetchUsageTurns,
    fetchAuditLog,
    fetchLogsOnly,
    loadTabData,
    render,
  } = NS;

  function renderTimelineChart(points) {
    if (!points || points.length === 0) {
      return el('div', { className: 'ent-muted', text: 'No timeline activity recorded for this range.' });
    }
    const svgNS = 'http://www.w3.org/2000/svg';
    const W = 680;
    const H = 165;
    const padL = 12;
    const padR = 12;
    const padT = 14;
    const padB = 28;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;

    let maxVal = 1;
    for (const p of points) {
      const v = Number(p.effective_tokens || p.input_tokens || p.requests || 0);
      if (v > maxVal) maxVal = v;
    }

    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('viewBox', `0 0 ${W} ${H}`);
    svg.setAttribute('class', 'ent-chart-svg');

    for (let i = 0; i <= 3; i++) {
      const y = padT + (plotH * i) / 3;
      const line = document.createElementNS(svgNS, 'line');
      line.setAttribute('x1', String(padL));
      line.setAttribute('x2', String(W - padR));
      line.setAttribute('y1', y.toFixed(1));
      line.setAttribute('y2', y.toFixed(1));
      line.setAttribute('class', 'ent-chart-gridline');
      svg.appendChild(line);
    }

    const slotW = plotW / Math.max(1, points.length);
    const barW = Math.max(4, Math.min(28, slotW * 0.66));
    const labelStep = Math.max(1, Math.ceil(points.length / 8));

    points.forEach((p, idx) => {
      const totalV = Number(p.effective_tokens || p.input_tokens || p.requests || 0);
      const cacheV = Math.min(totalV, Number(p.cache_read_tokens || 0));
      const hTotal = Math.max(totalV > 0 ? 2 : 0, (totalV / maxVal) * plotH);
      const hCache = totalV > 0 ? Math.min(hTotal, (cacheV / Math.max(1, Number(p.input_tokens || totalV))) * hTotal) : 0;
      const x = padL + idx * slotW + (slotW - barW) / 2;
      const yTotal = padT + plotH - hTotal;

      const rect = document.createElementNS(svgNS, 'rect');
      rect.setAttribute('x', x.toFixed(1));
      rect.setAttribute('y', yTotal.toFixed(1));
      rect.setAttribute('width', barW.toFixed(1));
      rect.setAttribute('height', hTotal.toFixed(1));
      rect.setAttribute('rx', '3');
      rect.setAttribute('class', 'ent-chart-bar');
      svg.appendChild(rect);

      if (hCache > 1) {
        const cRect = document.createElementNS(svgNS, 'rect');
        cRect.setAttribute('x', x.toFixed(1));
        cRect.setAttribute('y', (padT + plotH - hCache).toFixed(1));
        cRect.setAttribute('width', barW.toFixed(1));
        cRect.setAttribute('height', hCache.toFixed(1));
        cRect.setAttribute('rx', '2');
        cRect.setAttribute('class', 'ent-chart-bar-cache');
        svg.appendChild(cRect);
      }

      if (idx % labelStep === 0 || idx === points.length - 1) {
        const lbl = document.createElementNS(svgNS, 'text');
        lbl.setAttribute('x', (x + barW / 2).toFixed(1));
        lbl.setAttribute('y', String(H - 8));
        lbl.setAttribute('text-anchor', 'middle');
        lbl.setAttribute('class', 'ent-chart-label');
        const rawLbl = String(p.bucket || p.label || p.time || '');
        lbl.textContent = rawLbl.length > 10 ? rawLbl.slice(5, 16) : rawLbl;
        svg.appendChild(lbl);
      }
    });

    return el('div', { className: 'ent-col' }, [
      el('div', { className: 'ent-chart-wrap' }, [svg]),
      el('div', { className: 'ent-chart-legend' }, [
        el('span', { className: 'ent-legend-item' }, [el('span', { className: 'ent-legend-dot total' }), 'Effective Tokens']),
        el('span', { className: 'ent-legend-item' }, [el('span', { className: 'ent-legend-dot cache' }), 'Cached Share']),
      ]),
    ]);
  }

  function renderUsageFilterBar(onApply) {
    const f = state.usageFilters;
    const rangeSel = el('select', {
      className: 'ent-select',
      onChange: async (e) => {
        f.range = e.target.value;
        if (f.range !== 'custom') {
          f.page = 1;
          await onApply();
        }
        render();
      },
    }, [
      ['1h', 'Last 1h'],
      ['5h', 'Last 5h'],
      ['today', 'Today'],
      ['24h', 'Last 24h'],
      ['7d', 'Last 7d'],
      ['30d', 'Last 30d'],
      ['custom', 'Custom Range'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (f.range === v) o.selected = true;
      return o;
    }));

    const userSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.user_id = e.target.value; },
    }, [
      el('option', { value: '', text: 'All Users' }),
      ...(state.users || []).map((row) => {
        const u = row.user;
        const o = el('option', { value: u.id, text: u.username });
        if (f.user_id === u.id) o.selected = true;
        return o;
      }),
    ]);

    const famSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.family = e.target.value; },
    }, [['all', 'All Families'], ['gemini', 'Gemini'], ['claude', 'Claude']].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (f.family === v) o.selected = true;
      return o;
    }));

    const modelIn = el('input', {
      className: 'ent-input', value: f.model, placeholder: 'Model ID (all)',
      onInput: (e) => { f.model = e.target.value; },
    });

    const upSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.upstream_account = e.target.value; },
    }, [
      el('option', { value: '', text: 'All Upstreams' }),
      ...(state.upstreamAccounts || []).map((a) => {
        const o = el('option', { value: a.email, text: a.email });
        if (f.upstream_account === a.email) o.selected = true;
        return o;
      }),
    ]);

    const cacheSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.cache_status = e.target.value; },
    }, [
      ['all', 'All Cache'],
      ['HIT', 'HIT'],
      ['MISS', 'MISS'],
      ['BELOW_MIN', 'BELOW_MIN'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (f.cache_status === v) o.selected = true;
      return o;
    }));

    const statusSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.status = e.target.value; },
    }, [
      ['all', 'All Status'],
      ['2xx', '2xx OK'],
      ['429', '429 Rate/Quota'],
      ['4xx', '4xx Client Err'],
      ['5xx', '5xx Server Err'],
      ['aborted', 'Aborted'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (f.status === v) o.selected = true;
      return o;
    }));

    const utilSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.include_utility = e.target.value === '1'; },
    }, [
      ['0', 'Exclude Tab'],
      ['1', 'Include Tab'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if ((f.include_utility ? '1' : '0') === v) o.selected = true;
      return o;
    }));

    const fromIn = el('input', {
      className: 'ent-input', type: 'date', value: f.from,
      onInput: (e) => { f.from = e.target.value; },
    });
    const toIn = el('input', {
      className: 'ent-input', type: 'date', value: f.to,
      onInput: (e) => { f.to = e.target.value; },
    });

    const exportQS = buildUsageQueryParams(false);
    const csvHref = '/enterprise/api/admin/usage/export?format=csv&' + exportQS.toString();
    const jsonHref = '/enterprise/api/admin/usage/export?format=json&' + exportQS.toString();

    return el('div', { className: 'ent-filter-bar' }, [
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Range' }), rangeSel]),
      f.range === 'custom' ? el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'From' }), fromIn]) : null,
      f.range === 'custom' ? el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'To' }), toIn]) : null,
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'User' }), userSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Family' }), famSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Model' }), modelIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Upstream' }), upSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Cache' }), cacheSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Status' }), statusSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Tab Models' }), utilSel]),
      el('div', { className: 'ent-filter-actions' }, [
        el('button', {
          className: 'ent-btn sm', text: 'Apply',
          onClick: async () => { f.page = 1; await onApply(); render(); },
        }),
        el('a', { className: 'ent-btn sm secondary', href: csvHref, text: 'Export CSV' }),
        el('a', { className: 'ent-btn sm secondary', href: jsonHref, text: 'Export JSON' }),
      ]),
    ]);
  }

  function renderUsageAnalyticsSubTab() {
    const s = state.usageSummary || {};
    const t = s.totals || s;
    const inTok = Number(t.input_tokens || 0);
    const cacheRead = Number(t.cache_read_tokens || 0);
    const cachePct = t.cache_hit_pct !== undefined ? Number(t.cache_hit_pct) : (inTok > 0 ? (cacheRead * 100) / inTok : 0);
    const outTok = Number(t.output_tokens || 0);
    const thTok = Number(t.thoughts_tokens || 0);
    const effTok = Number(t.effective_tokens || 0);
    const savingsUSD = Number(t.cache_savings_usd || 0);
    const avgTTFT = Number(t.avg_ttft_ms || 0);
    const p50TTFT = Number(t.p50_ttft_ms || 0);
    const e2eTPS = Number(t.e2e_tok_per_sec ?? t.avg_tok_per_sec ?? 0);
    const decTPS = Number(t.decode_tok_per_sec || 0);
    const peakConc = Number(t.peak_concurrent || 0);
    const reqs = Number(t.requests || 0);
    const exclUtil = t.exclude_utility !== false;

    const speedSub = [
      p50TTFT > 0 ? `TTFT p50 ${Math.round(p50TTFT)}ms (avg ${Math.round(avgTTFT)}ms)` : `TTFT ${Math.round(avgTTFT)}ms`,
      decTPS > 0 ? `dec ${decTPS.toFixed(0)}` : '',
      peakConc > 0 ? `peak ${peakConc} conc` : '',
    ].filter(Boolean).join(' · ');

    const kpis = el('div', { className: 'ent-grid' }, [
      statCard('Total Input', fmtTok(inTok), `${reqs} requests`),
      statCard('Cache Read', fmtTok(cacheRead), `${cachePct.toFixed(1)}% hit rate`),
      statCard('Output + Thoughts', fmtTok(outTok + thTok), `Out ${fmtTok(outTok)} · Th ${fmtTok(thTok)}`),
      statCard('Effective Tokens', fmtM(effTok), 'cache90 weighted'),
      statCard('Cache Savings', '$' + savingsUSD.toFixed(2), `Display $${Number(t.cost_usd_display || 0).toFixed(2)}`),
      statCard(exclUtil ? 'Speed (e2e, excl. tab)' : 'Speed (e2e, all)', `${e2eTPS.toFixed(1)} tok/s`, speedSub),
    ]);

    const showLowConf = Boolean(state.showLowConfidenceBurn);
    const allUltra = s.ultra_burn || [];
    const filteredUltra = showLowConf ? allUltra : allUltra.filter((u) => String(u.confidence || 'medium') !== 'low');
    const lowConfCount = allUltra.length - allUltra.filter((u) => String(u.confidence || 'medium') !== 'low').length;
    const ultraSummaryCards = [];
    for (const cs of (s.ultra_capacity_summary || [])) {
      const fam = String(cs.family || '-').toUpperCase();
      const fmtRangeEff = (w) => {
        const g = Number(w.est_100pct_eff_gross || 0);
        const n = Number(w.est_100pct_eff_net || 0);
        return (n > 0 && n !== g) ? `${fmtM(Math.min(g, n))}–${fmtM(Math.max(g, n))}` : fmtM(g);
      };
      const fmtRangeUSD = (w) => {
        const g = Number(w.est_100pct_usd_gross || 0);
        const n = Number(w.est_100pct_usd_net || 0);
        return (n > 0 && Math.abs(n - g) >= 1) ? `$${Math.min(g, n).toFixed(0)}–$${Math.max(g, n).toFixed(0)}` : `$${g.toFixed(0)}`;
      };
      if (cs.window_5h) {
        const w = cs.window_5h;
        ultraSummaryCards.push(statCard(
          `${fam} 5h (${String(w.confidence || 'medium').toUpperCase()})`,
          fmtRangeEff(w),
          `${fmtRangeUSD(w)} API · ${fmtM(w.est_100pct_raw_gross || 0)} raw · ${w.sample_count || 0} samples`,
        ));
      }
      if (cs.window_weekly) {
        const w = cs.window_weekly;
        const rat = Number(cs.ratio_weekly_to_5h || 0) > 0 ? ` · ~${Number(cs.ratio_weekly_to_5h).toFixed(1)}× of 5h` : '';
        ultraSummaryCards.push(statCard(
          `${fam} Weekly (${String(w.confidence || 'medium').toUpperCase()})`,
          fmtRangeEff(w),
          `${fmtRangeUSD(w)} API${rat} · ${w.sample_count || 0} samples`,
        ));
      }
    }

    const ultraRows = filteredUltra.map((u) => {
      const conf = String(u.confidence || 'medium').toLowerCase();
      const confCls = conf === 'high' ? 'ok' : (conf === 'medium' ? 'warn' : '');
      const grossDrop = Number(u.gross_drop_pct ?? u.delta_pct ?? 0);
      const netDrop = Number(u.net_drop_pct ?? grossDrop);
      const estUSD = Number(u.est_100pct_usd || 0);
      return el('tr', {}, [
        el('td', { text: u.account_email || u.account || u.email || u.upstream_account || '-' }),
        el('td', {}, [el('span', { className: 'ent-badge ' + (u.family === 'claude' ? 'warn' : 'accent'), text: (u.family || '-').toUpperCase() })]),
        el('td', { text: u.window || '-' }),
        el('td', { className: 'ent-muted', text: `${fmtDateTime(u.from_at)} → ${fmtDateTime(u.to_at)}` }),
        el('td', { text: Math.abs(grossDrop - netDrop) >= 0.1 ? `${netDrop.toFixed(1)}% / ${grossDrop.toFixed(1)}%` : `${grossDrop.toFixed(1)}%` }),
        el('td', { text: fmtTok(u.tokens_per_1pct || u.tokens_per_pct || 0) }),
        el('td', { text: estUSD > 0 ? `${fmtM(u.est_100pct_tokens || 0)} ($${estUSD.toFixed(0)})` : fmtM(u.est_100pct_tokens || 0) }),
        el('td', { text: Number(u.avg_cache_hit_pct || u.cache_hit_pct || 0).toFixed(1) + '%' }),
        el('td', {}, [el('span', { className: 'ent-badge ' + confCls, text: conf.toUpperCase() })]),
        el('td', { className: 'ent-muted', text: String(u.sample_count || '-') }),
      ]);
    });

    const byUserRows = (s.by_user || []).map((r) => el('tr', {}, [
      el('td', {}, [el('strong', { text: r.key || r.username || '-' })]),
      el('td', { text: String(r.requests || 0) }),
      el('td', { text: fmtTok(r.input_tokens || 0) }),
      el('td', { text: Number(r.cache_hit_pct || 0).toFixed(1) + '%' }),
      el('td', { text: fmtTok(Number(r.output_tokens || 0) + Number(r.thoughts_tokens || 0)) }),
      el('td', { text: fmtM(r.effective_tokens || 0) }),
      el('td', { text: '$' + Number(r.cache_savings_usd || 0).toFixed(2) }),
    ]));

    const byModelRows = (s.by_model || []).map((r) => el('tr', {}, [
      el('td', { className: 'ent-mono', text: r.key || r.model_id || '-' }),
      el('td', { className: 'ent-num', text: String(r.requests || 0) }),
      el('td', { className: 'ent-num', text: fmtTok(r.input_tokens || 0) }),
      el('td', { className: 'ent-num', text: Number(r.cache_hit_pct || 0).toFixed(1) + '%' }),
      el('td', { className: 'ent-num ent-muted', text: r.p50_ttft_ms ? `${Math.round(Number(r.p50_ttft_ms))}ms` : '-' }),
      el('td', { className: 'ent-num ent-muted', text: r.e2e_tok_per_sec ? `${Number(r.e2e_tok_per_sec).toFixed(1)}t/s` : '-' }),
      el('td', { className: 'ent-num', text: fmtM(r.effective_tokens || 0) }),
      el('td', { className: 'ent-num', text: '$' + Number(r.cache_savings_usd || 0).toFixed(2) }),
    ]));

    const byUpRows = (s.by_upstream || []).map((r) => {
      const acct = String(r.key || r.upstream_account || r.email || '').trim();
      const isUnassigned = !acct || acct === '-';
      return el('tr', {}, [
        el('td', { className: isUnassigned ? 'ent-cell-nowrap ent-muted' : 'ent-cell-nowrap', text: isUnassigned ? 'Unassigned / Failed' : acct }),
        el('td', { className: 'ent-num', text: String(r.requests || 0) }),
        el('td', { className: 'ent-num', text: fmtTok(r.input_tokens || 0) }),
        el('td', { className: 'ent-num', text: Number(r.cache_hit_pct || 0).toFixed(1) + '%' }),
        el('td', { className: 'ent-num ent-muted', text: r.p50_ttft_ms ? `${Math.round(Number(r.p50_ttft_ms))}ms` : '-' }),
        el('td', { className: 'ent-num ent-muted', text: r.e2e_tok_per_sec ? `${Number(r.e2e_tok_per_sec).toFixed(1)}t/s` : '-' }),
        el('td', { className: 'ent-num', text: fmtM(r.effective_tokens || 0) }),
        el('td', { className: 'ent-num', text: '$' + Number(r.cache_savings_usd || 0).toFixed(2) }),
      ]);
    });

    return el('div', { className: 'ent-col' }, [
      renderUsageFilterBar(fetchUsageSummary),
      el('div', { className: 'ent-card' }, [el('h3', { text: 'Usage KPIs' }), kpis]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'Token Activity Timeline' }),
        renderTimelineChart(s.timeline || []),
      ]),
      el('div', { className: 'ent-card' }, [
        el('div', { className: 'ent-turns-hdr' }, [
          el('div', { className: 'ent-row' }, [
            el('h3', { text: 'Ultra Quota Burn Correlation' }),
            el('span', { className: 'ent-turns-status', text: 'Polling: 5m during active traffic' }),
          ]),
          el('div', { className: 'ent-turns-controls' }, [
            el('button', {
              className: 'ent-btn sm secondary',
              text: 'Refresh',
              onClick: async () => { await fetchUsageSummary(); render(); },
            }),
            lowConfCount > 0 ? el('button', {
              className: 'ent-btn sm secondary',
              text: showLowConf ? 'Hide Low-Confidence' : `Show Low-Confidence (${lowConfCount})`,
              onClick: () => { state.showLowConfidenceBurn = !showLowConf; render(); },
            }) : null,
          ]),
        ]),
        ultraSummaryCards.length ? el('div', { className: 'ent-grid ent-ultra-summary-grid' }, ultraSummaryCards) : null,
        ultraRows.length === 0
          ? el('div', { className: 'ent-muted', text: 'No medium/high-confidence Ultra quota burn samples yet for this filter.' })
          : el('div', { className: 'ent-table-wrap' }, [
              el('table', { className: 'ent-table' }, [
                el('thead', {}, [el('tr', {}, [
                  el('th', { text: 'Account' }), el('th', { text: 'Family' }), el('th', { text: 'Window' }),
                  el('th', { text: 'Period' }), el('th', { text: 'Drop (Net/Gross)' }),
                  el('th', { text: 'Eff / 1%' }), el('th', { text: 'Est 100% (Eff / $)' }),
                  el('th', { text: 'Cache %' }), el('th', { text: 'Conf.' }), el('th', { text: 'Samples' }),
                ])]),
                el('tbody', {}, ultraRows),
              ]),
            ]),
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'Breakdown by User' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'User' }), el('th', { text: 'Reqs' }), el('th', { text: 'Input' }),
              el('th', { text: 'Cache Hit %' }), el('th', { text: 'Out + Th' }),
              el('th', { text: 'Effective' }), el('th', { text: 'Cache Savings' }),
            ])]),
            el('tbody', {}, byUserRows.length ? byUserRows : [el('tr', {}, [el('td', { colspan: 7, className: 'ent-muted', text: 'No user usage in this period.' })])]),
          ]),
        ]),
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'Breakdown by Model' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Model' }), el('th', { className: 'ent-num', text: 'Reqs' }),
              el('th', { className: 'ent-num', text: 'Input' }), el('th', { className: 'ent-num', text: 'Cache %' }),
              el('th', { className: 'ent-num', text: 'TTFT p50' }), el('th', { className: 'ent-num', text: 'Speed e2e' }),
              el('th', { className: 'ent-num', text: 'Effective' }), el('th', { className: 'ent-num', text: 'Cache Savings' }),
            ])]),
            el('tbody', {}, byModelRows.length ? byModelRows : [el('tr', {}, [el('td', { colspan: 8, className: 'ent-muted', text: 'No model usage in this period.' })])]),
          ]),
        ]),
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'Breakdown by Upstream Account' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Account' }), el('th', { className: 'ent-num', text: 'Reqs' }), el('th', { className: 'ent-num', text: 'Input' }),
              el('th', { className: 'ent-num', text: 'Cache %' }), el('th', { className: 'ent-num', text: 'TTFT p50' }), el('th', { className: 'ent-num', text: 'Speed e2e' }),
              el('th', { className: 'ent-num', text: 'Effective' }), el('th', { className: 'ent-num', text: 'Cache Savings' }),
            ])]),
            el('tbody', {}, byUpRows.length ? byUpRows : [el('tr', {}, [el('td', { colspan: 8, className: 'ent-muted', text: 'No upstream usage in this period.' })])]),
          ]),
        ]),
      ]),
    ]);
  }

  function buildUsageTurnRows(rawRows) {
    if (!rawRows || !rawRows.length) {
      return [el('tr', {}, [el('td', { colspan: 10, className: 'ent-muted', text: 'No request turns found for this filter.' })])];
    }
    return rawRows.map((r) => {
      const cStatus = String(r.cache_status || 'MISS').toUpperCase();
      const cBadge = cStatus === 'HIT' ? 'ok' : (cStatus === 'MISS' ? 'warn' : '');
      const stCode = Number(r.status_code || 0);
      const stBadge = r.aborted ? 'warn' : (stCode >= 200 && stCode < 300 ? 'ok' : 'err');
      const rem5 = r.upstream_5h_rem_pct !== undefined && r.upstream_5h_rem_pct !== null ? `${Math.round(Number(r.upstream_5h_rem_pct))}%` : '-';
      const uncached = r.uncached_input_tokens !== undefined ? r.uncached_input_tokens : Math.max(0, Number(r.input_tokens || 0) - Number(r.cache_read_tokens || 0));
      const isNew = state.usageNewTurnKeys && state.usageNewTurnKeys.has(turnRowKey(r));
      return el('tr', { className: isNew ? 'ent-row-new' : '' }, [
        el('td', { className: 'ent-muted', text: fmtDateTime(r.created_at) }),
        el('td', { text: r.username || r.user_id || '-' }),
        el('td', { className: 'ent-mono', text: r.model_id || '-' }),
        el('td', { text: `${fmtTok(r.input_tokens)} / ${fmtTok(r.cache_read_tokens)} / ${fmtTok(uncached)}` }),
        el('td', { text: `${fmtTok(r.output_tokens)} + ${fmtTok(r.thoughts_tokens)}` }),
        el('td', {}, [
          el('div', { className: 'ent-row' }, [
            el('span', { text: Number(r.cache_hit_pct || 0).toFixed(0) + '%' }),
            el('span', { className: 'ent-badge ' + cBadge, text: cStatus }),
          ]),
        ]),
        el('td', { text: fmtTok(r.effective_tokens) }),
        el('td', { className: 'ent-muted', text: (r.aborted || stCode >= 400 || !Number(r.tok_per_sec || 0)) ? `${Math.round(Number(r.ttft_ms || 0))}ms · -` : `${Math.round(Number(r.ttft_ms || 0))}ms · ${Number(r.tok_per_sec).toFixed(1)}t/s e2e` }),
        el('td', { className: 'ent-muted', text: `${r.upstream_account || '-'} (${rem5})` }),
        el('td', {}, [el('span', { className: 'ent-badge ' + stBadge, text: r.aborted ? 'ABORTED' : String(stCode || '-') })]),
      ]);
    });
  }

  function usageTurnsStatusText() {
    const f = state.usageFilters;
    if (state.usageTurnsSyncErr) return state.usageTurnsSyncErr;
    if ((f.page || 1) > 1 && state.usageAutoRefresh) return `Paused on page ${f.page}`;
    if (state.usageTurnsLastUpdated) return `Updated ${state.usageTurnsLastUpdated}`;
    return '';
  }

  function updateUsageTurnsInPlace() {
    const ut = state.usageTurns || { rows: [], total: 0, page: 1, limit: 50 };
    const f = state.usageFilters;
    const rows = ut.rows || [];
    const total = ut.total || rows.length;
    const totalPages = Math.max(1, Math.ceil((ut.total || 0) / (ut.limit || 50)));

    const titleEl = document.querySelector('[data-usage-turns-title]');
    if (titleEl) titleEl.textContent = `Request Ledger (${total} turns)`;

    const statusEl = document.querySelector('[data-usage-turns-status]');
    if (statusEl) {
      statusEl.textContent = usageTurnsStatusText();
      statusEl.className = 'ent-turns-status' + (state.usageTurnsSyncErr ? ' err' : '');
    }

    const tbody = document.querySelector('[data-usage-turns-tbody]');
    if (tbody) {
      tbody.textContent = '';
      for (const tr of buildUsageTurnRows(rows)) {
        tbody.appendChild(tr);
      }
    }

    const pagerText = document.querySelector('[data-usage-turns-pager-text]');
    if (pagerText) pagerText.textContent = `Page ${f.page} of ${totalPages} (${ut.total || 0} total)`;

    const prevBtn = document.querySelector('[data-usage-turns-prev]');
    if (prevBtn) prevBtn.disabled = f.page <= 1;

    const nextBtn = document.querySelector('[data-usage-turns-next]');
    if (nextBtn) nextBtn.disabled = f.page >= totalPages;

    const refBtn = document.querySelector('[data-usage-turns-refresh]');
    if (refBtn) {
      refBtn.disabled = Boolean(state.usageTurnsRefreshing);
      refBtn.textContent = state.usageTurnsRefreshing ? 'Refreshing...' : 'Refresh';
    }

    const liveBtn = document.querySelector('[data-usage-turns-live]');
    if (liveBtn) {
      liveBtn.className = 'ent-btn sm ' + (state.usageAutoRefresh ? 'ok' : 'secondary');
      liveBtn.textContent = state.usageAutoRefresh ? 'Live: ON (5s)' : 'Live: OFF';
    }
  }

  function syncUsageTurnsTimer() {
    stopUsageTurnsTimer();
    if (!state.authed || state.tab !== 'usage' || state.usageSubTab !== 'turns') return;
    if (!state.usageAutoRefresh || (state.usageFilters.page || 1) > 1) return;
    const intervalMs = Math.max(2000, Number(state.usagePollIntervalMs || 5000));
    state.usagePollTimer = setInterval(async () => {
      if (!state.authed || state.tab !== 'usage' || state.usageSubTab !== 'turns' || !state.usageAutoRefresh || (state.usageFilters.page || 1) > 1) {
        stopUsageTurnsTimer();
        return;
      }
      if (document.hidden || state.usageTurnsInFlight) return;
      await fetchUsageTurns({ silent: true, highlightNew: true });
      if (state.authed && state.tab === 'usage' && state.usageSubTab === 'turns') {
        updateUsageTurnsInPlace();
      }
    }, intervalMs);
  }

  function renderUsageTurnsSubTab() {
    const f = state.usageFilters;
    const ut = state.usageTurns || { rows: [], total: 0, page: 1, limit: 50 };
    const totalPages = Math.max(1, Math.ceil((ut.total || 0) / (ut.limit || 50)));
    const rows = buildUsageTurnRows(ut.rows || []);

    const refreshBtn = el('button', {
      className: 'ent-btn sm',
      'data-usage-turns-refresh': '1',
      disabled: Boolean(state.usageTurnsRefreshing),
      text: state.usageTurnsRefreshing ? 'Refreshing...' : 'Refresh',
      onClick: async () => {
        if (state.usageTurnsRefreshing) return;
        state.usageTurnsRefreshing = true;
        updateUsageTurnsInPlace();
        try {
          await fetchUsageTurns({ silent: true, highlightNew: true });
        } finally {
          state.usageTurnsRefreshing = false;
          updateUsageTurnsInPlace();
        }
      },
    });

    const liveBtn = el('button', {
      className: 'ent-btn sm ' + (state.usageAutoRefresh ? 'ok' : 'secondary'),
      'data-usage-turns-live': '1',
      text: state.usageAutoRefresh ? 'Live: ON (5s)' : 'Live: OFF',
      onClick: async () => {
        state.usageAutoRefresh = !state.usageAutoRefresh;
        if (state.usageAutoRefresh) {
          syncUsageTurnsTimer();
          if ((f.page || 1) <= 1) {
            await fetchUsageTurns({ silent: true, highlightNew: true });
          }
        } else {
          stopUsageTurnsTimer();
        }
        updateUsageTurnsInPlace();
      },
    });

    return el('div', { className: 'ent-col' }, [
      renderUsageFilterBar(async () => {
        state.usageSeenTurnKeys = new Set();
        state.usageNewTurnKeys = new Set();
        await fetchUsageTurns({ highlightNew: false });
        syncUsageTurnsTimer();
      }),
      el('div', { className: 'ent-card' }, [
        el('div', { className: 'ent-turns-hdr' }, [
          el('div', { className: 'ent-row' }, [
            el('h3', { 'data-usage-turns-title': '1', text: `Request Ledger (${ut.total || (ut.rows || []).length} turns)` }),
            el('span', {
              'data-usage-turns-status': '1',
              className: 'ent-turns-status' + (state.usageTurnsSyncErr ? ' err' : ''),
              text: usageTurnsStatusText(),
            }),
          ]),
          el('div', { className: 'ent-turns-controls' }, [refreshBtn, liveBtn]),
        ]),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Time' }), el('th', { text: 'User' }), el('th', { text: 'Model' }),
              el('th', { text: 'In / Cache / Uncached' }), el('th', { text: 'Out + Th' }),
              el('th', { text: 'Cache Status' }), el('th', { text: 'Effective' }),
              el('th', { text: 'TTFT / tok/s' }), el('th', { text: 'Upstream + Rem%' }),
              el('th', { text: 'Status' }),
            ])]),
            el('tbody', { 'data-usage-turns-tbody': '1' }, rows),
          ]),
        ]),
        el('div', { className: 'ent-pager' }, [
          el('span', { 'data-usage-turns-pager-text': '1', className: 'ent-muted', text: `Page ${f.page} of ${totalPages} (${ut.total || 0} total)` }),
          el('div', { className: 'ent-row' }, [
            el('button', {
              className: 'ent-btn sm secondary', 'data-usage-turns-prev': '1', text: 'Prev', disabled: f.page <= 1,
              onClick: async () => {
                f.page = Math.max(1, f.page - 1);
                state.usageNewTurnKeys = new Set();
                await fetchUsageTurns({ highlightNew: false });
                syncUsageTurnsTimer();
                render();
              },
            }),
            el('button', {
              className: 'ent-btn sm secondary', 'data-usage-turns-next': '1', text: 'Next', disabled: f.page >= totalPages,
              onClick: async () => {
                f.page = f.page + 1;
                state.usageNewTurnKeys = new Set();
                await fetchUsageTurns({ highlightNew: false });
                syncUsageTurnsTimer();
                render();
              },
            }),
          ]),
        ]),
      ]),
    ]);
  }

  function renderAudit() {
    const f = state.auditFilters;
    const totalPages = Math.max(1, Math.ceil((state.auditTotal || 0) / (f.limit || 50)));

    const actorIn = el('input', {
      className: 'ent-input', value: f.actor, placeholder: 'Actor',
      onInput: (e) => { f.actor = e.target.value; },
    });
    const catSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.category = e.target.value; },
    }, ['all', 'auth', 'users', 'invites', 'quotas', 'upstream', 'security', 'proxy'].map((v) => {
      const o = el('option', { value: v, text: v === 'all' ? 'All Categories' : v });
      if (f.category === v) o.selected = true;
      return o;
    }));
    const targetIn = el('input', {
      className: 'ent-input', value: f.target_user, placeholder: 'Target User',
      onInput: (e) => { f.target_user = e.target.value; },
    });
    const ipIn = el('input', {
      className: 'ent-input', value: f.ip, placeholder: 'Client IP',
      onInput: (e) => { f.ip = e.target.value; },
    });
    const fromIn = el('input', {
      className: 'ent-input', type: 'date', value: f.from,
      onInput: (e) => { f.from = e.target.value; },
    });
    const toIn = el('input', {
      className: 'ent-input', type: 'date', value: f.to,
      onInput: (e) => { f.to = e.target.value; },
    });
    const qIn = el('input', {
      className: 'ent-input', value: f.q, placeholder: 'Search action / details...',
      onInput: (e) => { f.q = e.target.value; },
    });

    const expQS = buildAuditQueryParams(false);
    const csvHref = '/enterprise/api/admin/audit/export?format=csv&' + expQS.toString();
    const jsonHref = '/enterprise/api/admin/audit/export?format=json&' + expQS.toString();

    const filterBar = el('div', { className: 'ent-filter-bar' }, [
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Actor' }), actorIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Category' }), catSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Target User' }), targetIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'IP' }), ipIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'From' }), fromIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'To' }), toIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Search' }), qIn]),
      el('div', { className: 'ent-filter-actions' }, [
        el('button', {
          className: 'ent-btn sm', text: 'Apply',
          onClick: async () => { f.page = 1; await fetchAuditLog(); render(); },
        }),
        el('button', {
          className: 'ent-btn sm secondary', text: 'Verify Hash Chain',
          onClick: async () => {
            const r = await api('/enterprise/api/admin/audit/verify', 'GET');
            setMsg(r.data.ok ? `Audit chain verified (${r.data.verified} entries intact).` : `TAMPER DETECTED: ${r.data.error}`, !r.data.ok);
          },
        }),
        el('a', { className: 'ent-btn sm secondary', href: csvHref, text: 'Export CSV' }),
        el('a', { className: 'ent-btn sm secondary', href: jsonHref, text: 'Export JSON' }),
      ]),
    ]);

    const aRows = (state.audit || []).map((a) => el('tr', {}, [
      el('td', { className: 'ent-muted', text: fmtDateTime(a.created_at) }),
      el('td', { text: a.actor || '-' }),
      el('td', { className: 'ent-mono', text: a.action || '-' }),
      el('td', { text: a.target_user || '-' }),
      el('td', { className: 'ent-muted', text: a.ip || '-' }),
      el('td', { className: 'ent-mono', text: a.detail_json && a.detail_json !== '{}' ? String(a.detail_json).slice(0, 120) : '-' }),
    ]));

    return el('div', { className: 'ent-col' }, [
      filterBar,
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'Tamper-Evident Audit Log' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Time' }), el('th', { text: 'Actor' }),
              el('th', { text: 'Action' }), el('th', { text: 'Target' }), el('th', { text: 'IP' }), el('th', { text: 'Details' }),
            ])]),
            el('tbody', {}, aRows.length ? aRows : [el('tr', {}, [el('td', { colspan: 6, className: 'ent-muted', text: 'No matching audit entries.' })])]),
          ]),
        ]),
        el('div', { className: 'ent-pager' }, [
          el('span', { className: 'ent-muted', text: `Page ${f.page} of ${totalPages} (${state.auditTotal || 0} entries)` }),
          el('div', { className: 'ent-row' }, [
            el('button', {
              className: 'ent-btn sm secondary', text: 'Prev', disabled: f.page <= 1,
              onClick: async () => { f.page = Math.max(1, f.page - 1); await fetchAuditLog(); render(); },
            }),
            el('button', {
              className: 'ent-btn sm secondary', text: 'Next', disabled: f.page >= totalPages,
              onClick: async () => { f.page = f.page + 1; await fetchAuditLog(); render(); },
            }),
          ]),
        ]),
      ]),
    ]);
  }

  function renderUsage() {
    const subTabs = [
      ['analytics', 'Usage Analytics'],
      ['turns', 'Request Ledger (Turns)'],
      ['activity', 'User Activity'],
      ['audit', 'Audit Log'],
    ];

    const seg = el('div', { className: 'ent-seg' }, subTabs.map(([id, label]) => el('button', {
      className: 'ent-seg-btn' + (state.usageSubTab === id ? ' active' : ''),
      text: label,
      onClick: async () => {
        stopUsageTurnsTimer();
        if (NS.stopUserActivityTimer) NS.stopUserActivityTimer();
        state.usageSubTab = id;
        syncRouteHash(true);
        if (id === 'turns') await fetchUsageTurns({ highlightNew: false });
        else if (id === 'activity' && NS.fetchUserActivity) await NS.fetchUserActivity();
        else if (id === 'audit') await fetchAuditLog();
        else await fetchUsageSummary();
        render();
        if (id === 'turns') syncUsageTurnsTimer();
        else if (id === 'activity' && NS.syncUserActivityTimer) NS.syncUserActivityTimer();
      },
    })));

    let content = null;
    if (state.usageSubTab === 'turns') content = renderUsageTurnsSubTab();
    else if (state.usageSubTab === 'activity' && NS.renderUserActivitySubTab) content = NS.renderUserActivitySubTab();
    else if (state.usageSubTab === 'audit') content = renderAudit();
    else content = renderUsageAnalyticsSubTab();

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('h2', { className: 'ent-page-title', text: 'Usage & Audit' }),
      ]),
      seg,
      content,
    ]);
  }

  function renderTemplates() {
    const tpl = state.templates || {};
    return el('div', { className: 'ent-card ent-col' }, [
      el('h3', { text: 'Internet Production Templates (Nginx TLS & Systemd)' }),
      el('div', { className: 'ent-row' }, [
        el('button', { className: 'ent-btn sm secondary', text: 'Copy Hardened Nginx Config', onClick: () => copyText(tpl.nginx || '', 'Nginx config copied.') }),
        el('button', { className: 'ent-btn sm secondary', text: 'Copy Hardened Systemd Unit', onClick: () => copyText(tpl.systemd || '', 'Systemd unit copied.') }),
      ]),
    ]);
  }

  function renderSecurity() {
    const cfg = state.config || {};
    const sd = state.secDraft || {
      admin_session_idle_hours: String(cfg.admin_session_idle_hours || 168),
      admin_session_max_days: String(cfg.admin_session_max_days || 30),
      weekly_reset_mode: cfg.weekly_reset_mode || 'auto',
      sync_5h_with_upstream: Boolean(cfg.sync_5h_with_upstream),
      max_token_subnets: String(cfg.max_token_subnets || 0),
    };
    state.secDraft = sd;

    const disPw = el('input', { className: 'ent-input', type: 'password', placeholder: 'Confirm admin password', autocomplete: 'current-password' });
    const disTotp = el('input', { className: 'ent-input', placeholder: 'Current 2FA TOTP or Recovery Code', autocomplete: 'one-time-code' });
    const verifyCode = el('input', { className: 'ent-input', placeholder: 'Enter 6-digit TOTP code', autocomplete: 'one-time-code' });
    const curPw = el('input', { className: 'ent-input', type: 'password', placeholder: 'Current admin password', autocomplete: 'current-password' });
    const newPw = el('input', { className: 'ent-input', type: 'password', placeholder: 'New admin password (16+ chars)', autocomplete: 'new-password' });
    const pwTotp = el('input', { className: 'ent-input', placeholder: 'Current 2FA TOTP code', autocomplete: 'one-time-code' });

    const idleIn = el('input', {
      className: 'ent-input ent-full', type: 'number', min: '1', value: sd.admin_session_idle_hours,
      onInput: (e) => { sd.admin_session_idle_hours = e.target.value; },
    });
    const maxDaysIn = el('input', {
      className: 'ent-input ent-full', type: 'number', min: '1', value: sd.admin_session_max_days,
      onInput: (e) => { sd.admin_session_max_days = e.target.value; },
    });
    const resetModeSel = el('select', {
      className: 'ent-select ent-full',
      onChange: (e) => { sd.weekly_reset_mode = e.target.value; },
    }, [
      ['auto', 'Auto (Recommended)'],
      ['sync_upstream', 'Sync with Upstream Account'],
      ['primary_anchor', 'Primary Anchor Account'],
      ['account_affinity', 'Account Affinity (Per-User Anchor)'],
      ['rolling_7d', 'Rolling 7-Day Window'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (sd.weekly_reset_mode === v) o.selected = true;
      return o;
    }));
    const sync5hChk = el('input', {
      type: 'checkbox', className: 'ent-chk', checked: sd.sync_5h_with_upstream,
      onChange: (e) => { sd.sync_5h_with_upstream = e.target.checked; },
    });
    const subnetsIn = el('input', {
      className: 'ent-input ent-full', type: 'number', min: '0', value: sd.max_token_subnets,
      onInput: (e) => { sd.max_token_subnets = e.target.value; },
    });

    const revokeSessionsCtrl = !state.confirmRevokeSessions
      ? el('button', {
          className: 'ent-btn sm warn', text: 'Sign Out All Other Admin Sessions',
          onClick: () => { state.confirmRevokeSessions = true; render(); },
        })
      : el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm danger', text: 'Confirm Sign Out Other Sessions',
            onClick: async () => {
              state.confirmRevokeSessions = false;
              const r = await api('/enterprise/api/admin/security/sessions/revoke-all', 'POST', {});
              setMsg(r.data.ok ? 'All other admin sessions signed out.' : (r.data.error || 'Failed to revoke sessions'), !r.data.ok);
            },
          }),
          el('button', {
            className: 'ent-btn sm secondary', text: 'Cancel',
            onClick: () => { state.confirmRevokeSessions = false; render(); },
          }),
        ]);

    let setup2FABox = null;
    if (state.setup2FA) {
      setup2FABox = el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { text: 'Add this secret to Google Authenticator / Bitwarden / Authy:' }),
        el('div', { className: 'ent-mono', text: 'Secret: ' + state.setup2FA.secret }),
        state.setup2FA.otpauth_uri ? el('div', { className: 'ent-row' }, [
          el('input', {
            className: 'ent-copy-input', type: 'text', value: state.setup2FA.otpauth_uri, readOnly: true,
            onClick: (e) => e.target.select(),
          }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy OTPAuth URI', onClick: () => copyText(state.setup2FA.otpauth_uri, 'OTPAuth URI copied.') }),
        ]) : null,
        el('div', { className: 'ent-muted', text: 'Recovery Codes (save offline): ' + (state.setup2FA.recovery_codes || []).join('  ·  ') }),
        el('div', { className: 'ent-row' }, [
          verifyCode,
          el('button', {
            className: 'ent-btn sm', text: 'Verify & Enable 2FA',
            onClick: async () => {
              const r = await api('/enterprise/api/admin/security/2fa/enable', 'POST', { code: verifyCode.value });
              if (r.data.ok) {
                state.adminTotpEnabled = true;
                state.setup2FA = null;
                setMsg('Admin 2FA enabled successfully!', false);
              } else {
                setMsg(r.data.error || 'Invalid 6-digit code', true);
              }
            },
          }),
        ]),
      ]);
    }

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [el('h2', { className: 'ent-page-title', text: 'Security' })]),
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: 'Session & Reset Policy' }),
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Admin Session Idle Timeout (hours)' }), idleIn]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Admin Session Max Lifetime (days)' }), maxDaysIn]),
        ]),
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Weekly Reset Alignment Mode' }), resetModeSel]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Max Concurrent /24 Subnets per Token (0 = alert only)' }), subnetsIn]),
        ]),
        el('label', { className: 'ent-row' }, [sync5hChk, 'Sync 5h Window with Upstream']),
        el('div', { className: 'ent-row ent-between ent-hdr-sep' }, [
          el('button', {
            className: 'ent-btn sm', text: 'Save Session & Reset Policy',
            onClick: async () => {
              const payload = {
                admin_session_idle_hours: Math.max(1, Number(sd.admin_session_idle_hours) || 168),
                admin_session_max_days: Math.max(1, Number(sd.admin_session_max_days) || 30),
                weekly_reset_mode: sd.weekly_reset_mode || 'auto',
                sync_5h_with_upstream: Boolean(sd.sync_5h_with_upstream),
                max_token_subnets: Math.max(0, Number(sd.max_token_subnets) || 0),
              };
              const r = await api('/enterprise/api/admin/config', 'PUT', payload);
              setMsg(r.data.ok ? 'Session & reset policy saved.' : (r.data.error || 'Failed to save policy'), !r.data.ok);
              if (r.data.ok) await loadTabData();
            },
          }),
          revokeSessionsCtrl,
        ]),
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        el('div', { className: 'ent-row' }, [
          el('h3', { text: 'Admin 2-Step Verification (TOTP 2FA)' }),
          el('span', { className: 'ent-badge ' + (state.adminTotpEnabled ? 'ok' : 'warn'), text: state.adminTotpEnabled ? 'ENABLED' : 'DISABLED' }),
        ]),
        state.adminTotpEnabled ? el('div', { className: 'ent-row' }, [
          disPw,
          disTotp,
          el('button', {
            className: 'ent-btn sm danger', text: 'Disable 2FA',
            onClick: async () => {
              const payload = { password: disPw.value };
              if (disTotp.value.trim()) payload.totp_code = disTotp.value.trim();
              const r = await api('/enterprise/api/admin/security/2fa/disable', 'POST', payload);
              if (r.data.ok) {
                state.adminTotpEnabled = false;
                setMsg('Admin 2FA disabled. You can re-enable it anytime here.', false);
              } else {
                setMsg(r.data.error || 'Incorrect admin password or 2FA code', true);
              }
            },
          }),
        ]) : el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm', text: 'Enable 2FA (Generate Secret)',
            onClick: async () => {
              const r = await api('/enterprise/api/admin/security/2fa/setup', 'POST', {});
              if (r.data.ok) { state.setup2FA = r.data; render(); }
              else setMsg(r.data.error || 'Setup failed', true);
            },
          }),
        ]),
        setup2FABox,
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: 'Change Admin Password' }),
        el('div', { className: 'ent-row' }, [
          curPw, newPw,
          state.adminTotpEnabled ? pwTotp : null,
          el('button', {
            className: 'ent-btn sm', text: 'Update Admin Password',
            onClick: async () => {
              const payload = { current_password: curPw.value, new_password: newPw.value };
              if (state.adminTotpEnabled && pwTotp.value.trim()) payload.totp_code = pwTotp.value.trim();
              const r = await api('/enterprise/api/admin/security/password', 'POST', payload);
              if (r.data.ok) {
                stopLogTimer();
                state.authed = false;
                setMsg('Admin password updated. Please sign in again.', false);
              } else {
                setMsg(r.data.error || 'Password update failed', true);
              }
            },
          }),
        ]),
      ]),
      renderTemplates(),
    ]);
  }

  function renderNetworkProxy() {
    const d = state.proxyDraft;
    const isDirect = d.mode === 'direct';
    const isDNS = d.mode === 'dns';
    const isHosts = d.mode === 'hosts';
    const dnsPresets = (Array.isArray(state.proxy.dns_presets) && state.proxy.dns_presets.length)
      ? state.proxy.dns_presets
      : [
          { id: 'shecan_udp', label: 'Shecan (UDP)', protocol: 'UDP', dns_servers: ['178.22.122.100', '185.51.200.2'], dns_prefer_ipv4: true },
          { id: 'shecan_doh', label: 'Shecan (DoH)', protocol: 'DoH', dns_servers: ['https://free.shecan.ir/dns-query'], dns_bootstrap: '178.22.122.100', dns_prefer_ipv4: true },
          { id: 'electro_udp', label: 'Electro (UDP)', protocol: 'UDP', dns_servers: ['78.157.42.100', '78.157.42.101'], dns_prefer_ipv4: true },
          { id: 'cloudflare_doh', label: 'Cloudflare (DoH)', protocol: 'DoH', dns_servers: ['https://cloudflare-dns.com/dns-query'], dns_bootstrap: '1.1.1.1', dns_prefer_ipv4: true },
          { id: 'cloudflare_dot', label: 'Cloudflare (DoT)', protocol: 'DoT', dns_servers: ['tls://1.1.1.1:853', 'tls://1.0.0.1:853'], dns_prefer_ipv4: true },
          { id: 'adguard_doq', label: 'AdGuard (DoQ)', protocol: 'DoQ', dns_servers: ['quic://dns.adguard-dns.com:853'], dns_bootstrap: '94.140.14.14', dns_prefer_ipv4: true },
        ];
    const defaultHostPatterns = (Array.isArray(state.proxy.default_host_patterns) && state.proxy.default_host_patterns.length)
      ? state.proxy.default_host_patterns
      : ['*.googleapis.com', 'accounts.google.com', '*.gvt1.com', 'dl.google.com', '*.googleusercontent.com', 'github.com', 'api.github.com', '*.githubusercontent.com'];

    const orgIn = el('input', { className: 'ent-input', value: state.orgName, placeholder: 'Organization Name' });
    const modeSel = el('select', {
      className: 'ent-select ent-full',
      onChange: (e) => { state.proxyDraft.mode = e.target.value; state.proxyTest = null; render(); },
    }, [
      ['direct', 'Direct (No Proxy)'],
      ['dns', 'Anti-Sanction / Custom DNS (UDP · TCP · DoH · DoH3 · DoT · DoQ · DNSCrypt)'],
      ['hosts', 'Custom Host / SNI IP Override (Map Google/Antigravity domains to 1 IP)'],
      ['socks5', 'SOCKS5 Proxy (Remote DNS — socks5h://)'],
      ['http', 'HTTP / HTTPS Proxy'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if (d.mode === v) o.selected = true;
      return o;
    }));

    const hostIn = el('input', {
      className: 'ent-input ent-full', value: d.host, placeholder: '127.0.0.1 or proxy host', disabled: isDirect,
      onInput: (e) => { state.proxyDraft.host = e.target.value; },
    });
    const portIn = el('input', {
      className: 'ent-input ent-full', type: 'number', value: d.port, placeholder: '1080 / 2080 / 10808', disabled: isDirect,
      onInput: (e) => { state.proxyDraft.port = e.target.value; },
    });
    const userIn = el('input', {
      className: 'ent-input ent-full', value: d.username, placeholder: 'Optional proxy username', disabled: isDirect,
      onInput: (e) => { state.proxyDraft.username = e.target.value; },
    });
    const passIn = el('input', {
      className: 'ent-input ent-full', type: 'password', value: d.password, disabled: isDirect,
      placeholder: state.proxy.has_password ? 'Saved (leave blank to keep)' : 'Optional proxy password',
      onInput: (e) => { state.proxyDraft.password = e.target.value; },
    });
    const clearPassChk = el('input', {
      type: 'checkbox', className: 'ent-chk', checked: d.clearPassword, disabled: isDirect || !state.proxy.has_password,
      onChange: (e) => { state.proxyDraft.clearPassword = e.target.checked; render(); },
    });
    const dnsPrimaryIn = el('input', {
      className: 'ent-input ent-full', value: d.dnsPrimary || '',
      placeholder: '178.22.122.100, https://free.shecan.ir/dns-query, tls://..., quic://..., sdns://...',
      onInput: (e) => { state.proxyDraft.dnsPrimary = e.target.value; },
    });
    const dnsSecondaryIn = el('input', {
      className: 'ent-input ent-full', value: d.dnsSecondary || '',
      placeholder: 'Optional failover DNS (e.g. 185.51.200.2 or tcp://178.22.122.100:53)',
      onInput: (e) => { state.proxyDraft.dnsSecondary = e.target.value; },
    });
    const dnsBootstrapIn = el('input', {
      className: 'ent-input ent-full', value: d.dnsBootstrap || '',
      placeholder: 'Optional bootstrap DNS IP for DoH/DoT/DoQ hostnames (e.g. 178.22.122.100 or 1.1.1.1)',
      onInput: (e) => { state.proxyDraft.dnsBootstrap = e.target.value; },
    });
    const dnsPreferV4Chk = el('input', {
      type: 'checkbox', className: 'ent-chk', checked: d.dnsPreferIPv4 !== false,
      onChange: (e) => { state.proxyDraft.dnsPreferIPv4 = e.target.checked; render(); },
    });
    const hostIPIn = el('input', {
      className: 'ent-input ent-full', value: d.hostIP || '',
      placeholder: 'Target SNI-Proxy IP (e.g. 203.0.113.10 — maps all Google/Antigravity/GitHub domains)',
      onInput: (e) => { state.proxyDraft.hostIP = e.target.value; },
    });
    const hostRulesIn = el('textarea', {
      className: 'ent-input ent-full', rows: 4, value: d.hostRulesText || '',
      placeholder: 'Optional per-domain overrides (/etc/hosts style or domain=IP, one per line):\n203.0.113.10 daily-cloudcode-pa.googleapis.com\n*.googleapis.com=203.0.113.10',
      onInput: (e) => { state.proxyDraft.hostRulesText = e.target.value; },
    });
    const stepUpPwIn = el('input', {
      className: 'ent-input', type: 'password', placeholder: 'Admin Password (step-up)', autocomplete: 'current-password',
    });
    const stepUpTotpIn = el('input', {
      className: 'ent-input', placeholder: 'Current 2FA TOTP code', autocomplete: 'one-time-code',
    });

    const buildPayload = (includeStepUp) => {
      const payload = {
        mode: state.proxyDraft.mode,
      };
      if (state.proxyDraft.mode === 'dns') {
        payload.dns_servers = [state.proxyDraft.dnsPrimary, state.proxyDraft.dnsSecondary]
          .map((s) => String(s || '').trim())
          .filter(Boolean);
        payload.dns_bootstrap = String(state.proxyDraft.dnsBootstrap || '').trim();
        payload.dns_prefer_ipv4 = state.proxyDraft.dnsPreferIPv4 !== false;
      } else if (state.proxyDraft.mode === 'hosts') {
        payload.host_ip = String(state.proxyDraft.hostIP || '').trim();
        payload.host_rules = String(state.proxyDraft.hostRulesText || '').split('\n').map((s) => s.trim()).filter(Boolean);
      } else {
        payload.host = state.proxyDraft.host.trim();
        payload.port = Number(state.proxyDraft.port || 0);
        payload.username = state.proxyDraft.username.trim();
        payload.password = state.proxyDraft.password;
        payload.clear_password = Boolean(state.proxyDraft.clearPassword);
      }
      if (includeStepUp) {
        if (stepUpPwIn.value) payload.step_up_password = stepUpPwIn.value;
        if (state.adminTotpEnabled && stepUpTotpIn.value.trim()) payload.step_up_totp = stepUpTotpIn.value.trim();
      }
      return payload;
    };

    const routeBadgeInfo = (kind, hint) => {
      if (kind === 'sni_proxy') return { cls: 'ok', text: `SNI Proxy ✓ · ${hint || 'Anti-sanction active'}` };
      if (kind === 'custom_host') return { cls: 'ok', text: `Custom Host ✓ · ${hint || 'Static SNI IP'}` };
      if (kind === 'google_direct') return { cls: 'warn', text: `Direct Google ⚠ · ${hint || 'Not rewritten by DNS'}` };
      if (kind === 'sinkhole') return { cls: 'err', text: `ISP Sinkhole ✕ · ${hint || 'Blocked'}` };
      return { cls: 'err', text: hint || 'Unresolved' };
    };

    let testBox = null;
    if (state.proxyTest) {
      const t = state.proxyTest;
      const probes = Array.isArray(t.dns_probes) ? t.dns_probes : [];
      const probeTable = probes.length ? el('div', { className: 'ent-table-wrap' }, [
        el('table', { className: 'ent-table' }, [
          el('thead', {}, [el('tr', {}, [
            el('th', { text: 'Target Domain' }),
            el('th', { text: 'Resolved / Hosted IP(s)' }),
            el('th', { text: 'Anti-Sanction Status' }),
            el('th', { text: 'Protocol / Latency' }),
          ])]),
          el('tbody', {}, probes.map((pr) => {
            const ips = Array.isArray(pr.ips) && pr.ips.length ? pr.ips.join(', ') : (pr.error || 'unresolved');
            const badge = routeBadgeInfo(pr.route_kind, pr.route_hint);
            const meta = [pr.protocol, pr.latency_ms !== undefined ? `${pr.latency_ms}ms` : ''].filter(Boolean).join(' · ');
            return el('tr', {}, [
              el('td', { className: 'ent-mono', text: pr.host || '-' }),
              el('td', { className: 'ent-mono', text: ips }),
              el('td', {}, [el('span', { className: `ent-badge ${badge.cls}`, text: badge.text })]),
              el('td', { className: 'ent-mono', text: meta || '-' }),
            ]);
          })),
        ]),
      ]) : null;
      testBox = el('div', { className: 'ent-msg ' + (t.ok ? 'ok' : 'err') }, [
        el('div', { text: `${t.ok ? 'Connected' : 'Connection Failed'} via ${t.proxy_summary || d.mode} (${t.latency_ms || 0} ms${t.dns_latency_ms ? `, DNS ${t.dns_latency_ms} ms` : ''})` }),
        el('div', { className: 'ent-mono', text: `OAuth: ${t.oauth_reachable ? 'OK (' + t.oauth_status + ')' : (t.oauth_error || 'FAIL')} | CloudCode: ${t.cloudcode_reachable ? 'OK (' + t.cloudcode_status + ')' : (t.cloudcode_error || 'FAIL')}` }),
        !t.ok && t.error ? el('div', { className: 'ent-mono', text: t.error }) : null,
        probeTable,
      ]);
    }

    let scanBox = null;
    if (!isDNS && !isHosts && state.proxyScan && state.proxyScan.length > 0) {
      scanBox = el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { className: 'ent-muted', text: `Detected ${state.proxyScan.length} local proxy port(s) on server — click to fill:` }),
        el('div', { className: 'ent-row' }, state.proxyScan.map((p) => el('button', {
          className: 'ent-scan-pill',
          text: `${p.mode.toUpperCase()} ${p.host}:${p.port}`,
          onClick: () => {
            state.proxyDraft.mode = p.mode;
            state.proxyDraft.host = p.host;
            state.proxyDraft.port = String(p.port);
            setMsg(`Selected ${p.mode}://${p.host}:${p.port} — click Test or Save & Apply.`, false);
          },
        }))),
      ]);
    }

    const dnsSection = isDNS ? el('div', { className: 'ent-col' }, [
      el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { className: 'ent-muted', text: 'Quick Anti-Sanction & Encrypted DNS Presets — click to fill:' }),
        el('div', { className: 'ent-row' }, dnsPresets.map((p) => el('button', {
          className: 'ent-scan-pill',
          text: p.label,
          onClick: () => {
            const srvs = Array.isArray(p.dns_servers) ? p.dns_servers : (Array.isArray(p.servers) ? p.servers : []);
            const pref = p.dns_prefer_ipv4 !== undefined ? p.dns_prefer_ipv4 : p.prefer_ipv4;
            state.proxyDraft.mode = 'dns';
            state.proxyDraft.dnsPrimary = srvs[0] || '';
            state.proxyDraft.dnsSecondary = srvs[1] || '';
            state.proxyDraft.dnsBootstrap = p.dns_bootstrap || p.bootstrap || '';
            state.proxyDraft.dnsPreferIPv4 = pref !== false;
            state.proxyTest = null;
            setMsg(`Loaded preset ${p.label} — click Test DNS & Upstream or Save & Apply Live.`, false);
          },
        }))),
      ]),
      el('div', { className: 'ent-grid2' }, [
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Primary DNS Server (UDP / TCP / DoH / DoH3 / DoT / DoQ / sdns://)' }), dnsPrimaryIn]),
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Secondary / Failover DNS (Optional)' }), dnsSecondaryIn]),
      ]),
      el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Bootstrap DNS IP (Optional — resolves DoH/DoT/DoQ hostnames without ISP poisoning)' }), dnsBootstrapIn]),
      el('label', { className: 'ent-row' }, [dnsPreferV4Chk, 'Prefer IPv4 (A records) — recommended for anti-sanction SNI proxies']),
      el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { className: 'ent-label', text: 'How to verify Anti-Sanction DNS works (click "Test DNS & Upstream"):' }),
        el('div', { className: 'ent-muted', text: '• SNI Proxy IP ✓ (e.g. Shecan 178.22.122.* / 185.51.200.*, Electro 78.157.42.*, or custom SNI IP): Google/Antigravity traffic is actively hosted through the anti-sanction proxy.' }),
        el('div', { className: 'ent-muted', text: '• Direct Google IP ⚠ (142.250.*, 172.217.*, 216.58.*, 74.125.*): DNS did NOT rewrite that domain — may fail with HTTP 403 in sanctioned regions without VPN/proxy.' }),
        el('div', { className: 'ent-muted', text: '• ISP Sinkhole ✕ (10.10.34.34–36): Blocked by ISP filter — switch to DoH/DoT/DoQ or another anti-sanction DNS.' }),
      ]),
    ]) : null;

    const hostsSection = isHosts ? el('div', { className: 'ent-col' }, [
      el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { className: 'ent-label', text: 'Custom Host / SNI IP Override (Hosts Hosting)' }),
        el('div', { className: 'ent-muted', text: `Maps Antigravity & Google HTTPS traffic directly to your chosen SNI-proxy IP (keeping TLS SNI intact). Default mapped domains: ${defaultHostPatterns.join(', ')}.` }),
      ]),
      el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Target SNI-Proxy IP (Single IP for all Google/Antigravity/GitHub domains)' }), hostIPIn]),
      el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Optional Per-Domain Host Rules (/etc/hosts format "IP domain" or "domain=IP")' }), hostRulesIn]),
    ]) : null;

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('h2', { className: 'ent-page-title', text: 'Network & Proxy' }),
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: 'Outbound Transport for Google OAuth, CloudCode & Self-Updates' }),
        el('div', { className: 'ent-muted', text: `Active live transport: ${state.proxy.summary || 'direct'}. Supports Direct, Anti-Sanction / Custom DNS, Custom Host / SNI IP Override, SOCKS5 (socks5h://), and HTTP proxies without restarting.` }),
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Outbound Mode' }), modeSel]),
        isDNS ? dnsSection : (isHosts ? hostsSection : el('div', { className: 'ent-col' }, [
          el('div', { className: 'ent-grid2' }, [
            el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Host' }), hostIn]),
            el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Port' }), portIn]),
          ]),
          el('div', { className: 'ent-grid2' }, [
            el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Username (Optional)' }), userIn]),
            el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Password (Encrypted at Rest)' }), passIn]),
          ]),
          state.proxy.has_password ? el('label', { className: 'ent-row' }, [clearPassChk, 'Clear saved proxy password']) : null,
        ])),
        el('div', { className: 'ent-row' }, [
          stepUpPwIn,
          state.adminTotpEnabled ? stepUpTotpIn : null,
        ]),
        el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn', disabled: state.proxyBusy, text: state.proxyBusy ? 'Working...' : 'Save & Apply Live',
            onClick: async () => {
              state.proxyBusy = true; render();
              const r = await api('/enterprise/api/admin/proxy', 'POST', buildPayload(true));
              state.proxyBusy = false;
              if (r.data.ok) {
                state.proxy = r.data;
                state.proxyDraft.password = '';
                state.proxyDraft.clearPassword = false;
                if (Array.isArray(r.data.dns_servers)) {
                  state.proxyDraft.dnsPrimary = r.data.dns_servers[0] || '';
                  state.proxyDraft.dnsSecondary = r.data.dns_servers[1] || '';
                }
                if (typeof r.data.dns_bootstrap === 'string') state.proxyDraft.dnsBootstrap = r.data.dns_bootstrap;
                if (typeof r.data.dns_prefer_ipv4 === 'boolean') state.proxyDraft.dnsPreferIPv4 = r.data.dns_prefer_ipv4;
                if (typeof r.data.host_ip === 'string') state.proxyDraft.hostIP = r.data.host_ip;
                if (Array.isArray(r.data.host_rules)) state.proxyDraft.hostRulesText = r.data.host_rules.join('\n');
                setMsg(`Outbound transport applied live: ${r.data.summary}`, false);
              } else {
                setMsg(r.data.error || 'Failed to save network settings', true);
              }
            },
          }),
          el('button', {
            className: 'ent-btn secondary', disabled: state.proxyBusy, text: isDNS ? 'Test DNS & Upstream' : (isHosts ? 'Test Host IP & Upstream' : 'Test Connection'),
            onClick: async () => {
              state.proxyBusy = true; state.proxyTest = null; render();
              const r = await api('/enterprise/api/admin/proxy/test', 'POST', buildPayload(false));
              state.proxyBusy = false;
              state.proxyTest = r.data;
              render();
            },
          }),
          (!isDNS && !isHosts) ? el('button', {
            className: 'ent-btn secondary', disabled: state.proxyBusy, text: 'Scan Local Ports',
            onClick: async () => {
              state.proxyBusy = true; render();
              const r = await api('/enterprise/api/admin/proxy/scan', 'GET');
              state.proxyBusy = false;
              if (r.data.ok) {
                state.proxyScan = r.data.ports || [];
                setMsg(state.proxyScan.length ? `Found ${state.proxyScan.length} local proxy port(s) on server.` : 'No local SOCKS5/HTTP proxy ports detected on 127.0.0.1.', !state.proxyScan.length);
              } else {
                setMsg(r.data.error || 'Port scan failed', true);
              }
            },
          }) : null,
        ]),
        scanBox,
        testBox,
      ]),
      NS.renderNetLabSection ? NS.renderNetLabSection() : null,
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: 'Organization Display Name' }),
        el('div', { className: 'ent-row' }, [
          orgIn,
          el('button', {
            className: 'ent-btn sm', text: 'Update Org Name',
            onClick: async () => {
              const r = await api('/enterprise/api/admin/org', 'POST', { org_name: orgIn.value });
              if (r.data.ok) {
                state.orgName = r.data.org_name;
                setMsg(`Organization name updated to "${r.data.org_name}".`, false);
              } else {
                setMsg(r.data.error || 'Failed to update org name', true);
              }
            },
          }),
        ]),
      ]),
    ]);
  }

  function buildLogRows(logs) {
    if (!logs || logs.length === 0) {
      return [el('div', { className: 'ent-muted', text: 'No matching log entries.' })];
    }
    return logs.map((entry) => el('div', { className: 'ent-log-row' }, [
      el('span', { className: 'ent-log-ts', text: (entry.time || '').replace('T', ' ').slice(0, 23) }),
      el('span', { className: 'ent-log-lvl ' + (entry.level || 'info'), text: entry.level || 'info' }),
      el('span', { className: 'ent-log-cat', text: entry.category || 'system' }),
      el('div', { className: 'ent-log-body' }, [
        el('div', { text: entry.message || '' }),
        entry.fields ? el('div', { className: 'ent-log-fields', text: JSON.stringify(entry.fields) }) : null,
      ]),
    ]));
  }

  function updateLogConsoleInPlace() {
    const consoleEl = app ? app.querySelector('.ent-log-console') : null;
    if (!consoleEl) {
      render();
      return;
    }
    const prevScrollTop = consoleEl.scrollTop;
    consoleEl.replaceChildren(...buildLogRows(state.logs));
    consoleEl.scrollTop = prevScrollTop;
  }

  function renderLogs() {
    const lvlSel = el('select', {
      className: 'ent-select',
      onChange: async (e) => { state.logFilterLevel = e.target.value; await fetchLogsOnly(); updateLogConsoleInPlace(); },
    }, ['all', 'debug', 'info', 'warn', 'error'].map((v) => {
      const o = el('option', { value: v, text: 'Level: ' + v.toUpperCase() });
      if (state.logFilterLevel === v) o.selected = true;
      return o;
    }));

    const catSel = el('select', {
      className: 'ent-select',
      onChange: async (e) => { state.logFilterCat = e.target.value; await fetchLogsOnly(); updateLogConsoleInPlace(); },
    }, ['all', 'oauth', 'proxy', 'upstream', 'cloudcode', 'quota', 'auth', 'system'].map((v) => {
      const o = el('option', { value: v, text: 'Category: ' + v });
      if (state.logFilterCat === v) o.selected = true;
      return o;
    }));

    const srvLvlSel = el('select', {
      className: 'ent-select',
      onChange: async (e) => {
        const r = await api('/enterprise/api/admin/logs/level', 'POST', { level: e.target.value });
        if (r.data.ok) {
          state.logLevel = r.data.log_level;
          setMsg(`Server log verbosity set to ${r.data.log_level.toUpperCase()}.`, false);
          await fetchLogsOnly();
          updateLogConsoleInPlace();
        }
      },
    }, ['debug', 'info', 'warn', 'error'].map((v) => {
      const o = el('option', { value: v, text: 'Capture: ' + v.toUpperCase() });
      if (state.logLevel === v) o.selected = true;
      return o;
    }));

    const qIn = el('input', {
      className: 'ent-input', value: state.logSearch, placeholder: 'Filter logs (error, proxy, email...)',
      onInput: (e) => { state.logSearch = e.target.value; },
    });

    const clearCtrl = !state.confirmClearLogs
      ? el('button', {
          className: 'ent-btn sm danger', text: 'Clear Buffer',
          onClick: () => { state.confirmClearLogs = true; render(); },
        })
      : el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm danger', text: 'Confirm Clear',
            onClick: async () => {
              state.confirmClearLogs = false;
              const r = await api('/enterprise/api/admin/logs/clear', 'POST', {});
              if (!r.data.ok) {
                setMsg(r.data.error || 'Failed to clear logs', true);
                return;
              }
              await fetchLogsOnly();
              setMsg('Log buffer cleared.', false);
            },
          }),
          el('button', {
            className: 'ent-btn sm secondary', text: 'Cancel',
            onClick: () => { state.confirmClearLogs = false; render(); },
          }),
        ]);

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('h2', { className: 'ent-page-title', text: 'Logs' }),
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        el('div', { className: 'ent-muted', text: `Auto-redacted structured logs (zero tokens/passwords). Persistent rotating file: ${state.logFile || '~/.config/antigravity-enterprise/enterprise.log'}` }),
        el('div', { className: 'ent-row' }, [
          srvLvlSel, lvlSel, catSel, qIn,
          el('button', { className: 'ent-btn sm', text: 'Refresh', onClick: async () => { await fetchLogsOnly(); updateLogConsoleInPlace(); } }),
          el('button', {
            className: 'ent-btn sm ' + (state.logAutoRefresh ? 'ok' : 'secondary'),
            text: state.logAutoRefresh ? 'Auto-Refresh: ON (3s)' : 'Auto-Refresh: OFF',
            onClick: () => {
              if (state.logAutoRefresh) {
                stopLogTimer();
              } else {
                stopLogTimer();
                state.logAutoRefresh = true;
                state.logTimer = setInterval(async () => {
                  if (state.tab !== 'logs' || !state.authed || !state.logAutoRefresh) {
                    stopLogTimer();
                    return;
                  }
                  await fetchLogsOnly();
                  if (state.tab === 'logs' && state.authed) {
                    updateLogConsoleInPlace();
                  }
                }, 3000);
              }
              render();
            },
          }),
          el('a', { className: 'ent-btn sm secondary', href: '/enterprise/api/admin/logs/download', text: 'Download .log' }),
          clearCtrl,
        ]),
        el('div', { className: 'ent-log-console' }, buildLogRows(state.logs)),
      ]),
    ]);
  }

  NS.renderUsage = renderUsage;
  NS.renderAudit = renderAudit;
  NS.renderTemplates = renderTemplates;
  NS.renderSecurity = renderSecurity;
  NS.renderNetworkProxy = renderNetworkProxy;
  NS.renderLogs = renderLogs;
  NS.updateLogConsoleInPlace = updateLogConsoleInPlace;
  NS.updateUsageTurnsInPlace = updateUsageTurnsInPlace;
  NS.syncUsageTurnsTimer = syncUsageTurnsTimer;
})();
