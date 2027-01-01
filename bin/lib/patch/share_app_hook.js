'use strict';

/**
 * Electron main-process hook for Antigravity App LAN Chat Share & Server Mode patch.
 */

const fs = require('fs');
const os = require('os');
const path = require('path');
const http = require('http');
const crypto = require('crypto');

let _lastPushedLsKey = '';
let _wcvBridgeState = null;

function isAllowedWcvUrl(raw) {
    const s = String(raw || '').trim();
    if (!s) return false;
    if (s.toLowerCase() === 'about:blank') return true;
    try {
        const u = new URL(s);
        return (u.protocol === 'http:' || u.protocol === 'https:') && Boolean(u.host);
    } catch (_) {
        return false;
    }
}

function getWcvRegistry() {
    try {
        const mod = require('./wcvBrowserRegistry.js');
        return mod && mod.wcvBrowserRegistry ? mod.wcvBrowserRegistry : null;
    } catch (_) {
        return null;
    }
}

function getMainElectronWindow() {
    try {
        const { BrowserWindow } = require('electron');
        const wins = typeof BrowserWindow?.getAllWindows === 'function' ? BrowserWindow.getAllWindows() : [];
        return wins.find((w) => w && !w.isDestroyed() && !w.__agyFallbackWcvWin) || null;
    } catch (_) {
        return null;
    }
}

function readJsonBody(req, maxBytes = 128 * 1024) {
    return new Promise((resolve, reject) => {
        const chunks = [];
        let total = 0;
        req.on('data', (c) => {
            total += c.length;
            if (total > maxBytes) {
                reject(new Error('payload too large'));
                req.destroy();
                return;
            }
            chunks.push(c);
        });
        req.on('end', () => {
            try {
                const txt = Buffer.concat(chunks).toString('utf8').trim();
                resolve(txt ? JSON.parse(txt) : {});
            } catch (e) {
                reject(e);
            }
        });
        req.on('error', reject);
    });
}

function safeTokenMatch(provided, expected) {
    const a = Buffer.from(String(provided || ''), 'utf8');
    const b = Buffer.from(String(expected || ''), 'utf8');
    return a.length > 0 && a.length === b.length && crypto.timingSafeEqual(a, b);
}

