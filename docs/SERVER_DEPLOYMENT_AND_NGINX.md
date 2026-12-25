# Antigravity Turbo — Production Server Deployment & Optimal Nginx Guide

> Complete, high-performance deployment blueprint for running **Antigravity Turbo Server Mode** on a Linux VPS (`Ubuntu 22.04 / 24.04` or `Debian 12`) with **headless standalone Language Server** (~250–350 MB RAM, zero Electron/Xvfb/GPU overhead), **HTTP/2 + Brotli + Keepalive Nginx edge**, **PWA + Web Push**, and **zero-friction delta deploys**.
>
> All examples below use RFC 2606 placeholders (`agy.example.com`, `203.0.113.10`, `user@example.com`). Replace them with your own domain and credentials.

---

## 1. Architecture Overview

```text
Mobile PWA / Desktop Browser (HTTPS / HTTP/2 / Brotli / WebSocket / Web Push)
        │
        ▼
  Nginx Reverse Proxy (:443 TLS 1.3 + Brotli + Rate Limit + Keepalive)
        │  127.0.0.1:43001 (loopback only — closed to WAN)
        ▼
  antigravity-daemon (Go: Router :41999 + ShareGW / PWA / Auth :43001)
        │  127.0.0.1:<random-port> (random --csrf_token)
        ▼
  language_server --standalone (Headless Go binary — NO Electron, NO Xvfb, NO GPU)
```

**Why this stack is fast and lightweight:**
- **No Electron / Xvfb / GPU process:** Server Mode runs the standalone `language_server` directly via `antigravity-turbo` supervisor (~250–350 MB RSS vs 1.5–4.9 GB with Electron + Xvfb).
- **HTTP/2 + Brotli (`br`) on `main.js`:** Compresses Antigravity's 15.5 MB JS bundle down to ~3.4–3.6 MB (saving >1.2 MB over gzip on mobile cold loads).
- **Immutable + Service Worker Cache-First:** Versioned assets (`/main.js?v=...`, `/*.css?v=...`, `/_suite/*?v=...`, `Vazirmatn-Variable.woff2`, PWA icons) return `Cache-Control: private, max-age=31536000, immutable` and are cached in `/sw.js`, making repeat mobile PWA launches near-instant (`0 ms` static network wait).
- **Fail-Closed Auth:** Nginx never uses `proxy_cache` on authenticated routes — every request still passes `sharegw` session verification.

---

## 2. Prerequisites & Firewall Hardening

```bash
# Install Nginx, Certbot, Brotli filter module, and rsync
sudo apt-get update
sudo apt-get install -y nginx certbot python3-certbot-nginx libnginx-mod-http-brotli-filter rsync curl

# Verify Brotli module is enabled
ls -la /etc/nginx/modules-enabled/ | grep -i brotli
```

**Lock down internal ports with UFW** (only `22`, `80`, `443` should ever be public — never expose `:41999` or `:43001`):

```bash
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw enable
```

---

## 3. Kernel TCP BBR Tuning (Optional — Big Win on Mobile 4G/LTE)

Enable Google's BBR congestion control to cut tail latency and packet-loss stalls on cellular links:

```bash
cat <<'EOF' | sudo tee /etc/sysctl.d/99-antigravity-bbr.conf
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.ipv4.tcp_fastopen = 3
EOF
sudo sysctl --system
sysctl net.ipv4.tcp_congestion_control
```

---

## 4. Install Antigravity App, Binaries & Patches

1. Install the Linux Antigravity App bundle into `/opt/antigravity2` (or `/opt/Antigravity-x64`).
2. Install the stripped Go binaries (`antigravity-turbo` and `antigravity-daemon`) into `/usr/local/bin/`:

```bash
# Build stripped Linux binaries locally (cuts size ~30%)
GOOS=linux GOARCH=amd64 go build -mod=mod -ldflags="-s -w" -o /tmp/antigravity-turbo ./cmd/antigravity-turbo
GOOS=linux GOARCH=amd64 go build -mod=mod -ldflags="-s -w" -o /tmp/antigravity-daemon ./cmd/antigravity-daemon

# Upload to server
scp /tmp/antigravity-turbo /tmp/antigravity-daemon root@203.0.113.10:/usr/local/bin/
ssh root@203.0.113.10 'chmod +x /usr/local/bin/antigravity-turbo /usr/local/bin/antigravity-daemon'
```

3. Apply patches to the server Antigravity installation:

