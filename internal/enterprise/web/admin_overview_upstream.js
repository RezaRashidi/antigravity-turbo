(function () {
  'use strict';

  const NS = window.__agyEntAdmin;
  const {
    state,
    el,
    api,
    copyText,
    renderPoolQuotaGrid,
    statCard,
    fmtTok,
    fmtM,
    setMsg,
    syncRouteHash,
    stopLogTimer,
    stopOverviewTimer,
    stopAllPollTimers,
    loadUserManageData,
    loadTabData,
    render,
  } = NS;

  function fmtElapsed(sec) {
    const s = Math.max(0, Math.round(Number(sec || 0)));
    if (s >= 60) {
      const m = Math.floor(s / 60);
      return `${m}m ${s % 60}s`;
    }
    return `${s}s`;
  }

  async function refreshOverviewData() {
    if (!state.authed || state.overviewInFlight) return false;
    state.overviewInFlight = true;
    try {
      const [ov, up, us] = await Promise.all([
        api('/enterprise/api/admin/overview', 'GET'),
        api('/enterprise/api/admin/upstream', 'GET'),
        api('/enterprise/api/admin/users', 'GET'),
      ]);
      if (ov.data && ov.data.ok) state.overview = ov.data;
      if (up.data && up.data.ok) {
        state.upstreamAccounts = up.data.accounts || [];
        state.upstreamIsolatedDir = up.data.isolated_dir || '';
      }
      if (us.data && us.data.ok) state.users = us.data.users || [];
      const dt = new Date();
      const pad = (n) => String(n).padStart(2, '0');
      state.overviewLastUpdated = `${pad(dt.getHours())}:${pad(dt.getMinutes())}:${pad(dt.getSeconds())}`;
      return true;
    } catch (_) {
      return false;
    } finally {
      state.overviewInFlight = false;
    }
  }

  function syncOverviewTimer() {
    stopOverviewTimer();
    if (!state.authed || state.tab !== 'overview' || !state.overviewAutoRefresh) return;
    state.overviewPollTimer = setInterval(async () => {
      if (!state.authed || state.tab !== 'overview' || !state.overviewAutoRefresh) {
        stopOverviewTimer();
        return;
      }
      if (document.hidden || state.overviewInFlight) return;
      const ok = await refreshOverviewData();
      if (ok && state.authed && state.tab === 'overview') {
        render();
      }
    }, 3000);
  }

  function renderOverview() {
    const ov = state.overview || {};
    const upList = state.upstreamAccounts || [];
    const enabledUp = upList.filter((a) => a.enabled).length;
    const byUpstream = ov.active_by_upstream || {};
    const liveList = Array.isArray(ov.live_streams) ? ov.live_streams : [];

    const stats = el('div', { className: 'ent-grid' }, [
      statCard('Pool Accounts', `${enabledUp} / ${upList.length}`, enabledUp === 0 ? 'Add one in Upstream Pool' : 'Isolated from host desktop'),
      statCard('Live Connections', `${ov.active_stream_users || 0} users`, `${ov.active_streams || 0} active streams`),
      statCard('Enabled Accounts', `${ov.users_active || 0} / ${ov.users_total || 0}`, `${ov.users_suspended || 0} suspended`),
      statCard('System Usage (5h)', fmtM(ov.tokens_5h), 'Effective tokens across team'),
      statCard('System Usage (Weekly)', fmtM(ov.tokens_weekly), `Est. $${Number(ov.cost_usd_display || 0).toFixed(2)} display`),
      statCard('Prompt Cache Hit', Number(ov.cache_hit_pct || 0).toFixed(1) + '%', 'Across all team turns'),
    ]);

    const poolCards = upList.length === 0
      ? [el('div', { className: 'ent-muted', text: 'No Google pool accounts connected yet. Open "Upstream Pool" to add accounts.' })]
      : upList.map((a) => {
          const upLive = Number(byUpstream[a.email] || 0);
          return el('div', { className: 'ent-acct-card ent-col' }, [
            el('div', { className: 'ent-row ent-between' }, [
              el('div', { className: 'ent-row' }, [
                el('strong', { text: a.email }),
                upLive > 0 ? el('span', { className: 'ent-badge accent', text: `${upLive} live` }) : null,
                el('span', { className: 'ent-badge accent', text: a.tier || 'Google Account' }),
                el('span', { className: 'ent-badge ' + (a.enabled ? 'ok' : 'warn'), text: a.enabled ? 'ENABLED' : 'DISABLED' }),
                a.license_status && a.license_status !== 'ok' ? el('span', { className: 'ent-badge err', text: a.license_status }) : null,
              ]),
              el('span', { className: 'ent-muted', text: `${a.plan || '-'} · ${a.model_count || 0} models` }),
            ]),
            renderPoolQuotaGrid(a.quotas),
          ]);
        });

    const renderMiniBar = (label, bucket) => {
      const used = Number(bucket.used_tokens || 0);
      const limit = Number(bucket.limit_tokens || 0);
      const remPct = limit > 0
        ? Math.max(0, Math.min(100, Math.round(((limit - used) / limit) * 100)))
        : Math.max(0, Math.min(100, Math.round(Number(bucket.percent ?? 100))));
      const cls = remPct >= 50 ? 'ok' : (remPct >= 20 ? 'warn' : 'err');
      const prog = el('progress', { className: 'ent-progress ' + cls, max: 100, value: remPct });
      return el('div', { className: 'ent-mini-bar-row' }, [
        el('div', { className: 'ent-mini-bar-meta' }, [
          el('span', { text: `${label}: ${fmtM(used)} / ${fmtM(limit)}` }),
          el('span', { className: 'ent-mini-bar-pct', text: `${remPct}%` }),
        ]),
        prog,
      ]);
    };

    const userCards = (state.users || []).map((row) => {
      const u = row.user;
      const q = row.quota || {};
      const g5 = (q.quotas || []).find((b) => b.family === 'gemini' && b.window === '5h') || {};
      const gw = (q.quotas || []).find((b) => b.family === 'gemini' && b.window === 'weekly') || {};
      const c5 = (q.quotas || []).find((b) => b.family === 'claude' && b.window === '5h') || {};
      const cw = (q.quotas || []).find((b) => b.family === 'claude' && b.window === 'weekly') || {};
      const streams = Number(row.active_streams || 0);
      const openUserDetails = async () => {
        stopAllPollTimers();
        state.tab = 'users';
        state.msg = '';
        state.expandedUser[u.id] = 'manage';
        if (!state.manageUserTab[u.id]) state.manageUserTab[u.id] = 'quota';
        state.userDrafts[u.id] = {
          display_name: u.display_name || u.username || '',
          quota_profile_id: u.quota_profile_id || '',
          max_concurrent_streams: String(u.max_concurrent_streams || 2),
          allowed_cidrs: (u.allowed_cidrs || []).join(', '),
          anchor_upstream_id: u.anchor_upstream_id || '',
          notes: u.notes || '',
        };
        syncRouteHash(true);
        await loadTabData();
        await loadUserManageData(u.id);
        render();
        const targetRow = document.querySelector(`[data-user-row-id="${u.id}"]`);
        if (targetRow && typeof targetRow.scrollIntoView === 'function') {
          targetRow.scrollIntoView({ behavior: 'smooth', block: 'center' });
        }
      };
      return el('div', { className: 'ent-user-snap-card' }, [
        el('div', { className: 'ent-user-snap-hdr' }, [
          el('div', {}, [
            el('button', {
              className: 'ent-user-link-btn',
              type: 'button',
              title: `Open ${u.username} settings, quota & usage`,
              text: u.username,
              onClick: openUserDetails,
            }),
            u.display_name && u.display_name !== u.username ? el('div', { className: 'ent-muted', text: u.display_name }) : null,
          ]),
          el('div', { className: 'ent-row' }, [
            streams > 0 ? el('span', { className: 'ent-badge accent', text: `${streams} stream${streams > 1 ? 's' : ''}` }) : null,
            el('span', { className: 'ent-badge ' + (u.status === 'active' ? 'ok' : 'err'), text: u.status }),
          ]),
        ]),
        el('div', { className: 'ent-user-snap-pools' }, [
          el('div', { className: 'ent-user-pool-col' }, [
            el('div', { className: 'ent-user-pool-title gemini', text: 'Gemini' }),
            renderMiniBar('5h', g5),
            renderMiniBar('Wk', gw),
          ]),
          el('div', { className: 'ent-user-pool-col' }, [
            el('div', { className: 'ent-user-pool-title claude', text: 'Claude' }),
            renderMiniBar('5h', c5),
            renderMiniBar('Wk', cw),
          ]),
        ]),
      ]);
    });

    const openUserById = async (userId, username) => {
      stopAllPollTimers();
      state.tab = 'users';
      state.msg = '';
      state.expandedUser[userId] = 'manage';
      if (!state.manageUserTab[userId]) state.manageUserTab[userId] = 'quota';
      const found = (state.users || []).find((x) => x.user && x.user.id === userId);
      const uObj = found ? found.user : { id: userId, username };
      state.userDrafts[userId] = {
        display_name: uObj.display_name || uObj.username || '',
        quota_profile_id: uObj.quota_profile_id || '',
        max_concurrent_streams: String(uObj.max_concurrent_streams || 2),
        allowed_cidrs: (uObj.allowed_cidrs || []).join(', '),
        anchor_upstream_id: uObj.anchor_upstream_id || '',
        notes: uObj.notes || '',
      };
      syncRouteHash(true);
      await loadTabData();
      await loadUserManageData(userId);
      render();
      const targetRow = document.querySelector(`[data-user-row-id="${userId}"]`);
      if (targetRow && typeof targetRow.scrollIntoView === 'function') {
        targetRow.scrollIntoView({ behavior: 'smooth', block: 'center' });
      }
    };

    const fmtLiveSpeed = (s) => {
      const tps = Number(s.live_tok_per_sec || 0);
      const estTok = Number(s.est_tokens || 0);
      const phase = s.phase || (s.waiting_content ? 'waiting' : 'streaming');
      const prefix = s.exact_tokens ? '' : '~';
      const stallThresh = phase === 'streaming' ? 15 : 30;
      if (Number(s.stalled_sec || 0) >= stallThresh) {
        return tps > 0 ? `${prefix}${tps.toFixed(0)} tok/s · stalled ${s.stalled_sec}s` : `stalled ${s.stalled_sec}s`;
      }
      if (phase === 'waiting') {
        return `waiting ${fmtElapsed(s.elapsed_sec)}`;
      }
      if (phase === 'thinking' && tps <= 0) {
        return `thinking ${fmtElapsed(s.elapsed_sec)}`;
      }
      if (tps <= 0) {
        return `streaming ${fmtElapsed(s.elapsed_sec)}`;
      }
      return estTok > 0 ? `${prefix}${tps.toFixed(0)} tok/s (${prefix}${fmtTok(estTok)})` : `${prefix}${tps.toFixed(0)} tok/s`;
    };
    let totalLiveTPS = 0;
    let activeSpeedCount = 0;
    let hasApprox = false;
    for (const s of liveList) {
      const v = Number(s.live_tok_per_sec || 0);
      if (v > 0) {
        totalLiveTPS += v;
        activeSpeedCount++;
        if (!s.exact_tokens) hasApprox = true;
      }
    }
    const pfx = hasApprox ? '~' : '';
    const liveTitle = activeSpeedCount > 0
      ? `Live Active Streams (${liveList.length}) · ${pfx}${totalLiveTPS.toFixed(0)} tok/s total · ${pfx}${(totalLiveTPS / activeSpeedCount).toFixed(0)}/stream`
      : `Live Active Streams (${liveList.length})`;

    const liveRows = liveList.map((s) => el('tr', {}, [
      el('td', {}, [el('button', {
        className: 'ent-user-link-btn',
        type: 'button',
        text: s.username || s.user_id || '-',
        onClick: () => openUserById(s.user_id, s.username),
      })]),
      el('td', { className: 'ent-mono', text: s.model_id || '-' }),
      el('td', { className: 'ent-muted', text: s.upstream_account || 'selecting...' }),
      el('td', { className: Number(s.stalled_sec || 0) >= ((s.phase === 'streaming') ? 15 : 30) ? 'ent-err' : 'ent-muted', text: fmtLiveSpeed(s) }),
      el('td', { text: fmtElapsed(s.elapsed_sec) }),
    ]));

    const liveCard = el('div', { className: 'ent-card' }, [
      el('div', { className: 'ent-turns-hdr' }, [
        el('div', { className: 'ent-row' }, [
          el('h3', { text: liveTitle }),
          state.overviewLastUpdated ? el('span', { className: 'ent-turns-status', text: `Updated ${state.overviewLastUpdated}` }) : null,
        ]),
        el('div', { className: 'ent-turns-controls' }, [
          el('button', {
            className: 'ent-btn sm secondary',
            text: 'Refresh',
            onClick: async () => { await refreshOverviewData(); render(); },
          }),
        ]),
      ]),
      liveList.length === 0
        ? el('div', { className: 'ent-muted', text: 'No active streams right now.' })
        : el('div', { className: 'ent-table-wrap' }, [
            el('table', { className: 'ent-table' }, [
              el('thead', {}, [el('tr', {}, [
                el('th', { text: 'User' }),
                el('th', { text: 'Model' }),
                el('th', { text: 'Upstream Pool Account' }),
                el('th', { text: 'Live Speed' }),
                el('th', { text: 'Elapsed' }),
              ])]),
              el('tbody', {}, liveRows),
            ]),
          ]),
    ]);

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('h2', { className: 'ent-page-title', text: 'Overview' }),
        el('div', { className: 'ent-turns-controls' }, [
          el('button', {
            className: 'ent-btn sm secondary', text: 'Refresh',
            onClick: async () => { await refreshOverviewData(); render(); },
          }),
          el('button', {
            className: 'ent-btn sm ' + (state.overviewAutoRefresh ? 'ok' : 'secondary'),
            text: state.overviewAutoRefresh ? 'Live: ON (3s)' : 'Live: OFF',
            onClick: () => {
              state.overviewAutoRefresh = !state.overviewAutoRefresh;
              syncOverviewTimer();
              render();
            },
          }),
        ]),
      ]),
      enabledUp === 0 ? el('div', { className: 'ent-msg err', text: 'No upstream Google account connected yet. Open "Upstream Pool" to add account(s) to the isolated pool.' }) : null,
      el('div', { className: 'ent-card' }, [
        el('div', { className: 'ent-turns-hdr' }, [
          el('div', { className: 'ent-row' }, [
            el('h3', { text: 'System Usage Summary' }),
            state.overviewLastUpdated ? el('span', { className: 'ent-turns-status', text: `Updated ${state.overviewLastUpdated}` }) : null,
          ]),
        ]),
        stats,
      ]),
      liveCard,
      el('div', { className: 'ent-card ent-col' }, [
        el('div', { className: 'ent-turns-hdr' }, [
          el('div', { className: 'ent-row' }, [
            el('h3', { text: 'Upstream Account Pool Quotas' }),
            el('span', { className: 'ent-turns-status', text: state.overviewLastUpdated ? `Backend cache (no Google call) · ${state.overviewLastUpdated}` : 'Backend cache (no Google call)' }),
          ]),
          el('div', { className: 'ent-turns-controls' }, [
            el('button', {
              className: 'ent-btn sm secondary',
              text: 'Refresh',
              onClick: async () => { await refreshOverviewData(); render(); },
            }),
          ]),
        ]),
        ...poolCards,
      ]),
      el('div', { className: 'ent-card' }, [
        el('div', { className: 'ent-turns-hdr' }, [
          el('div', { className: 'ent-row' }, [
            el('h3', { text: 'Per-User Usage Snapshot' }),
            state.overviewLastUpdated ? el('span', { className: 'ent-turns-status', text: `Updated ${state.overviewLastUpdated}` }) : null,
          ]),
          el('div', { className: 'ent-turns-controls' }, [
            el('button', {
              className: 'ent-btn sm secondary',
              text: 'Refresh',
              onClick: async () => { await refreshOverviewData(); render(); },
            }),
          ]),
        ]),
        userCards.length === 0
          ? el('div', { className: 'ent-muted', text: 'No enterprise users yet.' })
          : el('div', { className: 'ent-user-snap-grid' }, userCards),
      ]),
    ]);
  }

  function renderUpstreamAccounts() {
    const cfg = state.config || {};
    const list = state.upstreamAccounts || [];

    const modeSel = el('select', {
      className: 'ent-select',
      onChange: async (e) => {
        const r = await api('/enterprise/api/admin/config', 'PUT', { upstream_mode: e.target.value });
        setMsg(r.data.ok ? 'Pool routing strategy updated.' : (r.data.error || 'Failed'), !r.data.ok);
        await loadTabData();
      },
    }, [
      ['pool_failover', 'Pool Failover (Recommended)'],
      ['pool_distribute', 'Pool Distribute (Round-Robin)'],
      ['pinned', 'Pinned (Primary Account Only)'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if ((cfg.upstream_mode || 'pool_failover') === v) o.selected = true;
      return o;
    }));

    const addOAuthBtn = el('button', {
      className: 'ent-btn',
      text: '+ Connect Google Account (OAuth)',
      onClick: async () => {
        const r = await api('/enterprise/api/admin/upstream/oauth/start', 'POST', {});
        if (!r.data.ok) {
          setMsg(r.data.error || 'Failed to start Google OAuth', true);
          return;
        }
        state.oauthSessionId = r.data.session_id;
        state.oauthAuthURL = r.data.auth_url;
        state.showImportBox = false;
        render();
      },
    });

    const toggleImportBtn = el('button', {
      className: 'ent-btn secondary',
      text: state.showImportBox ? 'Close JSON Import' : 'Import Account JSON',
      onClick: () => {
        state.showImportBox = !state.showImportBox;
        if (state.showImportBox) { state.oauthSessionId = ''; state.oauthAuthURL = ''; }
        render();
      },
    });

    let oauthBox = null;
    if (state.oauthAuthURL) {
      const cbIn = el('input', { className: 'ent-input ent-full', placeholder: 'Paste final redirected URL (http://127.0.0.1:49876/callback?state=...&code=...)' });
      const lblIn = el('input', { className: 'ent-input', placeholder: 'Optional label (e.g. Pool Main)' });
      oauthBox = el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { text: 'Step 1: Open Google Sign-In in a new tab and log in to your Google account.' }),
        el('div', { className: 'ent-row' }, [
          el('a', { className: 'ent-btn sm', href: state.oauthAuthURL, target: '_blank', rel: 'noopener noreferrer', text: 'Open Google Sign-In' }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy OAuth URL', onClick: () => copyText(state.oauthAuthURL, 'OAuth URL copied.') }),
        ]),
        el('div', { className: 'ent-muted', text: 'Step 2: After Google redirects to localhost (even if browser says "site can\'t be reached"), copy the FULL address bar URL and paste it below:' }),
        cbIn,
        el('div', { className: 'ent-row' }, [
          lblIn,
          el('button', {
            className: 'ent-btn sm',
            text: 'Complete & Encrypt Account',
            onClick: async () => {
              const r = await api('/enterprise/api/admin/upstream/oauth/complete', 'POST', {
                session_id: state.oauthSessionId, callback_url: cbIn.value, label: lblIn.value,
              });
              if (!r.data.ok) { setMsg(r.data.error || 'OAuth exchange failed', true); return; }
              state.oauthSessionId = ''; state.oauthAuthURL = '';
              setMsg(`Account ${r.data.account.email} connected and encrypted in Enterprise DB!`, false);
              await loadTabData();
            },
          }),
          el('button', { className: 'ent-btn sm secondary', text: 'Cancel', onClick: () => { state.oauthSessionId = ''; state.oauthAuthURL = ''; render(); } }),
        ]),
      ]);
    }

    let importBox = null;
    if (state.showImportBox) {
      const ta = el('textarea', { className: 'ent-textarea', placeholder: 'Paste full contents of a Google account JSON file (email + token.refresh_token)...' });
      const lblIn = el('input', { className: 'ent-input', placeholder: 'Optional label' });
      importBox = el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { className: 'ent-muted', text: 'Imported tokens are encrypted with HKDF + AES-256-GCM inside enterprise.db and never touch desktop Antigravity files.' }),
        ta,
        el('div', { className: 'ent-row' }, [
          lblIn,
          el('button', {
            className: 'ent-btn sm',
            text: 'Import & Verify Quota',
            onClick: async () => {
              const r = await api('/enterprise/api/admin/upstream/import', 'POST', { account_json: ta.value, label: lblIn.value });
              if (!r.data.ok) { setMsg(r.data.error || 'Import failed', true); return; }
              state.showImportBox = false;
              setMsg(`Imported ${r.data.account.email} cleanly into isolated Account Pool!`, false);
              await loadTabData();
            },
          }),
        ]),
      ]);
    }

    const acctCards = list.length === 0
      ? [el('div', { className: 'ent-muted', text: 'No upstream pool accounts yet. Click "+ Connect Google Account (OAuth)" or "Import Account JSON" above.' })]
      : list.map((a) => {
          const confirmDel = Boolean(state.confirmUpstreamDel[a.id]);
          return el('div', { className: 'ent-acct-card ent-col' }, [
            el('div', { className: 'ent-row ent-between' }, [
              el('div', { className: 'ent-row' }, [
                el('strong', { text: a.email }),
                el('span', { className: 'ent-badge accent', text: a.tier || 'Google Account' }),
                el('span', { className: 'ent-badge ' + (a.enabled ? 'ok' : 'warn'), text: a.enabled ? 'ENABLED' : 'DISABLED' }),
                a.license_status && a.license_status !== 'ok' ? el('span', { className: 'ent-badge err', text: a.license_status }) : null,
              ]),
              el('div', { className: 'ent-row' }, [
                el('button', {
                  className: 'ent-btn sm secondary', text: 'Refresh Quota',
                  onClick: async () => {
                    const r = await api('/enterprise/api/admin/upstream/' + a.id + '/refresh', 'POST', {});
                    setMsg(r.data.ok ? `Refreshed ${a.email}` : (r.data.error || 'Refresh failed'), !r.data.ok);
                    await loadTabData();
                  },
                }),
                el('button', {
                  className: 'ent-btn sm ' + (a.enabled ? 'warn' : 'secondary'),
                  text: a.enabled ? 'Disable' : 'Enable',
                  onClick: async () => {
                    await api('/enterprise/api/admin/upstream/' + a.id, 'PUT', { enabled: !a.enabled });
                    await loadTabData();
                  },
                }),
                !confirmDel ? el('button', {
                  className: 'ent-btn sm danger', text: 'Remove',
                  onClick: () => { state.confirmUpstreamDel[a.id] = true; render(); },
                }) : el('div', { className: 'ent-row' }, [
                  el('button', {
                    className: 'ent-btn sm danger', text: 'Confirm Remove ' + a.email,
                    onClick: async () => {
                      delete state.confirmUpstreamDel[a.id];
                      const r = await api('/enterprise/api/admin/upstream/' + a.id, 'DELETE');
                      setMsg(r.data.ok ? `Removed ${a.email}` : (r.data.error || 'Failed'), !r.data.ok);
                      await loadTabData();
                    },
                  }),
                  el('button', {
                    className: 'ent-btn sm secondary', text: 'Cancel',
                    onClick: () => { delete state.confirmUpstreamDel[a.id]; render(); },
                  }),
                ]),
              ]),
            ]),
            el('div', { className: 'ent-muted', text: `Plan: ${a.plan || '-'} · Project: ${a.project_id || 'aicode-consumers'} · Models: ${a.model_count || 0}` }),
            renderPoolQuotaGrid(a.quotas),
          ]);
        });

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('h2', { className: 'ent-page-title', text: 'Upstream Pool' }),
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        el('div', { className: 'ent-muted', text: `Dedicated isolated database: ${state.upstreamIsolatedDir || '~/.config/antigravity-enterprise/enterprise.db'} — completely separated from any Antigravity App/IDE on this server.` }),
        el('div', { className: 'ent-proxy-bar' }, [
          el('div', { className: 'ent-row' }, [
            el('span', { className: 'ent-muted', text: 'Outbound Google Proxy:' }),
            el('span', { className: 'ent-badge ' + ((state.proxy && state.proxy.mode && state.proxy.mode !== 'direct') ? 'ok' : 'warn'), text: (state.proxy && state.proxy.summary) || 'direct' }),
          ]),
          el('button', {
            className: 'ent-btn sm secondary', text: 'Configure SOCKS5 / HTTP Proxy',
            onClick: async () => { stopAllPollTimers(); state.tab = 'network'; state.msg = ''; syncRouteHash(true); await loadTabData(); },
          }),
        ]),
        el('div', { className: 'ent-row' }, [addOAuthBtn, toggleImportBtn, el('label', { className: 'ent-row' }, ['Routing: ', modeSel])]),
        oauthBox,
        importBox,
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: `Connected Upstream Accounts (${list.length})` }),
        ...acctCards,
      ]),
    ]);
  }

  NS.refreshOverviewData = refreshOverviewData;
  NS.renderOverview = renderOverview;
  NS.renderUpstreamAccounts = renderUpstreamAccounts;
  NS.syncOverviewTimer = syncOverviewTimer;
})();
