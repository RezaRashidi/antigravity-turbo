(function () {
  'use strict';

  const app = document.getElementById('app');
  const state = {
    authed: false,
    csrf: '',
    username: '',
    orgName: 'Antigravity Enterprise',
    theme: localStorage.getItem('ent_theme') || 'light',
    msg: '',
    msgErr: false,
    quota: null,
    publicURL: '',
    usage: [],
    tokens: [],
    confirmRevokeToken: {},
    totpURI: '',
    totpSecret: '',
    needTotp: false,
  };
  document.body.setAttribute('data-theme', state.theme);

  function el(tag, props, children) {
    const node = document.createElement(tag);
    if (props) {
      for (const [k, v] of Object.entries(props)) {
        if (v === null || v === undefined) continue;
        if (k === 'className') node.className = v;
        else if (k === 'text') node.textContent = String(v);
        else if (k === 'value') node.value = String(v);
        else if (k === 'readOnly') {
          node.readOnly = Boolean(v);
          if (v) node.setAttribute('readonly', '');
        }
        else if (k === 'type') node.type = v;
        else if (k === 'placeholder') node.placeholder = v;
        else if (k === 'onClick') node.addEventListener('click', v);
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
    if (v >= 1e6) return (v / 1e6).toFixed(2) + 'M';
    if (v >= 1e3) return (v / 1e3).toFixed(1) + 'k';
    return String(v);
  }

  async function api(path, method, body) {
    const headers = {};
    if (state.csrf && method && method !== 'GET') headers['X-CSRF-Token'] = state.csrf;
    const opts = { method: method || 'GET', credentials: 'same-origin', headers };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const resp = await fetch(path, opts);
    const data = await resp.json().catch(() => ({ ok: false, error: 'HTTP ' + resp.status }));
    if (resp.status === 401 && path !== '/enterprise/api/auth/login' && !path.startsWith('/enterprise/api/auth/me')) {
      state.authed = false;
      render();
    }
    return data;
  }

  async function loadAll() {
    const [q, u, t] = await Promise.all([
      api('/enterprise/api/me/quota', 'GET'),
      api('/enterprise/api/me/usage', 'GET'),
      api('/enterprise/api/me/tokens', 'GET'),
    ]);
    if (q.ok) { state.quota = q.quota; state.publicURL = q.public_url || window.location.origin; }
    if (u.ok) state.usage = u.rows || [];
    if (t.ok) state.tokens = t.tokens || [];
    render();
  }

  async function init() {
    const [info, me] = await Promise.all([
      api('/enterprise/api/auth/info', 'GET'),
      api('/enterprise/api/auth/me?role=user', 'GET'),
    ]);
    if (info && info.ok) state.orgName = info.org_name || state.orgName;
    if (me && me.ok && me.role === 'user') {
      state.authed = true;
      state.csrf = me.csrf_token || '';
      state.username = me.username || '';
      state.orgName = me.org_name || state.orgName;
      await loadAll();
    } else {
      render();
    }
  }

  function renderLogin() {
    const uIn = el('input', { className: 'ent-input ent-full', id: 'usr-u', placeholder: 'Enter your username', autocomplete: 'username' });
    const pIn = el('input', { className: 'ent-input ent-full', id: 'usr-p', type: 'password', placeholder: 'Enter your password', autocomplete: 'current-password' });
    const tIn = el('input', { className: 'ent-input ent-full', id: 'usr-t', placeholder: '2FA Code (if enabled)', autocomplete: 'one-time-code' });

    const form = el('form', {
      onSubmit: async (ev) => {
        ev.preventDefault();
        const r = await api('/enterprise/api/auth/login', 'POST', {
          username: uIn.value, password: pIn.value, totp_code: tIn.value.trim(),
        });
        if (!r.ok) {
          if (r.totp_required) state.needTotp = true;
          state.msg = r.totp_required ? 'Enter your 6-digit 2FA code to continue.' : (r.error || 'Invalid credentials');
          state.msgErr = true;
          render();
          return;
        }
        state.authed = true;
        state.csrf = r.csrf_token || '';
        state.username = r.username || '';
        state.orgName = r.org_name || state.orgName;
        state.msg = '';
        await loadAll();
      },
    }, [
      el('div', { className: 'ent-brand-mark', text: 'A' }),
      el('h1', { className: 'ent-login-title', text: 'Sign in' }),
      el('p', { className: 'ent-login-sub', text: state.orgName + ' — Personal Quota Portal' }),
      state.msg ? el('div', { className: 'ent-msg ' + (state.msgErr ? 'err' : 'ok'), text: state.msg }) : null,
      el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', for: 'usr-u', text: 'Username' }), uIn]),
      el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', for: 'usr-p', text: 'Password' }), pIn]),
      el('div', { className: 'ent-field' }, [el('label', { className: 'ent-label', for: 'usr-t', text: '2FA Verification Code (optional)' }), tIn]),
      el('button', { className: 'ent-btn lg', type: 'submit', text: 'Sign In' }),
    ]);

    return el('div', { className: 'ent-login-page' }, [
      el('div', { className: 'ent-login-box' }, [form]),
    ]);
  }

  function copyText(txt, okMsg) {
    if (!txt) return;
    const done = (ok) => {
      state.msg = ok ? okMsg : 'Copy failed — click inside the box and press Ctrl+C.';
      state.msgErr = !ok;
      render();
    };
    if (window.isSecureContext && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      navigator.clipboard.writeText(txt).then(() => done(true)).catch(() => fallbackCopyText(txt, done));
      return;
    }
    fallbackCopyText(txt, done);
  }

  function fallbackCopyText(txt, done) {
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
      done(ok);
    } catch (_) {
      done(false);
    }
  }

  function getPortalServerURL() {
    const raw = (state.publicURL && !state.publicURL.includes('127.0.0.1') && !state.publicURL.includes('localhost'))
      ? String(state.publicURL).trim()
      : window.location.origin;
    return raw.replace(/\/+$/, '');
  }

  function render() {
    app.textContent = '';
    if (!state.authed) {
      app.appendChild(renderLogin());
      return;
    }
    const q = state.quota || {};
    const srvURL = getPortalServerURL();
    const wrap = el('div', { className: 'ent-portal-wrap' }, [
      el('div', { className: 'ent-portal-hdr' }, [
        el('div', { className: 'ent-row' }, [
          el('div', { className: 'ent-sidebar-logo', text: 'A' }),
          el('div', {}, [
            el('div', { className: 'ent-sidebar-org', text: `${state.username} @ ${state.orgName}` }),
            el('div', { className: 'ent-sidebar-role', text: 'Personal Enterprise Quota Portal' }),
          ]),
          q.boost_active ? el('span', { className: 'ent-badge accent', text: 'BOOST ACTIVE' }) : null,
        ]),
        el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn sm secondary', text: 'Copy Server URL',
            onClick: () => copyText(srvURL, 'Server URL copied.'),
          }),
          el('button', {
            className: 'ent-btn sm secondary', text: state.theme === 'dark' ? 'Light' : 'Dark',
            onClick: () => {
              state.theme = state.theme === 'dark' ? 'light' : 'dark';
              localStorage.setItem('ent_theme', state.theme);
              document.body.setAttribute('data-theme', state.theme);
              render();
            },
          }),
          el('button', {
            className: 'ent-btn sm secondary', text: 'Sign Out',
            onClick: async () => { await api('/enterprise/api/auth/logout?role=user', 'POST', {}); state.authed = false; render(); },
          }),
        ]),
      ]),
      state.msg ? el('div', { className: 'ent-msg ' + (state.msgErr ? 'err' : 'ok'), text: state.msg }) : null,
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: 'How to Connect in Antigravity App / IDE' }),
        el('div', { className: 'ent-row' }, [
          el('span', { className: 'ent-muted', text: 'Server URL:' }),
          el('input', {
            className: 'ent-copy-input', type: 'text', value: srvURL, readOnly: true,
            onClick: (e) => e.target.select(),
          }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy', onClick: () => copyText(srvURL, 'Server URL copied.') }),
          srvURL.startsWith('http://')
            ? el('span', { className: 'ent-badge ok', text: 'Private LAN HTTP' })
            : el('span', { className: 'ent-badge ok', text: 'HTTPS' }),
        ]),
        el('div', { className: 'ent-muted', text: '1. Account Selector -> Providers -> Enterprise Hub' }),
        el('div', { className: 'ent-muted', text: '2. Paste your 24h single-use invite link (agy-ent://...) from your admin, or sign in with Server URL + Username & Password.' }),
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'My Token Quotas (Gemini & Claude Pools)' }),
        el('div', { className: 'ent-pool-grid' }, ['gemini', 'claude'].filter((fam) => (q.quotas || []).some((b) => b.family === fam)).map((fam) => {
          const items = (q.quotas || []).filter((b) => b.family === fam);
          return el('div', { className: 'ent-pool-box' }, [
            el('div', { className: 'ent-pool-box-hdr ' + fam }, [
              el('span', { text: fam === 'claude' ? 'Claude Pool' : 'Gemini Pool' }),
              el('span', { className: 'ent-badge ' + (fam === 'claude' ? 'warn' : 'accent'), text: fam.toUpperCase() }),
            ]),
            el('div', { className: 'ent-donut-row' }, items.map((b) => {
              const pct = Math.max(0, Math.min(100, Math.round(Number(b.percent || 0))));
              const cls = pct >= 50 ? 'ok' : (pct >= 20 ? 'warn' : 'err');
              const r = 30;
              const circ = 2 * Math.PI * r;
              const offset = circ * (1 - pct / 100);
              const svgNS = 'http://www.w3.org/2000/svg';
              const svg = document.createElementNS(svgNS, 'svg');
              svg.setAttribute('viewBox', '0 0 72 72');
              svg.setAttribute('class', 'ent-donut-svg');
              const tr = document.createElementNS(svgNS, 'circle');
              tr.setAttribute('cx', '36'); tr.setAttribute('cy', '36'); tr.setAttribute('r', String(r));
              tr.setAttribute('class', 'ent-donut-track');
              const arc = document.createElementNS(svgNS, 'circle');
              arc.setAttribute('cx', '36'); arc.setAttribute('cy', '36'); arc.setAttribute('r', String(r));
              arc.setAttribute('class', 'ent-donut-arc ' + cls);
              arc.setAttribute('stroke-dasharray', circ.toFixed(2));
              arc.setAttribute('stroke-dashoffset', offset.toFixed(2));
              svg.appendChild(tr); svg.appendChild(arc);
              return el('div', { className: 'ent-donut-card' }, [
                el('div', { className: 'ent-donut-wrap' }, [svg, el('div', { className: 'ent-donut-pct', text: pct + '%' })]),
                el('div', { className: 'ent-donut-meta' }, [
                  el('div', { className: 'ent-donut-lbl', text: b.label || b.window }),
                  el('div', { className: 'ent-donut-reset', text: `${fmtTok(b.remaining_tokens)} / ${fmtTok(b.limit_tokens)}` }),
                ]),
              ]);
            })),
          ]);
        })),
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'Allowed Models & Per-Model Quotas' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [el('th', { text: 'Model' }), el('th', { text: 'Remaining' }), el('th', { text: '5h' }), el('th', { text: 'Weekly' }), el('th', { text: 'Reset' })])]),
            el('tbody', {}, (q.model_quotas || []).map((m) => el('tr', {}, [
              el('td', { className: 'ent-mono', text: m.model_id }),
              el('td', { text: m.remaining_pct + '%' }),
              el('td', { text: m.limit_5h_tokens ? `${fmtTok(m.used_5h_tokens)} / ${fmtTok(m.limit_5h_tokens)}` : 'Global 5h' }),
              el('td', { text: m.limit_weekly_tokens ? `${fmtTok(m.used_weekly_tokens)} / ${fmtTok(m.limit_weekly_tokens)}` : 'Global Weekly' }),
              el('td', { className: 'ent-muted', text: m.reset_time }),
            ]))),
          ]),
        ]),
      ]),
      el('div', { className: 'ent-card' }, [
        el('h3', { text: 'My Active Client Tokens' }),
        el('div', { className: 'ent-table-wrap' }, [
          el('table', { className: 'ent-table' }, [
            el('thead', {}, [el('tr', {}, [el('th', { text: 'Prefix' }), el('th', { text: 'Label' }), el('th', { text: 'Last IP' }), el('th', { text: 'Status' }), el('th', { text: '' })])]),
            el('tbody', {}, (state.tokens || []).map((t) => {
              const confirming = Boolean(state.confirmRevokeToken[t.id]);
              const actionCell = t.revoked_at
                ? null
                : (!confirming
                    ? el('button', {
                        className: 'ent-btn sm danger', text: 'Revoke',
                        onClick: () => { state.confirmRevokeToken[t.id] = true; render(); },
                      })
                    : el('div', { className: 'ent-row' }, [
                        el('button', {
                          className: 'ent-btn sm danger', text: 'Confirm Revoke',
                          onClick: async () => {
                            delete state.confirmRevokeToken[t.id];
                            const r = await api('/enterprise/api/me/tokens/' + t.id, 'DELETE');
                            state.msg = r.ok ? 'Token revoked.' : (r.error || 'Failed to revoke token');
                            state.msgErr = !r.ok;
                            await loadAll();
                          },
                        }),
                        el('button', {
                          className: 'ent-btn sm secondary', text: 'Cancel',
                          onClick: () => { delete state.confirmRevokeToken[t.id]; render(); },
                        }),
                      ]));
              return el('tr', {}, [
                el('td', { className: 'ent-mono', text: t.token_prefix + '...' }),
                el('td', { text: t.label }),
                el('td', { text: t.last_ip || '-' }),
                el('td', {}, [el('span', { className: 'ent-badge ' + (t.revoked_at ? 'err' : 'ok'), text: t.revoked_at ? 'revoked' : 'active' })]),
                el('td', {}, [actionCell]),
              ]);
            })),
          ]),
        ]),
      ]),
    ]);

    const curP = el('input', { className: 'ent-input', type: 'password', placeholder: 'Current password', autocomplete: 'current-password' });
    const newP = el('input', { className: 'ent-input', type: 'password', placeholder: 'New password (12+ chars)', autocomplete: 'new-password' });
    const pwTotp = el('input', { className: 'ent-input', placeholder: '2FA Code (if enabled)', autocomplete: 'one-time-code' });
    const totpCode = el('input', { className: 'ent-input', placeholder: '6-digit TOTP code', autocomplete: 'one-time-code' });
    wrap.appendChild(el('div', { className: 'ent-card ent-col' }, [
      el('h3', { text: 'Account Security' }),
      el('div', { className: 'ent-row' }, [
        curP, newP, pwTotp,
        el('button', {
          className: 'ent-btn sm', text: 'Change Password',
          onClick: async () => {
            const payload = { current_password: curP.value, new_password: newP.value };
            if (pwTotp.value.trim()) payload.totp_code = pwTotp.value.trim();
            const r = await api('/enterprise/api/me/password', 'POST', payload);
            state.msg = r.ok ? 'Password changed. Please sign in again.' : (r.error || 'Failed');
            state.msgErr = !r.ok;
            if (r.ok) state.authed = false;
            render();
          },
        }),
      ]),
      el('div', { className: 'ent-row' }, [
        el('button', {
          className: 'ent-btn sm secondary', text: 'Setup 2FA (TOTP)',
          onClick: async () => {
            const r = await api('/enterprise/api/me/totp/setup', 'POST', {});
            if (r.ok) { state.totpSecret = r.secret || ''; state.totpURI = r.otpauth_uri || ''; render(); }
            else { state.msg = r.error || 'Failed to initialize 2FA setup'; state.msgErr = true; render(); }
          },
        }),
      ]),
      state.totpSecret ? el('div', { className: 'ent-step-box ent-col' }, [
        el('div', { className: 'ent-muted', text: 'Add this secret or OTPAuth URI to Google Authenticator, Bitwarden, or Authy:' }),
        el('div', { className: 'ent-row' }, [
          el('span', { className: 'ent-mono', text: 'Secret: ' + state.totpSecret }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy Secret', onClick: () => copyText(state.totpSecret, '2FA secret copied.') }),
        ]),
        state.totpURI ? el('div', { className: 'ent-row' }, [
          el('input', {
            className: 'ent-copy-input', type: 'text', value: state.totpURI, readOnly: true,
            onClick: (e) => e.target.select(),
          }),
          el('button', { className: 'ent-btn sm secondary', text: 'Copy OTPAuth URI', onClick: () => copyText(state.totpURI, 'OTPAuth URI copied.') }),
        ]) : null,
        el('div', { className: 'ent-row' }, [
          totpCode,
          el('button', {
            className: 'ent-btn sm', text: 'Verify & Enable 2FA',
            onClick: async () => {
              const r = await api('/enterprise/api/me/totp/enable', 'POST', { code: totpCode.value });
              state.msg = r.ok ? '2FA enabled!' : (r.error || 'Invalid code');
              state.msgErr = !r.ok;
              if (r.ok) { state.totpSecret = ''; state.totpURI = ''; }
              render();
            },
          }),
          el('button', {
            className: 'ent-btn sm secondary', text: 'Cancel',
            onClick: () => { state.totpSecret = ''; state.totpURI = ''; render(); },
          }),
        ]),
      ]) : null,
    ]));
    app.appendChild(wrap);
  }

  init();
})();
