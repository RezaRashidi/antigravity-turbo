'use strict';

/**
 * Runtime environment injector for Antigravity IDE v2.10+ (`extensions/agy`).
 * Ensures spawned `agy --hub` backend processes route CloudCode and AI Code
 * requests through the local multi-account router (`127.0.0.1:41999`).
 */

const fs = require('fs');
const net = require('net');
const os = require('os');
const path = require('path');
const { spawn } = require('child_process');

const DEFAULT_ROUTER_PORT = 41999;
const LOOPBACK_HOSTS = new Set(['127.0.0.1', 'localhost', '::1', '[::1]']);
const CLOUD_CODE_GOOGLE_RE = /^https?:\/\/(?:daily-|autopush-|preprod-daily-)?cloudcode-pa(?:\.sandbox)?\.googleapis\.com(?:$|[/?#])/i;
const AICODE_GOOGLE_RE = /^https?:\/\/(?:autopush-|daily-|preprod-daily-)?b?aicode(?:\.sandbox)?\.googleapis\.com(?:$|[/?#])/i;
const GEMINI_GOOGLE_RE = /^https?:\/\/generativelanguage\.googleapis\.com(?:$|[/?#])/i;
const AICODE_ENDPOINT_KEYS = [
    'AICODE_ENDPOINT_URL',
    'AICODE_PREDICTION_ENDPOINT_URL',
    'AICODE_MANAGEMENT_ENDPOINT_URL',
    'AICODE_REMOTE_AGENT_ENDPOINT_URL',
    'AICODE_TELEMETRY_ENDPOINT_URL',
    'BAICODE_ENDPOINT_URL',
    'BAICODE_PREDICTION_ENDPOINT_URL',
    'BAICODE_MANAGEMENT_ENDPOINT_URL',
    'BAICODE_REMOTE_AGENT_ENDPOINT_URL',
    'BAICODE_TELEMETRY_ENDPOINT_URL',
];

function resolveEffectiveHome(env, fallbackEnv = process.env, platform = process.platform) {
    const srcEnv = env || {};
    const fbEnv = fallbackEnv || {};
    if (srcEnv.REAL_HOME && String(srcEnv.REAL_HOME).trim()) return String(srcEnv.REAL_HOME).trim();
    if (fbEnv.REAL_HOME && String(fbEnv.REAL_HOME).trim()) return String(fbEnv.REAL_HOME).trim();
    if (platform === 'win32') {
        return String(srcEnv.USERPROFILE || fbEnv.USERPROFILE || os.homedir());
    }
    return String(srcEnv.HOME || fbEnv.HOME || os.homedir());
}

function isDefaultSystemCABundle(p) {
    const s = String(p || '').trim();
    if (!s) return true;
    return s === '/etc/ssl/cert.pem' ||
        s === '/etc/ssl/certs/ca-certificates.crt' ||
        s === '/etc/ssl/ca-bundle.pem' ||
        s.startsWith('/etc/pki/');
}

/**
 * Parses and bounds a TCP port number, falling back to DEFAULT_ROUTER_PORT.
 */
function parseRouterPort(rawPort) {
    const num = Number(rawPort);
    if (Number.isInteger(num) && num >= 1 && num <= 65535) return num;
    return DEFAULT_ROUTER_PORT;
}

/**
 * Resolves the target multi-account router endpoint, host, port, and loopback flag.
 */
function resolveRouterTarget(env, fallbackEnv = process.env) {
    const srcEnv = env || {};
    const fbEnv = fallbackEnv || {};
    const port = parseRouterPort(srcEnv.ANTIGRAVITY_ROUTER_PORT || fbEnv.ANTIGRAVITY_ROUTER_PORT);
    const rawEndpoint = srcEnv.ANTIGRAVITY_CLOUD_CODE_ENDPOINT || fbEnv.ANTIGRAVITY_CLOUD_CODE_ENDPOINT || '';
    const trimmed = typeof rawEndpoint === 'string' ? rawEndpoint.trim() : '';

    if (trimmed) {
        try {
            const parsed = new URL(trimmed);
            const resolvedPort = parsed.port
                ? parseRouterPort(parsed.port)
                : (parsed.protocol === 'https:' ? 443 : 80);
            const host = parsed.hostname || '127.0.0.1';
            return {
                endpoint: trimmed.replace(/\/+$/, ''),
                host,
                port: resolvedPort,
                isLoopback: LOOPBACK_HOSTS.has(host.toLowerCase()),
            };
        } catch (_) {}
    }

    return {
        endpoint: `http://127.0.0.1:${port}`,
        host: '127.0.0.1',
        port,
        isLoopback: true,
    };
}

/**
 * Ensures localhost addresses bypass any upstream HTTP(S) proxy in NO_PROXY / no_proxy.
 * When stripWildcard is true (e.g. routing HTTPS_PROXY to local loopback bridge),
 * strips `*` so Go's http.ProxyFromEnvironment never bypasses the local bridge.
 */
function ensureLoopbackNoProxy(env, options = {}) {
    if (!env || typeof env !== 'object') return env;
    const stripWildcard = Boolean(options && options.stripWildcard);
    for (const key of ['NO_PROXY', 'no_proxy']) {
        const cur = String(env[key] || '').trim();
        if (cur === '*' && !stripWildcard) continue;
        const rawParts = cur ? cur.split(',').map((s) => s.trim()).filter(Boolean) : [];
        const parts = [];
        const seen = new Set();
        for (const p of rawParts) {
            if (stripWildcard && p === '*') continue;
            const low = p.toLowerCase();
            if (!seen.has(low)) {
                seen.add(low);
                parts.push(p);
            }
        }
        for (const host of ['127.0.0.1', 'localhost', '::1']) {
            if (!seen.has(host)) {
                seen.add(host);
                parts.push(host);
            }
        }
        env[key] = parts.join(',');
    }
    return env;
}

/**
 * Converts `socks5h://` to `socks5://` because Go `agy` rejects `socks5h://`.
 */
function normalizeGoProxyScheme(urlStr) {
    if (typeof urlStr !== 'string') return urlStr;
    return urlStr.replace(/^socks5h:\/\//i, 'socks5://');
}

/**
 * Reads suite `proxy.json` if enabled, returning a Go-compatible proxy URL or null.
 */
function readConfiguredProxyUrl(env, fsModule = fs, options = {}) {
    const srcEnv = env || {};
    const home = resolveEffectiveHome(srcEnv, options.baseProcessEnv || process.env, options.platform || process.platform);
    const proxyFile = srcEnv.ANTIGRAVITY_PROXY_FILE || path.join(home, '.config', 'antigravity', 'proxy.json');
    try {
        if (!proxyFile || !fsModule.existsSync(proxyFile)) return null;
        const cfg = JSON.parse(fsModule.readFileSync(proxyFile, 'utf8'));
        if (!cfg || cfg.enabled !== true) return null;
        const mode = String(cfg.mode || '').trim().toLowerCase();
        if (mode === 'off' || mode === 'direct' || mode === 'tun' || mode === 'none') return null;
        const rawUrl = typeof cfg.url === 'string' ? cfg.url.trim() : '';
        if (!rawUrl) return null;
        return normalizeGoProxyScheme(rawUrl);
    } catch (_) {
        return null;
    }
}

/**
 * Normalizes proxy env schemes for Go and applies suite proxy.json when no proxy is active.
 */
function injectGoProxyIfConfigured(env, fsModule = fs, options = {}) {
    if (!env || typeof env !== 'object') return env;
    for (const key of ['HTTP_PROXY', 'http_proxy', 'HTTPS_PROXY', 'https_proxy', 'ALL_PROXY', 'all_proxy']) {
        if (typeof env[key] === 'string' && /^socks5h:\/\//i.test(env[key].trim())) {
            env[key] = normalizeGoProxyScheme(env[key].trim());
        }
    }
    const noProxy = String(env.NO_PROXY || env.no_proxy || '').trim();
    if (noProxy === '*') return env;

    const hasExplicitProxy = Boolean(
        (env.HTTPS_PROXY && String(env.HTTPS_PROXY).trim()) ||
        (env.https_proxy && String(env.https_proxy).trim()) ||
        (env.ALL_PROXY && String(env.ALL_PROXY).trim()) ||
        (env.all_proxy && String(env.all_proxy).trim())
    );
    if (hasExplicitProxy) return env;

    const cfgUrl = readConfiguredProxyUrl(env, fsModule, options);
    if (cfgUrl) {
        env.HTTP_PROXY = cfgUrl;
        env.http_proxy = cfgUrl;
        env.HTTPS_PROXY = cfgUrl;
        env.https_proxy = cfgUrl;
    }
    return env;
}

/**
 * Returns true if endpointVar should be updated to route through local multi-account router.
 */
function shouldOverrideEndpoint(curVal, googleRe) {
    const trimmed = typeof curVal === 'string' ? curVal.trim() : '';
    return !trimmed || googleRe.test(trimmed);
}

function isEnterpriseBridgeActive(envOrFs = fs, maybeFs = null, options = {}) {
    let env = {};
    let fsModule = fs;
    if (envOrFs && typeof envOrFs.existsSync === 'function') {
        fsModule = envOrFs;
    } else {
        env = envOrFs || {};
        fsModule = maybeFs || fs;
    }
    try {
        if (!fsModule || typeof fsModule.existsSync !== 'function' || typeof fsModule.readFileSync !== 'function') return false;
        const home = resolveEffectiveHome(env, options.baseProcessEnv || process.env, options.platform || process.platform);
        const gemDir = path.join(home, '.gemini');
        for (const name of ['jetski-standalone-oauth-token', 'jetski-standalone-oauth-token-unified']) {
            const fp = path.join(gemDir, name);
            if (!fsModule.existsSync(fp)) continue;
            const raw = String(fsModule.readFileSync(fp, 'utf8') || '');
            if (raw.includes('antigravity-enterprise-bridge') || raw.includes('agy-enterprise-bridge-token')) return true;
        }
    } catch (_) {}
    return false;
}

function hasEnterpriseAccountConfigured(env, fsModule = fs, options = {}) {
    try {
        if (!fsModule || typeof fsModule.existsSync !== 'function' || typeof fsModule.readdirSync !== 'function') return false;
        const home = resolveEffectiveHome(env, options.baseProcessEnv || process.env, options.platform || process.platform);
        const cfgDir = (env && env.ANTIGRAVITY_CONFIG_DIR) || (options.baseProcessEnv || process.env).ANTIGRAVITY_CONFIG_DIR || path.join(home, '.config', 'antigravity');
        const accDir = (env && env.ANTIGRAVITY_ACCOUNTS_DIR) || (options.baseProcessEnv || process.env).ANTIGRAVITY_ACCOUNTS_DIR || path.join(cfgDir, 'accounts');
        if (!fsModule.existsSync(accDir)) return false;
        for (const name of fsModule.readdirSync(accDir)) {
            if (!name.endsWith('.json') || name === 'state.json' || name === 'bindings.json' || name === 'account_bindings.json') continue;
            if (name.startsWith('enterprise-')) return true;
            if (typeof fsModule.readFileSync === 'function') {
                const raw = String(fsModule.readFileSync(path.join(accDir, name), 'utf8') || '');
                if (raw.includes('"enterprise_hub"')) return true;
            }
        }
    } catch (_) {}
    return false;
}

function applyCATrustEnv(out, cfgDir, fsModule = fs, platform = process.platform) {
    try {
        if (!fsModule || typeof fsModule.existsSync !== 'function') return;
        const caCert = path.join(cfgDir, 'local_ca.pem');
        const caBundle = path.join(cfgDir, 'local_ca_bundle.pem');
        const caMerged = path.join(cfgDir, 'local_ca_merged.pem');
        if (!fsModule.existsSync(caCert)) return;

        let effCA = caCert;
        const existingAgyCA = String(out.AGY_CA_CERT || '').trim();
        if (
            existingAgyCA &&
            existingAgyCA !== caCert &&
            existingAgyCA !== caMerged &&
            !isDefaultSystemCABundle(existingAgyCA) &&
            fsModule.existsSync(existingAgyCA) &&
            typeof fsModule.readFileSync === 'function' &&
            typeof fsModule.writeFileSync === 'function'
        ) {
            try {
                const a = String(fsModule.readFileSync(existingAgyCA, 'utf8') || '').trim();
                const b = String(fsModule.readFileSync(caCert, 'utf8') || '').trim();
                const merged = a.includes(b) ? `${a}\n` : `${a}\n${b}\n`;
                fsModule.writeFileSync(caMerged, merged, { mode: 0o644 });
                effCA = caMerged;
            } catch (_) {}
        }

        out.AGY_CA_CERT = effCA;
        out.AGY_LLM_GATEWAY_CA_CERT = effCA;

        if (platform === 'win32') {
            if (isDefaultSystemCABundle(out.NODE_EXTRA_CA_CERTS)) {
                out.NODE_EXTRA_CA_CERTS = effCA;
            }
            return;
        }
        if (platform === 'darwin') {
            if (String(out.SSL_CERT_FILE || '').trim() === '/etc/ssl/cert.pem') {
                delete out.SSL_CERT_FILE;
            }
            if (!out.NODE_EXTRA_CA_CERTS || String(out.NODE_EXTRA_CA_CERTS).trim() === '/etc/ssl/cert.pem') {
                out.NODE_EXTRA_CA_CERTS = effCA;
            }
            return;
        }
        if (isDefaultSystemCABundle(out.SSL_CERT_FILE) && fsModule.existsSync(caBundle)) {
            out.SSL_CERT_FILE = caBundle;
        }
        if (isDefaultSystemCABundle(out.NODE_EXTRA_CA_CERTS)) {
            out.NODE_EXTRA_CA_CERTS = effCA;
        }
    } catch (_) {}
}

/**
 * Returns a cloned env object with active router endpoint overrides applied.
 */
function applyRouterEnv(env, target, fsModule = fs, options = {}) {
    const baseEnv = options.baseProcessEnv || process.env;
    const platform = options.platform || process.platform;
    const out = { ...(env || {}) };
    const cleanEp = String(target.endpoint || '').replace(/\/+$/, '');
    out.ANTIGRAVITY_ROUTER_PORT = String(target.port);
    out.ANTIGRAVITY_CLOUD_CODE_ENDPOINT = cleanEp;
    out.ANTIGRAVITY_ROUTER_ALIVE = '1';
    const tlsEp = cleanEp.replace(/^http:\/\/127\.0\.0\.1:/, 'https://localhost:');
    if (shouldOverrideEndpoint(out.CLOUD_CODE_URL, CLOUD_CODE_GOOGLE_RE)) {
        out.CLOUD_CODE_URL = cleanEp;
    }
    for (const key of AICODE_ENDPOINT_KEYS) {
        if (shouldOverrideEndpoint(out[key], AICODE_GOOGLE_RE)) {
            out[key] = tlsEp;
        }
    }
    if (shouldOverrideEndpoint(out.GOOGLE_GEMINI_BASE_URL, GEMINI_GOOGLE_RE)) {
        out.GOOGLE_GEMINI_BASE_URL = `${cleanEp}/gemini-native`;
    }
    const home = resolveEffectiveHome(out, baseEnv, platform);
    const cfgDir = out.ANTIGRAVITY_CONFIG_DIR || baseEnv.ANTIGRAVITY_CONFIG_DIR || path.join(home, '.config', 'antigravity');
    applyCATrustEnv(out, cfgDir, fsModule, platform);

    const bridgeActive = isEnterpriseBridgeActive(out, fsModule, { baseProcessEnv: baseEnv, platform });
    const entConfigured = hasEnterpriseAccountConfigured(out, fsModule, { baseProcessEnv: baseEnv, platform });
    if (bridgeActive) {
        out.AGY_CLI_FORCE_FILE_TOKEN_STORAGE = '1';
    }
    if (bridgeActive || entConfigured) {
        const prevHttps = String(out.HTTPS_PROXY || out.https_proxy || '').trim();
        if (prevHttps && !prevHttps.includes(cleanEp)) {
            out.ANTIGRAVITY_UPSTREAM_PROXY = prevHttps;
        }
        out.HTTPS_PROXY = cleanEp;
        out.https_proxy = cleanEp;
        ensureLoopbackNoProxy(out, { stripWildcard: true });
        return out;
    }
    ensureLoopbackNoProxy(out);
    injectGoProxyIfConfigured(out, fsModule, { baseProcessEnv: baseEnv, platform });
    return out;
}

/**
 * Synchronous helper for `buildServerEnvironment`: applies router env if already marked alive.
 */
function applySync(env, options = {}) {
    const baseEnv = options.baseProcessEnv || process.env;
    const fsModule = options.fsModule || fs;
    const out = { ...(env || {}) };
    const isMarkedAlive =
        out.ANTIGRAVITY_ROUTER_ALIVE === '1' ||
        baseEnv.ANTIGRAVITY_ROUTER_ALIVE === '1' ||
        Boolean(baseEnv.CLOUD_CODE_URL && String(baseEnv.CLOUD_CODE_URL).trim()) ||
        Boolean(out.ANTIGRAVITY_CLOUD_CODE_ENDPOINT && String(out.ANTIGRAVITY_CLOUD_CODE_ENDPOINT).trim());

    if (isMarkedAlive) {
        const target = resolveRouterTarget(out, baseEnv);
        return applyRouterEnv(out, target, fsModule, { baseProcessEnv: baseEnv, platform: options.platform });
    }
    ensureLoopbackNoProxy(out);
    injectGoProxyIfConfigured(out, fsModule, { baseProcessEnv: baseEnv, platform: options.platform });
    return out;
}

/**
 * Probes whether a TCP host:port is accepting connections within timeoutMs.
 */
function probeTcpPort(host, port, timeoutMs = 150, netModule = net) {
    return new Promise((resolve) => {
        let settled = false;
        const finish = (ok) => {
            if (settled) return;
            settled = true;
            try { sock.destroy(); } catch (_) {}
            resolve(ok);
        };
        try {
            const sock = netModule.createConnection({ host, port });
            sock.setTimeout(timeoutMs);
            sock.once('connect', () => finish(true));
            sock.once('timeout', () => finish(false));
            sock.once('error', () => finish(false));
        } catch (_) {
            finish(false);
        }
    });
}

/**
 * Finds the packaged CommonJS router entrypoint relative to `extensions/agy/vscode`.
 */
function resolveRouterScriptPath(extensionDir, candidates, fsModule = fs) {
    const baseDir = extensionDir || __dirname;
    const searchList = [
        ...(Array.isArray(candidates) ? candidates : []),
        path.resolve(baseDir, '../../../out/agy_turbo_client.cjs'),
        path.resolve(baseDir, '../../out/agy_turbo_client.cjs'),
        path.resolve(baseDir, '../../../out/agy_turbo_client.js'),
        path.resolve(baseDir, '../../out/agy_turbo_client.js'),
    ];
    for (const cand of searchList) {
        if (cand && fsModule.existsSync(cand)) return cand;
    }
    return null;
}

/**
 * Ensures the Go multi-account daemon is listening on target.host:target.port.
 */
async function ensureRouterListening(target, options = {}) {
    const netModule = options.netModule || net;
    const fsModule = options.fsModule || fs;
    const probeFn = options.probeFn || ((h, p, t) => probeTcpPort(h, p, t, netModule));

    if (await probeFn(target.host, target.port, 150)) {
        return true;
    }
    if (!target.isLoopback) {
        return false;
    }

    const clientPath = resolveRouterScriptPath(options.extensionDir, options.routerCandidates, fsModule);
    const isTestEnv = process.env.ANTIGRAVITY_TEST === '1' || Boolean(process.env.NODE_TEST_CONTEXT);
    const waitMs = typeof options.waitMs === 'number' ? options.waitMs : 5000;
    if (!options.spawnFn && !isTestEnv && clientPath) {
        try {
            const res = await require(clientPath).ensureGoDaemonRunning(target.port, waitMs);
            if (res && res.ok) return true;
        } catch (_) {}
    }

    const deadline = Date.now() + waitMs;
    while (Date.now() < deadline) {
        await new Promise((r) => setTimeout(r, 75));
        if (await probeFn(target.host, target.port, 120)) {
            return true;
        }
    }
    return await probeFn(target.host, target.port, 120);
}

/**
 * Asynchronous pre-spawn hook: guarantees the router is listening and injects endpoint env vars.
 */
async function prepareServerEnv(serverEnv, options = {}) {
    const baseProcessEnv = options.baseProcessEnv || process.env;
    const fsModule = options.fsModule || fs;
    const target = resolveRouterTarget(serverEnv, baseProcessEnv);
    const alive = await ensureRouterListening(target, { ...options, env: serverEnv, baseProcessEnv });

    if (alive) {
        const prepared = applyRouterEnv(serverEnv, target, fsModule, { baseProcessEnv, platform: options.platform });
        if (!options.skipProcessEnv) {
            baseProcessEnv.ANTIGRAVITY_ROUTER_ALIVE = '1';
            baseProcessEnv.ANTIGRAVITY_ROUTER_PORT = String(target.port);
            baseProcessEnv.ANTIGRAVITY_CLOUD_CODE_ENDPOINT = target.endpoint;
        }
        return prepared;
    }

    const fallback = { ...(serverEnv || {}) };
    ensureLoopbackNoProxy(fallback);
    injectGoProxyIfConfigured(fallback, fsModule, { baseProcessEnv, platform: options.platform });
    return fallback;
}

module.exports = {
    DEFAULT_ROUTER_PORT,
    parseRouterPort,
    resolveEffectiveHome,
    resolveRouterTarget,
    ensureLoopbackNoProxy,
    normalizeGoProxyScheme,
    readConfiguredProxyUrl,
    injectGoProxyIfConfigured,
    applyCATrustEnv,
    applyRouterEnv,
    applySync,
    probeTcpPort,
    resolveRouterScriptPath,
    ensureRouterListening,
    prepareServerEnv,
};