function ensureWcvLoopbackBridge() {
    if (_wcvBridgeState || process.env.ANTIGRAVITY_TEST === '1' || process.env.NODE_TEST_CONTEXT) return;
    let electronMod = null;
    try { electronMod = require('electron'); } catch (_) {}
    if (!electronMod || typeof electronMod.BrowserWindow !== 'function') return;

    const SHARED_PARTITION = 'persist:hub-browser-shared';
    const token = crypto.randomBytes(32).toString('hex');
    const fallbackTabs = new Map();
    const downloadsMap = new Map();
    const certErrorWcIds = new Set();
    const activeSubs = new Map();
    const downloadDir = path.join(os.tmpdir(), 'agy-wcv-downloads');

    const cleanupStaleDownloads = () => {
        try {
            if (!fs.existsSync(downloadDir)) return;
            const cutoff = Date.now() - 24 * 60 * 60 * 1000;
            for (const name of fs.readdirSync(downloadDir)) {
                const fp = path.join(downloadDir, name);
                try {
                    const st = fs.statSync(fp);
                    if (st.isFile() && st.mtimeMs < cutoff) fs.unlinkSync(fp);
                } catch (_) {}
            }
        } catch (_) {}
    };
    cleanupStaleDownloads();

    const unlinkIfTempDownload = (savePath) => {
        try {
            if (!savePath) return;
            const resolved = path.resolve(savePath);
            const base = path.resolve(downloadDir) + path.sep;
            if (resolved.startsWith(base) && fs.existsSync(resolved)) fs.unlinkSync(resolved);
        } catch (_) {}
    };

    const serializeDownloads = () => {
        const out = [];
        for (const d of downloadsMap.values()) {
            out.push({
                id: d.id,
                filename: d.filename,
                url: d.url,
                savePath: d.savePath,
                mimeType: d.mimeType,
                receivedBytes: d.receivedBytes,
                totalBytes: d.totalBytes,
                state: d.state,
                isAgentDownload: Boolean(d.isAgentDownload),
                updatedAt: d.updatedAt,
            });
        }
        out.sort((a, b) => (b.updatedAt || 0) - (a.updatedAt || 0));
        return out.slice(0, 40);
    };

    const attachDownloadSession = (ses) => {
        try {
            if (!ses || ses.__agySuiteDownloadHooked || typeof ses.on !== 'function') return;
            ses.__agySuiteDownloadHooked = true;
            ses.on('will-download', (_ev, item, wc) => {
                try {
                    const id = `dl_${Date.now().toString(36)}_${crypto.randomBytes(4).toString('hex')}`;
                    const rawName = path.basename(String(item.getFilename?.() || 'download')).replace(/[^\w.\- ()\u0600-\u06FF]+/g, '_').slice(0, 140) || 'download';
                    let targetPath = String(item.getSavePath?.() || '');
                    // Respect savePath already chosen by Antigravity's built-in webviewDownloadRouting.js (e.g. agent downloads).
                    if (!targetPath) {
                        fs.mkdirSync(downloadDir, { recursive: true, mode: 0o700 });
                        targetPath = path.join(downloadDir, `${id}_${rawName}`);
                        if (typeof item.setSavePath === 'function') item.setSavePath(targetPath);
                    }
                    let isAgent = false;
                    try {
                        const reg = getWcvRegistry();
                        if (reg && reg.entries && wc) {
                            for (const ent of reg.entries.values()) {
                                if (ent?.view?.webContents === wc && ent.everAgentOwned) { isAgent = true; break; }
                            }
                        }
                    } catch (_) {}
                    const rec = {
                        id,
                        filename: rawName,
                        url: String(item.getURL?.() || ''),
                        savePath: targetPath,
                        mimeType: String(item.getMimeType?.() || 'application/octet-stream'),
                        receivedBytes: Number(item.getReceivedBytes?.() || 0),
                        totalBytes: Number(item.getTotalBytes?.() || 0),
                        state: 'progressing',
                        isAgentDownload: isAgent,
                        updatedAt: Date.now(),
                        item,
                    };
                    downloadsMap.set(id, rec);
                    while (downloadsMap.size > 50) {
                        const oldest = downloadsMap.keys().next().value;
                        if (!oldest || oldest === id) break;
                        const oldRec = downloadsMap.get(oldest);
                        downloadsMap.delete(oldest);
                        if (oldRec && !oldRec.item) unlinkIfTempDownload(oldRec.savePath);
                    }
                    item.on('updated', (_e, st) => {
                        rec.receivedBytes = Number(item.getReceivedBytes?.() || rec.receivedBytes || 0);
                        rec.totalBytes = Number(item.getTotalBytes?.() || rec.totalBytes || 0);
                        if (item.getSavePath?.()) rec.savePath = String(item.getSavePath());
                        rec.state = st === 'interrupted' ? 'interrupted' : 'progressing';
                        rec.updatedAt = Date.now();
                    });
                    item.once('done', (_e, st) => {
                        rec.receivedBytes = Number(item.getReceivedBytes?.() || rec.receivedBytes || 0);
                        rec.totalBytes = Number(item.getTotalBytes?.() || rec.totalBytes || rec.receivedBytes || 0);
                        rec.savePath = String(item.getSavePath?.() || rec.savePath || targetPath);
                        rec.state = st === 'completed' ? 'completed' : (st === 'cancelled' ? 'cancelled' : 'interrupted');
                        rec.updatedAt = Date.now();
                        rec.item = null;
                    });
                } catch (_) {}
            });
        } catch (_) {}
    };

    try {
        attachDownloadSession(electronMod.session?.fromPartition?.(SHARED_PARTITION));
        attachDownloadSession(electronMod.session?.defaultSession);
        const reg = getWcvRegistry();
        if (reg && reg.entries && typeof reg.entries.values === 'function') {
            for (const ent of reg.entries.values()) {
                if (ent?.view?.webContents?.session) attachDownloadSession(ent.view.webContents.session);
            }
        }
        electronMod.app?.on?.('session-created', (ses) => {
            attachDownloadSession(ses);
        });
        electronMod.app?.on?.('certificate-error', (_ev, wc) => {
            if (wc && typeof wc.id === 'number') certErrorWcIds.add(wc.id);
        });
    } catch (_) {}

    const computeSecurityLevel = (wc, urlStr) => {
        if (wc && typeof wc.id === 'number' && certErrorWcIds.has(wc.id)) return 'dangerous';
        if (/^https:\/\//i.test(String(urlStr || ''))) return 'secure';
        return 'neutral';
    };

    const stopDirtySub = (tabKey, releaseRemote) => {
        const sub = activeSubs.get(tabKey);
        if (sub) {
            if (sub.settleTimer) clearTimeout(sub.settleTimer);
            try {
                if (sub.wc && !sub.wc.isDestroyed() && typeof sub.wc.endFrameSubscription === 'function') {
                    sub.wc.endFrameSubscription();
                }
            } catch (_) {}
            activeSubs.delete(tabKey);
        }
        if (releaseRemote) {
            const target = resolveTabTarget(tabKey);
            if (target && target.kind === 'wcv') {
                // Never call setBackgroundThrottling(true); releasing remoteStreamActive lets Antigravity's
                // built-in safe hidden view visibility & eviction policy pause compositing while keeping JS alive.
                try { target.reg.setRemoteStreamActive?.(tabKey, false); } catch (_) {}
            }
        }
    };

    const startDirtySub = (target, quality) => {
        const tabKey = target.tabKey;
        const q = Math.max(35, Math.min(90, Number(quality) || 68));
        if (target.kind === 'wcv') {
            try { target.reg.setRemoteStreamActive?.(tabKey, true); } catch (_) {}
            if (!target.entry.visible) {
                try { target.reg.prepareHiddenCapture?.(tabKey); } catch (_) {}
            }
        }
        const existing = activeSubs.get(tabKey);
        if (existing && existing.wc === target.wc && !target.wc.isDestroyed()) {
            existing.quality = q;
            return existing;
        }
        if (existing) stopDirtySub(tabKey, false);
        const sub = {
            tabKey,
            wc: target.wc,
            quality: q,
            seq: 0,
            jpg: null,
            width: 1280,
            height: 800,
            lastEncodeAt: 0,
            settleTimer: null,
            subscribed: false,
        };
        activeSubs.set(tabKey, sub);
        const encodeImage = (img, useQuality) => {
            if (!img || (typeof img.isEmpty === 'function' && img.isEmpty())) return;
            const sz = typeof img.getSize === 'function' ? img.getSize() : { width: 1280, height: 800 };
            sub.jpg = img.toJPEG(Math.max(35, Math.min(92, useQuality)));
            sub.width = sz.width || 1280;
            sub.height = sz.height || 800;
            sub.seq += 1;
        };
        if (typeof target.wc.beginFrameSubscription === 'function') {
            try {
                target.wc.beginFrameSubscription(true, (img) => {
                    if (activeSubs.get(tabKey) !== sub || target.wc.isDestroyed()) return;
                    const now = Date.now();
                    const gap = now - sub.lastEncodeAt;
                    if (gap < 75) {
                        if (!sub.settleTimer) {
                            sub.settleTimer = setTimeout(() => {
                                sub.settleTimer = null;
                                if (activeSubs.get(tabKey) !== sub || target.wc.isDestroyed()) return;
                                void target.wc.capturePage().then((im) => {
                                    if (activeSubs.get(tabKey) === sub) {
                                        sub.lastEncodeAt = Date.now();
                                        encodeImage(im, Math.min(84, sub.quality + 10));
                                    }
                                }).catch(() => {});
                            }, 220);
                            if (sub.settleTimer && typeof sub.settleTimer.unref === 'function') sub.settleTimer.unref();
                        }
                        return;
                    }
                    sub.lastEncodeAt = now;
                    const adaptiveQ = gap < 180 ? Math.max(45, sub.quality - 12) : sub.quality;
                    try { encodeImage(img, adaptiveQ); } catch (_) {}
                    if (sub.settleTimer) clearTimeout(sub.settleTimer);
                    if (adaptiveQ < sub.quality) {
                        sub.settleTimer = setTimeout(() => {
                            sub.settleTimer = null;
                            if (activeSubs.get(tabKey) !== sub || target.wc.isDestroyed()) return;
                            void target.wc.capturePage().then((im) => {
                                if (activeSubs.get(tabKey) === sub) {
                                    sub.lastEncodeAt = Date.now();
                                    encodeImage(im, Math.min(84, sub.quality + 10));
                                }
                            }).catch(() => {});
                        }, 240);
                        if (sub.settleTimer && typeof sub.settleTimer.unref === 'function') sub.settleTimer.unref();
                    }
                });
                sub.subscribed = true;
                target.wc.once('destroyed', () => stopDirtySub(tabKey, false));
            } catch (_) {}
        }
        return sub;
    };

    const isBrowserTabWc = (wc) => {
        if (!wc) return false;
        const reg = getWcvRegistry();
        if (reg && reg.entries && typeof reg.entries.values === 'function') {
            for (const entry of reg.entries.values()) {
                if (entry?.view?.webContents === wc) return true;
            }
        }
        for (const win of fallbackTabs.values()) {
            if (win && !win.isDestroyed() && win.webContents === wc) return true;
        }
        return false;
    };

    const listHubWebContents = () => {
        const out = [];
        const seen = new Set();
        const lsInfo = readActiveAuthBootLs();
        const lsPortStr = lsInfo.port > 0 ? `:${lsInfo.port}` : '';
        const pushWc = (wc) => {
            if (!wc || seen.has(wc) || (typeof wc.isDestroyed === 'function' && wc.isDestroyed())) return;
            if (isBrowserTabWc(wc)) return;
            seen.add(wc);
            out.push(wc);
        };
        try {
            const all = typeof electronMod.webContents?.getAllWebContents === 'function'
                ? electronMod.webContents.getAllWebContents() : [];
            const preferred = [];
            const secondary = [];
            for (const wc of all) {
                if (!wc || wc.isDestroyed() || isBrowserTabWc(wc)) continue;
                const curUrl = String(typeof wc.getURL === 'function' ? wc.getURL() : '');
                if (!/^https?:\/\/(?:127\.0\.0\.1|localhost):\d+/i.test(curUrl)) continue;
                if (lsPortStr && curUrl.includes(lsPortStr)) preferred.push(wc);
                else secondary.push(wc);
            }
            for (const wc of preferred) pushWc(wc);
            for (const wc of secondary) pushWc(wc);
        } catch (_) {}
        const win = getMainElectronWindow();
        if (win && win.webContents) pushWc(win.webContents);
        return out;
    };

    const inspectTabElement = async (target, xRaw, yRaw, viewWRaw, viewHRaw, mode) => {
        const xIn = Math.max(0, Math.min(8192, Number(xRaw) || 0));
        const yIn = Math.max(0, Math.min(8192, Number(yRaw) || 0));
        const vwIn = Math.max(0, Math.min(8192, Number(viewWRaw) || 0));
        const vhIn = Math.max(0, Math.min(8192, Number(viewHRaw) || 0));
        const script = `(function(rx,ry,vw,vh){
            var iw=Math.max(1,window.innerWidth||1),ih=Math.max(1,window.innerHeight||1);
            var px=vw>0?Math.round(rx*(iw/vw)):Math.round(rx);
            var py=vh>0?Math.round(ry*(ih/vh)):Math.round(ry);
            var el=document.elementFromPoint(px,py);
            if(!el)return null;
            var r=el.getBoundingClientRect();
            var tag=(el.tagName||'').toLowerCase();
            var id=typeof el.id==='string'?el.id.trim():'';
            var cls=typeof el.className==='string'?el.className.trim().split(/\\s+/).filter(Boolean).slice(0,4):[];
            var buildSel=function(node){
                var parts=[],cur=node,depth=0;
                while(cur&&cur.nodeType===1&&depth<4){
                    var t=(cur.tagName||'').toLowerCase();
                    if(!t||t==='html'||t==='body'){if(!parts.length&&t)parts.unshift(t);break;}
                    var cid=typeof cur.id==='string'?cur.id.trim():'';
                    if(cid&&/^[A-Za-z_][\\w-]*$/.test(cid)){parts.unshift(t+'#'+cid);break;}
                    var cList=typeof cur.className==='string'?cur.className.trim().split(/\\s+/).filter(function(c){return /^[A-Za-z_][\\w-]{0,36}$/.test(c);}).slice(0,2):[];
                    var seg=t+(cList.length?'.'+cList.join('.'):'');
                    var par=cur.parentElement;
                    if(par){
                        var sibs=Array.prototype.filter.call(par.children,function(ch){return ch.tagName===cur.tagName;});
                        if(sibs.length>1)seg+=':nth-of-type('+(sibs.indexOf(cur)+1)+')';
                    }
                    parts.unshift(seg);
                    cur=par;depth++;
                }
                return parts.join(' > ');
            };
            var inpType=(el.getAttribute&&el.getAttribute('type')||'').toLowerCase();
            var autoCmp=(el.getAttribute&&el.getAttribute('autocomplete')||'').toLowerCase();
            var sensitive=inpType==='password'||inpType==='hidden'||/cc-|card|cvv|cvc|ssn|otp|token|secret/i.test(autoCmp+' '+(el.name||'')+' '+id);
            var role=(el.getAttribute&&el.getAttribute('role'))||'';
            var aria=(el.getAttribute&&(el.getAttribute('aria-label')||el.getAttribute('title')||el.getAttribute('alt')||el.getAttribute('placeholder')))||'';
            var txt=sensitive?'':String(aria||el.innerText||el.textContent||'').replace(/\\s+/g,' ').trim().slice(0,140);
            var cs=window.getComputedStyle?window.getComputedStyle(el):null;
            var styles=cs?{color:cs.color,backgroundColor:cs.backgroundColor,fontSize:cs.fontSize,display:cs.display}:{};
            return {
                tag:tag,id:id,classes:cls,role:role,name:txt,selector:buildSel(el),sensitive:sensitive,
                box:{x:Math.round(r.left),y:Math.round(r.top),w:Math.round(r.width),h:Math.round(r.height)},
                norm:{x:r.left/iw,y:r.top/ih,w:r.width/iw,h:r.height/ih},
                styles:styles,url:location.href,title:document.title||'',vw:iw,vh:ih
            };
        })(${xIn},${yIn},${vwIn},${vhIn})`;
        const elem = await target.wc.executeJavaScript(script, true).catch(() => null);
        if (!elem || typeof elem !== 'object') return { ok: true, element: null, pngDataUrl: '' };
        let pngDataUrl = '';
        if (mode === 'pick' && !elem.sensitive && elem.box && elem.box.w >= 4 && elem.box.h >= 4) {
            try {
                const pad = 8;
                const cx = Math.max(0, Math.floor(elem.box.x - pad));
                const cy = Math.max(0, Math.floor(elem.box.y - pad));
                const cw = Math.max(8, Math.min(1280, Math.ceil(elem.box.w + pad * 2)));
                const ch = Math.max(8, Math.min(900, Math.ceil(elem.box.h + pad * 2)));
                const snap = await target.wc.capturePage({ x: cx, y: cy, width: cw, height: ch });
                if (snap && (typeof snap.isEmpty !== 'function' || !snap.isEmpty())) {
                    const url = snap.toDataURL();
                    if (typeof url === 'string' && url.startsWith('data:image/') && url.length <= 700000) {
                        pngDataUrl = url;
                    }
                }
            } catch (_) {}
        }
        return { ok: true, element: elem, pngDataUrl };
    };

    const listAllTabs = () => {
        const out = [];
        const seen = new Set();
        const reg = getWcvRegistry();
        if (reg && reg.entries && typeof reg.entries.values === 'function') {
            for (const entry of reg.entries.values()) {
                const wc = entry?.view?.webContents;
                if (!wc || wc.isDestroyed()) continue;
                const k = String(entry.tabKey || '');
                if (!k || seen.has(k)) continue;
                seen.add(k);
                const b = typeof entry.view?.getBounds === 'function' ? entry.view.getBounds() : (entry.boundsDip || { width: 1280, height: 800 });
                const tabUrl = String((typeof wc.getURL === 'function' ? wc.getURL() : '') || entry.lastUrl || '');
                out.push({
                    tabKey: k,
                    url: tabUrl,
                    title: String((typeof wc.getTitle === 'function' ? wc.getTitle() : '') || entry.lastTitle || ''),
                    loading: Boolean(typeof wc.isLoading === 'function' && wc.isLoading()),
                    canGoBack: Boolean(wc.navigationHistory?.canGoBack?.() ?? wc.canGoBack?.()),
                    canGoForward: Boolean(wc.navigationHistory?.canGoForward?.() ?? wc.canGoForward?.()),
                    securityLevel: computeSecurityLevel(wc, tabUrl),
                    agentOwned: Boolean(entry.everAgentOwned || (typeof reg.isTabEverAgentOwned === 'function' && reg.isTabEverAgentOwned(k))),
                    width: b?.width || 1280,
                    height: b?.height || 800,
                    source: 'wcv',
                });
            }
        }
        for (const [k, win] of fallbackTabs.entries()) {
            if (!win || win.isDestroyed() || !win.webContents || win.webContents.isDestroyed()) {
                fallbackTabs.delete(k);
                continue;
            }
            if (seen.has(k)) continue;
            const wc = win.webContents;
            const sz = typeof win.getContentSize === 'function' ? win.getContentSize() : [1280, 800];
            const fbUrl = String(wc.getURL() || '');
            out.push({
                tabKey: k,
                url: fbUrl,
                title: String(wc.getTitle() || ''),
                loading: Boolean(wc.isLoading()),
                canGoBack: Boolean(wc.navigationHistory?.canGoBack?.() ?? wc.canGoBack?.()),
                canGoForward: Boolean(wc.navigationHistory?.canGoForward?.() ?? wc.canGoForward?.()),
                securityLevel: computeSecurityLevel(wc, fbUrl),
                agentOwned: false,
                width: sz[0] || 1280,
                height: sz[1] || 800,
                source: 'electron',
            });
        }
        return out;
    };

    const resolveTabTarget = (tabKey) => {
        const k = String(tabKey || '').trim();
        if (!k) return null;
        const reg = getWcvRegistry();
        if (reg && typeof reg.getEntry === 'function') {
            const entry = reg.getEntry(k);
            const wc = entry?.view?.webContents;
            if (entry && wc && !wc.isDestroyed()) {
                return { kind: 'wcv', reg, entry, wc, tabKey: k };
            }
        }
        const fbWin = fallbackTabs.get(k);
        if (fbWin && !fbWin.isDestroyed() && fbWin.webContents && !fbWin.webContents.isDestroyed()) {
            return { kind: 'fallback', win: fbWin, wc: fbWin.webContents, tabKey: k };
        }
        return null;
    };

    const wireManualTabGuards = (wc) => {
        if (!wc || wc.__agyManualGuardsWired || wc.isDestroyed()) return;
        wc.__agyManualGuardsWired = true;
        try {
            if (wc.session) attachDownloadSession(wc.session);
            wc.on('did-finish-load', () => {
                if (typeof wc.id === 'number') certErrorWcIds.delete(wc.id);
            });
            wc.on('did-fail-load', (_e, code) => {
                if (typeof wc.id === 'number' && code <= -200 && code >= -217) certErrorWcIds.add(wc.id);
            });
            if (typeof wc.setWindowOpenHandler === 'function') {
                wc.setWindowOpenHandler((details) => {
                    const nextUrl = String(details?.url || '').trim();
                    if (isAllowedWcvUrl(nextUrl)) {
                        void openTab(nextUrl, 1280, 800).catch(() => {});
                    }
                    return { action: 'deny' };
                });
            }
        } catch (_) {}
    };

    const openTab = async (rawUrl, width, height) => {
        const w = Math.max(320, Math.min(2560, Number(width) || 1280));
        const h = Math.max(320, Math.min(1600, Number(height) || 800));
        const tabKey = `server-browser:${crypto.randomBytes(6).toString('hex')}`;
        const reg = getWcvRegistry();
        const mainWin = getMainElectronWindow();
        if (reg && mainWin && typeof reg.acquire === 'function') {
            try {
                await reg.acquire(mainWin, mainWin.webContents, {
                    tabKey,
                    partition: SHARED_PARTITION,
                    initialUrl: rawUrl,
                });
                const entry = reg.getEntry?.(tabKey);
                if (entry?.view?.webContents && !entry.view.webContents.isDestroyed()) {
                    wireManualTabGuards(entry.view.webContents);
                    try { reg.setRemoteStreamActive?.(tabKey, true); } catch (_) {}
                    try { reg.prepareHiddenCapture?.(tabKey); } catch (_) {}
                    try { entry.view.setBounds({ x: 0, y: 0, width: w, height: h }); } catch (_) {}
                    if (rawUrl && rawUrl !== 'about:blank' && !entry.view.webContents.getURL()) {
                        void entry.view.webContents.loadURL(rawUrl).catch(() => {});
                    }
                    return tabKey;
                }
            } catch (_) {}
        }
        const win = new electronMod.BrowserWindow({
            show: false,
            width: w,
            height: h,
            useContentSize: true,
            webPreferences: {
                partition: SHARED_PARTITION,
                contextIsolation: true,
                nodeIntegration: false,
                sandbox: true,
                backgroundThrottling: false,
            },
        });
        win.__agyFallbackWcvWin = true;
        wireManualTabGuards(win.webContents);
        fallbackTabs.set(tabKey, win);
        win.on('closed', () => { stopDirtySub(tabKey, false); fallbackTabs.delete(tabKey); });
        void win.loadURL(rawUrl).catch(() => {});
        return tabKey;
    };

    const server = http.createServer(async (req, res) => {
        try {
            if (!safeTokenMatch(req.headers['x-agy-wcv-token'], token)) {
                res.writeHead(401, { 'Content-Type': 'application/json' });
                res.end('{"error":"unauthorized"}');
                return;
            }
            const u = new URL(req.url || '/', 'http://127.0.0.1');
            if (req.method === 'GET' && u.pathname === '/wcv/tabs') {
                if (!_wcvBridgeState?.hubWindowId) {
                    const discovered = await readElectronHubWindowId();
                    if (discovered && _wcvBridgeState) {
                        _wcvBridgeState.hubWindowId = discovered;
                        pushWcvBridgeToRouter();
                    }
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify({ ok: true, hubWindowId: _wcvBridgeState?.hubWindowId || '', tabs: listAllTabs(), downloads: serializeDownloads() }));
                return;
            }
            if (req.method === 'GET' && u.pathname === '/wcv/downloads') {
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify({ ok: true, downloads: serializeDownloads() }));
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/downloads/cancel') {
                const body = await readJsonBody(req);
                const id = String(body.id || '').trim();
                const rec = downloadsMap.get(id);
                let cancelled = false;
                if (rec && rec.item && typeof rec.item.cancel === 'function') {
                    try { rec.item.cancel(); cancelled = true; } catch (_) {}
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify({ ok: true, cancelled }));
                return;
            }
            if (req.method === 'GET' && u.pathname === '/wcv/downloads/file') {
                const id = String(u.searchParams.get('id') || '').trim();
                const rec = downloadsMap.get(id);
                if (!rec || rec.state !== 'completed' || !rec.savePath || !fs.existsSync(rec.savePath)) {
                    res.writeHead(404, { 'Content-Type': 'application/json' });
                    res.end('{"error":"download_not_found"}');
                    return;
                }
                const st = fs.statSync(rec.savePath);
                const safeDisp = String(rec.filename || 'download').replace(/["\\\r\n]+/g, '_');
                res.writeHead(200, {
                    'Content-Type': rec.mimeType || 'application/octet-stream',
                    'Content-Length': String(st.size),
                    'Content-Disposition': `attachment; filename="${safeDisp}"`,
                    'X-Content-Type-Options': 'nosniff',
                });
                fs.createReadStream(rec.savePath).pipe(res);
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/register-convo') {
                const body = await readJsonBody(req);
                const cid = String(body.cascadeId || '').trim();
                if (!/^[A-Za-z0-9._:-]{1,128}$/.test(cid)) {
                    res.writeHead(400, { 'Content-Type': 'application/json' });
                    res.end('{"error":"invalid_cascade_id"}');
                    return;
                }
                const registered = await registerRemoteConversationInHub(cid);
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify({ ok: true, registered, hubWindowId: _wcvBridgeState?.hubWindowId || '' }));
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/inspect') {
                const body = await readJsonBody(req);
                const target = resolveTabTarget(body.tabKey);
                if (!target) {
                    res.writeHead(404, { 'Content-Type': 'application/json' });
                    res.end('{"error":"tab_not_found"}');
                    return;
                }
                const mode = body.mode === 'pick' ? 'pick' : 'hover';
                const out = await inspectTabElement(target, body.x, body.y, body.viewW, body.viewH, mode);
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify(out));
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/stream-state') {
                const body = await readJsonBody(req);
                const k = String(body.tabKey || '').trim();
                const active = Boolean(body.active);
                if (k) {
                    if (active) {
                        const target = resolveTabTarget(k);
                        if (target) startDirtySub(target, body.quality);
                    } else {
                        stopDirtySub(k, true);
                    }
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end('{"ok":true}');
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/clear-site-data') {
                const body = await readJsonBody(req);
                const target = resolveTabTarget(body.tabKey);
                const origin = String(body.origin || '').trim();
                if (!target || !isAllowedWcvUrl(origin)) {
                    res.writeHead(400, { 'Content-Type': 'application/json' });
                    res.end('{"error":"invalid_origin_or_tab"}');
                    return;
                }
                const parsedOrigin = new URL(origin).origin;
                if (target.wc.session && typeof target.wc.session.clearStorageData === 'function') {
                    await target.wc.session.clearStorageData({ origin: parsedOrigin }).catch(() => {});
                    await target.wc.session.clearCache?.().catch(() => {});
                }
                target.wc.reload();
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end('{"ok":true}');
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/stop-agent') {
                const body = await readJsonBody(req);
                const scopeId = String(body.scopeId || '').trim().slice(0, 128);
                let stopped = false;
                const expr = `typeof globalThis.__AGY_STOP_AGENT_BROWSER__==='function'?Boolean(globalThis.__AGY_STOP_AGENT_BROWSER__(${JSON.stringify(scopeId)})):false`;
                for (const wc of listHubWebContents()) {
                    if (!wc || wc.isDestroyed()) continue;
                    const ok = await wc.executeJavaScript(expr).catch(() => false);
                    if (ok) { stopped = true; break; }
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify({ ok: true, stopped }));
                return;
            }
            if (req.method === 'GET' && u.pathname === '/wcv/frame') {
                const target = resolveTabTarget(u.searchParams.get('tabKey'));
                if (!target) {
                    res.writeHead(404, { 'Content-Type': 'application/json' });
                    res.end('{"error":"tab_not_found"}');
                    return;
                }
                const fmt = String(u.searchParams.get('format') || 'jpeg').toLowerCase();
                const curUrl = String(target.wc.getURL() || '');
                const baseHeaders = {
                    'X-Wcv-Url': encodeURIComponent(curUrl),
                    'X-Wcv-Title': encodeURIComponent(String(target.wc.getTitle() || '')),
                    'X-Wcv-Loading': target.wc.isLoading() ? '1' : '0',
                    'X-Wcv-Back': (target.wc.navigationHistory?.canGoBack?.() ?? target.wc.canGoBack?.()) ? '1' : '0',
                    'X-Wcv-Forward': (target.wc.navigationHistory?.canGoForward?.() ?? target.wc.canGoForward?.()) ? '1' : '0',
                    'X-Wcv-Security': computeSecurityLevel(target.wc, curUrl),
                };
                if (fmt === 'png') {
                    if (target.kind === 'wcv' && !target.entry.visible) {
                        try { target.reg.prepareHiddenCapture?.(target.tabKey); } catch (_) {}
                    }
                    const img = await target.wc.capturePage();
                    if (!img || (typeof img.isEmpty === 'function' && img.isEmpty())) {
                        res.writeHead(204);
                        res.end();
                        return;
                    }
                    const sz = typeof img.getSize === 'function' ? img.getSize() : { width: 1280, height: 800 };
                    const png = img.toPNG();
                    res.writeHead(200, {
                        ...baseHeaders,
                        'Content-Type': 'image/png',
                        'Content-Length': String(png.length),
                        'X-Wcv-Width': String(sz.width || 1280),
                        'X-Wcv-Height': String(sz.height || 800),
                    });
                    res.end(png);
                    return;
                }
                const q = Math.max(35, Math.min(92, Number(u.searchParams.get('q')) || 68));
                const sinceSeq = Number(u.searchParams.get('sinceSeq') || 0) || 0;
                const sub = startDirtySub(target, q);
                if (sub.subscribed && sub.seq > 0) {
                    if (sinceSeq > 0 && sub.seq <= sinceSeq) {
                        res.writeHead(204, { ...baseHeaders, 'X-Wcv-Seq': String(sub.seq) });
                        res.end();
                        return;
                    }
                    if (sub.jpg && sub.jpg.length > 0) {
                        res.writeHead(200, {
                            ...baseHeaders,
                            'Content-Type': 'image/jpeg',
                            'Content-Length': String(sub.jpg.length),
                            'X-Wcv-Width': String(sub.width),
                            'X-Wcv-Height': String(sub.height),
                            'X-Wcv-Seq': String(sub.seq),
                        });
                        res.end(sub.jpg);
                        return;
                    }
                }
                const img = await target.wc.capturePage();
                if (!img || (typeof img.isEmpty === 'function' && img.isEmpty())) {
                    res.writeHead(204);
                    res.end();
                    return;
                }
                const sz = typeof img.getSize === 'function' ? img.getSize() : { width: 1280, height: 800 };
                const jpg = img.toJPEG(q);
                sub.jpg = jpg;
                sub.width = sz.width || 1280;
                sub.height = sz.height || 800;
                sub.seq += 1;
                res.writeHead(200, {
                    ...baseHeaders,
                    'Content-Type': 'image/jpeg',
                    'Content-Length': String(jpg.length),
                    'X-Wcv-Width': String(sub.width),
                    'X-Wcv-Height': String(sub.height),
                    'X-Wcv-Seq': String(sub.seq),
                });
                res.end(jpg);
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/open') {
                const body = await readJsonBody(req);
                const rawUrl = String(body.url || 'https://www.google.com').trim();
                if (!isAllowedWcvUrl(rawUrl)) {
                    res.writeHead(400, { 'Content-Type': 'application/json' });
                    res.end('{"error":"disallowed_url_scheme"}');
                    return;
                }
                const tabKey = await openTab(rawUrl, body.width, body.height);
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify({ ok: true, tabKey }));
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/close') {
                const body = await readJsonBody(req);
                const target = resolveTabTarget(body.tabKey);
                if (target) {
                    stopDirtySub(target.tabKey, false);
                    if (target.kind === 'wcv') {
                        try { target.reg.setRemoteStreamActive?.(target.tabKey, false); } catch (_) {}
                        try { target.reg.dispose?.(target.tabKey); } catch (_) {}
                    } else if (target.win && !target.win.isDestroyed()) {
                        target.win.destroy();
                        fallbackTabs.delete(target.tabKey);
                    }
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end('{"ok":true}');
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/navigate') {
                const body = await readJsonBody(req);
                const rawUrl = String(body.url || '').trim();
                const target = resolveTabTarget(body.tabKey);
                if (!target || !isAllowedWcvUrl(rawUrl)) {
                    res.writeHead(400, { 'Content-Type': 'application/json' });
                    res.end('{"error":"invalid_target_or_url"}');
                    return;
                }
                void target.wc.loadURL(rawUrl).catch(() => {});
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end('{"ok":true}');
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/control') {
                const body = await readJsonBody(req);
                const target = resolveTabTarget(body.tabKey);
                if (!target) {
                    res.writeHead(404, { 'Content-Type': 'application/json' });
                    res.end('{"error":"tab_not_found"}');
                    return;
                }
                const act = String(body.action || '');
                if (act === 'back') {
                    if (target.wc.navigationHistory?.canGoBack?.()) target.wc.navigationHistory.goBack();
                    else if (target.wc.canGoBack?.()) target.wc.goBack();
                } else if (act === 'forward') {
                    if (target.wc.navigationHistory?.canGoForward?.()) target.wc.navigationHistory.goForward();
                    else if (target.wc.canGoForward?.()) target.wc.goForward();
                } else if (act === 'reload') {
                    target.wc.reload();
                } else if (act === 'stop') {
                    target.wc.stop();
                } else if (act === 'resize') {
                    const nw = Math.max(320, Math.min(2560, Number(body.width) || 1280));
                    const nh = Math.max(320, Math.min(1600, Number(body.height) || 800));
                    if (target.kind === 'wcv' && typeof target.entry.view?.setBounds === 'function') {
                        target.entry.view.setBounds({ x: 0, y: 0, width: nw, height: nh });
                    } else if (target.kind === 'fallback' && !target.win.isDestroyed()) {
                        target.win.setContentSize(nw, nh);
                    }
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end('{"ok":true}');
                return;
            }
            if (req.method === 'POST' && u.pathname === '/wcv/input') {
                const body = await readJsonBody(req);
                const target = resolveTabTarget(body.tabKey);
                const ev = body.event && typeof body.event === 'object' ? body.event : null;
                if (!target || !ev) {
                    res.writeHead(400, { 'Content-Type': 'application/json' });
                    res.end('{"error":"invalid_input"}');
                    return;
                }
                const kind = String(ev.kind || '');
                const mods = Array.isArray(ev.modifiers) ? ev.modifiers.filter((m) => typeof m === 'string').slice(0, 6) : [];
                if (kind === 'insertText' && typeof ev.text === 'string' && ev.text.length > 0 && ev.text.length <= 4096) {
                    target.wc.focus();
                    await target.wc.insertText(ev.text);
                } else if (kind === 'mouseDown' || kind === 'mouseUp' || kind === 'mouseMove') {
                    if (kind === 'mouseDown') target.wc.focus();
                    target.wc.sendInputEvent({
                        type: kind,
                        x: Math.round(Number(ev.x) || 0),
                        y: Math.round(Number(ev.y) || 0),
                        button: ['left', 'middle', 'right'].includes(ev.button) ? ev.button : 'left',
                        clickCount: Math.max(1, Math.min(3, Number(ev.clickCount) || 1)),
                        modifiers: mods,
                    });
                } else if (kind === 'mouseWheel') {
                    target.wc.sendInputEvent({
                        type: 'mouseWheel',
                        x: Math.round(Number(ev.x) || 0),
                        y: Math.round(Number(ev.y) || 0),
                        deltaX: Math.round(Number(ev.deltaX) || 0),
                        deltaY: Math.round(Number(ev.deltaY) || 0),
                        canScroll: true,
                        modifiers: mods,
                    });
                } else if (kind === 'keyDown' || kind === 'keyUp' || kind === 'char') {
                    const keyCode = String(ev.keyCode || '').slice(0, 32);
                    if (keyCode) {
                        target.wc.focus();
                        target.wc.sendInputEvent({ type: kind, keyCode, modifiers: mods });
                    }
                }
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end('{"ok":true}');
                return;
            }
            res.writeHead(404, { 'Content-Type': 'application/json' });
            res.end('{"error":"not_found"}');
        } catch (err) {
            res.writeHead(500, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify({ error: String(err?.message || 'internal_error') }));
        }
    });

    _wcvBridgeState = { server, token, port: 0, listHubWebContents };
    server.listen(0, '127.0.0.1', () => {
        const addr = server.address();
        if (addr && typeof addr === 'object' && addr.port) {
            _wcvBridgeState.port = addr.port;
            pushWcvBridgeToRouter();
        }
    });
    if (typeof server.unref === 'function') server.unref();
}

async function readElectronHubWindowId() {
    try {
        const listFn = _wcvBridgeState?.listHubWebContents;
        const targets = typeof listFn === 'function' ? listFn() : [];
        if (targets.length === 0) {
            const win = getMainElectronWindow();
            if (win && win.webContents && !win.webContents.isDestroyed()) targets.push(win.webContents);
        }
        for (const wc of targets) {
            if (!wc || wc.isDestroyed()) continue;
            const id = await wc.executeJavaScript('String(window.__AGY_LOCAL_HUB_WINDOW_ID__ || "")').catch(() => '');
            if (typeof id === 'string' && id.trim()) return id.trim().slice(0, 128);
        }
        return '';
    } catch (_) {
        return '';
    }
}

async function registerRemoteConversationInHub(cascadeId) {
    try {
        const cid = String(cascadeId || '').trim();
        if (!cid) return false;
        const listFn = _wcvBridgeState?.listHubWebContents;
        const targets = typeof listFn === 'function' ? listFn() : [];
        if (targets.length === 0) {
            const win = getMainElectronWindow();
            if (win && win.webContents && !win.webContents.isDestroyed()) targets.push(win.webContents);
        }
        let anyOk = false;
        const cidLit = JSON.stringify(cid);
        const expr = `(function(){var id=${cidLit};var s=(globalThis.__AGY_REMOTE_CONVOS__=globalThis.__AGY_REMOTE_CONVOS__||new Set());s.add(id);if(typeof globalThis.__AGY_ACTUATOR_READVERTISE__==='function'){globalThis.__AGY_ACTUATOR_READVERTISE__(id);return true;}return false;})()`;
        for (const wc of targets) {
            if (!wc || wc.isDestroyed()) continue;
            const ok = await wc.executeJavaScript(expr).catch(() => false);
            if (ok) anyOk = true;
            if (!_wcvBridgeState?.hubWindowId) {
                const wid = await wc.executeJavaScript('String(window.__AGY_LOCAL_HUB_WINDOW_ID__ || "")').catch(() => '');
                if (typeof wid === 'string' && wid.trim() && _wcvBridgeState) {
                    _wcvBridgeState.hubWindowId = wid.trim().slice(0, 128);
                    pushWcvBridgeToRouter();
                }
            }
        }
        return anyOk;
    } catch (_) {
        return false;
    }
}

function pushWcvBridgeToRouter() {
    if (!_wcvBridgeState || !_wcvBridgeState.port || !_wcvBridgeState.token) return;
    if (process.env.ANTIGRAVITY_TEST === '1' || process.env.NODE_TEST_CONTEXT) return;
    const routerPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
    void readElectronHubWindowId().then((hubWindowId) => {
        if (hubWindowId) _wcvBridgeState.hubWindowId = hubWindowId;
        try {
            const cli = require('./agy_turbo_client.js');
            void cli.daemonFetch('/api/share/register-wcv', {
                port: _wcvBridgeState.port,
                token: _wcvBridgeState.token,
                pid: process.pid,
                hubWindowId: _wcvBridgeState.hubWindowId || '',
            }, routerPort).catch(() => {});
        } catch (_) {}
    });
}
function readActiveAuthBootLs() {
    try {
        const authBoot = require('./authBootstrap.js');
        return {
            port: typeof authBoot.getActiveLsPort === 'function' ? Number(authBoot.getActiveLsPort() || 0) : 0,
            csrfToken: typeof authBoot.getActiveLsCsrfToken === 'function' ? String(authBoot.getActiveLsCsrfToken() || '') : '',
            mintBootstrapToken: typeof authBoot.mintActiveLsBootstrapToken === 'function' ? authBoot.mintActiveLsBootstrapToken : null,
        };
    } catch (_) {
        return { port: 0, csrfToken: '', mintBootstrapToken: null };
    }
}

function pushLsAuthToRouter() {
    if (process.env.ANTIGRAVITY_TEST === '1' || process.env.NODE_TEST_CONTEXT) return false;
    const info = readActiveAuthBootLs();
    if (!info.port || !info.csrfToken) return false;
    const key = `${info.port}:${info.csrfToken}`;
    if (key === _lastPushedLsKey) return true;
    const routerPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
    try {
        const cli = require('./agy_turbo_client.js');
        cli.recordLsRuntimeInfo({ port: info.port, csrf: info.csrfToken, pid: process.pid });
        void cli.daemonFetch('/api/share/register-ls', { port: info.port, csrfToken: info.csrfToken, pid: process.pid }, routerPort)
            .then((res) => { if (res && res.ok) _lastPushedLsKey = key; })
            .catch(() => {});
    } catch (_) {}
    return true;
}

function schedulePushLsAuthToRouter() {
    ensureWcvLoopbackBridge();
    pushLsAuthToRouter();
    pushWcvBridgeToRouter();
    for (const ms of [1200, 3500, 7500, 15000, 30000]) {
        const t = setTimeout(() => { pushLsAuthToRouter(); pushWcvBridgeToRouter(); }, ms);
        if (t && typeof t.unref === 'function') t.unref();
    }
}

let _cachedUiCode = null;
function getShareUiCode() {
    if (_cachedUiCode === null) {
        const uiPath = path.join(__dirname, 'ui', 'share_ui.js');
        _cachedUiCode = fs.existsSync(uiPath) ? fs.readFileSync(uiPath, 'utf8') : '';
    }
    return _cachedUiCode;
}

module.exports = function attachAppShareHook(win) {
    if (!win || !win.webContents || win._antigravitySuiteShareAttached) return;
    win._antigravitySuiteShareAttached = true;

    const injectIntoTarget = (target) => {
        try {
            if (!target || (typeof target.isDestroyed === 'function' && target.isDestroyed())) return;
            const currentURL = typeof target.getURL === 'function' ? target.getURL() : '';
            if (!currentURL || !/^https?:\/\/(?:127\.0\.0\.1|localhost):\d+/i.test(currentURL)) return;
            const code = getShareUiCode();
            if (!code) return;
            const routerPort = Number(process.env.ANTIGRAVITY_ROUTER_PORT || 41999) || 41999;
            let tokBoot = '';
            try { tokBoot = require('./agy_turbo_client.js').buildRendererSessionBootstrapJS(routerPort) + '\n;\n'; } catch (_) {}
            const headlessPerf = process.env.ANTIGRAVITY_SERVER_BROWSER_BRIDGE === '1'
                ? 'globalThis.__AGY_SHARED_BROWSER_SESSION__=true;(function(){try{if(!document.getElementById("agy-headless-perf-css")){var s=document.createElement("style");s.id="agy-headless-perf-css";s.textContent="*,*::before,*::after{animation-duration:0s!important;animation-iteration-count:1!important;transition-duration:0s!important;backdrop-filter:none!important}";(document.head||document.documentElement).appendChild(s);}}catch(_){}})();\n'
                : '';
            const payload = `${headlessPerf}${tokBoot}window.__AGY_ROUTER_HOST__ = ${JSON.stringify(`http://127.0.0.1:${routerPort}`)};\n${code}`;
            if (typeof target.executeJavaScript === 'function') {
                void target.executeJavaScript(payload).catch(() => {});
            }
        } catch (_) {}
    };

    try {
        if (typeof win.webContents.setMaxListeners === 'function') {
            win.webContents.setMaxListeners(Math.max(win.webContents.getMaxListeners?.() || 10, 24));
        }
    } catch (_) {}

    win.webContents.on('did-finish-load', () => {
        schedulePushLsAuthToRouter();
        injectIntoTarget(win.webContents);
    });
    win.webContents.on('did-frame-finish-load', (_e, isMainFrame, frameProcessId, frameRoutingId) => {
        if (isMainFrame) return;
        try {
            const { webFrameMain } = require('electron');
            if (webFrameMain && typeof webFrameMain.fromId === 'function' && frameRoutingId != null) {
                const frame = webFrameMain.fromId(frameProcessId, frameRoutingId);
                if (frame) injectIntoTarget(frame);
            }
        } catch (_) {}
    });
    win.webContents.on('did-create-window', (childWin) => {
        try { attachAppShareHook(childWin); } catch (_) {}
    });
};
