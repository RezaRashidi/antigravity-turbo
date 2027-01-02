package enterprise

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

var reSafeNginxHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)

func sanitizeNginxHost(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return "hub.example.org"
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "hub.example.org"
	}
	h := strings.TrimSpace(u.Hostname())
	if !reSafeNginxHost.MatchString(h) {
		return "hub.example.org"
	}
	return h
}

func sanitizeNginxCIDR(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "/") {
		if _, cidr, err := net.ParseCIDR(s); err == nil {
			return cidr.String()
		}
		return ""
	}
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return ""
}

// RenderNginxConfig generates an Internet-hardened Nginx reverse proxy configuration
// with TLS 1.3/1.2, strict hostname/CIDR sanitization, unbuffered SSE streaming, and Admin CIDR lock.
func RenderNginxConfig(cfg Config) string {
	host := sanitizeNginxHost(cfg.PublicURL)
	port := cfg.Port
	if port <= 0 {
		port = DefaultPort
	}
	maxMB := cfg.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 12
	}
	adminAllow := "        # allow 203.0.113.0/24;  # Uncomment office/VPN CIDR\n        # deny all;"
	var lines []string
	for _, c := range cfg.AdminAllowedCIDRs {
		if clean := sanitizeNginxCIDR(c); clean != "" {
			lines = append(lines, "        allow "+clean+";")
		}
	}
	if len(lines) > 0 {
		lines = append(lines, "        deny all;")
		adminAllow = strings.Join(lines, "\n")
	}

	return fmt.Sprintf(`# Antigravity Enterprise Hub — Hardened Nginx Reverse Proxy
# Security headers (CSP, HSTS, X-Frame-Options, nosniff) are emitted directly by the Go Hub.
limit_req_zone $binary_remote_addr zone=agy_auth:10m rate=5r/m;
limit_req_zone $binary_remote_addr zone=agy_api:20m rate=30r/s;
limit_conn_zone $binary_remote_addr zone=agy_conn:10m;

server {
    listen 80;
    listen [::]:80;
    server_name %s;
    return 301 https://%s$request_uri;
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name %s;

    ssl_certificate     /etc/letsencrypt/live/%s/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/%s/privkey.pem;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_prefer_server_ciphers on;
    server_tokens       off;
    client_max_body_size %dm;
    client_body_timeout 60s;
    client_header_timeout 15s;

    # Zero-buffering SSE & generation RPC endpoints
    location ~ ^/enterprise/v1internal:(streamGenerateContent|streamGenerateChat|generateContent|generateChat|tabChat|completeCode|generateCode|transformCode|internalAtomicAgenticChat)$ {
        limit_conn agy_conn 10;
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_buffering off;
        proxy_cache off;
        gzip off;
        proxy_read_timeout 900s;
        proxy_send_timeout 900s;
    }

    # Admin login explicitly gated by AdminAllowedCIDRs + strict auth rate limit
    location = /enterprise/api/auth/admin/login {
%s
        limit_req zone=agy_auth burst=5 nodelay;
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 30s;
    }

    # User login & invite redeem endpoints with edge brute-force rate limit
    location ~ ^/enterprise/api/auth/(login|invite/redeem)$ {
        limit_req zone=agy_auth burst=5 nodelay;
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 30s;
    }

    # Admin Panel & Admin APIs (restrict to office/VPN CIDR when possible)
    location ~ ^/enterprise/(admin|api/admin/) {
%s
        limit_req zone=agy_api burst=20 nodelay;
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 30s;
    }

    # General Enterprise APIs & User Portal
    location /enterprise/ {
        limit_req zone=agy_api burst=40 nodelay;
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 60s;
    }

    location / {
        return 404;
    }
}
`, host, host, host, host, host, maxMB, port, adminAllow, port, port, adminAllow, port, port)
}

// RenderSystemdUnit generates a hardened unprivileged Linux systemd unit for Antigravity Enterprise Hub.
func RenderSystemdUnit(cfg Config) string {
	_ = cfg
	return `[Unit]
Description=Antigravity Enterprise Hub
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=antigravity-hub
Group=antigravity-hub
WorkingDirectory=/var/lib/antigravity-hub
ExecStart=/usr/local/bin/antigravity-turbo enterprise serve --data-dir /var/lib/antigravity-hub
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=3s

# Performance & GC ceiling (sized safely for bounded Argon2id + SQLite WAL + concurrent SSE streams)
Environment=GOMEMLIMIT=750MiB
Environment=GOGC=100
MemoryMax=1G

# Secret injection via systemd LoadCredential
LoadCredential=master_key:/etc/antigravity-hub/master.key
# Optional headless Google OAuth credentials (or configure via Admin UI / enterprise oauth-config)
EnvironmentFile=-/etc/antigravity-hub/oauth.env

# Strict OS sandboxing
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
LockPersonality=true
CapabilityBoundingSet=
RestrictAddressFamilies=AF_INET AF_INET6
ReadWritePaths=/var/lib/antigravity-hub

[Install]
WantedBy=multi-user.target
`
}