```bash
/usr/local/bin/antigravity-turbo patch app --app-dir /opt/antigravity2
```

4. Enable Server Mode via CLI (or Turbo Control Center UI) with a strong password, `trustProxy: true`, and your domain `https://agy.example.com`.

---

## 5. Systemd Always-On Service (`antigravity-server.service`)

Create `/etc/systemd/system/antigravity-server.service`:

```ini
[Unit]
Description=Antigravity Server Mode Always-On Service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
Environment=HOME=/root
Environment=ANTIGRAVITY_APP_DIR=/opt/antigravity2
ExecStart=/usr/local/bin/antigravity-turbo server run
Restart=always
RestartSec=3
LimitNOFILE=65536
OOMScoreAdjust=-200

[Install]
WantedBy=multi-user.target
```

Enable and start:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now antigravity-server.service
sudo systemctl status antigravity-server.service
```

---

## 6. Optimal Nginx Configuration (HTTP/2 + Brotli + Keepalive + Security)

### Step 6.1 — Shared Tuning File (`/etc/nginx/conf.d/antigravity-tuning.conf`)

This defines:
- **Login brute-force rate limit** (`5 req/min` per IP with burst 5)
- **Smart Brotli Upstream Header Map:** strips `Accept-Encoding` toward loopback ONLY when the browser supports `br`, allowing Nginx to Brotli-compress `main.js` (15.5 MB → ~3.5 MB) instead of passing through larger gzip, while non-`br` clients keep zero-CPU upstream gzip!
- **Loopback Keepalive Pool:** reuses 16 idle TCP connections between Nginx and `antigravity-daemon` (`:43001`).

```nginx
limit_req_zone $binary_remote_addr zone=anti_login:10m rate=5r/m;

map $http_accept_encoding $agy_static_upstream_ae {
    ~*br    "";
    default $http_accept_encoding;
}

upstream agy_sharegw_local {
    server 127.0.0.1:43001;
    keepalive 16;
}
```

### Step 6.2 — Site Virtual Host (`/etc/nginx/sites-available/agy.example.com`)

First obtain a TLS certificate via Certbot:

```bash
sudo certbot certonly --nginx -d agy.example.com
```

Then write `/etc/nginx/sites-available/agy.example.com`:

```nginx
server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name agy.example.com;
    server_tokens off;

    ssl_certificate /etc/letsencrypt/live/agy.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/agy.example.com/privkey.pem;
    include /etc/letsencrypt/options-ssl-nginx.conf;
    ssl_dhparam /etc/letsencrypt/ssl-dhparams.pem;

    # Prevent duplicate security headers (Nginx owns them consistently on all status codes)
    proxy_hide_header X-Powered-By;
    proxy_hide_header Strict-Transport-Security;
    proxy_hide_header X-Content-Type-Options;
    proxy_hide_header Referrer-Policy;

    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
    add_header X-Content-Type-Options "nosniff" always;
    add_header Referrer-Policy "same-origin" always;

    # Brotli for modern mobile & desktop browsers (HTML is always included implicitly)
    # Intentionally excludes text/event-stream and application/connect+* to preserve streaming latency
    brotli on;
    brotli_comp_level 4;
    brotli_min_length 512;
    brotli_types
        application/javascript
        text/javascript
        text/css
        application/json
        image/svg+xml
        text/plain
        application/manifest+json;

    # Gzip fallback + proxied JSON/HTML compression
    gzip on;
    gzip_vary on;
    gzip_proxied any;
    gzip_comp_level 5;
    gzip_min_length 512;
    gzip_types
        application/javascript
        text/javascript
        text/css
        application/json
        image/svg+xml
        text/plain
        application/manifest+json;

    client_max_body_size 32m;

    # 1. Rate-limited Server Mode login
    location = /_auth/login {
        limit_req zone=anti_login burst=5 nodelay;
        proxy_pass http://agy_sharegw_local;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # 2. Buffered + Brotli-enabled static assets (still authenticated via sharegw — NO proxy_cache!)
    location ~* ^/(?:main\.js|prism_bundle\.js|compiled_tailwind\.css|jetbox\.css|_suite/.+)$ {
        proxy_pass http://agy_sharegw_local;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Accept-Encoding $agy_static_upstream_ae;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_buffering on;
    }

    # 3. Main app, Connect-RPC, SSE, and WebSocket streams (unbuffered + 24h timeout)
    location / {
        proxy_pass http://agy_sharegw_local;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 86400s;
        proxy_send_timeout 86400s;
        proxy_buffering off;
    }
}

