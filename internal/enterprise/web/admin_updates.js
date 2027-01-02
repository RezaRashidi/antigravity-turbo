(function () {
  'use strict';

  const NS = window.__agyEntAdmin;
  const {
    state,
    el,
    api,
    copyText,
    statCard,
    setMsg,
    stopUpdateTimer,
    render,
  } = NS;

  function isUpdateActive(info) {
    if (!info || !info.status) return false;
    const st = info.status;
    if (st.updating) return true;
    const stage = String(st.stage || '').toLowerCase();
    return stage === 'checking' || stage === 'downloading' || stage === 'smoke_testing' || stage === 'installing' || stage === 'reloading' || stage === 'restarting';
  }

  function syncUpdateTimer() {
    stopUpdateTimer();
    if (!state.authed || state.tab !== 'updates') return;
    if (!isUpdateActive(state.updateInfo)) return;

    state.updatePollTimer = setInterval(async () => {
      if (!state.authed || state.tab !== 'updates') {
        stopUpdateTimer();
        return;
      }
      try {
        const r = await api('/enterprise/api/admin/update?status=1', 'GET');
        if (r.data && r.data.ok) {
          const prevPid = state.updateInfo && state.updateInfo.pid;
          state.updateInfo = r.data;
          const st = r.data.status || {};
          if (!isUpdateActive(r.data)) {
            stopUpdateTimer();
            state.updateBusy = false;
            if (st.stage === 'done') {
              const sw = prevPid && r.data.pid && prevPid !== r.data.pid
                ? ` (PID ${prevPid} → ${r.data.pid}, zero dropped requests)`
                : '';
              setMsg((st.message || `Updated to v${r.data.current_version}`) + sw, false);
              return;
            }
            if (st.stage === 'error') {
              setMsg((st.rolled_back ? 'Auto-rolled back safely: ' : 'Update failed: ') + (st.error || 'unknown error'), true);
              return;
            }
            if (st.stage === 'up_to_date') {
              setMsg(st.message || `Already up to date (v${r.data.current_version}).`, false);
              return;
            }
          }
          render();
        }
      } catch (_) {
        // Transient network hiccup during non-ZD restart on Windows; keep polling.
      }
    }, 1200);
  }

  function renderUpdates() {
    const info = state.updateInfo || {};
    const st = info.status || {};
    const curVer = info.current_version || '-';
    const latVer = info.latest_version || curVer;
    const updAvail = Boolean(info.update_available);
    const writable = info.writable !== false;
    const zdReady = Boolean(info.zero_downtime_capable);
    const active = isUpdateActive(info);
    const activeStreams = Number(info.active_streams || 0);
    const prog = Math.max(0, Math.min(100, Number(st.progress || 0)));
    const stage = String(st.stage || 'idle');

    const pwIn = el('input', {
      className: 'ent-input',
      type: 'password',
      placeholder: 'Admin Password (step-up)',
      autocomplete: 'current-password',
    });
    const totpIn = el('input', {
      className: 'ent-input',
      placeholder: 'Current 2FA TOTP code',
      autocomplete: 'one-time-code',
    });
    const drainIn = el('input', {
      className: 'ent-input',
      type: 'number',
      min: '5',
      max: '900',
      value: state.updateDrainSec || '120',
      placeholder: '120',
      onInput: (e) => { state.updateDrainSec = e.target.value; },
    });
    const forceChk = el('input', {
      type: 'checkbox',
      className: 'ent-chk',
      checked: Boolean(state.updateForce),
      onChange: (e) => { state.updateForce = e.target.checked; },
    });

    const stepUpPayload = () => {
      const p = {
        drain_timeout_sec: Math.max(5, Math.min(900, Number(state.updateDrainSec) || 120)),
      };
      if (pwIn.value) p.step_up_password = pwIn.value;
      if (state.adminTotpEnabled && totpIn.value.trim()) p.step_up_totp = totpIn.value.trim();
      return p;
    };

    const stats = el('div', { className: 'ent-grid' }, [
      statCard('Running Version', `v${curVer}`, `PID ${info.pid || '-'} · ${info.os || ''}/${info.arch || ''}`),
      statCard(
        'Latest Release',
        `v${latVer}`,
        updAvail ? 'Update available' : (info.check_error ? 'Check warning' : 'Up to date'),
      ),
      statCard(
        'Switchover Mode',
        zdReady ? 'Zero-Downtime' : (info.os === 'windows' ? 'Graceful Drain' : 'Standalone'),
        zdReady ? 'Socket FD handoff + SSE drain' : 'Run `enterprise serve` for FD handoff',
      ),
      statCard(
        'Live Streams',
        String(activeStreams),
        activeStreams > 0 ? 'Will finish cleanly during drain' : 'Idle — instant drain',
      ),
    ]);

    const progCls = stage === 'error' ? 'err' : (stage === 'reloading' ? 'warn' : 'ok');
    const progressBox = (active || stage === 'done' || stage === 'error' || stage === 'up_to_date')
      ? el('div', { className: 'ent-manage-sec ent-col' }, [
          el('div', { className: 'ent-row ent-between' }, [
            el('strong', { text: `Status: ${stage.replace(/_/g, ' ').toUpperCase()}` }),
            el('span', { className: 'ent-muted', text: `${prog}%` }),
          ]),
          el('progress', { className: 'ent-progress ' + progCls, max: 100, value: prog }),
          st.message ? el('div', { className: 'ent-muted ent-wrap-anywhere', text: st.message }) : null,
          st.error ? el('div', { className: 'ent-msg err ent-wrap-anywhere', text: (st.rolled_back ? '[Auto-Rolled Back] ' : '') + st.error }) : null,
        ])
      : null;

    const sandboxNotice = !writable
      ? el('div', { className: 'ent-manage-sec ent-col' }, [
          el('div', { className: 'ent-row' }, [
            el('span', { className: 'ent-badge warn', text: 'READ-ONLY SANDBOX' }),
            el('strong', { text: 'Binary protected by OS sandbox (ProtectSystem=strict)' }),
          ]),
          el('div', { className: 'ent-muted ent-wrap-anywhere', text: info.writable_reason || 'Service user cannot overwrite executable directly.' }),
          el('div', { className: 'ent-code-box', text: info.cli_command || 'sudo antigravity-turbo enterprise update --data-dir /var/lib/antigravity-hub && sudo systemctl reload antigravity-hub' }),
          el('div', { className: 'ent-row' }, [
            el('button', {
              className: 'ent-btn sm secondary',
              text: 'Copy Zero-Downtime SSH Command',
              onClick: () => copyText(info.cli_command || 'sudo antigravity-turbo enterprise update --data-dir /var/lib/antigravity-hub && sudo systemctl reload antigravity-hub', 'SSH update command copied.'),
            }),
          ]),
        ])
      : null;

    const updateExplainCard = updAvail
      ? el('div', { className: 'ent-step-box ent-col', 'data-update-avail-banner': '1' }, [
          el('div', { className: 'ent-row ent-between' }, [
            el('div', { className: 'ent-row' }, [
              el('span', { className: 'ent-badge warn', text: 'NEW RELEASE AVAILABLE' }),
              el('strong', { text: `v${latVer} is available on GitHub Releases (currently running v${curVer})` }),
            ]),
            info.release_url ? el('a', { className: 'ent-btn sm secondary', href: info.release_url, target: '_blank', rel: 'noopener noreferrer', text: 'View Changelog' }) : null,
          ]),
          el('div', {
            className: 'ent-muted ent-wrap-anywhere',
            text: writable
              ? 'A newer Antigravity Turbo binary has been published. Enter your admin password below and click "Upgrade to Latest Release" to download with SHA-256 verification and perform a zero-downtime handoff without disconnecting active chats.'
              : 'A newer Antigravity Turbo binary has been published, but this systemd unit runs in a read-only sandbox (ProtectSystem=strict). Run the zero-downtime SSH update command shown below on the server to upgrade safely.',
          }),
        ])
      : el('div', { className: 'ent-manage-sec ent-row ent-between', 'data-update-uptodate-banner': '1' }, [
          el('div', { className: 'ent-row' }, [
            el('span', { className: 'ent-badge ok', text: 'UP TO DATE' }),
            el('span', { className: 'ent-muted', text: `Server binary v${curVer} matches the latest checked GitHub release (v${latVer}).` }),
          ]),
          info.check_error ? el('span', { className: 'ent-badge warn', text: 'Last check warning: ' + info.check_error }) : null,
        ]);

    return el('div', {}, [
      el('div', { className: 'ent-page-hdr' }, [
        el('div', { className: 'ent-row' }, [
          el('h2', { className: 'ent-page-title', text: 'System & Updates' }),
          updAvail ? el('span', { className: 'ent-badge warn', text: `v${latVer} AVAILABLE` }) : el('span', { className: 'ent-badge ok', text: 'UP TO DATE' }),
          zdReady ? el('span', { className: 'ent-badge accent', text: 'ZERO-DOWNTIME READY' }) : null,
        ]),
        el('div', { className: 'ent-row' }, [
          info.release_url ? el('a', { className: 'ent-btn sm secondary', href: info.release_url, target: '_blank', rel: 'noopener noreferrer', text: 'Release Notes' }) : null,
          el('button', {
            className: 'ent-btn sm secondary',
            disabled: state.updateBusy || active,
            text: state.updateBusy ? 'Checking...' : 'Check for Updates',
            onClick: async () => {
              state.updateBusy = true;
              render();
              const r = await api('/enterprise/api/admin/update?force=1', 'GET');
              state.updateBusy = false;
              if (r.data && r.data.ok) {
                state.updateInfo = r.data;
                setMsg(
                  r.data.update_available
                    ? `New release v${r.data.latest_version} available (SHA-256 verified).`
                    : (r.data.check_error ? `Check warning: ${r.data.check_error}` : `Server is up to date (v${r.data.current_version}).`),
                  Boolean(r.data.check_error && !r.data.update_available),
                );
              } else {
                setMsg((r.data && r.data.error) || 'Failed to check updates', true);
              }
            },
          }),
        ]),
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        updateExplainCard,
        stats,
        el('div', { className: 'ent-muted ent-wrap-anywhere', text: `Executable: ${info.binary_path || '-'} · Update proxy: ${info.update_proxy || 'direct'} · Downloads route through Enterprise outbound proxy with mandatory SHA-256 + binary magic verification, pre-swap smoke test, and automatic rollback if the new worker fails readiness.` }),
        sandboxNotice,
        progressBox,
      ]),
      el('div', { className: 'ent-card ent-col' }, [
        el('h3', { text: 'Zero-Downtime Upgrade & Worker Reload' }),
        el('div', { className: 'ent-muted', text: 'Active CloudCode SSE chats finish naturally on the retiring worker while all new requests route immediately to the newly promoted worker over the inherited TCP socket (0 dropped requests, 0 logouts).' }),
        el('div', { className: 'ent-grid2' }, [
          el('div', { className: 'ent-field' }, [
            el('label', { className: 'ent-label', text: 'Graceful SSE Drain Timeout (seconds, 5–900)' }),
            drainIn,
          ]),
          el('div', { className: 'ent-field' }, [
            el('label', { className: 'ent-label', text: 'Options' }),
            el('label', { className: 'ent-row' }, [forceChk, 'Force re-download even if already on latest version']),
          ]),
        ]),
        el('div', { className: 'ent-row' }, [
          pwIn,
          state.adminTotpEnabled ? totpIn : null,
        ]),
        el('div', { className: 'ent-row' }, [
          el('button', {
            className: 'ent-btn',
            disabled: !writable || active || state.updateBusy,
            text: active ? 'Update in Progress...' : (zdReady ? 'Zero-Downtime Update & Switchover' : 'Update Server Binary'),
            onClick: async () => {
              const payload = Object.assign(stepUpPayload(), {
                force: Boolean(state.updateForce),
                restart: true,
              });
              state.updateBusy = true;
              render();
              const r = await api('/enterprise/api/admin/update/apply', 'POST', payload);
              state.updateBusy = false;
              if (r.data && r.data.ok) {
                if (state.updateInfo) state.updateInfo.status = r.data.status;
                setMsg('Zero-downtime update started — tracking progress...', false);
                syncUpdateTimer();
              } else {
                setMsg((r.data && r.data.error) || 'Failed to start server update', true);
              }
            },
          }),
          el('button', {
            className: 'ent-btn secondary',
            disabled: !zdReady || active || state.updateBusy,
            text: 'Zero-Downtime Reload (Recycle Worker)',
            onClick: async () => {
              const payload = stepUpPayload();
              state.updateBusy = true;
              render();
              const r = await api('/enterprise/api/admin/update/restart', 'POST', payload);
              state.updateBusy = false;
              if (r.data && r.data.ok) {
                if (state.updateInfo) {
                  state.updateInfo.status = {
                    updating: true,
                    stage: 'reloading',
                    progress: 90,
                    message: 'Performing zero-downtime worker reload...',
                  };
                }
                setMsg('Zero-downtime reload triggered — active streams will finish cleanly.', false);
                syncUpdateTimer();
              } else {
                setMsg((r.data && r.data.error) || 'Reload failed', true);
              }
            },
          }),
        ]),
      ]),
    ]);
  }

  NS.renderUpdates = renderUpdates;
  NS.syncUpdateTimer = syncUpdateTimer;
})();
