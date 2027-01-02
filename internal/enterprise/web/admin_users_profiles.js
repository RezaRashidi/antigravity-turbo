(function () {
  'use strict';

  const NS = window.__agyEntAdmin;
  const {
    state,
    el,
    api,
    copyText,
    fmtM,
    fmtDateTime,
    fmtCountdown,
    toM,
    fromM,
    setMsg,
    syncRouteHash,
    stopAllPollTimers,
    getEffectiveServerURL,
    buildConnectLink,
    buildUserSetupMessage,
    loadUserManageData,
    loadTabData,
    render,
  } = NS;

  function findQuotaBucket(q, family, win) {
    return ((q && q.quotas) || []).find((b) => b.family === family && b.window === win) || {};
  }

  function userQuotaSortMetrics(row) {
    const q = (row && row.quota) || {};
    const g5 = findQuotaBucket(q, 'gemini', '5h');
    const gw = findQuotaBucket(q, 'gemini', 'weekly');
    const c5 = findQuotaBucket(q, 'claude', '5h');
    const cw = findQuotaBucket(q, 'claude', 'weekly');
    const used5h = Number(g5.used_tokens || 0) + Number(c5.used_tokens || 0);
    const usedWeekly = Number(gw.used_tokens || 0) + Number(cw.used_tokens || 0);
    const pct = (b) => {
      const lim = Number(b.limit_tokens || 0);
      if (lim <= 0) return 0;
      return Math.min(100, Math.max(0, (Number(b.used_tokens || 0) / lim) * 100));
    };
    const maxUsedPct = Math.max(pct(g5), pct(gw), pct(c5), pct(cw));
    return {
      used5h,
      usedWeekly,
      maxUsedPct,
      streams: Number((row && row.active_streams) || 0),
    };
  }

  function sortUserRows(rows, sortMode) {
    const list = rows.slice();
    list.sort((a, b) => {
      const ma = userQuotaSortMetrics(a);
      const mb = userQuotaSortMetrics(b);
      const ua = String((a.user && a.user.username) || '');
      const ub = String((b.user && b.user.username) || '');
      if (sortMode === 'used_weekly_desc') return (mb.usedWeekly - ma.usedWeekly) || ua.localeCompare(ub);
      if (sortMode === 'used_pct_desc') return (mb.maxUsedPct - ma.maxUsedPct) || (mb.usedWeekly - ma.usedWeekly) || ua.localeCompare(ub);
      if (sortMode === 'streams_desc') return (mb.streams - ma.streams) || (mb.used5h - ma.used5h) || ua.localeCompare(ub);
      if (sortMode === 'username_asc') return ua.localeCompare(ub);
      return (mb.used5h - ma.used5h) || (mb.usedWeekly - ma.usedWeekly) || ua.localeCompare(ub);
    });
    return list;
  }

  function renderCompactQuotaBar(label, bucket) {
    const used = Number(bucket.used_tokens || 0);
    const limit = Number(bucket.limit_tokens || 0);
    const remPct = limit > 0
      ? Math.max(0, Math.min(100, Math.round(((limit - used) / limit) * 100)))
      : Math.max(0, Math.min(100, Math.round(Number(bucket.percent ?? 100))));
    const cls = remPct >= 50 ? 'ok' : (remPct >= 20 ? 'warn' : 'err');
    return el('div', { className: 'ent-mini-bar-row' }, [
      el('div', { className: 'ent-mini-bar-meta' }, [
        el('span', { text: `${label}: ${fmtM(used)} / ${fmtM(limit)}` }),
        el('span', { className: 'ent-mini-bar-pct', text: `${remPct}%` }),
      ]),
      el('progress', { className: 'ent-progress ' + cls, max: 100, value: remPct }),
    ]);
  }

  function makeDraftFromProfile(p) {
    const groups = state.modelGroups || [];
    const rawPools = (p && p.family_pools) ? p.family_pools : {};
    const gp = rawPools.gemini || {};
    const cp = rawPools.claude || {};
    const rawGR = (p && p.group_rules) ? p.group_rules : {};
    const groupRules = {};
    for (const g of groups) {
      const existing = rawGR[g.id];
      groupRules[g.id] = {
        enabled: existing ? Boolean(existing.enabled) : Boolean(g.default_enabled),
        multiplier: existing && existing.multiplier > 0 ? String(existing.multiplier) : String(g.default_multiplier || 1),
      };
    }
    const explicitModels = {};
    if (p && Array.isArray(p.allowed_models) && !p.allowed_models.includes('*')) {
      for (const id of p.allowed_models) explicitModels[id] = true;
    } else {
      for (const m of (state.poolModels || [])) explicitModels[m.id] = true;
    }
    return {
      id: p ? p.id : '',
      name: p ? p.name : '',
      description: p ? (p.description || '') : '',
      is_default: p ? Boolean(p.is_default) : false,
      maxConcurrent: p ? String(p.max_concurrent_streams || 2) : '2',
      maxOutput: p ? String(p.max_output_tokens_cap || 16384) : '16384',
      pools: {
        gemini: {
          enabled: gp.enabled !== undefined ? Boolean(gp.enabled) : true,
          baseGroup: gp.base_group || 'gemini-helium',
          limit5hM: toM(gp.limit_5h_tokens || (p ? p.limit_5h_tokens : 16000000)) || '16',
          limitWeekM: toM(gp.limit_weekly_tokens || (p ? p.limit_weekly_tokens : 80000000)) || '80',
        },
        claude: {
          enabled: cp.enabled !== undefined ? Boolean(cp.enabled) : true,
          baseGroup: cp.base_group || 'claude-sonnet-5-5',
          limit5hM: toM(cp.limit_5h_tokens || 300000) || '0.3',
          limitWeekM: toM(cp.limit_weekly_tokens || 1000000) || '1',
        },
      },
      groupRules,
      explicitModels,
      hasVariantOverride: false,
    };
  }

  function extractConnectLink(data) {
    if (!data) return '';
    if (data.connect_link) return String(data.connect_link);
    if (data.invite && data.invite.connect_link) return String(data.invite.connect_link);
    const srv = getEffectiveServerURL();
    if (data.raw_invite) return buildConnectLink(srv, data.raw_invite, state.orgName);
    if (data.invite_code) return buildConnectLink(srv, data.invite_code, state.orgName);
    if (data.raw_code) return buildConnectLink(srv, data.raw_code, state.orgName);
    if (data.initial_token) return buildConnectLink(srv, data.initial_token, state.orgName);
    return '';
  }

  async function issueUserInviteLink(u) {
    const r = await api('/enterprise/api/admin/users/' + u.id + '/invites', 'POST', {});
    if (!r.data.ok) {
      setMsg(r.data.error || 'Failed to generate 24h invite link', true);
      return;
    }
    const link = extractConnectLink(r.data);
    const expiresAt = (r.data.invite && r.data.invite.expires_at) || r.data.expires_at || '';
    state.inviteLinks[u.id] = { link, expiresAt };
    await loadUserManageData(u.id);
    setMsg(`Generated 24h single-use invite link for ${u.username}.`, false);
    render();
  }

  function buildProfileSelect(selectedID, onChangeFn) {
    const profiles = state.profiles || [];
    const defProf = profiles.find((p) => p.is_default) || profiles[0];
    const targetID = selectedID || (defProf ? defProf.id : '');
    const opts = profiles.map((p) => {
      const defTag = p.is_default ? ' (Default)' : '';
      const gp = (p.family_pools && p.family_pools.gemini) || {};
      const lim5 = gp.limit_5h_tokens || p.limit_5h_tokens || 0;
      const limW = gp.limit_weekly_tokens || p.limit_weekly_tokens || 0;
      const o = el('option', {
        value: p.id,
        text: `${p.name}${defTag} (${fmtM(lim5)}/5h · ${fmtM(limW)}/wk)`,
      });
      if (targetID === p.id) o.selected = true;
      return o;
    });
    return el('select', { className: 'ent-select', onChange: onChangeFn || null }, opts);
  }

  function renderUsers() {
    const uIn = el('input', { className: 'ent-input', placeholder: 'username (a-z0-9._-)' });
    const dIn = el('input', { className: 'ent-input', placeholder: 'Display Name' });
    const pIn = el('input', { className: 'ent-input', type: 'password', placeholder: 'Password (12+ chars)' });
    const profSel = buildProfileSelect('');

    const createCard = el('div', { className: 'ent-card' }, [
      el('h3', { text: '+ Create Enterprise User' }),
      el('div', { className: 'ent-row' }, [
        uIn, dIn, pIn, profSel,
        el('button', {
          className: 'ent-btn',
          text: 'Create User + 24h Invite',
          onClick: async () => {
            const r = await api('/enterprise/api/admin/users', 'POST', {
              username: uIn.value.trim(),
              display_name: dIn.value.trim(),
              password: pIn.value,
              use_baseline: true,
              quota_profile_id: profSel.value,
              issue_initial_invite: true,
            });
            if (!r.data.ok) { setMsg(r.data.error || 'Create failed', true); return; }
            const link = extractConnectLink(r.data);
            state.lastCreatedLink = link;
            state.lastCreatedUser = (r.data.user && r.data.user.username) || uIn.value.trim();
            state.lastCreatedExpires = (r.data.invite && r.data.invite.expires_at) || r.data.expires_at || '';
            setMsg(`User ${state.lastCreatedUser} created. Copy the 24h single-use invite link below.`, false);
            await loadTabData();
          },
        }),
      ]),
      state.lastCreatedLink ? (() => {
        const srv = getEffectiveServerURL();
        const cLink = state.lastCreatedLink;
        const setupMsg = buildUserSetupMessage(state.lastCreatedUser, cLink, srv);
        return el('div', { className: 'ent-inline-panel ent-col' }, [
          el('div', { className: 'ent-row ent-between' }, [
            el('strong', { text: `24h Single-Use Invite Link for ${state.lastCreatedUser}` }),
            el('span', { className: 'ent-badge warn', text: 'Valid 24h · Single-use only' }),
          ]),
          el('div', { className: 'ent-row' }, [
            el('input', {
              className: 'ent-copy-input', type: 'text', value: cLink, readOnly: true,
              onClick: (e) => e.target.select(),
            }),
            el('button', { className: 'ent-btn sm', text: 'Copy Connect Link', onClick: () => copyText(cLink, 'Invite link copied.') }),
            el('button', { className: 'ent-btn sm secondary', text: 'Copy Setup Message', onClick: () => copyText(setupMsg, 'Setup message copied.') }),
          ]),
        ]);
      })() : null,
    ]);

    const searchIn = el('input', {
      className: 'ent-input', placeholder: 'Search users...', value: state.search,
      onInput: (e) => { state.search = e.target.value; render(); },
    });
    const sortSel = el('select', {
      className: 'ent-select',
      'data-users-sort': '1',
      onChange: (e) => { state.userSort = e.target.value; render(); },
    }, [
      ['used_5h_desc', 'Sort: Most Used (5h)'],
      ['used_weekly_desc', 'Sort: Most Used (Weekly)'],
      ['used_pct_desc', 'Sort: Highest Quota %'],
      ['streams_desc', 'Sort: Live Streams'],
      ['username_asc', 'Sort: Username (A-Z)'],
    ].map(([v, t]) => {
      const o = el('option', { value: v, text: t });
      if ((state.userSort || 'used_5h_desc') === v) o.selected = true;
      return o;
    }));
    const qLower = (state.search || '').toLowerCase();
    const filtered = (state.users || []).filter((r) => !qLower || r.user.username.toLowerCase().includes(qLower) || (r.user.display_name || '').toLowerCase().includes(qLower));
    const rows = sortUserRows(filtered, state.userSort || 'used_5h_desc');
    const trNodes = [];
    for (const row of rows) {
      trNodes.push(renderUserRow(row));
      const detailRow = renderUserExpandedRow(row);
      if (detailRow) trNodes.push(detailRow);
    }

    const srvURL = getEffectiveServerURL();
    const isHTTP = srvURL.startsWith('http://');
    const portalURL = srvURL + '/enterprise/me';
    const guideText = [
      `${state.orgName || 'Antigravity Enterprise Hub'} Setup:`,
      '1. Open Antigravity App or IDE -> Account Selector -> Providers -> Enterprise Hub',
      '2. Paste your personal 24h single-use invite link (agy-ent://...) -> click Connect',
      `   Or use Server URL: ${srvURL} with Username & Password`,
      `3. View your quota anytime at: ${portalURL}`,
    ].join('\n');

    const guideCard = el('div', { className: 'ent-card ent-col' }, [
      el('div', { className: 'ent-row ent-between' }, [
        el('h3', { text: 'User Connection Guide (Antigravity App & IDE)' }),
        el('div', { className: 'ent-row' }, [
          el('button', { className: 'ent-btn sm secondary', text: 'Copy Server URL', onClick: () => copyText(srvURL, 'Server URL copied.') }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy User Guide', onClick: () => copyText(guideText, 'Connection guide copied.') }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy Portal Link', onClick: () => copyText(portalURL, 'Portal link copied.') }),
        ]),
      ]),
      el('div', { className: 'ent-row' }, [
        el('span', { className: 'ent-muted', text: 'Server URL:' }),
        el('input', {
          className: 'ent-copy-input', type: 'text', value: srvURL, readOnly: true,
          onClick: (e) => e.target.select(),
        }),
        isHTTP ? el('span', { className: 'ent-badge ok', text: 'Private LAN HTTP' }) : el('span', { className: 'ent-badge ok', text: 'HTTPS' }),
      ]),
    ]);

    const renderUsersBulkResetBar = () => {
      if (!state.confirmBulkReset) return null;
      const winSel = el('select', {
        className: 'ent-select',
        'data-bulk-reset-window': '1',
        onChange: (e) => { state.bulkResetWindow = e.target.value; },
      }, [
        ['weekly', 'Weekly Window'],
        ['5h', '5h Window'],
        ['both', 'Both (5h + Weekly)'],
      ].map(([v, t]) => {
        const o = el('option', { value: v, text: t });
        if ((state.bulkResetWindow || 'weekly') === v) o.selected = true;
        return o;
      }));
      const famSel = el('select', {
        className: 'ent-select',
        'data-bulk-reset-family': '1',
        onChange: (e) => { state.bulkResetFamily = e.target.value; },
      }, [
        ['all', 'All Pools (Gemini + Claude)'],
        ['gemini', 'Gemini Only'],
        ['claude', 'Claude Only'],
      ].map(([v, t]) => {
        const o = el('option', { value: v, text: t });
        if ((state.bulkResetFamily || 'all') === v) o.selected = true;
        return o;
      }));
      const totalUsers = (state.users || []).length;
      return el('div', { className: 'ent-step-box ent-row ent-between', 'data-bulk-reset-bar': '1' }, [
        el('div', { className: 'ent-row' }, [
          el('strong', { text: `Reset Quota for All Users (${totalUsers}):` }),
          famSel,
          winSel,
        ]),
        el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm warn',
            'data-bulk-reset-confirm': '1',
            text: `Confirm Reset All (${totalUsers})`,
            onClick: async () => {
              const win = state.bulkResetWindow || 'weekly';
              const fam = state.bulkResetFamily || 'all';
              state.confirmBulkReset = false;
              const r = await api('/enterprise/api/admin/users/reset-quota-all', 'POST', {
                window: win,
                family: fam,
                reason: 'admin_bulk_reset',
              });
              setMsg(
                r.data.ok
                  ? `Reset ${win} quota (${fam}) for ${r.data.users_reset} users.`
                  : (r.data.error || 'Bulk quota reset failed'),
                !r.data.ok
              );
              await loadTabData();
            },
          }),
          el('button', {
            className: 'ent-btn sm secondary',
            text: 'Cancel',
            onClick: () => { state.confirmBulkReset = false; render(); },
          }),
        ]),
      ]);
    };

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [el('h2', { className: 'ent-page-title', text: 'Users' })]),
      guideCard,
      createCard,
      el('div', { className: 'ent-card' }, [
        el('div', { className: 'ent-row ent-between' }, [
          el('h3', { text: `Team Members (${rows.length})` }),
          el('div', { className: 'ent-users-toolbar' }, [
            (state.users || []).length > 0 ? el('button', {
              className: 'ent-btn sm ' + (state.confirmBulkReset ? 'warn' : 'secondary'),
              'data-bulk-reset-trigger': '1',
              text: 'Reset All Quotas',
              onClick: () => { state.confirmBulkReset = !state.confirmBulkReset; render(); },
            }) : null,
            sortSel,
            searchIn,
          ]),
        ]),
        renderUsersBulkResetBar(),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'User' }),
              el('th', { text: 'Profile' }),
              el('th', { text: 'Status' }),
              el('th', { text: '5h / Weekly Quota (M)' }),
              el('th', { text: 'Actions' }),
            ])]),
            el('tbody', {}, trNodes),
          ]),
        ]),
      ]),
    ]);
  }

  function renderUserRow(row) {
    const u = row.user;
    const q = row.quota || {};
    const mode = state.expandedUser[u.id] || '';
    const profiles = state.profiles || [];
    const assignedProf = profiles.find((p) => p.id === u.quota_profile_id) || profiles.find((p) => p.is_default);

    const actions = el('div', { className: 'ent-row' }, [
      el('button', {
        className: 'ent-btn sm' + (mode === 'invite' ? '' : ' secondary'),
        text: mode === 'invite' ? 'Close' : 'Invite (24h)',
        onClick: async () => {
          if (mode === 'invite') {
            state.expandedUser[u.id] = '';
            render();
            return;
          }
          state.expandedUser[u.id] = 'invite';
          if (!state.inviteLinks[u.id]) {
            await issueUserInviteLink(u);
          } else {
            render();
          }
        },
      }),
      el('button', {
        className: 'ent-btn sm' + (mode === 'manage' ? '' : ' secondary'),
        text: mode === 'manage' ? 'Close' : 'Manage',
        onClick: async () => {
          if (mode === 'manage') {
            state.expandedUser[u.id] = '';
            delete state.confirmSuspendUser[u.id];
            delete state.confirmDeleteUser[u.id];
            render();
            return;
          }
          state.expandedUser[u.id] = 'manage';
          if (!state.manageUserTab[u.id]) state.manageUserTab[u.id] = 'profile';
          state.userDrafts[u.id] = {
            display_name: u.display_name || u.username || '',
            quota_profile_id: u.quota_profile_id || (assignedProf ? assignedProf.id : ''),
            max_concurrent_streams: String(u.max_concurrent_streams || 0),
            allowed_cidrs: (u.allowed_cidrs || []).join(', '),
            anchor_upstream_id: u.anchor_upstream_id || '',
            notes: u.notes || '',
          };
          render();
          await loadUserManageData(u.id);
          render();
        },
      }),
    ]);

    const g5 = findQuotaBucket(q, 'gemini', '5h');
    const gw = findQuotaBucket(q, 'gemini', 'weekly');
    const c5 = findQuotaBucket(q, 'claude', '5h');
    const cw = findQuotaBucket(q, 'claude', 'weekly');
    const streams = Number(row.active_streams || 0);

    return el('tr', { 'data-user-row-id': u.id }, [
      el('td', {}, [
        el('div', { className: 'ent-row' }, [
          el('strong', { text: u.username }),
          streams > 0 ? el('span', { className: 'ent-badge accent', text: `${streams} live` }) : null,
        ]),
        u.display_name && u.display_name !== u.username ? el('div', { text: u.display_name, className: 'ent-muted' }) : null,
      ]),
      el('td', {}, [el('span', { className: 'ent-badge accent', text: assignedProf ? assignedProf.name : 'Standard' })]),
      el('td', {}, [el('span', { className: 'ent-badge ' + (u.status === 'active' ? 'ok' : 'err'), text: u.status })]),
      el('td', { className: 'ent-user-quota-cell' }, [
        el('div', { className: 'ent-user-quota-grid' }, [
          el('div', { className: 'ent-user-pool-col' }, [
            el('div', { className: 'ent-user-pool-title gemini', text: 'Gemini' }),
            renderCompactQuotaBar('5h', g5),
            renderCompactQuotaBar('Wk', gw),
          ]),
          el('div', { className: 'ent-user-pool-col' }, [
            el('div', { className: 'ent-user-pool-title claude', text: 'Claude' }),
            renderCompactQuotaBar('5h', c5),
            renderCompactQuotaBar('Wk', cw),
          ]),
        ]),
      ]),
      el('td', {}, [actions]),
    ]);
  }

  function renderUserExpandedRow(row) {
    const u = row.user;
    const mode = state.expandedUser[u.id] || '';
    if (!mode) return null;

    if (mode === 'invite') {
      const inv = state.inviteLinks[u.id];
      const srv = getEffectiveServerURL();
      const cLink = inv ? inv.link : '';
      const setupMsg = inv ? buildUserSetupMessage(u.username, cLink, srv) : '';
      return el('tr', { className: 'ent-manage-row' }, [
        el('td', { colspan: 5 }, [
          el('div', { className: 'ent-inline-panel ent-col' }, [
            el('div', { className: 'ent-row ent-between' }, [
              el('strong', { text: `24h Single-Use Invite Link for ${u.username}` }),
              el('div', { className: 'ent-row' }, [
                el('span', { className: 'ent-badge warn', text: 'Valid 24h · Single-use only' }),
                el('button', {
                  className: 'ent-btn sm secondary',
                  text: 'Close',
                  onClick: () => {
                    state.expandedUser[u.id] = '';
                    render();
                  },
                }),
              ]),
            ]),
            inv && cLink ? el('div', { className: 'ent-row' }, [
              el('input', {
                className: 'ent-copy-input', type: 'text', value: cLink, readOnly: true,
                onClick: (e) => e.target.select(),
              }),
              el('button', { className: 'ent-btn sm', text: 'Copy Connect Link', onClick: () => copyText(cLink, 'Invite link copied.') }),
              el('button', { className: 'ent-btn sm secondary', text: 'Copy Setup Message', onClick: () => copyText(setupMsg, 'Setup message copied.') }),
              el('button', { className: 'ent-btn sm secondary', text: 'Generate New', onClick: () => issueUserInviteLink(u) }),
            ]) : el('div', { className: 'ent-muted', text: 'Generating 24h single-use invite link...' }),
          ]),
        ]),
      ]);
    }

    // Manage Panel: Clean 4-Tab User Management Drawer (Profile, Quota & Reset, Invites & Devices, Security)
    const profiles = state.profiles || [];
    const defProf = profiles.find((p) => p.is_default) || profiles[0];
    const assignedProf = profiles.find((p) => p.id === u.quota_profile_id) || defProf;
    const draft = state.userDrafts[u.id] || {
      display_name: u.display_name || u.username || '',
      quota_profile_id: u.quota_profile_id || (defProf ? defProf.id : ''),
      max_concurrent_streams: String(u.max_concurrent_streams || 0),
      allowed_cidrs: (u.allowed_cidrs || []).join(', '),
      anchor_upstream_id: u.anchor_upstream_id || '',
      notes: u.notes || '',
    };
    state.userDrafts[u.id] = draft;
    const activeTab = state.manageUserTab[u.id] || 'profile';
    const q = row.quota || {};
    const gW = (q.quotas || []).find((b) => b.family === 'gemini' && b.window === 'weekly') || {};
    const g5 = (q.quotas || []).find((b) => b.family === 'gemini' && b.window === '5h') || {};
    const cW = (q.quotas || []).find((b) => b.family === 'claude' && b.window === 'weekly') || {};
    const c5 = (q.quotas || []).find((b) => b.family === 'claude' && b.window === '5h') || {};

    const renderQuotaLine = (lbl, b) => {
      const used = Number(b.used_tokens || 0);
      const limit = Number(b.limit_tokens || 0);
      const remPct = limit > 0
        ? Math.max(0, Math.min(100, Math.round(((limit - used) / limit) * 100)))
        : Math.max(0, Math.min(100, Math.round(Number(b.percent ?? 100))));
      const cls = remPct >= 50 ? 'ok' : (remPct >= 20 ? 'warn' : 'err');
      return el('div', { className: 'ent-mini-bar-row' }, [
        el('div', { className: 'ent-mini-bar-meta' }, [
          el('span', { text: `${lbl}: ${fmtM(used)} / ${fmtM(limit)} · ${fmtCountdown(b.reset_time)}` }),
          el('span', { className: 'ent-mini-bar-pct', text: `${remPct}%` }),
        ]),
        el('progress', { className: 'ent-progress ' + cls, max: 100, value: remPct }),
      ]);
    };

    const panelHeader = el('div', { className: 'ent-manage-hdr' }, [
      el('div', { className: 'ent-row' }, [
        el('div', { className: 'ent-manage-avatar', text: (u.display_name || u.username || 'U').slice(0, 1).toUpperCase() }),
        el('div', {}, [
          el('div', { className: 'ent-row' }, [
            el('strong', { text: u.display_name || u.username }),
            el('span', { className: 'ent-muted ent-mono', text: '@' + u.username }),
            el('span', { className: 'ent-badge ' + (u.status === 'active' ? 'ok' : 'err'), text: u.status }),
            el('span', { className: 'ent-badge accent', text: assignedProf ? assignedProf.name : 'Standard' }),
          ]),
          el('div', { className: 'ent-muted', text: `Gemini ${fmtM(g5.used_tokens)}/${fmtM(g5.limit_tokens)} (5h) · Claude ${fmtM(c5.used_tokens)}/${fmtM(c5.limit_tokens)} (5h)` }),
        ]),
      ]),
      el('div', { className: 'ent-row' }, [
        el('button', {
          className: 'ent-btn sm secondary',
          text: 'Usage & Turns',
          onClick: async () => {
            stopAllPollTimers();
            state.usageFilters.user_id = u.id;
            state.usageFilters.page = 1;
            state.usageSeenTurnKeys = new Set();
            state.usageNewTurnKeys = new Set();
            state.tab = 'usage';
            state.usageSubTab = 'turns';
            syncRouteHash(true);
            await loadTabData();
          },
        }),
        el('button', {
          className: 'ent-btn sm secondary', text: 'Close',
          onClick: () => {
            state.expandedUser[u.id] = '';
            delete state.confirmSuspendUser[u.id];
            delete state.confirmDeleteUser[u.id];
            render();
          },
        }),
      ]),
    ]);

    const tabsBar = el('div', { className: 'ent-seg' }, [
      ['profile', 'Profile & Limits'],
      ['quota', 'Quota & Reset'],
      ['invites', 'Invites & Devices'],
      ['activity', 'Activity'],
      ['security', 'Security'],
    ].map(([tid, tlbl]) => el('button', {
      className: 'ent-seg-btn' + (activeTab === tid ? ' active' : ''),
      text: tlbl,
      onClick: async () => {
        state.manageUserTab[u.id] = tid;
        render();
        if (tid === 'activity' && NS.fetchSingleUserActivity) {
          await NS.fetchSingleUserActivity(u.id);
          render();
        }
      },
    })));

    let tabBody = null;
    if (activeTab === 'profile') {
      const dispIn = el('input', {
        className: 'ent-input ent-full', value: draft.display_name, placeholder: 'Display Name',
        onInput: (e) => { draft.display_name = e.target.value; },
      });
      const pSel = buildProfileSelect(draft.quota_profile_id, (e) => { draft.quota_profile_id = e.target.value; });
      const mcIn = el('input', {
        className: 'ent-input ent-full', type: 'number', min: '0', placeholder: '0 = Inherit profile', value: draft.max_concurrent_streams,
        onInput: (e) => { draft.max_concurrent_streams = e.target.value; },
      });
      const cidrsIn = el('input', {
        className: 'ent-input ent-full', value: draft.allowed_cidrs, placeholder: 'Optional CIDRs (e.g. 10.0.0.0/8, 192.168.1.0/24)',
        onInput: (e) => { draft.allowed_cidrs = e.target.value; },
      });
      const anchorSel = el('select', {
        className: 'ent-select ent-full',
        onChange: (e) => { draft.anchor_upstream_id = e.target.value; },
      }, [
        el('option', { value: '', text: 'Auto (Pool Default)' }),
        ...(state.upstreamAccounts || []).map((a) => {
          const o = el('option', { value: a.id, text: `${a.email}${a.label ? ' (' + a.label + ')' : ''}` });
          if (draft.anchor_upstream_id === a.id) o.selected = true;
          return o;
        }),
      ]);
      const notesIn = el('input', {
        className: 'ent-input ent-full', value: draft.notes, placeholder: 'Internal admin notes (optional)',
        onInput: (e) => { draft.notes = e.target.value; },
      });
      tabBody = el('div', { className: 'ent-manage-body ent-col' }, [
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Display Name' }), dispIn]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Quota Profile' }), pSel]),
        ]),
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-field' }, [
            el('label', {
              className: 'ent-label',
              text: `Max Concurrent Streams (0 = Inherit: ${(assignedProf && assignedProf.max_concurrent_streams) || 2} from ${(assignedProf && assignedProf.name) || 'Baseline'})`,
            }),
            mcIn,
          ]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Reset Anchor Account (5h/Weekly Sync)' }), anchorSel]),
        ]),
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Allowed CIDRs (comma-separated)' }), cidrsIn]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Admin Notes' }), notesIn]),
        ]),
        el('div', { className: 'ent-row ent-between ent-hdr-sep' }, [
          el('span', { className: 'ent-muted', text: 'Changes apply immediately to active sessions and quota checks.' }),
          el('button', {
            className: 'ent-btn sm', text: 'Save Changes',
            onClick: async () => {
              const cidrs = draft.allowed_cidrs.split(',').map((s) => s.trim()).filter(Boolean);
              const payload = {
                display_name: draft.display_name.trim() || u.username,
                use_baseline: u.use_baseline !== false,
                quota_profile_id: draft.quota_profile_id,
                max_concurrent_streams: Math.max(0, Number(draft.max_concurrent_streams) || 0),
                allowed_cidrs: cidrs,
                anchor_upstream_id: draft.anchor_upstream_id,
                notes: draft.notes.trim(),
              };
              const r = await api('/enterprise/api/admin/users/' + u.id, 'PUT', payload);
              setMsg(r.data.ok ? `Saved settings for ${u.username}.` : (r.data.error || 'Failed to save user'), !r.data.ok);
              await loadTabData();
            },
          }),
        ]),
      ]);
    } else if (activeTab === 'quota') {
      const key5h = u.id + ':5h';
      const keyWk = u.id + ':weekly';
      const chosenFam = state.userResetFamily[u.id] || 'all';
      const famLabel = chosenFam === 'gemini' ? 'Gemini' : (chosenFam === 'claude' ? 'Claude' : 'All Pools');
      const famSel = el('select', {
        className: 'ent-select',
        onChange: (e) => {
          state.userResetFamily[u.id] = e.target.value;
          delete state.confirmResetQuota[key5h];
          delete state.confirmResetQuota[keyWk];
          render();
        },
      }, [
        ['all', 'All Pools (Gemini + Claude)'],
        ['gemini', 'Gemini Only'],
        ['claude', 'Claude Only'],
      ].map(([v, t]) => {
        const o = el('option', { value: v, text: t });
        if (chosenFam === v) o.selected = true;
        return o;
      }));
      const renderResetBtn = (winKey, winVal, btnLabel) => {
        const confirming = Boolean(state.confirmResetQuota[winKey]);
        if (!confirming) {
          return el('button', {
            className: 'ent-btn sm secondary',
            text: btnLabel,
            onClick: () => { state.confirmResetQuota[winKey] = true; render(); },
          });
        }
        return el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm warn',
            text: `Confirm ${btnLabel} (${famLabel})`,
            onClick: async () => {
              delete state.confirmResetQuota[winKey];
              const r = await api('/enterprise/api/admin/users/' + u.id + '/quota-adjust', 'POST', {
                kind: 'reset_marker',
                family: chosenFam,
                window: winVal,
                reason: 'admin_reset',
              });
              setMsg(r.data.ok ? `Reset ${winVal} quota (${famLabel}) for ${u.username}.` : (r.data.error || 'Reset failed'), !r.data.ok);
              await loadTabData();
            },
          }),
          el('button', {
            className: 'ent-btn sm secondary',
            text: 'Cancel',
            onClick: () => { delete state.confirmResetQuota[winKey]; render(); },
          }),
        ]);
      };
      tabBody = el('div', { className: 'ent-manage-body ent-col' }, [
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-manage-sec' }, [
            el('div', { className: 'ent-user-pool-title gemini', text: 'Gemini Pool' }),
            renderQuotaLine('Weekly', gW),
            renderQuotaLine('5h', g5),
          ]),
          el('div', { className: 'ent-manage-sec' }, [
            el('div', { className: 'ent-user-pool-title claude', text: 'Claude Pool' }),
            renderQuotaLine('Weekly', cW),
            renderQuotaLine('5h', c5),
          ]),
        ]),
        el('div', { className: 'ent-action-card' }, [
          el('div', {}, [
            el('div', { className: 'ent-manage-sec-title', text: 'Reset Usage Counters' }),
            el('div', { className: 'ent-muted', text: 'Clears current window usage for the selected pool without changing profile ceilings.' }),
          ]),
          el('div', { className: 'ent-row' }, [
            famSel,
            renderResetBtn(key5h, '5h', 'Reset 5h Quota'),
            renderResetBtn(keyWk, 'weekly', 'Reset Weekly Quota'),
          ]),
        ]),
      ]);
    } else if (activeTab === 'invites') {
      const latestInv = state.inviteLinks[u.id];
      const srv = getEffectiveServerURL();
      const invitesList = state.userInvites[u.id] || [];
      const tokensList = state.userTokens[u.id] || [];

      const inviteRows = invitesList.length === 0
        ? [el('tr', {}, [el('td', { colspan: 5, className: 'ent-muted', text: 'No invite links generated yet.' })])]
        : invitesList.map((iv) => {
            const st = iv.status || (iv.revoked_at ? 'revoked' : (iv.consumed_at ? 'used' : 'pending'));
            const badgeCls = st === 'pending' ? 'accent' : (st === 'used' ? 'ok' : (st === 'expired' ? 'warn' : 'err'));
            const confirming = Boolean(state.confirmRevokeInvite[iv.id]);
            const revokeCtrl = st !== 'pending'
              ? null
              : (!confirming
                  ? el('button', {
                      className: 'ent-btn sm danger', text: 'Revoke',
                      onClick: () => { state.confirmRevokeInvite[iv.id] = true; render(); },
                    })
                  : el('div', { className: 'ent-row' }, [
                      el('button', {
                        className: 'ent-btn sm danger', text: 'Confirm',
                        onClick: async () => {
                          delete state.confirmRevokeInvite[iv.id];
                          const r = await api('/enterprise/api/admin/invites/' + iv.id, 'DELETE');
                          setMsg(r.data.ok ? 'Invite revoked.' : (r.data.error || 'Revoke failed'), !r.data.ok);
                          await loadUserManageData(u.id);
                          render();
                        },
                      }),
                      el('button', {
                        className: 'ent-btn sm secondary', text: 'Cancel',
                        onClick: () => { delete state.confirmRevokeInvite[iv.id]; render(); },
                      }),
                    ]));
            return el('tr', {}, [
              el('td', { className: 'ent-mono', text: (iv.code_prefix || iv.id || '').slice(0, 14) + '...' }),
              el('td', {}, [el('span', { className: 'ent-badge ' + badgeCls, text: st })]),
              el('td', { className: 'ent-muted', text: fmtDateTime(iv.expires_at) }),
              el('td', { className: 'ent-muted', text: iv.consumed_at ? `${fmtDateTime(iv.consumed_at)} (${iv.consumed_ip || '-'})` : '-' }),
              el('td', {}, [revokeCtrl]),
            ]);
          });

      const tokenRows = tokensList.length === 0
        ? [el('tr', {}, [el('td', { colspan: 5, className: 'ent-muted', text: 'No connected devices / active tokens.' })])]
        : tokensList.map((t) => {
            const confirming = Boolean(state.confirmRevokeToken[t.id]);
            const revokeCtrl = t.revoked_at
              ? null
              : (!confirming
                  ? el('button', {
                      className: 'ent-btn sm danger', text: 'Revoke',
                      onClick: () => { state.confirmRevokeToken[t.id] = true; render(); },
                    })
                  : el('div', { className: 'ent-row' }, [
                      el('button', {
                        className: 'ent-btn sm danger', text: 'Confirm',
                        onClick: async () => {
                          delete state.confirmRevokeToken[t.id];
                          const r = await api('/enterprise/api/admin/tokens/' + t.id, 'DELETE');
                          setMsg(r.data.ok ? 'Device token revoked.' : (r.data.error || 'Revoke failed'), !r.data.ok);
                          await loadUserManageData(u.id);
                          render();
                        },
                      }),
                      el('button', {
                        className: 'ent-btn sm secondary', text: 'Cancel',
                        onClick: () => { delete state.confirmRevokeToken[t.id]; render(); },
                      }),
                    ]));
            return el('tr', {}, [
              el('td', { className: 'ent-mono', text: (t.token_prefix || '') + '...' }),
              el('td', { text: t.label || t.device_info || '-' }),
              el('td', { className: 'ent-muted', text: t.last_ip || '-' }),
              el('td', {}, [el('span', { className: 'ent-badge ' + (t.revoked_at ? 'err' : 'ok'), text: t.revoked_at ? 'revoked' : 'active' })]),
              el('td', {}, [revokeCtrl]),
            ]);
          });

      tabBody = el('div', { className: 'ent-manage-body ent-col' }, [
        el('div', { className: 'ent-row ent-between' }, [
          el('span', { className: 'ent-muted', text: 'Each invite link is valid for 24h and can be redeemed once.' }),
          el('button', {
            className: 'ent-btn sm',
            text: 'Generate 24h Invite Link',
            onClick: () => issueUserInviteLink(u),
          }),
        ]),
        latestInv && latestInv.link ? el('div', { className: 'ent-inline-panel ent-col' }, [
          el('div', { className: 'ent-row ent-between' }, [
            el('span', { className: 'ent-muted', text: 'One-time Connect Link (shown once):' }),
            el('span', { className: 'ent-badge warn', text: 'Valid 24h · Single-use only' }),
          ]),
          el('div', { className: 'ent-row' }, [
            el('input', {
              className: 'ent-copy-input', type: 'text', value: latestInv.link, readOnly: true,
              onClick: (e) => e.target.select(),
            }),
            el('button', { className: 'ent-btn sm', text: 'Copy Link', onClick: () => copyText(latestInv.link, 'Invite link copied.') }),
            el('button', { className: 'ent-btn sm secondary', text: 'Copy Setup Message', onClick: () => copyText(buildUserSetupMessage(u.username, latestInv.link, srv), 'Setup message copied.') }),
          ]),
        ]) : null,
        el('div', { className: 'ent-label', text: '24h Single-Use Invites' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Code' }), el('th', { text: 'Status' }), el('th', { text: 'Expires' }), el('th', { text: 'Used At / IP' }), el('th', { text: 'Action' }),
            ])]),
            el('tbody', {}, inviteRows),
          ]),
        ]),
        el('div', { className: 'ent-label ent-mt8', text: 'Connected Devices / Active Tokens' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Prefix' }), el('th', { text: 'Label' }), el('th', { text: 'Last IP' }), el('th', { text: 'Status' }), el('th', { text: 'Action' }),
            ])]),
            el('tbody', {}, tokenRows),
          ]),
        ]),
      ]);
    } else if (activeTab === 'activity') {
      tabBody = NS.renderSingleUserActivityTab
        ? NS.renderSingleUserActivityTab(u)
        : el('div', { className: 'ent-muted', text: 'Activity view unavailable.' });
    } else {
      // Tab 4: Security (Clean isolated cards, NO admin password prompt on Delete User)
      const resetPwIn = el('input', { className: 'ent-input ent-full', type: 'password', placeholder: `New password for ${u.username} (12+ chars)`, autocomplete: 'new-password' });
      const confirmSuspend = Boolean(state.confirmSuspendUser[u.id]);
      const confirmDelete = Boolean(state.confirmDeleteUser[u.id]);

      const suspendCtrl = u.status === 'active'
        ? (!confirmSuspend
            ? el('button', {
                className: 'ent-btn sm warn', text: 'Suspend User',
                onClick: () => { state.confirmSuspendUser[u.id] = true; render(); },
              })
            : el('div', { className: 'ent-row' }, [
                el('button', {
                  className: 'ent-btn sm danger', text: 'Confirm Suspend',
                  onClick: async () => {
                    delete state.confirmSuspendUser[u.id];
                    const r = await api('/enterprise/api/admin/users/' + u.id, 'PUT', { status: 'suspended' });
                    setMsg(r.data.ok ? `${u.username} suspended.` : (r.data.error || 'Failed'), !r.data.ok);
                    await loadTabData();
                  },
                }),
                el('button', {
                  className: 'ent-btn sm secondary', text: 'Cancel',
                  onClick: () => { delete state.confirmSuspendUser[u.id]; render(); },
                }),
              ]))
        : el('button', {
            className: 'ent-btn sm ok', text: 'Activate User',
            onClick: async () => {
              const r = await api('/enterprise/api/admin/users/' + u.id, 'PUT', { status: 'active' });
              setMsg(r.data.ok ? `${u.username} activated.` : (r.data.error || 'Failed'), !r.data.ok);
              await loadTabData();
            },
          });

      const deleteCtrl = !confirmDelete
        ? el('button', {
            className: 'ent-btn sm danger', text: 'Delete User',
            onClick: () => { state.confirmDeleteUser[u.id] = true; render(); },
          })
        : el('div', { className: 'ent-row' }, [
            el('button', {
              className: 'ent-btn sm danger', text: 'Confirm Delete ' + u.username,
              onClick: async () => {
                delete state.confirmDeleteUser[u.id];
                const r = await api('/enterprise/api/admin/users/' + u.id, 'DELETE', {});
                setMsg(r.data.ok ? `User ${u.username} deleted.` : (r.data.error || 'Delete failed'), !r.data.ok);
                if (r.data.ok) delete state.expandedUser[u.id];
                await loadTabData();
              },
            }),
            el('button', {
              className: 'ent-btn sm secondary', text: 'Cancel',
              onClick: () => { delete state.confirmDeleteUser[u.id]; render(); },
            }),
          ]);

      tabBody = el('div', { className: 'ent-manage-body ent-col' }, [
        el('div', { className: 'ent-action-card' }, [
          el('div', { className: 'ent-col ent-grow' }, [
            el('div', { className: 'ent-manage-sec-title', text: `Set New Password for ${u.username}` }),
            el('div', { className: 'ent-muted', text: 'Updates this user portal login password immediately.' }),
            el('div', { className: 'ent-row' }, [
              resetPwIn,
              el('button', {
                className: 'ent-btn sm secondary', text: 'Update Password',
                onClick: async () => {
                  const r = await api('/enterprise/api/admin/users/' + u.id + '/password', 'POST', {
                    password: resetPwIn.value,
                    must_change_password: false,
                  });
                  setMsg(r.data.ok ? `Password updated for ${u.username}.` : (r.data.error || 'Password reset failed'), !r.data.ok);
                  if (r.data.ok) resetPwIn.value = '';
                },
              }),
            ]),
          ]),
        ]),
        el('div', { className: 'ent-action-card' }, [
          el('div', {}, [
            el('div', { className: 'ent-manage-sec-title', text: 'Account Status' }),
            el('div', { className: 'ent-muted', text: u.status === 'active' ? 'Suspending cancels active streams and revokes user sessions/tokens.' : 'Reactivate user access to the Enterprise Hub.' }),
          ]),
          suspendCtrl,
        ]),
        el('div', { className: 'ent-action-card ent-manage-danger' }, [
          el('div', {}, [
            el('div', { className: 'ent-manage-sec-title', text: 'Delete User' }),
            el('div', { className: 'ent-muted', text: `Permanently remove @${u.username}, all invites, and active device tokens.` }),
          ]),
          deleteCtrl,
        ]),
      ]);
    }

    return el('tr', { className: 'ent-manage-row' }, [
      el('td', { colspan: 5 }, [
        el('div', { className: 'ent-manage-panel' }, [
          panelHeader,
          tabsBar,
          tabBody,
        ]),
      ]),
    ]);
  }

  function renderProfileEditorForm(d, onCancel) {
    const groups = state.modelGroups || [];
    const nameIn = el('input', {
      className: 'ent-input ent-full', value: d.name, placeholder: 'e.g. Standard / Developer / Lite / VIP',
      onInput: (e) => { d.name = e.target.value; },
    });
    const descIn = el('input', {
      className: 'ent-input ent-full', value: d.description, placeholder: 'Short description (optional)',
      onInput: (e) => { d.description = e.target.value; },
    });
    const mcIn = el('input', {
      className: 'ent-input ent-full', type: 'number', value: d.maxConcurrent, placeholder: '2',
      onInput: (e) => { d.maxConcurrent = e.target.value; },
    });
    const moIn = el('input', {
      className: 'ent-input ent-full', type: 'number', value: d.maxOutput, placeholder: '16384',
      onInput: (e) => { d.maxOutput = e.target.value; },
    });
    const defChk = el('input', {
      type: 'checkbox', className: 'ent-chk', checked: d.is_default,
      onChange: (e) => { d.is_default = e.target.checked; },
    });

    function renderFamilyPoolSection(fam, title) {
      const pool = d.pools[fam];
      const famGroups = groups.filter((g) => g.family === fam);
      const baseWkM = Number(pool.limitWeekM || 0);
      const base5hM = Number(pool.limit5hM || 0);

      const enChk = el('input', {
        type: 'checkbox', className: 'ent-chk', checked: pool.enabled,
        onChange: (e) => { pool.enabled = e.target.checked; render(); },
      });
      const baseSel = el('select', {
        className: 'ent-select ent-full', disabled: !pool.enabled,
        onChange: (e) => {
          pool.baseGroup = e.target.value;
          if (d.groupRules[pool.baseGroup]) d.groupRules[pool.baseGroup].multiplier = '1';
          render();
        },
      }, famGroups.map((g) => {
        const o = el('option', { value: g.id, text: `${g.display_name} (Base = 1.0×)` });
        if (pool.baseGroup === g.id) o.selected = true;
        return o;
      }));
      const p5In = el('input', {
        className: 'ent-input ent-full', type: 'number', step: '0.1', value: pool.limit5hM, disabled: !pool.enabled,
        onInput: (e) => { pool.limit5hM = e.target.value; },
        onChange: () => render(),
      });
      const pwIn = el('input', {
        className: 'ent-input ent-full', type: 'number', step: '0.5', value: pool.limitWeekM, disabled: !pool.enabled,
        onInput: (e) => { pool.limitWeekM = e.target.value; },
        onChange: () => render(),
      });

      const rows = famGroups.map((g) => {
        if (!d.groupRules[g.id]) {
          d.groupRules[g.id] = { enabled: Boolean(g.default_enabled), multiplier: String(g.default_multiplier || 1) };
        }
        const gr = d.groupRules[g.id];
        const isBase = pool.baseGroup === g.id;
        const multNum = isBase ? 1 : Math.max(0.05, Number(gr.multiplier || 1));
        const realWkM = baseWkM > 0 ? (baseWkM / multNum) : 0;
        const real5hM = base5hM > 0 ? (base5hM / multNum) : 0;
        const expanded = Boolean(state.expandedGroups[g.id]);

        const gChk = el('input', {
          type: 'checkbox', className: 'ent-chk', checked: gr.enabled, disabled: !pool.enabled,
          onChange: (e) => {
            gr.enabled = e.target.checked;
            for (const mid of g.models) d.explicitModels[mid] = e.target.checked;
            render();
          },
        });
        const multIn = el('input', {
          className: 'ent-input ent-mult-in', type: 'number', step: '0.1', min: '0.05',
          value: isBase ? '1' : gr.multiplier, disabled: !pool.enabled || !gr.enabled || isBase,
          onInput: (e) => { gr.multiplier = e.target.value; },
          onChange: () => render(),
        });

        const variantBox = expanded ? el('div', { className: 'ent-variant-list' }, g.models.map((mid) => {
          const vOn = d.explicitModels[mid] !== false;
          const vChk = el('input', {
            type: 'checkbox', className: 'ent-chk', checked: vOn && gr.enabled, disabled: !pool.enabled || !gr.enabled,
            onChange: (e) => {
              d.explicitModels[mid] = e.target.checked;
              d.hasVariantOverride = true;
              render();
            },
          });
          return el('label', { className: 'ent-variant-chip' }, [vChk, mid]);
        })) : null;

        return el('tr', {}, [
          el('td', {}, [gChk]),
          el('td', {}, [
            el('div', { className: 'ent-row' }, [
              el('strong', { text: g.display_name }),
              isBase ? el('span', { className: 'ent-badge ok', text: 'BASE 1.0×' }) : null,
              el('button', {
                className: 'ent-btn sm secondary',
                text: `${expanded ? '▴' : '▾'} ${g.models.length} variant${g.models.length === 1 ? '' : 's'}`,
                onClick: () => { state.expandedGroups[g.id] = !expanded; render(); },
              }),
            ]),
            g.note ? el('div', { className: 'ent-muted', text: g.note }) : null,
            variantBox,
          ]),
          el('td', {}, [el('div', { className: 'ent-row' }, [multIn, el('span', { className: 'ent-muted', text: '×' })])]),
          el('td', { className: 'ent-cap-hint', text: gr.enabled ? `≈ ${real5hM.toFixed(real5hM < 5 ? 2 : 1)}M / 5h` : 'Blocked' }),
          el('td', { className: 'ent-cap-hint', text: gr.enabled ? `≈ ${realWkM.toFixed(realWkM < 5 ? 2 : 1)}M / wk` : 'Blocked' }),
        ]);
      });

      return el('div', { className: 'ent-fam-card ' + fam }, [
        el('div', { className: 'ent-row ent-between' }, [
          el('div', { className: 'ent-row' }, [enChk, el('h3', { text: title })]),
          el('span', { className: 'ent-badge ' + (pool.enabled ? 'ok' : 'err'), text: pool.enabled ? 'POOL ENABLED' : 'POOL DISABLED' }),
        ]),
        el('div', { className: 'ent-grid' }, [
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Base Model (1.0×)' }), baseSel]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: '5h Base Quota (M Tokens)' }), p5In]),
          el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Weekly Base Quota (M Tokens)' }), pwIn]),
        ]),
        el('div', { className: 'ent-table-wrap ent-model-tbl' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'On' }), el('th', { text: 'Model Group (Thinking Levels Merged)' }),
              el('th', { text: 'Burn Multiplier' }), el('th', { text: 'Real 5h Cap' }), el('th', { text: 'Real Weekly Cap' }),
            ])]),
            el('tbody', {}, rows),
          ]),
        ]),
      ]);
    }

    const saveProfile = async () => {
      const family_pools = {
        gemini: {
          enabled: Boolean(d.pools.gemini.enabled),
          base_group: d.pools.gemini.baseGroup,
          limit_5h_tokens: fromM(d.pools.gemini.limit5hM),
          limit_weekly_tokens: fromM(d.pools.gemini.limitWeekM),
        },
        claude: {
          enabled: Boolean(d.pools.claude.enabled),
          base_group: d.pools.claude.baseGroup,
          limit_5h_tokens: fromM(d.pools.claude.limit5hM),
          limit_weekly_tokens: fromM(d.pools.claude.limitWeekM),
        },
      };
      const group_rules = {};
      const allowed_models = [];
      for (const g of groups) {
        const gr = d.groupRules[g.id] || { enabled: g.default_enabled, multiplier: String(g.default_multiplier || 1) };
        const isBase = family_pools[g.family] && family_pools[g.family].base_group === g.id;
        const mult = isBase ? 1.0 : Math.max(0.05, Number(gr.multiplier || 1));
        group_rules[g.id] = { enabled: Boolean(gr.enabled), multiplier: mult };
        if (gr.enabled && family_pools[g.family] && family_pools[g.family].enabled) {
          for (const mid of g.models) {
            if (!d.hasVariantOverride || d.explicitModels[mid] !== false) allowed_models.push(mid);
          }
        }
      }
      const payload = {
        name: d.name.trim(),
        description: d.description.trim(),
        is_default: Boolean(d.is_default),
        counting_mode: 'cache90',
        limit_5h_tokens: family_pools.gemini.limit_5h_tokens,
        limit_weekly_tokens: family_pools.gemini.limit_weekly_tokens,
        max_concurrent_streams: Number(d.maxConcurrent) || 2,
        max_output_tokens_cap: Number(d.maxOutput) || 16384,
        family_pools,
        group_rules,
        allowed_models,
      };
      const r = d.id
        ? await api('/enterprise/api/admin/profiles/' + d.id, 'PUT', payload)
        : await api('/enterprise/api/admin/profiles', 'POST', payload);
      if (r.data.ok) {
        state.creatingProfile = false;
        state.profileDraft = null;
        setMsg(`Saved quota profile "${r.data.profile.name}".`, false);
        await loadTabData();
      } else {
        setMsg(r.data.error || 'Failed to save quota profile', true);
      }
    };

    return el('div', { className: 'ent-inline-panel ent-col' }, [
      el('div', { className: 'ent-grid2' }, [
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Profile Name' }), nameIn]),
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Description' }), descIn]),
      ]),
      el('div', { className: 'ent-grid2' }, [
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Max Concurrent Streams' }), mcIn]),
        el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', text: 'Max Output Tokens / Turn' }), moIn]),
      ]),
      el('label', { className: 'ent-row' }, [defChk, 'Set as Default Profile for new users']),
      renderFamilyPoolSection('gemini', 'Gemini Quota Pool'),
      renderFamilyPoolSection('claude', 'Claude Quota Pool'),
      el('div', { className: 'ent-row ent-hdr-sep' }, [
        el('button', { className: 'ent-btn sm', text: d.id ? 'Save Profile Changes' : 'Create Profile', onClick: saveProfile }),
        el('button', { className: 'ent-btn sm secondary', text: 'Cancel', onClick: onCancel }),
      ]),
    ]);
  }

  function renderProfiles() {
    const profiles = state.profiles || [];
    const activeDraft = state.profileDraft;

    const createPanel = (state.creatingProfile && activeDraft && !activeDraft.id)
      ? el('div', { className: 'ent-card ent-col' }, [
          el('h3', { text: 'Create New Quota Profile' }),
          renderProfileEditorForm(activeDraft, () => {
            state.creatingProfile = false;
            state.profileDraft = null;
            render();
          }),
        ])
      : null;

    const cards = profiles.map((p) => {
      const isEditing = Boolean(!state.creatingProfile && activeDraft && activeDraft.id === p.id);
      const confirmDel = Boolean(state.confirmProfileDel[p.id]);
      const fp = p.family_pools || {};
      const gp = fp.gemini || {};
      const cp = fp.claude || {};
      const mCount = (p.allowed_models || []).includes('*') ? 'All' : String((p.allowed_models || []).length);
      return el('div', { className: 'ent-profile-card' + (isEditing ? ' active editing' : '') }, [
        el('div', { className: 'ent-row ent-between' }, [
          el('strong', { text: p.name }),
          p.is_default ? el('span', { className: 'ent-badge ok', text: 'DEFAULT' }) : null,
        ]),
        p.description ? el('div', { className: 'ent-muted', text: p.description }) : null,
        el('div', { className: 'ent-muted', text: `Gemini: ${fmtM(gp.limit_5h_tokens || p.limit_5h_tokens)}/5h · ${fmtM(gp.limit_weekly_tokens || p.limit_weekly_tokens)}/wk` }),
        el('div', { className: 'ent-muted', text: `Claude: ${fmtM(cp.limit_5h_tokens || 300000)}/5h · ${fmtM(cp.limit_weekly_tokens || 1000000)}/wk · ${mCount} models` }),
        el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm ' + (isEditing ? '' : 'secondary'),
            text: isEditing ? 'Close Editor' : 'Edit',
            onClick: () => {
              state.creatingProfile = false;
              if (isEditing) {
                state.profileDraft = null;
              } else {
                state.profileDraft = makeDraftFromProfile(p);
              }
              render();
            },
          }),
          profiles.length > 1 ? (!confirmDel ? el('button', {
            className: 'ent-btn sm danger', text: 'Delete',
            onClick: () => { state.confirmProfileDel[p.id] = true; render(); },
          }) : el('div', { className: 'ent-row' }, [
            el('button', {
              className: 'ent-btn sm danger', text: 'Confirm Delete',
              onClick: async () => {
                delete state.confirmProfileDel[p.id];
                const r = await api('/enterprise/api/admin/profiles/' + p.id, 'DELETE');
                if (r.data.ok) {
                  if (state.profileDraft && state.profileDraft.id === p.id) state.profileDraft = null;
                  setMsg(`Deleted profile "${p.name}".`, false);
                  await loadTabData();
                } else {
                  setMsg(r.data.error || 'Delete failed', true);
                }
              },
            }),
            el('button', {
              className: 'ent-btn sm secondary', text: 'Cancel',
              onClick: () => { delete state.confirmProfileDel[p.id]; render(); },
            }),
          ])) : null,
        ]),
        isEditing ? renderProfileEditorForm(activeDraft, () => { state.profileDraft = null; render(); }) : null,
      ]);
    });

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('div', {}, [
          el('h2', { className: 'ent-page-title', text: 'Quota Profiles' }),
          el('p', { className: 'ent-page-sub', text: '90% prompt-cache baseline (1M input @ 90% cache + 10k output = 1.00M effective; uncached = 4.38×).' }),
        ]),
        el('button', {
          className: 'ent-btn sm',
          text: state.creatingProfile ? 'Cancel New Profile' : '+ New Profile',
          onClick: () => {
            if (state.creatingProfile) {
              state.creatingProfile = false;
              state.profileDraft = null;
            } else {
              state.creatingProfile = true;
              state.profileDraft = makeDraftFromProfile(null);
            }
            render();
          },
        }),
      ]),
      createPanel,
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: `Saved Profiles (${profiles.length})` }),
        el('div', { className: 'ent-muted', text: 'Click Edit on any profile card to modify its Gemini & Claude pool quotas inline.' }),
        el('div', { className: 'ent-profile-grid' }, cards),
      ]),
    ]);
  }

  NS.makeDraftFromProfile = makeDraftFromProfile;
  NS.renderUsers = renderUsers;
  NS.renderUserRow = renderUserRow;
  NS.renderProfiles = renderProfiles;
  NS.userQuotaSortMetrics = userQuotaSortMetrics;
  NS.sortUserRows = sortUserRows;
})();
