// Antigravity Multi-Account UI: VPN / Proxy Status Pill & SOCKS5 Settings Modal (Pure-DOM, Zero innerHTML)
(function initVpnBannerModule() {
    if (typeof window === 'undefined' || typeof document === 'undefined') return;
    if (window.__antigravityVpnBannerInit) return;
    window.__antigravityVpnBannerInit = true;

    const apiH = () => window.__AGY_ROUTER_HOST__ || (typeof localStorage !== 'undefined' ? localStorage.getItem('agy_router_host') : '') || 'http://127.0.0.1:41999';

    function agyVpnFetch(url, opts) {
        const hdr = Object.assign({}, (opts && opts.headers) || {});
        const tok = (typeof window !== 'undefined' && (window.__AGY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN__ || window.__ANTIGRAVITY_SESSION_TOKEN)) || '';
        if (tok && !hdr['X-Agy-Session-Token']) hdr['X-Agy-Session-Token'] = String(tok).trim();
        return fetch(url, Object.assign({}, opts || {}, { headers: hdr }));
    }

    let lastStatus = null;
    let dismissedAtDisconnect = false;
    let pollTimer = null;
    let modalOpen = false;
    let scanningNow = false;
    let lastBannerSig = '';
    const vpnScope = (typeof window !== 'undefined' && window.__AntigravityRuntimeTS?.DisposableScope)
        ? new window.__AntigravityRuntimeTS.DisposableScope()
        : null;

    function detectProxyDarkTheme() {
        try {
            const pref = typeof localStorage !== 'undefined' ? localStorage.getItem('agy_turbo_theme') : '';
            if (pref === 'dark') return true;
            if (pref === 'light') return false;
            const wb = typeof document.querySelector === 'function' ? document.querySelector('.monaco-workbench') : null;
            if (wb) {
                if (wb.classList?.contains('vs') && !wb.classList?.contains('vs-dark') && !wb.classList?.contains('hc-black')) return false;
                if (wb.classList?.contains('vs-dark') || wb.classList?.contains('hc-black')) return true;
            }
            const rootEl = document.documentElement;
            const bodyEl = document.body;
            if (rootEl?.classList?.contains('light') || bodyEl?.classList?.contains('light') || rootEl?.getAttribute?.('data-theme') === 'light' || bodyEl?.getAttribute?.('data-theme') === 'light') return false;
            if (rootEl?.classList?.contains('dark') || bodyEl?.classList?.contains('dark') || rootEl?.getAttribute?.('data-theme') === 'dark' || bodyEl?.getAttribute?.('data-theme') === 'dark') return true;
            const mainSample = typeof document.querySelector === 'function' ? document.querySelector('#root, #app, main') : null;
            const samples = [bodyEl, rootEl, wb, mainSample].filter(Boolean);
            for (const el of samples) {
                const bg = typeof getComputedStyle === 'function' ? getComputedStyle(el).backgroundColor : '';
                const m = bg && bg.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?/i);
                if (m && (m[4] === undefined || Number(m[4]) > 0.1)) {
                    const lum = (0.2126 * Number(m[1]) + 0.7152 * Number(m[2]) + 0.0722 * Number(m[3])) / 255;
                    return lum < 0.5;
                }
            }
        } catch (_) {}
        return typeof window.matchMedia === 'function' ? window.matchMedia('(prefers-color-scheme: dark)').matches : true;
    }

    function applyProxyThemeClass(el) {
        if (!el) return;
        const dark = detectProxyDarkTheme();
        const themeCls = dark ? 'agy-theme-dark' : 'agy-theme-light';
        const oppositeCls = dark ? 'agy-theme-light' : 'agy-theme-dark';
        if (el.classList && typeof el.classList.toggle === 'function') {
            el.classList.toggle('agy-theme-dark', dark);
            el.classList.toggle('agy-theme-light', !dark);
        } else {
            const parts = String(el.className || '').split(/\s+/).filter((c) => c && c !== oppositeCls && c !== themeCls);
            parts.push(themeCls);
            el.className = parts.join(' ');
        }
        if (el.style) el.style.colorScheme = dark ? 'dark' : 'light';
    }

    function domEl(tag, opts, children) {
        const node = document.createElement(tag);
        if (opts) {
            if (opts.id) node.id = opts.id;
            if (opts.className) node.className = opts.className;
            if (opts.style && node.style) node.style.cssText = opts.style;
            if (opts.text !== undefined) node.textContent = String(opts.text);
            if (opts.type) node.type = opts.type;
            if (opts.value !== undefined) node.value = String(opts.value);
            if (opts.placeholder !== undefined) node.placeholder = String(opts.placeholder);
            if (opts.attrs && typeof node.setAttribute === 'function') {
                for (const [k, v] of Object.entries(opts.attrs)) {
                    if (v !== undefined && v !== null) node.setAttribute(k, String(v));
                }
            }
        }
        if (Array.isArray(children) && typeof node.appendChild === 'function') {
            for (const c of children) {
                if (c === null || c === undefined || c === false) continue;
                node.appendChild(typeof c === 'string' ? document.createTextNode(c) : c);
            }
        }
        return node;
    }

    async function fetchProxyStatus() {
        try {
            const ac = typeof AbortController !== 'undefined' ? new AbortController() : null;
            const tid = ac ? setTimeout(() => ac.abort(), 4000) : null;
            const res = await agyVpnFetch(apiH() + '/api/multi-account/proxy-status', ac ? { signal: ac.signal } : undefined);
            if (tid) clearTimeout(tid);
            if (!res.ok) return null;
            return await res.json();
        } catch (_) {
            return null;
        }
    }

    async function triggerProxyScan(opts) {
        if (scanningNow) return null;
        scanningNow = true;
        renderBanner(lastStatus);
        try {
            const switchToAuto = !(opts && opts.switchToAuto === false);
            const res = await agyVpnFetch(apiH() + '/api/multi-account/proxy-scan', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ allowDirect: true, switchToAuto }),
            });
            const out = await res.json();
            if (out?.status) {
                lastStatus = out.status;
                if (out.ok) {
                    dismissedAtDisconnect = false;
                    try { window.__antigravityRefreshModels?.(); } catch (_) {}
                }
            }
            return out;
        } catch (_) {
            return null;
        } finally {
            scanningNow = false;
            renderBanner(lastStatus);
        }
    }

    function removeBanner() {
        document.getElementById('agy-vpn-banner')?.remove();
    }

    function formatProxySummary(st) {
        const isDns = st?.config?.mode === 'dns' || st?.mode === 'dns';
        const dnsSum = st?.config?.dns_summary || (String(st?.activeProxy || '').startsWith('dns://') ? st.activeProxy : '');
        const hasProxy = st?.activeProxy && st.activeProxy !== 'direct' && st.activeProxy !== 'auto';
        const tunName = st?.tun?.primaryInterface || 'TUN';
        const via = isDns && dnsSum
            ? dnsSum
            : (hasProxy
                ? st.activeProxy
                : (st?.viaTun || st?.tun?.active ? `TUN (${tunName})` : 'Direct (no proxy)'));
        const rawErr = st?.lastError
            ? String(st.lastError).replace(/^(?:Get|Post|Head|Put|Delete|Patch)\s+"[^"]+":\s*/i, '').trim()
            : '';
        const reason = st?.lastStatusCode === 403
            ? 'HTTP 403'
            : (rawErr ? rawErr.slice(0, 64) : 'Unreachable');
        return { via, reason };
    }

    function formatDiagCopy(st, via, reason) {
        const ds = String(st?.diagState || '');
        const sug = st?.suggestedProxy ? ` · Open port found: ${st.suggestedProxy}` : '';
        switch (ds) {
            case 'local_network_down':
                return {
                    title: 'No Wi-Fi / Local Network',
                    sub: 'Device offline (not a VPN/proxy error) · Local chats still accessible',
                    pill: 'No Wi-Fi / LAN connection',
                };
            case 'internet_down':
                return {
                    title: 'Internet Outage (ISP / WAN Down)',
                    sub: 'Direct internet unreachable (not a VPN/proxy error) · Local chats still accessible',
                    pill: 'Internet outage (ISP/WAN down)',
                };
            case 'proxy_local_down':
                return {
                    title: `Proxy App Closed (${via})`,
                    sub: `Internet is online, local proxy port refused connection${sug}`,
                    pill: `Proxy app closed (${via})`,
                };
            case 'vpn_tunnel_down':
                return {
                    title: st?.diagSubReason === 'vpn_exit_blocked_403'
                        ? 'VPN Exit IP Blocked by Google (HTTP 403)'
                        : `VPN / Proxy Tunnel Down (${reason})`,
                    sub: st?.diagSubReason === 'vpn_exit_blocked_403'
                        ? `${via} · Internet is online — switch VPN server/location`
                        : `${via} · Internet is online, VPN server unreachable${sug}`,
                    pill: st?.diagSubReason === 'vpn_exit_blocked_403'
                        ? 'VPN exit IP blocked (403)'
                        : `VPN tunnel down (${via})`,
                };
            case 'google_geo_or_filter_blocked':
                return {
                    title: `VPN Off — Google Blocked (${reason})`,
                    sub: `Internet is online · Enable VPN/TUN or local proxy${sug}`,
                    pill: 'VPN off (Google blocked on direct ISP)',
                };
            default:
                return {
                    title: `Proxy disconnected (${reason})`,
                    sub: `${via} · Local chats still accessible`,
                    pill: `Proxy offline (${st?.lastError || 'HTTP 403'})`,
                };
        }
    }

    function updateProxyPillIndicator(st) {
        const dot = document.getElementById('agy-proxy-pill-dot');
        const proxyBtn = document.getElementById('agy-acc-proxy');
        const entScope = st?.enterpriseScope || '';
        if (dot && dot.style) {
            dot.style.background = (entScope === 'lan')
                ? 'var(--agy-green, #047857)'
                : (st?.vpnStatus === 'vpn_disconnected'
                    ? 'var(--agy-red, #b91c1c)'
                    : (st?.vpnStatus === 'ok' ? 'var(--agy-green, #047857)' : 'var(--agy-amber, #b45309)'));
        }
        if (proxyBtn && typeof proxyBtn.setAttribute === 'function') {
            let stateLabel;
            if (entScope === 'lan') {
                stateLabel = `Enterprise LAN (${st?.targetHost || 'direct'})`;
            } else if (entScope === 'domain') {
                stateLabel = st?.vpnStatus === 'vpn_disconnected'
                    ? `Enterprise Hub unreachable (${st?.lastError || 'error'})`
                    : `Enterprise Hub connected (${st?.targetHost || 'domain'})`;
            } else {
                const { via, reason } = formatProxySummary(st);
                const dc = formatDiagCopy(st, via, reason);
                stateLabel = st?.vpnStatus === 'vpn_disconnected'
                    ? dc.pill
                    : (st?.vpnStatus === 'ok' ? `Proxy connected (${via})` : `Proxy (${via})`);
            }
            proxyBtn.setAttribute('title', stateLabel);
            for (const node of proxyBtn.childNodes || []) {
                if (node && node.nodeType === 3) {
                    const isDns = st?.config?.mode === 'dns' || st?.mode === 'dns';
                    const hasProxy = st?.activeProxy && st.activeProxy !== 'direct' && st.activeProxy !== 'auto';
                    node.textContent = entScope === 'lan'
                        ? 'Proxy (LAN)'
                        : (isDns ? 'Proxy (DNS)' : ((!hasProxy && st?.tun?.active) ? 'Proxy (TUN)' : 'Proxy'));
                    break;
                }
            }
        }
    }

    function stopBannerDrag(el) {
        if (!el || typeof el.addEventListener !== 'function') return;
        for (const evt of ['pointerdown', 'mousedown', 'click']) {
            el.addEventListener(evt, (ev) => {
                if (typeof ev.stopPropagation === 'function') ev.stopPropagation();
            });
        }
    }

    function renderBanner(st) {
        if (!document.body) return;
        updateProxyPillIndicator(st);
        const entScope = st?.enterpriseScope || '';
        if (entScope === 'lan' || (st && typeof st.accountsCount === 'number' && st.accountsCount === 0)) {
            dismissedAtDisconnect = false;
            lastBannerSig = '';
            removeBanner();
            return;
        }
        const isDisconnected = Boolean(st && st.vpnStatus === 'vpn_disconnected');
        if (!isDisconnected) {
            dismissedAtDisconnect = false;
            lastBannerSig = '';
            removeBanner();
            return;
        }
        if (dismissedAtDisconnect) {
            lastBannerSig = '';
            removeBanner();
            return;
        }
        const isEntDomain = entScope === 'domain';
        const sig = `${st.vpnStatus || ''}|${st.diagState || ''}|${st.diagSubReason || ''}|${st.suggestedProxy || ''}|${entScope}|${st.targetHost || ''}|${st.activeProxy || ''}|${st.viaTun ? 1 : 0}|${st.tun?.active ? 1 : 0}|${st.tun?.primaryInterface || ''}|${st.lastStatusCode || ''}|${st.lastError || ''}|${st.scanning ? 1 : 0}|${scanningNow ? 1 : 0}|${dismissedAtDisconnect ? 1 : 0}`;
        const existingBar = document.getElementById('agy-vpn-banner');
        if (existingBar && sig === lastBannerSig) {
            applyProxyThemeClass(existingBar);
            return;
        }
        lastBannerSig = sig;

        let bar = document.getElementById('agy-vpn-banner');
        if (!bar) {
            bar = domEl('div', { id: 'agy-vpn-banner', className: 'agy-vpn-banner', attrs: { dir: 'ltr', role: 'alert' } });
            stopBannerDrag(bar);
            document.body.appendChild(bar);
        }
        applyProxyThemeClass(bar);

        const { via, reason } = formatProxySummary(st);
        const diagCopy = formatDiagCopy(st, via, reason);
        const titleText = isEntDomain
            ? `Enterprise Hub unreachable (${reason})`
            : diagCopy.title;
        const subText = isEntDomain
            ? `${st.targetHost || via} · Local chats still accessible`
            : diagCopy.sub;

        const scanBtn = domEl('button', {
            type: 'button',
            className: 'agy-vpn-btn primary',
            text: (scanningNow || st.scanning) ? (isEntDomain ? 'Checking...' : 'Scanning...') : (isEntDomain ? 'Retry' : 'Scan & Fix'),
        });
        scanBtn.disabled = Boolean(scanningNow || st.scanning);
        scanBtn.addEventListener('click', (ev) => {
            if (ev && typeof ev.stopPropagation === 'function') ev.stopPropagation();
            void triggerProxyScan();
        });

        const cfgBtn = domEl('button', {
            type: 'button',
            className: 'agy-vpn-btn',
            text: 'Proxy Settings',
        });
        cfgBtn.addEventListener('click', (ev) => {
            if (ev && typeof ev.stopPropagation === 'function') ev.stopPropagation();
            openProxySettingsModal();
        });

        const closeBtn = domEl('button', {
            type: 'button',
            className: 'agy-vpn-close',
            text: '×',
            attrs: { title: 'Dismiss until connection changes', 'aria-label': 'Dismiss proxy alert' },
        });
        closeBtn.addEventListener('click', (ev) => {
            if (ev && typeof ev.stopPropagation === 'function') ev.stopPropagation();
            dismissedAtDisconnect = true;
            removeBanner();
        });

        const actionNodes = isEntDomain ? [scanBtn, closeBtn] : [scanBtn, cfgBtn, closeBtn];
        bar.replaceChildren(
            domEl('div', { className: 'agy-vpn-msg-col' }, [
                domEl('div', { className: 'agy-vpn-title' }, [
                    domEl('span', { className: 'agy-vpn-dot' }),
                    domEl('span', { text: titleText }),
                ]),
                domEl('div', { className: 'agy-vpn-sub', text: subText }),
            ]),
            domEl('div', { className: 'agy-vpn-actions' }, actionNodes)
        );
    }

    function openProxySettingsModal() {
        const prevModal = document.getElementById('agy-proxy-modal-backdrop');
        if (prevModal) {
            if (typeof prevModal.__agyClose === 'function') prevModal.__agyClose();
            else prevModal.remove();
        }
        modalOpen = true;

        const cfg = lastStatus?.config || { mode: 'auto', protocol: 'socks5', host: '127.0.0.1', port: 1080, username: '', hasPassword: false, dns_servers: [], dns_bootstrap: '', dns_prefer_ipv4: true };

        const backdrop = domEl('div', {
            id: 'agy-proxy-modal-backdrop',
            className: 'agy-proxy-backdrop',
            attrs: { dir: 'ltr' },
        });
        applyProxyThemeClass(backdrop);
        const card = domEl('div', { className: 'agy-proxy-card', attrs: { role: 'dialog', 'aria-label': 'Proxy & DNS Settings' } });

        const modalScope = (typeof window !== 'undefined' && window.__AntigravityRuntimeTS?.DisposableScope)
            ? new window.__AntigravityRuntimeTS.DisposableScope()
            : null;
        let modalRefreshTid = null;
        const close = () => {
            modalOpen = false;
            if (modalRefreshTid) {
                clearTimeout(modalRefreshTid);
                modalRefreshTid = null;
            }
            if (modalScope) modalScope.dispose();
            else if (typeof window.removeEventListener === 'function') window.removeEventListener('keydown', onEsc);
            backdrop.remove();
        };
        const onEsc = (ev) => {
            if (ev.key === 'Escape') close();
        };
        if (modalScope) modalScope.on(window, 'keydown', onEsc);
        else if (typeof window.addEventListener === 'function') window.addEventListener('keydown', onEsc);
        backdrop.__agyClose = close;

        const hdrTitle = domEl('div', { className: 'agy-proxy-title-wrap' }, [
            domEl('div', { className: 'agy-proxy-title', text: 'Proxy & Connection Settings' }),
            domEl('div', { className: 'agy-proxy-subtitle', text: 'Route Google upstream traffic via TUN VPN, Anti-Sanction / Custom DNS, SOCKS5, or HTTP proxy' }),
        ]);
        const hdrClose = domEl('button', { type: 'button', className: 'agy-vpn-close', text: '×', attrs: { title: 'Close' } });
        hdrClose.addEventListener('click', close);
        const hdr = domEl('div', { className: 'agy-proxy-hdr' }, [hdrTitle, hdrClose]);

        const statusBadge = domEl('div', { className: 'agy-proxy-status-box' });
        const tunNote = domEl('div', { className: 'agy-proxy-subtitle', attrs: { dir: 'ltr' } });
        const updateStatusBox = (st) => {
            const ok = st?.vpnStatus === 'ok';
            const bad = st?.vpnStatus === 'vpn_disconnected';
            const entScope = st?.enterpriseScope || '';
            if (entScope === 'lan' || entScope === 'domain') {
                const hostLbl = st?.targetHost || (entScope === 'lan' ? 'LAN' : 'domain');
                const isLan = entScope === 'lan';
                statusBadge.className = `agy-proxy-status-box ${(isLan || !bad) ? 'is-ok' : 'is-err'}`;
                statusBadge.textContent = isLan
                    ? `Enterprise Hub Direct (LAN: ${hostLbl}) — No VPN/Proxy required`
                    : (bad
                        ? `Enterprise Hub Direct unreachable (${hostLbl}: ${st?.lastError || 'error'})`
                        : `Enterprise Hub Direct (${hostLbl}, HTTP ${st?.lastStatusCode || 200}) — No VPN/Proxy required`);
                tunNote.textContent = 'Active Enterprise Hub connects directly; proxy settings below apply only to Google accounts & international endpoints.';
                tunNote.style.display = 'block';
                return;
            }
            const isDns = st?.config?.mode === 'dns' || st?.mode === 'dns';
            const dnsSum = st?.config?.dns_summary || '';
            const hasProxy = st?.activeProxy && st.activeProxy !== 'direct' && st.activeProxy !== 'auto';
            const viaLabel = (isDns && dnsSum)
                ? dnsSum
                : (hasProxy
                    ? st.activeProxy
                    : (st?.viaTun || st?.tun?.active ? `TUN (${st.tun.primaryInterface || 'tun'})` : (st?.activeProxy || 'auto')));
            const isChecking = !st || Boolean(st.scanning) || st.vpnStatus === 'unknown';
            const badgeText = ok
                ? `Connected (${viaLabel}, HTTP ${st.lastStatusCode || 200})`
                : bad
                    ? (st.diagSummary ? `${st.diagSummary} (${viaLabel})` : `Disconnected (${viaLabel}: ${st.lastError || 'HTTP 403'})`)
                    : isChecking
                        ? `Checking connection (${viaLabel})...`
                        : `Unknown status (${viaLabel})`;
            statusBadge.className = `agy-proxy-status-box ${ok ? 'is-ok' : bad ? 'is-err' : ''}`;
            statusBadge.textContent = badgeText;
            if (st?.tun?.active) {
                const ifaces = (st.tun.interfaces || [st.tun.primaryInterface]).filter(Boolean).join(', ');
                tunNote.textContent = `Active TUN detected: ${ifaces}${st.tun.defaultRoute ? ' (default route)' : ''}`;
                tunNote.style.display = 'block';
            } else {
                tunNote.textContent = '';
                tunNote.style.display = 'none';
            }
        };
        updateStatusBox(lastStatus);

        const modeSel = domEl('select', { className: 'agy-proxy-input' }, [
            domEl('option', { value: 'auto', text: 'Auto-Detect (Scan TUN, local ports & system env)' }),
            domEl('option', { value: 'direct', text: 'Direct / TUN Mode (Includes OS VPN TUN route, no proxy)' }),
            domEl('option', { value: 'dns', text: 'Anti-Sanction / Custom DNS (UDP · TCP · DoH · DoH3 · DoT · DoQ · DNSCrypt)' }),
            domEl('option', { value: 'hosts', text: 'Custom Host / SNI IP Override (Google/AGY only — Enterprise Hub excluded)' }),
            domEl('option', { value: 'socks5', text: 'SOCKS5 Proxy (socks5:// with remote DNS)' }),
            domEl('option', { value: 'http', text: 'HTTP / HTTPS Proxy (http://)' }),
        ]);
        modeSel.value = (cfg.mode === 'tun' ? 'direct' : cfg.mode) || 'auto';

        const hostIn = domEl('input', { type: 'text', className: 'agy-proxy-input', value: cfg.host || '127.0.0.1', placeholder: '127.0.0.1', attrs: { dir: 'ltr' } });
        const portIn = domEl('input', { type: 'number', className: 'agy-proxy-input', value: String(cfg.port || 1080), placeholder: '1080', attrs: { dir: 'ltr', min: '1', max: '65535' } });
        const userIn = domEl('input', { type: 'text', className: 'agy-proxy-input', value: cfg.username || '', placeholder: 'Optional', attrs: { dir: 'ltr' } });
        const passIn = domEl('input', {
            type: 'password',
            className: 'agy-proxy-input',
            value: '',
            placeholder: cfg.hasPassword ? '•••••••• (leave blank to keep)' : 'Optional',
            attrs: { dir: 'ltr', autocomplete: 'new-password' },
        });

        const manualFields = domEl('div', { className: 'agy-proxy-grid' }, [
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Host' }), hostIn]),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Port' }), portIn]),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Username' }), userIn]),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Password' }), passIn]),
        ]);

        const savedDnsSrvs = Array.isArray(cfg.dns_servers) ? cfg.dns_servers : [];
        const dnsPresets = (Array.isArray(cfg.dns_presets) && cfg.dns_presets.length > 0) ? cfg.dns_presets : [
            { id: 'shecan_udp', label: 'Shecan (UDP)', dns_servers: ['178.22.122.100', '185.51.200.2'], dns_prefer_ipv4: true },
            { id: 'shecan_doh', label: 'Shecan (DoH)', dns_servers: ['https://free.shecan.ir/dns-query'], dns_bootstrap: '178.22.122.100', dns_prefer_ipv4: true },
            { id: 'electro_udp', label: 'Electro (UDP)', dns_servers: ['78.157.42.100', '78.157.42.101'], dns_prefer_ipv4: true },
            { id: 'cloudflare_doh', label: 'Cloudflare (DoH)', dns_servers: ['https://cloudflare-dns.com/dns-query'], dns_bootstrap: '1.1.1.1', dns_prefer_ipv4: true },
            { id: 'cloudflare_dot', label: 'Cloudflare (DoT)', dns_servers: ['tls://1.1.1.1:853', 'tls://1.0.0.1:853'], dns_prefer_ipv4: true },
            { id: 'adguard_doq', label: 'AdGuard (DoQ)', dns_servers: ['quic://dns.adguard-dns.com:853'], dns_bootstrap: '94.140.14.14', dns_prefer_ipv4: true },
        ];
        const dnsPrimaryIn = domEl('input', {
            type: 'text',
            className: 'agy-proxy-input',
            value: savedDnsSrvs[0] || '',
            placeholder: '178.22.122.100, https://free.shecan.ir/dns-query, tls://..., quic://..., sdns://...',
            attrs: { dir: 'ltr' },
        });
        const dnsSecondaryIn = domEl('input', {
            type: 'text',
            className: 'agy-proxy-input',
            value: savedDnsSrvs[1] || '',
            placeholder: 'Optional failover DNS (e.g. 185.51.200.2)',
            attrs: { dir: 'ltr' },
        });
        const dnsBootstrapIn = domEl('input', {
            type: 'text',
            className: 'agy-proxy-input',
            value: cfg.dns_bootstrap || '',
            placeholder: 'Optional bootstrap DNS IP (e.g. 178.22.122.100 or 1.1.1.1)',
            attrs: { dir: 'ltr' },
        });
        const dnsPreferV4Chk = domEl('input', { type: 'checkbox' });
        dnsPreferV4Chk.checked = cfg.dns_prefer_ipv4 !== false;
        const hostIPIn = domEl('input', {
            type: 'text',
            className: 'agy-proxy-input',
            value: cfg.host_ip || '',
            placeholder: 'Target SNI-Proxy IP (e.g. 203.0.113.10)',
            attrs: { dir: 'ltr' },
        });
        const hostRulesIn = domEl('textarea', {
            className: 'agy-proxy-input',
            style: 'min-height:60px;font-family:monospace;font-size:11px;resize:vertical;',
            value: Array.isArray(cfg.host_rules) ? cfg.host_rules.join('\n') : '',
            placeholder: 'Optional per-domain rules (/etc/hosts "IP domain" or "domain=IP", one per line)',
            attrs: { dir: 'ltr' },
        });

        let userEditedModal = false;
        const markEdited = () => { userEditedModal = true; };
        modeSel.addEventListener('change', markEdited);
        for (const inp of [hostIn, portIn, userIn, passIn, dnsPrimaryIn, dnsSecondaryIn, dnsBootstrapIn, dnsPreferV4Chk, hostIPIn, hostRulesIn]) {
            inp.addEventListener('input', markEdited);
        }
        const dnsPresetRow = domEl('div', { style: 'display:flex;gap:5px;flex-wrap:wrap;' }, dnsPresets.map((p) => {
            const pb = domEl('button', { type: 'button', className: 'agy-vpn-btn', text: p.label, style: 'padding:3px 7px;font-size:10.5px;' });
            pb.addEventListener('click', () => {
                userEditedModal = true;
                const srvs = Array.isArray(p.dns_servers) ? p.dns_servers : (Array.isArray(p.servers) ? p.servers : []);
                const pref = p.dns_prefer_ipv4 !== undefined ? p.dns_prefer_ipv4 : p.prefer_ipv4;
                dnsPrimaryIn.value = srvs[0] || '';
                dnsSecondaryIn.value = srvs[1] || '';
                dnsBootstrapIn.value = p.dns_bootstrap || p.bootstrap || '';
                dnsPreferV4Chk.checked = pref !== false;
                if (typeof logBox !== 'undefined') logBox.textContent = `Loaded preset ${p.label} — click Test or Save & Apply.`;
            });
            return pb;
        }));
        const dnsFields = domEl('div', { style: 'display:none;flex-direction:column;gap:8px;' }, [
            domEl('div', { className: 'agy-proxy-subtitle', text: 'Quick anti-sanction & encrypted DNS presets:' }),
            dnsPresetRow,
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Primary DNS Server (UDP / TCP / DoH / DoH3 / DoT / DoQ / sdns://)' }), dnsPrimaryIn]),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Secondary / Failover DNS (Optional)' }), dnsSecondaryIn]),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Bootstrap DNS IP (Optional for DoH/DoT/DoQ hostnames)' }), dnsBootstrapIn]),
            domEl('label', { style: 'display:flex;align-items:center;gap:6px;font-size:11.5px;cursor:pointer;color:var(--agy-dropdown-subtext, #9ca3af);' }, [
                dnsPreferV4Chk,
                domEl('span', { text: 'Prefer IPv4 (A records) — recommended for anti-sanction SNI proxies' }),
            ]),
            domEl('div', { style: 'font-size:10.5px;line-height:1.4;color:var(--agy-dropdown-subtext, #9ca3af);padding:6px 8px;border:1px solid rgba(148,163,184,0.22);border-radius:6px;' }, [
                domEl('div', { text: 'DNS Guide (click Test): SNI Proxy IP ✓ (Shecan/Electro/custom) = active · Direct Google ⚠ (142.250.*/172.217.*) = not rewritten · ISP Sinkhole ✕ (10.10.34.*) = blocked. Enterprise Hub always connects directly.' }),
            ]),
        ]);
        const hostsFields = domEl('div', { style: 'display:none;flex-direction:column;gap:8px;' }, [
            domEl('div', { className: 'agy-proxy-subtitle', text: 'Map Google/Antigravity HTTPS requests to 1 SNI-Proxy IP (Enterprise Hub ALWAYS connects directly):' }),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Target SNI-Proxy IP' }), hostIPIn]),
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Optional Per-Domain Rules ("IP domain" or "domain=IP")' }), hostRulesIn]),
        ]);

        let scanBtnRef = null;
        const syncVisibility = () => {
            const m = modeSel.value;
            manualFields.style.display = (m === 'http' || m === 'socks5') ? 'grid' : 'none';
            dnsFields.style.display = (m === 'dns') ? 'flex' : 'none';
            hostsFields.style.display = (m === 'hosts') ? 'flex' : 'none';
            if (scanBtnRef && scanBtnRef.style) {
                scanBtnRef.style.display = (m === 'dns' || m === 'hosts') ? 'none' : '';
            }
        };
        modeSel.addEventListener('change', syncVisibility);
        syncVisibility();

        const parseSelectableProxyUrl = (raw) => {
            const s = String(raw || '').trim();
            const m = s.match(/^(socks5h?|socks5|https?):\/\/(?:\S+@)?(\[[^\]]+\]|[^:/\s]+):(\d{1,5})/i);
            if (!m) return null;
            const sc = m[1].toLowerCase().startsWith('socks') ? 'socks5' : 'http';
            return { mode: sc, protocol: sc, host: m[2].replace(/^\[|\]$/g, ''), port: Number(m[3]) };
        };

        const logBox = domEl('div', { className: 'agy-proxy-results', text: '' });
        const applySavePayload = async (payload) => {
            setBusy(true);
            logBox.textContent = 'Saving and verifying connection...';
            try {
                const res = await agyVpnFetch(apiH() + '/api/multi-account/proxy-config', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(payload),
                });
                const out = await res.json();
                if (!out.ok) {
                    logBox.textContent = out.error || 'Failed to save proxy settings';
                    return;
                }
                if (out.status) {
                    lastStatus = out.status;
                    updateStatusBox(lastStatus);
                    renderBanner(lastStatus);
                }
                if (out.probeResult?.ok) {
                    dismissedAtDisconnect = false;
                    renderBanner(lastStatus);
                    try { window.__antigravityRefreshModels?.(); } catch (_) {}
                }
                if (out.status?.checkedCandidates?.length) {
                    renderScanResults(out.status.checkedCandidates);
                } else if (out.probeResult) {
                    renderScanResults([{ ...out.probeResult, url: out.probeResult.redactedProxy || modeSel.value, source: 'saved' }]);
                }
            } catch (err) {
                logBox.textContent = `Error: ${err?.message || 'save failed'}`;
            } finally {
                setBusy(false);
            }
        };

        const renderScanResults = (list) => {
            if (!Array.isArray(list) || !list.length) {
                logBox.textContent = '';
                return;
            }
            logBox.replaceChildren(...list.slice(0, 16).map((r) => {
                const targetLabel = (r.source && String(r.source).startsWith('tun:') && (!r.url || r.url === 'direct'))
                    ? `TUN (${String(r.source).slice(4)})`
                    : `${r.label ? r.label + ' · ' : ''}${r.url} (${r.source})`;
                const line = r.ok
                    ? `✓ ${targetLabel} -> HTTP ${r.statusCode} (${r.latencyMs}ms)`
                    : `✗ ${targetLabel} -> ${r.blocked403 ? 'HTTP 403' : (r.error || 'failed')}`;
                const rowText = domEl('span', { className: `agy-res-row-text ${r.ok ? 'agy-res-ok' : 'agy-res-err'}`, text: line, attrs: { dir: 'ltr' } });
                const canPick = r.source !== 'test' && r.source !== 'saved' && (r.url === 'direct' || Boolean(parseSelectableProxyUrl(r.url)));
                if (!canPick) return domEl('div', { className: 'agy-res-row' }, [rowText]);
                const useBtn = domEl('button', { type: 'button', className: 'agy-vpn-btn agy-res-use-btn', text: 'Use' });
                useBtn.addEventListener('click', () => {
                    if (r.url === 'direct') {
                        modeSel.value = 'direct';
                        syncVisibility();
                        void applySavePayload({ mode: 'direct', protocol: 'http', host: '', port: 0, url: '' });
                        return;
                    }
                    const parsed = parseSelectableProxyUrl(r.url);
                    if (!parsed) return;
                    modeSel.value = parsed.mode;
                    hostIn.value = parsed.host;
                    portIn.value = String(parsed.port);
                    userIn.value = '';
                    passIn.value = '';
                    syncVisibility();
                    void applySavePayload({ ...parsed, username: '' });
                });
                return domEl('div', { className: 'agy-res-row' }, [rowText, useBtn]);
            }));
        };
        if (lastStatus?.checkedCandidates?.length) renderScanResults(lastStatus.checkedCandidates);

        const buildPayload = () => {
            const m = modeSel.value;
            if (m === 'auto' || m === 'direct') {
                return { mode: m, url: '' };
            }
            if (m === 'dns') {
                return {
                    mode: 'dns',
                    dns_servers: [dnsPrimaryIn.value, dnsSecondaryIn.value].map((s) => String(s || '').trim()).filter(Boolean),
                    dns_bootstrap: String(dnsBootstrapIn.value || '').trim(),
                    dns_prefer_ipv4: Boolean(dnsPreferV4Chk.checked),
                };
            }
            if (m === 'hosts') {
                return {
                    mode: 'hosts',
                    host_ip: String(hostIPIn.value || '').trim(),
                    host_rules: String(hostRulesIn.value || '').split('\n').map((s) => s.trim()).filter(Boolean),
                };
            }
            const proto = m === 'socks5' ? 'socks5' : (cfg.protocol === 'https' ? 'https' : 'http');
            const p = {
                mode: m,
                protocol: proto,
                host: hostIn.value.trim() || '127.0.0.1',
                port: Number(portIn.value) || 1080,
                username: userIn.value.trim(),
            };
            if (passIn.value) p.password = passIn.value;
            return p;
        };

        const testBtn = domEl('button', { type: 'button', className: 'agy-vpn-btn', text: 'Test' });
        const scanBtn = domEl('button', { type: 'button', className: 'agy-vpn-btn', text: 'Scan Ports' });
        scanBtnRef = scanBtn;
        syncVisibility();
        const cancelBtn = domEl('button', { type: 'button', className: 'agy-vpn-btn', text: 'Close' });
        cancelBtn.addEventListener('click', close);
        const saveBtn = domEl('button', { type: 'button', className: 'agy-vpn-btn primary', text: 'Save & Apply' });

        const setBusy = (busy) => {
            testBtn.disabled = busy;
            scanBtn.disabled = busy;
            saveBtn.disabled = busy;
        };

        testBtn.addEventListener('click', async () => {
            setBusy(true);
            logBox.textContent = modeSel.value === 'dns'
                ? 'Testing custom DNS & upstream reachability...'
                : (modeSel.value === 'hosts' ? 'Testing custom Host SNI IP & upstream reachability...' : 'Testing connection to upstream...');
            try {
                const res = await agyVpnFetch(apiH() + '/api/multi-account/proxy-test', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json' },
                    body: JSON.stringify(buildPayload()),
                });
                const out = await res.json();
                const rows = [{
                    url: out.redactedProxy || modeSel.value,
                    source: 'test',
                    ok: Boolean(out.ok),
                    blocked403: Boolean(out.blocked403),
                    statusCode: out.statusCode || 0,
                    latencyMs: out.latencyMs || 0,
                    error: out.error || '',
                }];
                if (Array.isArray(out.dnsProbes)) {
                    for (const pr of out.dnsProbes) {
                        const rk = pr.route_kind || '';
                        const tag = rk === 'sni_proxy' ? 'SNI ✓' : (rk === 'custom_host' ? 'Host ✓' : (rk === 'google_direct' ? 'Direct ⚠' : (rk === 'sinkhole' ? 'Sinkhole ✕' : '')));
                        const hint = pr.route_hint ? ` · ${pr.route_hint}` : '';
                        rows.push({
                            url: `${pr.host} -> ${(pr.ips && pr.ips.length) ? pr.ips.join(', ') : 'unresolved'}${tag ? ' [' + tag + ']' : ''}${hint}`,
                            source: pr.protocol ? `dns:${pr.protocol}` : 'dns',
                            ok: !pr.error && rk !== 'sinkhole' && Array.isArray(pr.ips) && pr.ips.length > 0,
                            statusCode: 200,
                            latencyMs: pr.latency_ms || 0,
                            error: pr.error || (rk === 'sinkhole' ? 'ISP sinkhole' : ''),
                        });
                    }
                }
                renderScanResults(rows);
            } catch (err) {
                logBox.textContent = `Test failed: ${err?.message || 'network error'}`;
            } finally {
                setBusy(false);
            }
        });

        scanBtn.addEventListener('click', async () => {
            setBusy(true);
            logBox.textContent = 'Scanning active system ports...';
            try {
                const out = await triggerProxyScan({ switchToAuto: false });
                if (out?.status) {
                    lastStatus = out.status;
                    updateStatusBox(lastStatus);
                }
                renderScanResults(out?.results || []);
                if (out?.ok) {
                    const scannedMode = out?.status?.config?.mode;
                    if (scannedMode === 'tun' || scannedMode === 'direct' || (!scannedMode && out.viaTun)) {
                        modeSel.value = 'direct';
                    } else if (scannedMode) {
                        modeSel.value = scannedMode;
                    }
                }
                syncVisibility();
            } finally {
                setBusy(false);
            }
        });

        saveBtn.addEventListener('click', async () => {
            await applySavePayload(buildPayload());
        });

        backdrop.addEventListener('click', (ev) => {
            if (ev.target === backdrop) close();
        });

        card.replaceChildren(
            hdr,
            statusBadge,
            tunNote,
            domEl('label', { className: 'agy-proxy-label' }, [domEl('span', { text: 'Outbound Mode' }), modeSel]),
            manualFields,
            dnsFields,
            hostsFields,
            logBox,
            domEl('div', { className: 'agy-proxy-actions' }, [
                domEl('div', { className: 'agy-proxy-actions-group' }, [testBtn, scanBtn]),
                domEl('div', { className: 'agy-proxy-actions-group' }, [cancelBtn, saveBtn]),
            ])
        );
        backdrop.appendChild(card);
        document.body.appendChild(backdrop);

        // If status was still unknown/checking when modal opened, refresh live without leaving modal stuck on "Unknown status".
        const hadInitialStatus = Boolean(lastStatus);
        if (!hadInitialStatus || lastStatus.vpnStatus === 'unknown' || lastStatus.scanning) {
            let tries = 0;
            const refreshModalStatus = async () => {
                if (!modalOpen) return;
                const fresh = await fetchProxyStatus();
                if (!modalOpen || !fresh) return;
                lastStatus = fresh;
                updateStatusBox(fresh);
                updateProxyPillIndicator(fresh);
                if (!hadInitialStatus && !userEditedModal && fresh.config) {
                    const fc = fresh.config;
                    modeSel.value = (fc.mode === 'tun' ? 'direct' : fc.mode) || 'auto';
                    if (fc.host) hostIn.value = fc.host;
                    if (fc.port) portIn.value = String(fc.port);
                    const fs = Array.isArray(fc.dns_servers) ? fc.dns_servers : [];
                    dnsPrimaryIn.value = fs[0] || '';
                    dnsSecondaryIn.value = fs[1] || '';
                    dnsBootstrapIn.value = fc.dns_bootstrap || '';
                    dnsPreferV4Chk.checked = fc.dns_prefer_ipv4 !== false;
                    hostIPIn.value = fc.host_ip || '';
                    hostRulesIn.value = Array.isArray(fc.host_rules) ? fc.host_rules.join('\n') : '';
                    syncVisibility();
                }
                if ((fresh.vpnStatus === 'unknown' || fresh.scanning) && tries < 4) {
                    tries += 1;
                    modalRefreshTid = setTimeout(() => { void refreshModalStatus(); }, 1500);
                    if (modalRefreshTid && typeof modalRefreshTid.unref === 'function') modalRefreshTid.unref();
                }
            };
            void refreshModalStatus();
        }
    }

    let scanRetryTid = null;
    async function pollOnce() {
        if (typeof document !== 'undefined' && document.hidden) return;
        const st = await fetchProxyStatus();
        if (!st) return;
        const prevState = lastStatus?.vpnStatus;
        lastStatus = st;
        if (prevState === 'vpn_disconnected' && st.vpnStatus === 'ok') {
            dismissedAtDisconnect = false;
            try { window.__antigravityRefreshModels?.(); } catch (_) {}
            try { window.dispatchEvent(new CustomEvent('antigravity:proxy-recovered')); } catch (_) {}
        }
        renderBanner(st);
        if ((st.scanning || st.vpnStatus === 'unknown') && !scanRetryTid && !modalOpen) {
            scanRetryTid = setTimeout(() => {
                scanRetryTid = null;
                if (!modalOpen) void pollOnce();
            }, 1800);
            if (scanRetryTid && typeof scanRetryTid.unref === 'function') scanRetryTid.unref();
        }
    }

    window.__antigravityOpenProxySettings = openProxySettingsModal;
    window.__antigravityScanProxy = triggerProxyScan;
    window.__antigravityPollProxyStatus = pollOnce;

    const bootDelayMs = (typeof window !== 'undefined' && window.__AGY_SHARE_GATEWAY_CONFIG__?.isServerSession) ? 2200 : 600;
    const bootTid = setTimeout(() => { void pollOnce(); }, bootDelayMs);
    pollTimer = setInterval(() => {
        if (modalOpen) return;
        void pollOnce();
    }, 10000);
    if (pollTimer && typeof pollTimer.unref === 'function') pollTimer.unref();
    const onAccountsUpdated = (ev) => {
        dismissedAtDisconnect = false;
        lastBannerSig = '';
        const det = ev?.detail;
        if (det && (det.provider === 'enterprise_hub' || det.account?.provider === 'enterprise_hub' || String(det.email || '').startsWith('enterprise-'))) {
            removeBanner();
        }
        if (!modalOpen) void pollOnce();
    };
    if (vpnScope) {
        vpnScope.add(() => clearTimeout(bootTid));
        vpnScope.add(() => { if (scanRetryTid) { clearTimeout(scanRetryTid); scanRetryTid = null; } });
        vpnScope.add(() => { if (pollTimer) { clearInterval(pollTimer); pollTimer = null; } });
        if (typeof document.addEventListener === 'function') {
            vpnScope.on(document, 'visibilitychange', () => {
                if (!document.hidden && !modalOpen) void pollOnce();
            });
        }
        if (typeof window.addEventListener === 'function') {
            vpnScope.on(window, 'online', () => { if (!modalOpen) void pollOnce(); });
            vpnScope.on(window, 'focus', () => { if (!modalOpen) void pollOnce(); });
            vpnScope.on(window, 'antigravity:accounts-updated', onAccountsUpdated);
            vpnScope.on(window, 'antigravity:account-switched', onAccountsUpdated);
            window.addEventListener('pagehide', () => vpnScope.dispose(), { once: true });
        }
    } else if (typeof window.addEventListener === 'function') {
        window.addEventListener('antigravity:accounts-updated', onAccountsUpdated);
        window.addEventListener('antigravity:account-switched', onAccountsUpdated);
    }
})();
