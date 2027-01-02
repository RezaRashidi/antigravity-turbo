(function () {
  'use strict';

  const app = document.getElementById('app');
  const state = {
    authed: false,
    csrf: '',
    username: '',
    orgName: 'Antigravity Enterprise',
    adminTotpEnabled: false,
    tab: 'overview',
    theme: localStorage.getItem('ent_theme') || 'light',
    msg: '',
    msgErr: false,
    overview: null,
    overviewAutoRefresh: true,
    overviewPollTimer: null,
    overviewInFlight: false,
    overviewLastUpdated: '',
    overviewLiveSSE: null,
    overviewLivePollTimer: null,
    overviewLiveRetryTimer: null,
    overviewLiveWatchdogTimer: null,
    overviewLiveInFlight: false,
    overviewLiveMode: 'idle',
    overviewSummaryRefreshTimer: null,
    config: null,
    secDraft: null,
    confirmRevokeSessions: false,
    upstreamAccounts: [],
    upstreamIsolatedDir: '',
    oauthStatus: null,
    showOAuthConfigBox: false,
    oauthDraft: { client_id: '', client_secret: '', raw_json: '' },
    oauthSessionId: '',
    oauthAuthURL: '',
    showImportBox: false,
    users: [],
    profiles: [],
    poolModels: [],
    modelGroups: [],
    expandedGroups: {},
    profileDraft: null,
    creatingProfile: false,
    confirmProfileDel: {},
    confirmSuspendUser: {},
    confirmDeleteUser: {},
    confirmRevokeToken: {},
    confirmRevokeInvite: {},
    confirmResetQuota: {},
    userResetFamily: {},
    confirmBulkReset: false,
    bulkResetWindow: 'weekly',
    bulkResetFamily: 'all',
    confirmClearLogs: false,
    manageUserTab: {},
    userInvites: {},
    userTokens: {},
    userDrafts: {},
    tokens: [],
    usageSubTab: 'analytics',
    usageFilters: {
      range: 'today',
      from: '',
      to: '',
      user_id: '',
      family: 'all',
      model: '',
      upstream_account: '',
      cache_status: 'all',
      status: 'all',
      include_utility: false,
      page: 1,
      limit: 50,
    },
    usageSummary: null,
    usageTurns: { rows: [], total: 0, page: 1, limit: 50 },
    usageAutoRefresh: true,
    usagePollIntervalMs: 5000,
    usagePollTimer: null,
    usageTurnsInFlight: false,
    usageTurnsRefreshing: false,
    usageTurnsLastUpdated: '',
    usageTurnsSyncErr: '',
    usageSeenTurnKeys: new Set(),
    usageNewTurnKeys: new Set(),
    auditFilters: {
      actor: '',
      category: 'all',
      target_user: '',
      ip: '',
      from: '',
      to: '',
      q: '',
      page: 1,
      limit: 50,
    },
    audit: [],
    auditTotal: 0,
    activityFilters: {
      user_id: '',
      group: 'all',
      ip: '',
      from: '',
      to: '',
      q: '',
      page: 1,
      limit: 50,
    },
    activity: [],
    activityTotal: 0,
    activitySummary: {},
    activityAutoRefresh: false,
    activityPollTimer: null,
    userActivity: {},
    userActivityOnlyFail: {},
    templates: null,
    search: '',
    userSort: 'used_5h_desc',
    expandedUser: {},
    confirmUpstreamDel: {},
    lastCreatedLink: '',
    lastCreatedUser: '',
    lastCreatedExpires: '',
    inviteLinks: {},
    setup2FA: null,
    proxy: { mode: 'direct', host: '', port: 1080, username: '', has_password: false, dns_servers: [], dns_bootstrap: '', dns_prefer_ipv4: true, dns_presets: [], host_ip: '', host_rules: [], default_host_patterns: [], summary: 'direct' },
    proxyDraft: { mode: 'direct', host: '', port: '1080', username: '', password: '', clearPassword: false, dnsPrimary: '', dnsSecondary: '', dnsBootstrap: '', dnsPreferIPv4: true, hostIP: '', hostRulesText: '' },
    proxyTest: null,
    proxyScan: [],
    proxyBusy: false,
    logs: [],
    logLevel: 'info',
    logFile: '',
    logFilterLevel: 'all',
    logFilterCat: 'all',
    logSearch: '',
    logAutoRefresh: false,
    logTimer: null,
    updateInfo: null,
    updateBusy: false,
    updateDrainSec: '120',
    updateForce: false,
    updatePollTimer: null,
    netlabState: null,
    netlabBusy: false,
    netlabPollTimer: null,
    netlabDraft: {
      route_source: 'active',
      samples: 5,
      timeoutSec: 10,
      streamBytesKB: 128,
      includeH2Compare: true,
      includeChatProbe: true,
      includeStreamTest: true,
      includeWSProbe: true,
      includeLiveAIChat: false,
      useChaos: false,
      chaosPreset: 'iran_weak_vpn',
    },
  };
  document.body.setAttribute('data-theme', state.theme);

  const NAV_ITEMS = [
    ['overview', 'Overview'],
    ['users', 'Users'],
    ['profiles', 'Quota Profiles'],
    ['upstream', 'Upstream Pool'],
    ['usage', 'Usage & Audit'],
    ['security', 'Security'],
    ['network', 'Network & Proxy'],
    ['updates', 'System & Updates'],
    ['logs', 'Logs'],
  ];

  const VALID_TABS = new Set(NAV_ITEMS.map((item) => item[0]));
  const VALID_USAGE_SUBTABS = new Set(['analytics', 'turns', 'activity', 'audit']);

  function parseRouteFromHash(rawHash) {
    const clean = String(rawHash || '').replace(/^#/, '').trim().toLowerCase();
    if (!clean) return { tab: 'overview', usageSubTab: 'analytics' };
    const parts = clean.split('/');
    const tab = parts[0];
    if (!VALID_TABS.has(tab)) {
      return { tab: 'overview', usageSubTab: 'analytics' };
    }
    if (tab === 'usage') {
      const sub = parts.length > 1 ? parts[1] : 'analytics';
      return {
        tab: 'usage',
        usageSubTab: VALID_USAGE_SUBTABS.has(sub) ? sub : 'analytics',
      };
    }
    return { tab, usageSubTab: state.usageSubTab && VALID_USAGE_SUBTABS.has(state.usageSubTab) ? state.usageSubTab : 'analytics' };
  }

  function buildRouteHash(tab, usageSubTab) {
    const safeTab = VALID_TABS.has(tab) ? tab : 'overview';
    if (safeTab === 'usage') {
      const safeSub = VALID_USAGE_SUBTABS.has(usageSubTab) ? usageSubTab : 'analytics';
      return 'usage/' + safeSub;
    }
    return safeTab;
  }

  function syncRouteHash(replace) {
    const nextHash = '#' + buildRouteHash(state.tab, state.usageSubTab);
    if (window.location.hash === nextHash) return;
    if (replace !== false && window.history && typeof window.history.replaceState === 'function') {
      window.history.replaceState(null, '', nextHash);
    } else {
      window.location.hash = nextHash;
    }
  }

  function stopLogTimer() {
    if (state.logTimer) {
      clearInterval(state.logTimer);
      state.logTimer = null;
    }
    state.logAutoRefresh = false;
  }

  function stopOverviewTimer() {
    if (state.overviewPollTimer) {
      clearInterval(state.overviewPollTimer);
      state.overviewPollTimer = null;
    }
    if (state.overviewLivePollTimer) {
      clearInterval(state.overviewLivePollTimer);
      state.overviewLivePollTimer = null;
    }
    if (state.overviewLiveRetryTimer) {
      clearTimeout(state.overviewLiveRetryTimer);
      state.overviewLiveRetryTimer = null;
    }
    if (state.overviewLiveWatchdogTimer) {
      clearTimeout(state.overviewLiveWatchdogTimer);
      state.overviewLiveWatchdogTimer = null;
    }
    if (state.overviewSummaryRefreshTimer) {
      clearTimeout(state.overviewSummaryRefreshTimer);
      state.overviewSummaryRefreshTimer = null;
    }
    if (state.overviewLiveSSE) {
      try { state.overviewLiveSSE.close(); } catch (_) {}
      state.overviewLiveSSE = null;
    }
    state.overviewLiveMode = state.overviewAutoRefresh ? 'idle' : 'paused';
  }

  function stopUsageTurnsTimer() {
    if (state.usagePollTimer) {
      clearInterval(state.usagePollTimer);
      state.usagePollTimer = null;
    }
  }

  function stopUpdateTimer() {
    if (state.updatePollTimer) {
      clearInterval(state.updatePollTimer);
      state.updatePollTimer = null;
    }
  }

  function stopNetLabTimer() {
    if (state.netlabPollTimer) {
      clearInterval(state.netlabPollTimer);
      state.netlabPollTimer = null;
    }
  }

  function stopUserActivityTimer() {
    if (state.activityPollTimer) {
      clearInterval(state.activityPollTimer);
      state.activityPollTimer = null;
    }
  }

  function stopAllPollTimers() {
    stopLogTimer();
    stopOverviewTimer();
    stopUsageTurnsTimer();
    stopUpdateTimer();
    stopNetLabTimer();
    stopUserActivityTimer();
  }

  function turnRowKey(r) {
    if (!r || typeof r !== 'object') return '';
    if (r.id !== undefined && r.id !== null && String(r.id) !== '') return String(r.id);
    return [r.created_at || '', r.user_id || '', r.model_id || '', r.effective_tokens || 0, r.status_code || 0, r.aborted ? 1 : 0].join('|');
  }

  function fmtTimeHMS(d) {
    const dt = d instanceof Date ? d : new Date();
    const pad = (n) => String(n).padStart(2, '0');
    return `${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`;
  }

  function el(tag, props, children) {
    const node = document.createElement(tag);
    if (props) {
      for (const [k, v] of Object.entries(props)) {
        if (v === null || v === undefined) continue;
        if (k === 'className') node.className = v;
        else if (k === 'text') node.textContent = String(v);
        else if (k === 'value') node.value = String(v);
        else if (k === 'checked') node.checked = Boolean(v);
        else if (k === 'readOnly') {
          node.readOnly = Boolean(v);
          if (v) node.setAttribute('readonly', '');
        }
        else if (k === 'type') node.type = v;
        else if (k === 'placeholder') node.placeholder = v;
        else if (k === 'disabled') node.disabled = Boolean(v);
        else if (k === 'onClick') node.addEventListener('click', v);
        else if (k === 'onInput') node.addEventListener('input', v);
        else if (k === 'onChange') node.addEventListener('change', v);
        else if (k === 'onSubmit') node.addEventListener('submit', v);
        else node.setAttribute(k, String(v));
      }
    }
    if (children) {
      for (const c of children) {
        if (c === null || c === undefined) continue;
        if (typeof c === 'string') node.appendChild(document.createTextNode(c));
        else node.appendChild(c);
      }
    }
    return node;
  }

  function fmtTok(n) {
    const v = Number(n || 0);
    if (v >= 1e9) return (v / 1e9).toFixed(2).replace(/\.00$/, '') + 'B';
    if (v >= 1e6) return (v / 1e6).toFixed(2).replace(/\.00$/, '') + 'M';
    if (v >= 1e3) return (v / 1e3).toFixed(1).replace(/\.0$/, '') + 'k';
    return String(Math.round(v));
  }

  function toM(raw) {
    const v = Number(raw || 0);
    if (v <= 0) return '';
    return String(Number((v / 1e6).toFixed(3)));
  }

  function fromM(mVal) {
    const v = Number(String(mVal || '').trim());
    if (!Number.isFinite(v) || v <= 0) return 0;
    return Math.round(v * 1e6);
  }

  function fmtM(raw) {
    const v = Number(raw || 0);
    if (v <= 0) return '0M';
    return Number((v / 1e6).toFixed(2)).toString() + 'M';
  }

  function fmtDateTime(iso) {
    if (!iso) return '-';
    const s = String(iso);
    if (s.includes('T')) return s.replace('T', ' ').slice(0, 19);
    return s;
  }

  function fmtCountdown(iso) {
    if (!iso || iso === 'active') return 'Ready · starts on use';
    const ts = Date.parse(iso);
    if (!Number.isFinite(ts)) return iso;
    const diff = Math.max(0, ts - Date.now());
    if (diff === 0) return 'Resetting now';
    const mins = Math.floor(diff / 60000);
    const days = Math.floor(mins / 1440);
    const hrs = Math.floor((mins % 1440) / 60);
    const remM = mins % 60;
    if (days > 0) return `Resets in ${days}d ${hrs}h`;
    if (hrs > 0) return `Resets in ${hrs}h ${remM}m`;
    return `Resets in ${remM}m`;
  }

  function setMsg(text, isErr) {
    state.msg = text || '';
    state.msgErr = Boolean(isErr);
    render();
  }

  function statCard(label, val, sub) {
    return el('div', { className: 'ent-stat' }, [
      el('div', { className: 'ent-stat-label', text: label }),
      el('div', { className: 'ent-stat-val', text: val }),
      sub ? el('div', { className: 'ent-muted', text: sub }) : null,
    ]);
  }

  function svgDonut(pctVal, label, sub, titleTxt) {
    const pct = Math.max(0, Math.min(100, Math.round(Number(pctVal || 0))));
    const cls = pct >= 50 ? 'ok' : (pct >= 20 ? 'warn' : 'err');
    const r = 30;
    const circ = 2 * Math.PI * r;
    const offset = circ * (1 - pct / 100);
    const svgNS = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('viewBox', '0 0 72 72');
    svg.setAttribute('class', 'ent-donut-svg');
    const track = document.createElementNS(svgNS, 'circle');
    track.setAttribute('cx', '36'); track.setAttribute('cy', '36'); track.setAttribute('r', String(r));
    track.setAttribute('class', 'ent-donut-track');
    const arc = document.createElementNS(svgNS, 'circle');
    arc.setAttribute('cx', '36'); arc.setAttribute('cy', '36'); arc.setAttribute('r', String(r));
    arc.setAttribute('class', 'ent-donut-arc ' + cls);
    arc.setAttribute('stroke-dasharray', circ.toFixed(2));
    arc.setAttribute('stroke-dashoffset', offset.toFixed(2));
    svg.appendChild(track);
    svg.appendChild(arc);

    return el('div', { className: 'ent-donut-card', title: titleTxt || '' }, [
      el('div', { className: 'ent-donut-wrap' }, [
        svg,
        el('div', { className: 'ent-donut-pct', text: pct + '%' }),
      ]),
      el('div', { className: 'ent-donut-meta' }, [
        el('div', { className: 'ent-donut-lbl', text: label }),
        el('div', { className: 'ent-donut-reset', text: sub }),
      ]),
    ]);
  }

  function renderPoolQuotaGrid(quotas) {
    const byFam = {};
    for (const q of (quotas || [])) {
      const f = String(q.family || 'gemini').toLowerCase();
      if (!byFam[f]) byFam[f] = [];
      byFam[f].push(q);
    }
    const famRank = (f) => (f === 'gemini' ? 0 : (f === 'claude' ? 1 : 2));
    const winRank = (w) => (w === 'weekly' ? 0 : (w === '5h' ? 1 : 2));
    const fams = Object.keys(byFam).sort((a, b) => (famRank(a) - famRank(b)) || a.localeCompare(b));
    if (fams.length === 0) {
      return el('div', { className: 'ent-muted', text: 'Quota not fetched yet — click Refresh Quota.' });
    }
    return el('div', { className: 'ent-pool-grid' }, fams.map((fam) => {
      const items = byFam[fam].slice().sort((a, b) => (winRank(a.window) - winRank(b.window)));
      const famTitle = fam === 'claude' ? 'Claude Pool' : (fam === 'gemini' ? 'Gemini Pool' : fam.toUpperCase() + ' Pool');
      return el('div', { className: 'ent-pool-box' }, [
        el('div', { className: 'ent-pool-box-hdr ' + fam }, [
          el('span', { text: famTitle }),
          el('span', { className: 'ent-badge ' + (fam === 'claude' ? 'warn' : 'accent'), text: fam.toUpperCase() }),
        ]),
        el('div', { className: 'ent-donut-row' }, items.map((q) => {
          const lbl = q.window === '5h' ? '5-Hour Window' : 'Weekly Window';
          const title = q.reset_time ? `Exact reset: ${new Date(q.reset_time).toLocaleString()}` : 'Active window';
          return svgDonut(q.percent, lbl, fmtCountdown(q.reset_time), title);
        })),
      ]);
    }));
  }

  function getEffectiveServerURL() {
    const rawPub = (state.overview && state.overview.public_url) ? String(state.overview.public_url).trim() : '';
    return (rawPub && !rawPub.includes('127.0.0.1') && !rawPub.includes('localhost'))
      ? rawPub.replace(/\/+$/, '')
      : window.location.origin;
  }

  function buildConnectLink(srvURL, token, orgName) {
    try {
      const u = new URL(srvURL);
      const scheme = u.protocol === 'http:' ? 'http' : 'https';
      const qs = new URLSearchParams();
      if (String(token || '').startsWith('agy_inv_')) {
        qs.set('invite', token);
      } else {
        qs.set('token', token);
      }
      if (scheme === 'http') qs.set('scheme', 'http');
      if (orgName) qs.set('org', orgName);
      const p = (u.pathname && u.pathname !== '/') ? u.pathname.replace(/\/+$/, '') : '';
      return `agy-ent://${u.host}${p}?${qs.toString()}`;
    } catch (_) {
      return '';
    }
  }

  function buildUserSetupMessage(username, connectLink, srvURL) {
    const org = state.orgName || 'Antigravity Enterprise';
    return [
      `${org} — Antigravity Setup (${username || 'user'})`,
      '1. Open Antigravity App or IDE -> Account Selector -> Providers -> Enterprise Hub',
      '2. Paste this 24h single-use invite link and click Connect:',
      connectLink,
      '   (Valid for 24 hours · Single-use only)',
      `3. Personal Quota Portal: ${srvURL}/enterprise/me`,
    ].join('\n');
  }

  function copyText(txt, okMsg) {
    if (!txt) return;
    if (window.isSecureContext && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      navigator.clipboard.writeText(txt)
        .then(() => setMsg(okMsg, false))
        .catch(() => fallbackCopyText(txt, okMsg));
      return;
    }
    fallbackCopyText(txt, okMsg);
  }

  function fallbackCopyText(txt, okMsg) {
    try {
      const ta = document.createElement('textarea');
      ta.className = 'ent-hidden-copy';
      ta.value = txt;
      ta.setAttribute('readonly', '');
      document.body.appendChild(ta);
      ta.focus();
      ta.select();
      const ok = document.execCommand('copy');
      document.body.removeChild(ta);
      setMsg(ok ? okMsg : 'Copy failed — click inside the input box and press Ctrl+C.', !ok);
    } catch (_) {
      setMsg('Copy failed — click inside the input box and press Ctrl+C.', true);
    }
  }

  async function api(path, method, body, opts) {
    const headers = {};
    if (state.csrf && method && method !== 'GET') headers['X-CSRF-Token'] = state.csrf;
    const fetchOpts = { method: method || 'GET', credentials: 'same-origin', headers };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      fetchOpts.body = JSON.stringify(body);
    }
    const timeoutMs = (opts && Number(opts.timeoutMs)) || 12000;
    let ctrl = null;
    let timer = null;
    if (typeof AbortController === 'function' && timeoutMs > 0) {
      ctrl = new AbortController();
      fetchOpts.signal = ctrl.signal;
      timer = setTimeout(() => { try { ctrl.abort(); } catch (_) {} }, timeoutMs);
    }
    try {
      const resp = await fetch(path, fetchOpts);
      const data = await resp.json().catch(() => ({ ok: false, error: 'HTTP ' + resp.status }));
      if (resp.status === 401 && path !== '/enterprise/api/auth/admin/login' && !path.startsWith('/enterprise/api/auth/me')) {
        stopAllPollTimers();
        state.authed = false;
        render();
      }
      return { status: resp.status, data };
    } catch (err) {
      const msg = (err && err.name === 'AbortError') ? 'Request timed out' : 'Network error';
      return { status: 0, data: { ok: false, error: msg } };
    } finally {
      if (timer) clearTimeout(timer);
    }
  }

  function buildUsageQueryParams(includePaging) {
    const f = state.usageFilters;
    const qs = new URLSearchParams();
    if (f.range) qs.set('range', f.range);
    if (f.range === 'today') {
      qs.set('tz_offset', String(new Date().getTimezoneOffset()));
    }
    if (f.range === 'custom') {
      if (f.from) qs.set('from', f.from);
      if (f.to) qs.set('to', f.to);
    }
    if (f.user_id) qs.set('user_id', f.user_id);
    if (f.family && f.family !== 'all') qs.set('family', f.family);
    if (f.model && f.model.trim()) qs.set('model_id', f.model.trim());
    if (f.upstream_account) qs.set('upstream_account', f.upstream_account);
    if (f.cache_status && f.cache_status !== 'all') qs.set('cache_status', f.cache_status);
    if (f.status && f.status !== 'all') qs.set('status_class', f.status);
    qs.set('exclude_utility', f.include_utility ? '0' : '1');
    if (includePaging) {
      qs.set('page', String(f.page || 1));
      qs.set('limit', String(f.limit || 50));
    }
    return qs;
  }

  function buildAuditQueryParams(includePaging) {
    const f = state.auditFilters;
    const qs = new URLSearchParams();
    if (f.actor && f.actor.trim()) qs.set('actor', f.actor.trim());
    if (f.category && f.category !== 'all') qs.set('category', f.category);
    if (f.target_user && f.target_user.trim()) qs.set('target_user', f.target_user.trim());
    if (f.ip && f.ip.trim()) qs.set('ip', f.ip.trim());
    if (f.from) qs.set('from', f.from);
    if (f.to) qs.set('to', f.to);
    if (f.q && f.q.trim()) qs.set('q', f.q.trim());
    if (includePaging) {
      qs.set('page', String(f.page || 1));
      qs.set('limit', String(f.limit || 50));
    }
    return qs;
  }

  async function fetchUsageSummary() {
    const qs = buildUsageQueryParams(false);
    const r = await api('/enterprise/api/admin/usage/summary?' + qs.toString(), 'GET');
    if (r.data && r.data.ok) {
      state.usageSummary = r.data;
    }
  }

  async function fetchUsageTurns(opts) {
    if (state.usageTurnsInFlight) return false;
    const silent = Boolean(opts && opts.silent);
    const highlightNew = Boolean(opts && opts.highlightNew);
    state.usageTurnsInFlight = true;
    try {
      const qs = buildUsageQueryParams(true);
      const r = await api('/enterprise/api/admin/usage/turns?' + qs.toString(), 'GET');
      if (r && r.data && r.data.ok) {
        const rows = r.data.turns || r.data.rows || [];
        const hadPrior = state.usageSeenTurnKeys.size > 0;
        const freshKeys = new Set();
        for (const row of rows) {
          const k = turnRowKey(row);
          if (!k) continue;
          if (highlightNew && hadPrior && !state.usageSeenTurnKeys.has(k)) {
            freshKeys.add(k);
          }
          state.usageSeenTurnKeys.add(k);
        }
        if (state.usageSeenTurnKeys.size > 500) {
          state.usageSeenTurnKeys = new Set(rows.map(turnRowKey).filter(Boolean));
        }
        state.usageNewTurnKeys = freshKeys;
        state.usageTurns = {
          rows,
          total: Number(r.data.total || 0),
          page: Number(r.data.page || state.usageFilters.page || 1),
          limit: Number(r.data.limit || state.usageFilters.limit || 50),
        };
        state.usageTurnsLastUpdated = fmtTimeHMS(new Date());
        state.usageTurnsSyncErr = '';
        return true;
      }
      if (r && r.status !== 401) {
        if (silent) state.usageTurnsSyncErr = 'Sync failed — retrying';
        else state.usageTurnsSyncErr = (r.data && r.data.error) || 'Failed to load turns';
      }
      return false;
    } catch (_) {
      if (silent) state.usageTurnsSyncErr = 'Sync failed — retrying';
      else state.usageTurnsSyncErr = 'Network error';
      return false;
    } finally {
      state.usageTurnsInFlight = false;
    }
  }

  async function fetchAuditLog() {
    const qs = buildAuditQueryParams(true);
    const r = await api('/enterprise/api/admin/audit?' + qs.toString(), 'GET');
    if (r.data && r.data.ok) {
      state.audit = r.data.entries || [];
      state.auditTotal = Number(r.data.total !== undefined ? r.data.total : state.audit.length);
    }
  }

  function buildUserActivityQueryParams(includePaging) {
    const f = state.activityFilters;
    const qs = new URLSearchParams();
    if (f.user_id) qs.set('user_id', f.user_id);
    if (f.group && f.group !== 'all') qs.set('group', f.group);
    if (f.ip && f.ip.trim()) qs.set('ip', f.ip.trim());
    if (f.from) qs.set('from', f.from);
    if (f.to) qs.set('to', f.to);
    if (f.q && f.q.trim()) qs.set('q', f.q.trim());
    if (includePaging) {
      qs.set('page', String(f.page || 1));
      qs.set('limit', String(f.limit || 50));
    }
    return qs;
  }

  async function fetchUserActivity() {
    const qs = buildUserActivityQueryParams(true);
    const r = await api('/enterprise/api/admin/user-activity?' + qs.toString(), 'GET');
    if (r.data && r.data.ok) {
      state.activity = r.data.entries || [];
      state.activityTotal = Number(r.data.total !== undefined ? r.data.total : state.activity.length);
      state.activitySummary = r.data.summary || {};
    }
  }

  async function fetchSingleUserActivity(userID) {
    const qs = new URLSearchParams({ user_id: userID, page: '1', limit: '50' });
    const r = await api('/enterprise/api/admin/user-activity?' + qs.toString(), 'GET');
    if (r.data && r.data.ok) {
      state.userActivity[userID] = r.data.entries || [];
    }
  }

  async function loadUserManageData(userID) {
    const [inv, tok] = await Promise.all([
      api('/enterprise/api/admin/users/' + userID + '/invites', 'GET'),
      api('/enterprise/api/admin/users/' + userID + '/tokens', 'GET'),
    ]);
    if (inv.data && inv.data.ok) {
      state.userInvites[userID] = inv.data.invites || [];
    }
    if (tok.data && tok.data.ok) {
      state.userTokens[userID] = tok.data.tokens || [];
    }
  }

  async function fetchLogsOnly() {
    const qs = new URLSearchParams({
      level: state.logFilterLevel || 'all',
      category: state.logFilterCat || 'all',
      q: state.logSearch || '',
      limit: '250',
    });
    const r = await api('/enterprise/api/admin/logs?' + qs.toString(), 'GET');
    if (r.data.ok) {
      state.logs = r.data.entries || [];
      state.logLevel = r.data.log_level || state.logLevel;
      state.logFile = r.data.log_file || '';
    }
  }

  async function loadTabData() {
    if (!state.authed) return;
    if (state.tab === 'overview') {
      const [ov, up, us] = await Promise.all([
        api('/enterprise/api/admin/overview', 'GET'),
        api('/enterprise/api/admin/upstream', 'GET'),
        api('/enterprise/api/admin/users', 'GET'),
      ]);
      if (ov.data.ok) state.overview = ov.data;
      if (up.data.ok) {
        state.upstreamAccounts = up.data.accounts || [];
        state.upstreamIsolatedDir = up.data.isolated_dir || '';
        if (up.data.oauth_status) state.oauthStatus = up.data.oauth_status;
      }
      if (us.data.ok) state.users = us.data.users || [];
      const dt = new Date();
      const pad = (n) => String(n).padStart(2, '0');
      state.overviewLastUpdated = `${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`;
    } else if (state.tab === 'upstream') {
      const [up, cfg, px] = await Promise.all([
        api('/enterprise/api/admin/upstream', 'GET'),
        api('/enterprise/api/admin/config', 'GET'),
        api('/enterprise/api/admin/proxy', 'GET'),
      ]);
      if (up.data.ok) {
        state.upstreamAccounts = up.data.accounts || [];
        state.upstreamIsolatedDir = up.data.isolated_dir || '';
        state.oauthStatus = up.data.oauth_status || null;
        if (state.oauthStatus && !state.oauthStatus.configured) {
          state.showOAuthConfigBox = true;
        }
      }
      if (cfg.data.ok) state.config = cfg.data.config;
      if (px.data.ok) state.proxy = px.data;
    } else if (state.tab === 'network') {
      const [px, cfg, nl] = await Promise.all([
        api('/enterprise/api/admin/proxy', 'GET'),
        api('/enterprise/api/admin/config', 'GET'),
        api('/enterprise/api/admin/netlab/state', 'GET'),
      ]);
      if (cfg.data.ok) {
        state.config = cfg.data.config;
        state.adminTotpEnabled = Boolean(cfg.data.config && cfg.data.config.admin_totp_enabled);
      }
      if (px.data.ok) {
        state.proxy = px.data;
        state.orgName = px.data.org_name || state.orgName;
        const srvs = Array.isArray(px.data.dns_servers) ? px.data.dns_servers : [];
        state.proxyDraft = {
          mode: px.data.mode || 'direct',
          host: px.data.host || '',
          port: px.data.port ? String(px.data.port) : '1080',
          username: px.data.username || '',
          password: '',
          clearPassword: false,
          dnsPrimary: srvs[0] || '',
          dnsSecondary: srvs[1] || '',
          dnsBootstrap: px.data.dns_bootstrap || '',
          dnsPreferIPv4: px.data.dns_prefer_ipv4 !== false,
          hostIP: px.data.host_ip || '',
          hostRulesText: Array.isArray(px.data.host_rules) ? px.data.host_rules.join('\n') : '',
        };
      }
      if (nl.data.ok) {
        state.netlabState = nl.data;
      }
    } else if (state.tab === 'updates') {
      const [cfg, upd] = await Promise.all([
        api('/enterprise/api/admin/config', 'GET'),
        api('/enterprise/api/admin/update', 'GET'),
      ]);
      if (cfg.data.ok) {
        state.config = cfg.data.config;
        state.adminTotpEnabled = Boolean(cfg.data.config && cfg.data.config.admin_totp_enabled);
      }
      if (upd.data.ok) {
        state.updateInfo = upd.data;
      }
    } else if (state.tab === 'logs') {
      await fetchLogsOnly();
    } else if (state.tab === 'users') {
      const [us, ov, pf, up] = await Promise.all([
        api('/enterprise/api/admin/users', 'GET'),
        api('/enterprise/api/admin/overview', 'GET'),
        api('/enterprise/api/admin/profiles', 'GET'),
        api('/enterprise/api/admin/upstream', 'GET'),
      ]);
      if (us.data.ok) state.users = us.data.users || [];
      if (ov.data.ok) state.overview = ov.data;
      if (pf.data.ok) {
        state.profiles = pf.data.profiles || [];
        state.poolModels = pf.data.pool_models || [];
        state.modelGroups = pf.data.model_groups || [];
      }
      if (up.data.ok) {
        state.upstreamAccounts = up.data.accounts || [];
      }
      const openManageIDs = Object.keys(state.expandedUser).filter((id) => state.expandedUser[id] === 'manage');
      if (openManageIDs.length > 0) {
        await Promise.all(openManageIDs.map((id) => loadUserManageData(id)));
      }
    } else if (state.tab === 'profiles') {
      const pf = await api('/enterprise/api/admin/profiles', 'GET');
      if (pf.data.ok) {
        state.profiles = pf.data.profiles || [];
        state.poolModels = pf.data.pool_models || [];
        state.modelGroups = pf.data.model_groups || [];
        if (state.profileDraft && state.profileDraft.id) {
          const refreshed = state.profiles.find((p) => p.id === state.profileDraft.id);
          if (!refreshed) state.profileDraft = null;
        }
      }
    } else if (state.tab === 'usage') {
      const jobs = [];
      if (!state.users.length) {
        jobs.push(api('/enterprise/api/admin/users', 'GET').then((r) => { if (r.data.ok) state.users = r.data.users || []; }));
      }
      if (!state.upstreamAccounts.length) {
        jobs.push(api('/enterprise/api/admin/upstream', 'GET').then((r) => { if (r.data.ok) state.upstreamAccounts = r.data.accounts || []; }));
      }
      if (state.usageSubTab === 'turns') jobs.push(fetchUsageTurns());
      else if (state.usageSubTab === 'activity') jobs.push(fetchUserActivity());
      else if (state.usageSubTab === 'audit') jobs.push(fetchAuditLog());
      else jobs.push(fetchUsageSummary());
      await Promise.all(jobs);
    } else if (state.tab === 'security') {
      const [cfg, tpl] = await Promise.all([
        api('/enterprise/api/admin/config', 'GET'),
        api('/enterprise/api/admin/templates', 'GET'),
      ]);
      if (cfg.data.ok) {
        state.config = cfg.data.config;
        state.adminTotpEnabled = Boolean(cfg.data.config && cfg.data.config.admin_totp_enabled);
        const c = cfg.data.config || {};
        state.secDraft = {
          admin_session_idle_hours: String(c.admin_session_idle_hours || 168),
          admin_session_max_days: String(c.admin_session_max_days || 30),
          weekly_reset_mode: c.weekly_reset_mode || 'auto',
          sync_5h_with_upstream: Boolean(c.sync_5h_with_upstream),
          max_token_subnets: String(c.max_token_subnets || 0),
        };
      }
      if (tpl.data.ok) state.templates = tpl.data;
    }
    render();
    const NS = window.__agyEntAdmin;
    if (state.authed && state.tab === 'overview' && NS.syncOverviewTimer) {
      NS.syncOverviewTimer();
    } else if (state.authed && state.tab === 'usage' && state.usageSubTab === 'turns' && NS.syncUsageTurnsTimer) {
      NS.syncUsageTurnsTimer();
    } else if (state.authed && state.tab === 'usage' && state.usageSubTab === 'activity' && NS.syncUserActivityTimer) {
      NS.syncUserActivityTimer();
    } else if (state.authed && state.tab === 'network' && NS.syncNetLabTimer) {
      NS.syncNetLabTimer();
    } else if (state.authed && state.tab === 'updates' && NS.syncUpdateTimer) {
      NS.syncUpdateTimer();
    } else {
      stopOverviewTimer();
      stopUsageTurnsTimer();
      stopUserActivityTimer();
      stopNetLabTimer();
      stopUpdateTimer();
    }
  }

  function renderLogin() {
    const uIn = el('input', { className: 'ent-input ent-full', id: 'adm-u', value: 'admin', autocomplete: 'username' });
    const pIn = el('input', { className: 'ent-input ent-full', id: 'adm-p', type: 'password', placeholder: 'Enter admin password', autocomplete: 'current-password' });
    const tIn = el('input', { className: 'ent-input ent-full', id: 'adm-t', placeholder: '2FA Code (if enabled)', autocomplete: 'one-time-code' });

    const form = el('form', {
      onSubmit: async (ev) => {
        ev.preventDefault();
        const r = await api('/enterprise/api/auth/admin/login', 'POST', {
          username: uIn.value,
          password: pIn.value,
          totp_code: tIn.value.trim(),
        });
        if (!r.data.ok) {
          setMsg(r.data.error === 'invalid_credentials' ? 'Invalid username, password, or 2FA code.' : (r.data.error || 'Sign in failed'), true);
          return;
        }
        state.authed = true;
        state.csrf = r.data.csrf_token || '';
        state.username = r.data.username || '';
        state.orgName = r.data.org_name || state.orgName;
        state.msg = '';
        await loadTabData();
      },
    }, [
      el('div', { className: 'ent-brand-mark', text: 'A' }),
      el('h1', { className: 'ent-login-title', text: 'Sign in' }),
      el('p', { className: 'ent-login-sub', text: state.orgName + ' — Enterprise Admin Console' }),
      state.msg ? el('div', { className: 'ent-msg ' + (state.msgErr ? 'err' : 'ok'), text: state.msg }) : null,
      el('div', { className: 'ent-field' }, [
        el('label', { className: 'ent-label', for: 'adm-u', text: 'Admin Username' }),
        uIn,
      ]),
      el('div', { className: 'ent-field' }, [
        el('label', { className: 'ent-label', for: 'adm-p', text: 'Password' }),
        pIn,
      ]),
      el('div', { className: 'ent-field' }, [
        el('label', { className: 'ent-label', for: 'adm-t', text: '2FA Code (if enabled)' }),
        tIn,
      ]),
      el('button', { className: 'ent-btn lg', type: 'submit', text: 'Sign In to Admin Console' }),
    ]);

    return el('div', { className: 'ent-login-page' }, [
      el('div', { className: 'ent-login-box' }, [form]),
    ]);
  }

  function render() {
    app.textContent = '';
    if (!state.authed) {
      app.appendChild(renderLogin());
      return;
    }

    const curVerLabel = (state.updateInfo && state.updateInfo.current_version)
      || (state.overview && state.overview.server_update && state.overview.server_update.current_version)
      || '';

    const navList = el('nav', { className: 'ent-nav-list' }, NAV_ITEMS.map(([id, label]) => el('button', {
      className: 'ent-nav-btn' + (state.tab === id ? ' active' : ''),
      'data-nav-id': id,
      onClick: async () => {
        stopAllPollTimers();
        state.tab = id;
        state.msg = '';
        state.confirmClearLogs = false;
        state.confirmRevokeSessions = false;
        syncRouteHash(true);
        await loadTabData();
      },
    }, [
      el('span', { text: label }),
    ])));

    const sidebar = el('aside', { className: 'ent-sidebar' }, [
      el('div', { className: 'ent-sidebar-brand' }, [
        el('div', { className: 'ent-sidebar-logo', text: 'A' }),
        el('div', {}, [
          el('div', { className: 'ent-sidebar-org', text: state.orgName }),
          el('div', { className: 'ent-sidebar-role', text: curVerLabel ? `Enterprise v${curVerLabel}` : 'Enterprise Admin' }),
        ]),
      ]),
      navList,
      el('div', { className: 'ent-sidebar-footer' }, [
        el('button', {
          className: 'ent-btn sm secondary ent-full',
          text: state.theme === 'dark' ? 'Light' : 'Dark',
          onClick: () => {
            state.theme = state.theme === 'dark' ? 'light' : 'dark';
            localStorage.setItem('ent_theme', state.theme);
            document.body.setAttribute('data-theme', state.theme);
            render();
          },
        }),
        el('button', {
          className: 'ent-btn sm secondary ent-full', text: 'Sign Out',
          onClick: async () => {
            stopAllPollTimers();
            await api('/enterprise/api/auth/logout?role=admin', 'POST', {});
            state.authed = false;
            render();
          },
        }),
      ]),
    ]);

    const NS = window.__agyEntAdmin;
    const renderView = () => {
      if (state.tab === 'overview' && NS.renderOverview) return NS.renderOverview();
      if (state.tab === 'users' && NS.renderUsers) return NS.renderUsers();
      if (state.tab === 'profiles' && NS.renderProfiles) return NS.renderProfiles();
      if (state.tab === 'upstream' && NS.renderUpstreamAccounts) return NS.renderUpstreamAccounts();
      if (state.tab === 'usage' && NS.renderUsage) return NS.renderUsage();
      if (state.tab === 'security' && NS.renderSecurity) return NS.renderSecurity();
      if (state.tab === 'network' && NS.renderNetworkProxy) return NS.renderNetworkProxy();
      if (state.tab === 'updates' && NS.renderUpdates) return NS.renderUpdates();
      if (state.tab === 'logs' && NS.renderLogs) return NS.renderLogs();
      return el('div', { className: 'ent-muted', text: 'Loading view...' });
    };

    const main = el('main', { className: 'ent-main' }, [
      state.msg ? el('div', { className: 'ent-msg ' + (state.msgErr ? 'err' : 'ok'), text: state.msg }) : null,
      renderView(),
    ]);

    app.appendChild(el('div', { className: 'ent-layout' }, [sidebar, main]));
  }

  async function init() {
    const initialRoute = parseRouteFromHash(window.location.hash);
    state.tab = initialRoute.tab;
    state.usageSubTab = initialRoute.usageSubTab;

    window.addEventListener('hashchange', async () => {
      const next = parseRouteFromHash(window.location.hash);
      if (next.tab === state.tab && next.usageSubTab === state.usageSubTab) return;
      stopAllPollTimers();
      state.tab = next.tab;
      state.usageSubTab = next.usageSubTab;
      state.msg = '';
      if (state.authed) await loadTabData();
      else render();
    });

    document.addEventListener('visibilitychange', async () => {
      if (document.hidden || !state.authed) return;
      const NS = window.__agyEntAdmin;
      if (state.tab === 'overview' && state.overviewAutoRefresh) {
        if (NS.refreshLiveStreamsOnly) await NS.refreshLiveStreamsOnly();
        if (NS.syncOverviewTimer && !state.overviewLiveSSE) NS.syncOverviewTimer();
        if (NS.refreshOverviewData && !state.confirmBulkReset) {
          const ok = await NS.refreshOverviewData();
          if (ok && state.tab === 'overview' && !state.confirmBulkReset) render();
        }
      } else if (state.tab === 'usage' && state.usageSubTab === 'turns' && state.usageAutoRefresh && (state.usageFilters.page || 1) <= 1) {
        await fetchUsageTurns({ silent: true, highlightNew: true });
        if (state.tab === 'usage' && state.usageSubTab === 'turns' && NS.updateUsageTurnsInPlace) {
          NS.updateUsageTurnsInPlace();
        }
      }
    });

    const [info, me] = await Promise.all([
      api('/enterprise/api/auth/info', 'GET'),
      api('/enterprise/api/auth/me?role=admin', 'GET'),
    ]);
    if (info.data && info.data.ok) {
      state.orgName = info.data.org_name || state.orgName;
    }
    if (me.data && me.data.ok && me.data.role === 'admin') {
      state.authed = true;
      state.csrf = me.data.csrf_token || '';
      state.username = me.data.username || 'admin';
      state.orgName = me.data.org_name || state.orgName;
      syncRouteHash(true);
      await loadTabData();
    }
    render();
  }

  window.__agyEntAdmin = Object.assign(window.__agyEntAdmin || {}, {
    app,
    state,
    NAV_ITEMS,
    el,
    api,
    copyText,
    fallbackCopyText,
    svgDonut,
    renderPoolQuotaGrid,
    statCard,
    fmtCountdown,
    fmtDateTime,
    fmtTok,
    fmtM,
    toM,
    fromM,
    setMsg,
    parseRouteFromHash,
    buildRouteHash,
    syncRouteHash,
    stopLogTimer,
    stopOverviewTimer,
    stopUsageTurnsTimer,
    stopUpdateTimer,
    stopNetLabTimer,
    stopUserActivityTimer,
    stopAllPollTimers,
    turnRowKey,
    fetchUsageTurns,
    getEffectiveServerURL,
    buildConnectLink,
    buildUserSetupMessage,
    buildUsageQueryParams,
    buildAuditQueryParams,
    buildUserActivityQueryParams,
    fetchUsageSummary,
    fetchUsageTurns,
    fetchAuditLog,
    fetchUserActivity,
    fetchSingleUserActivity,
    loadUserManageData,
    fetchLogsOnly,
    loadTabData,
    render,
    init,
  });

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    setTimeout(init, 0);
  }
})();
