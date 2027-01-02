(function () {
  'use strict';

  const NS = window.__agyEntAdmin;
  const {
    state,
    el,
    statCard,
    fmtDateTime,
    syncRouteHash,
    stopAllPollTimers,
    stopUserActivityTimer,
    buildUserActivityQueryParams,
    fetchUserActivity,
    fetchSingleUserActivity,
    loadTabData,
    loadUserManageData,
    render,
  } = NS;

  const EVENT_LABELS = {
    user_login: 'Portal Login',
    client_token_login: 'App/IDE Login',
    user_login_failed: 'Login Failed',
    user_logout: 'Logout',
    invite_redeem: 'Invite Connected',
    invite_redeem_failed: 'Invite Failed',
    client_connected: 'Client Connected',
    client_auth_failed: 'Auth Rejected',
    token_multi_ip_anomaly: 'Multi-IP Anomaly',
    user_quota_denied: 'Quota Denied',
    user_model_denied: 'Model Denied',
    password_changed: 'Password Changed',
    totp_enabled: '2FA Enabled',
    token_revoked: 'Token Revoked',
    user_suspended: 'Suspended',
  };

  const REASON_LABELS = {
    invalid_password: 'Wrong password',
    unknown_user: 'Unknown username',
    account_suspended: 'Account suspended',
    invalid_totp: 'Invalid 2FA TOTP code',
    ip_not_allowed: 'IP blocked by CIDR allowlist',
    password_change_required: 'Must change password first',
    totp_setup_required: '2FA setup required',
    too_many_attempts: 'Rate limited (too many attempts)',
    invite_expired: 'Invite link expired (24h)',
    invite_used: 'Invite link already used',
    invite_revoked: 'Invite link revoked',
    invalid_invite_code: 'Invalid invite code',
    max_tokens_reached: 'Max active devices/tokens reached',
    invalid_or_revoked_token: 'Invalid or revoked device token',
    subnet_limit_hit: 'Device subnet limit exceeded',
    rate_limited: 'Rate limited',
    session_start: 'Came online',
    reconnected: 'Reconnected after idle',
    ip_changed: 'Client IP changed',
    CONCURRENCY_LIMIT: 'Max concurrent streams reached',
    QUOTA_EXHAUSTED: 'Quota window exhausted',
    MODEL_NOT_ALLOWED: 'Model disabled by policy',
    EMERGENCY_RESERVE_MODE: 'Emergency reserve mode active',
  };

  function badgeClassForStatus(st) {
    if (st === 'error') return 'err';
    if (st === 'warn') return 'warn';
    return 'ok';
  }

  function formatActivityDetails(a) {
    const parts = [];
    const rsn = String(a.reason || '').trim();
    if (rsn) parts.push(REASON_LABELS[rsn] || rsn);
    if (a.detail_json && a.detail_json !== '{}') {
      try {
        const d = JSON.parse(a.detail_json);
        if (d.old_ip && d.new_ip) parts.push(`${d.old_ip} -> ${d.new_ip}`);
        else if (d.idle_minutes) parts.push(`idle ${d.idle_minutes}m`);
        if (d.model) parts.push(String(d.model));
        if (d.label && !d.old_ip) parts.push(String(d.label));
        if (d.error && !parts.includes(String(d.error))) parts.push(String(d.error));
      } catch (_) {}
    }
    return parts.join(' · ') || '-';
  }

  function syncUserActivityTimer() {
    stopUserActivityTimer();
    if (!state.authed || state.tab !== 'usage' || state.usageSubTab !== 'activity' || !state.activityAutoRefresh) return;
    state.activityPollTimer = setInterval(async () => {
      if (!state.authed || state.tab !== 'usage' || state.usageSubTab !== 'activity' || !state.activityAutoRefresh) {
        stopUserActivityTimer();
        return;
      }
      if (document.hidden || (state.activityFilters.page || 1) > 1) return;
      await fetchUserActivity();
      if (state.authed && state.tab === 'usage' && state.usageSubTab === 'activity') render();
    }, 10000);
  }

  async function jumpToUserActivity(userId, username) {
    if (!userId) return;
    stopAllPollTimers();
    state.tab = 'users';
    state.msg = '';
    state.expandedUser[userId] = 'manage';
    state.manageUserTab[userId] = 'activity';
    const found = (state.users || []).find((x) => x.user && x.user.id === userId);
    const uObj = found ? found.user : { id: userId, username };
    state.userDrafts[userId] = {
      display_name: uObj.display_name || uObj.username || '',
      quota_profile_id: uObj.quota_profile_id || '',
      max_concurrent_streams: String(uObj.max_concurrent_streams || 0),
      allowed_cidrs: (uObj.allowed_cidrs || []).join(', '),
      anchor_upstream_id: uObj.anchor_upstream_id || '',
      notes: uObj.notes || '',
    };
    syncRouteHash(true);
    await loadTabData();
    await loadUserManageData(userId);
    await fetchSingleUserActivity(userId);
    render();
  }

  function renderUserActivitySubTab() {
    const f = state.activityFilters;
    const sum = state.activitySummary || {};
    const totalPages = Math.max(1, Math.ceil((state.activityTotal || 0) / (f.limit || 50)));

    const kpis = el('div', { className: 'ent-grid' }, [
      statCard('Logins & Invites (24h)', String(sum.logins_24h || 0), 'Portal, App/IDE & invite connects'),
      statCard('Failed Attempts (24h)', String(sum.failures_24h || 0), Number(sum.failures_24h || 0) > 0 ? 'Click "Failures Only" to inspect' : 'No auth errors in 24h'),
      statCard('Connections & IP Switches', String(sum.connects_24h || 0), 'Session starts, reconnects & IP changes'),
      statCard('Active Users / IPs (24h)', `${sum.unique_users_24h || 0} users`, `${sum.unique_ips_24h || 0} unique IPs`),
    ]);

    const quickGroups = [
      ['all', 'All Events'],
      ['failures', 'Failures Only'],
      ['logins', 'Logins'],
      ['invites', 'Invites'],
      ['connections', 'Connections & IPs'],
      ['quota', 'Quota / Policy'],
    ];
    const quickBar = el('div', { className: 'ent-row' }, quickGroups.map(([gid, lbl]) => el('button', {
      className: 'ent-btn sm ' + ((f.group || 'all') === gid ? (gid === 'failures' ? 'danger' : '') : 'secondary'),
      text: lbl,
      onClick: async () => {
        f.group = gid;
        f.page = 1;
        await fetchUserActivity();
        render();
      },
    })));

    const userSel = el('select', {
      className: 'ent-select',
      onChange: (e) => { f.user_id = e.target.value; },
    }, [
      el('option', { value: '', text: 'All Users' }),
      ...(state.users || []).map((row) => {
        const o = el('option', { value: row.user.id, text: row.user.username });
        if (f.user_id === row.user.id) o.selected = true;
        return o;
      }),
    ]);
    const ipIn = el('input', {
      className: 'ent-input', value: f.ip || '', placeholder: 'Client IP',
      onInput: (e) => { f.ip = e.target.value; },
    });
    const fromIn = el('input', {
      className: 'ent-input', type: 'date', value: f.from || '',
      onInput: (e) => { f.from = e.target.value; },
    });
    const toIn = el('input', {
      className: 'ent-input', type: 'date', value: f.to || '',
      onInput: (e) => { f.to = e.target.value; },
    });
    const qIn = el('input', {
      className: 'ent-input', value: f.q || '', placeholder: 'Search user, reason, device...',
      onInput: (e) => { f.q = e.target.value; },
    });

    const expQS = buildUserActivityQueryParams(false);
    const csvHref = '/enterprise/api/admin/user-activity/export?format=csv&' + expQS.toString();
    const jsonHref = '/enterprise/api/admin/user-activity/export?format=json&' + expQS.toString();

    const filterBar = el('div', { className: 'ent-filter-bar' }, [
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'User' }), userSel]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'IP' }), ipIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'From' }), fromIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'To' }), toIn]),
      el('div', { className: 'ent-filter-item' }, [el('span', { className: 'ent-label', text: 'Search' }), qIn]),
      el('div', { className: 'ent-filter-actions' }, [
        el('button', {
          className: 'ent-btn sm', text: 'Apply',
          onClick: async () => { f.page = 1; await fetchUserActivity(); render(); },
        }),
        el('button', {
          className: 'ent-btn sm secondary', text: 'Refresh',
          onClick: async () => { await fetchUserActivity(); render(); },
        }),
        el('button', {
          className: 'ent-btn sm ' + (state.activityAutoRefresh ? 'ok' : 'secondary'),
          text: state.activityAutoRefresh ? 'Live: ON (10s)' : 'Live: OFF',
          onClick: () => {
            state.activityAutoRefresh = !state.activityAutoRefresh;
            syncUserActivityTimer();
            render();
          },
        }),
        el('a', { className: 'ent-btn sm secondary', href: csvHref, text: 'Export CSV' }),
        el('a', { className: 'ent-btn sm secondary', href: jsonHref, text: 'Export JSON' }),
      ]),
    ]);

    const rows = (state.activity || []).map((a) => {
      const userCell = a.user_id
        ? el('button', {
            className: 'ent-user-link-btn',
            type: 'button',
            text: a.username || a.user_id,
            onClick: () => jumpToUserActivity(a.user_id, a.username),
          })
        : el('span', { className: 'ent-muted', text: a.username || '(unknown)' });
      const devText = [a.device_info, a.token_prefix].filter(Boolean).join(' · ') || '-';
      return el('tr', {}, [
        el('td', { className: 'ent-muted', text: fmtDateTime(a.created_at) }),
        el('td', {}, [userCell]),
        el('td', {}, [el('span', { className: 'ent-badge ' + badgeClassForStatus(a.status), text: EVENT_LABELS[a.event_type] || a.event_type })]),
        el('td', { className: 'ent-wrap-anywhere', text: formatActivityDetails(a) }),
        el('td', { className: 'ent-mono ent-muted', text: devText }),
        el('td', { className: 'ent-mono ent-muted', text: a.ip || '-' }),
      ]);
    });

    return el('div', { className: 'ent-col' }, [
      kpis,
      el('div', { className: 'ent-card ent-col' }, [
        el('div', { className: 'ent-row ent-between' }, [
          el('h3', { text: 'User Login, Connection & Failure Log' }),
          quickBar,
        ]),
        filterBar,
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [
              el('th', { text: 'Time' }),
              el('th', { text: 'User' }),
              el('th', { text: 'Event' }),
              el('th', { text: 'Reason & Details' }),
              el('th', { text: 'Device / Token' }),
              el('th', { text: 'Client IP' }),
            ])]),
            el('tbody', {}, rows.length ? rows : [el('tr', {}, [el('td', { colspan: 6, className: 'ent-muted', text: 'No matching user activity events yet.' })])]),
          ]),
        ]),
        el('div', { className: 'ent-pager' }, [
          el('span', { className: 'ent-muted', text: `Page ${f.page} of ${totalPages} (${state.activityTotal || 0} events)` }),
          el('div', { className: 'ent-row' }, [
            el('button', {
              className: 'ent-btn sm secondary', text: 'Prev', disabled: f.page <= 1,
              onClick: async () => { f.page = Math.max(1, f.page - 1); await fetchUserActivity(); render(); },
            }),
            el('button', {
              className: 'ent-btn sm secondary', text: 'Next', disabled: f.page >= totalPages,
              onClick: async () => { f.page = f.page + 1; await fetchUserActivity(); render(); },
            }),
          ]),
        ]),
      ]),
    ]);
  }

  function renderSingleUserActivityTab(u) {
    const onlyFail = Boolean(state.userActivityOnlyFail[u.id]);
    const list = (state.userActivity[u.id] || []).filter((a) => !onlyFail || a.status === 'error' || a.status === 'warn');
    const rows = list.map((a) => el('tr', {}, [
      el('td', { className: 'ent-muted', text: fmtDateTime(a.created_at) }),
      el('td', {}, [el('span', { className: 'ent-badge ' + badgeClassForStatus(a.status), text: EVENT_LABELS[a.event_type] || a.event_type })]),
      el('td', { className: 'ent-wrap-anywhere', text: formatActivityDetails(a) }),
      el('td', { className: 'ent-mono ent-muted', text: [a.device_info, a.token_prefix].filter(Boolean).join(' · ') || '-' }),
      el('td', { className: 'ent-mono ent-muted', text: a.ip || '-' }),
    ]));

    return el('div', { className: 'ent-manage-body ent-col' }, [
      el('div', { className: 'ent-row ent-between' }, [
        el('div', {}, [
          el('div', { className: 'ent-manage-sec-title', text: `Recent Activity for ${u.username}` }),
          el('div', { className: 'ent-muted', text: 'Logins, failed attempts, invite redemptions, connections, IP switches, and quota denials.' }),
        ]),
        el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm ' + (onlyFail ? 'danger' : 'secondary'),
            text: onlyFail ? 'Showing Failures Only' : 'Failures Only',
            onClick: () => { state.userActivityOnlyFail[u.id] = !onlyFail; render(); },
          }),
          el('button', {
            className: 'ent-btn sm secondary',
            text: 'Refresh',
            onClick: async () => { await fetchSingleUserActivity(u.id); render(); },
          }),
        ]),
      ]),
      el('div', { className: 'ent-table-wrap' }, [
        el('table', { className: 'ent-table' }, [
          el('thead', {}, [el('tr', {}, [
            el('th', { text: 'Time' }),
            el('th', { text: 'Event' }),
            el('th', { text: 'Reason & Details' }),
            el('th', { text: 'Device / Token' }),
            el('th', { text: 'Client IP' }),
          ])]),
          el('tbody', {}, rows.length ? rows : [el('tr', {}, [el('td', { colspan: 5, className: 'ent-muted', text: onlyFail ? 'No failures recorded for this user.' : 'No activity events recorded yet.' })])]),
        ]),
      ]),
    ]);
  }

  NS.syncUserActivityTimer = syncUserActivityTimer;
  NS.renderUserActivitySubTab = renderUserActivitySubTab;
  NS.renderSingleUserActivityTab = renderSingleUserActivityTab;
})();