server {
    listen 80;
    listen [::]:80;
    server_name agy.example.com;
    return 301 https://$host$request_uri;
}
```

Enable, test, and reload:

```bash
sudo ln -sf /etc/nginx/sites-available/agy.example.com /etc/nginx/sites-enabled/agy.example.com
sudo nginx -t && sudo systemctl reload nginx
```

> **Note on HTTP/3 (QUIC):** Ubuntu 24.04 ships `nginx 1.24.0` (HTTP/2 only). If you want HTTP/3 over UDP 443, upgrade to official `nginx >= 1.25` (from `nginx.org` mainline repo) or place Caddy / Cloudflare in front of the VPS.

---

## 7. Fast Delta Updates (Recommended Deploy Script)

Because `antigravity-turbo` and `antigravity-daemon` share most binary pages across releases, pre-seeding `/tmp/` and using `rsync --no-whole-file` transfers only the binary diff (typically 10–30 seconds even on slow uplinks):

```bash
#!/usr/bin/env bash
set -euo pipefail
HOST="root@203.0.113.10"
APP_DIR="/opt/antigravity2"

# 1. Build stripped Linux binaries
GOOS=linux GOARCH=amd64 go build -mod=mod -ldflags="-s -w" -o /tmp/antigravity-turbo ./cmd/antigravity-turbo
GOOS=linux GOARCH=amd64 go build -mod=mod -ldflags="-s -w" -o /tmp/antigravity-daemon ./cmd/antigravity-daemon

# 2. Seed delta targets and sync only changed blocks
ssh "$HOST" 'cp -f /usr/local/bin/antigravity-turbo /tmp/antigravity-turbo && cp -f /usr/local/bin/antigravity-daemon /tmp/antigravity-daemon'
rsync -vz --no-whole-file --inplace /tmp/antigravity-turbo /tmp/antigravity-daemon "$HOST:/tmp/"

# 3. Atomic swap, re-patch, restart, and verify
ssh "$HOST" "
set -e
systemctl stop antigravity-server.service
mv -f /tmp/antigravity-turbo /usr/local/bin/antigravity-turbo
mv -f /tmp/antigravity-daemon /usr/local/bin/antigravity-daemon
chmod +x /usr/local/bin/antigravity-turbo /usr/local/bin/antigravity-daemon
/usr/local/bin/antigravity-turbo patch app --app-dir '$APP_DIR'
systemctl start antigravity-server.service
sleep 3
systemctl is-active antigravity-server.service
curl --cacert /root/.config/antigravity/local_ca_bundle.pem --http2 -sS https://localhost:41999/health
echo ''
"
```

---

## 8. Post-Deploy Verification Checklist

Run these from your laptop to confirm every layer is optimal:

```bash
# 1. HTTP/2 + healthz + single set of security headers
curl -sSI --http2 https://agy.example.com/healthz

# 2. Brotli compression active (expect: content-encoding: br)
curl -sS --http2 -H "Accept-Encoding: br, gzip" -D - -o /dev/null https://agy.example.com/_auth/login

# 3. Immutable caching on versioned /_suite/* assets (expect: max-age=31536000, immutable)
curl -sSI --http2 "https://agy.example.com/_suite/icon-192.png?v=check"

# 4. Server memory & restart count (expect ~250-350 MB RSS, NRestarts=0)
ssh root@203.0.113.10 'systemctl show antigravity-server.service -p ActiveState,NRestarts,MemoryCurrent,MemoryPeak'
```

### Troubleshooting Quick Reference
- **PWA does not show "Install App":** Confirm HTTPS certificate is valid, `/_suite/manifest.webmanifest` returns `200`, and `/sw.js` returns `Service-Worker-Allowed: /`.
- **Web Push not arriving on phone:** Open `⚡` Hub Sheet → **Notifications & Sound** → confirm permission is `granted`, **Push Alerts (This Device)** is ON, and tap **Test Push on This Device**.
- **Unexpected logout:** Default Server Mode session TTL is 7 days (`ttlMinutes: 10080`); check `journalctl -u antigravity-server.service -n 100` for `401` or `device lock` entries.
- **High RAM or stuck process:** Check `ps -eo pid,pcpu,rss,comm --sort=-rss | head` — you should see `language_server`, `antigravity-daemon`, and `antigravity-turbo` (never `Xvfb` or `antigravity-app`).
