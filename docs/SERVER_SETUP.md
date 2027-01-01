# 🌐 Antigravity Server — Complete Setup Guide

<p>
  <a href="#-english"><strong>🇺🇸 English</strong></a>
  &nbsp;&nbsp;•&nbsp;&nbsp;
  <a href="#-فارسی"><strong>🇮🇷 فارسی</strong></a>
</p>

> Step-by-step guide to deploying **Antigravity Turbo Server Mode** on a Linux VPS (`Ubuntu 22.04 / 24.04` or `Debian 12`) with HTTPS (Nginx + Let's Encrypt), always-on `systemd`, Mobile PWA + Web Push, Remote OAuth sign-in, and optional **Electron Browser Mode (Xvfb)** for live built-in browser streaming.
>
> All examples use RFC 2606 placeholders (`antigravity.example.com`, `203.0.113.10`, `user1@example.com`). Replace them with your own domain and credentials.
>
> For advanced Nginx Brotli, HTTP/2 keepalive pools, Linux TCP BBR tuning, and `rsync` delta deploys, also see [SERVER_DEPLOYMENT_AND_NGINX.md](SERVER_DEPLOYMENT_AND_NGINX.md).

---

<a id="-english"></a>

## 🇺🇸 English

### 1. Architecture & Choosing Your Mode

```text
Desktop Browser / Mobile PWA (HTTPS · WebSocket · Voice · Web Push)
        │
        ▼
  Nginx Reverse Proxy (:443 TLS 1.2/1.3)
        │  127.0.0.1:43001 (loopback only — never exposed publicly)
        ▼
  antigravity-turbo / antigravity-daemon (Router :41999 + ShareGW Auth :43001)
        │
        ├── Default: language_server --standalone  (lean headless mode)
        └── Optional (--electron-browser=true): Antigravity Electron App under Xvfb
```

| Mode | RAM | Idle CPU | Capabilities | Recommended VPS |
| :--- | :--- | :--- | :--- | :--- |
| **Standalone (Default)** | ~250–350 MB | < 2% | Full AI chats, multi-account, Codex/Custom Models, Mobile PWA, Web Push, Voice Chat, Terminal/File tools | 1 vCPU, 1–2 GB RAM |
| **Electron Browser Mode** (`--electron-browser=true`) | ~900 MB–1.4 GB | ~10–15% | Everything above **plus** live built-in Browser side panel, AI Browser Subagent, Screenshot, Element Picker, Downloads & shared browser logins across all accounts | 2+ vCPU, 2–4 GB RAM |

---

### 2. Prerequisites & Firewall Hardening

Install base packages on Ubuntu/Debian:

```bash
sudo apt-get update
sudo apt-get install -y curl ca-certificates nginx certbot python3-certbot-nginx libnginx-mod-http-brotli-filter
```

*(Optional — only if you want **Electron Browser Mode** for the live built-in browser and browser subagent)*:

```bash
sudo apt-get install -y xvfb libgbm1 libnss3 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libpango-1.0-0 libcairo2 libasound2t64 || \
sudo apt-get install -y xvfb libgbm1 libnss3 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libpango-1.0-0 libcairo2 libasound2
```

Lock down the firewall so **only SSH (`22`) and HTTP/HTTPS (`80`, `443`)** are reachable publicly (never expose `:41999` or `:43001`):

```bash
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw enable
```

---

### 3. Install Antigravity Turbo & Antigravity App

Download the latest release binary for your CPU architecture (`amd64` or `arm64`):

```bash
# For x86_64 (amd64) servers:
sudo curl -fsSL https://github.com/RezaRashidi/antigravity-turbo/releases/latest/download/antigravity-turbo-linux-amd64 -o /usr/local/bin/antigravity-turbo

# For ARM64 (aarch64) servers, use antigravity-turbo-linux-arm64 instead.
sudo chmod +x /usr/local/bin/antigravity-turbo
antigravity-turbo version
```

Download, install, and patch the Antigravity App automatically:

```bash
antigravity-turbo install app
```

*(If Antigravity App is already installed in a custom directory such as `/opt/Antigravity-x64`, patch it with `antigravity-turbo patch app --app-dir /opt/Antigravity-x64`.)*

---

### 4. Configure Server Mode

Choose a strong password (minimum 10 characters) and configure Server Mode using `--password-stdin` so your password is never saved in shell history:

```bash
printf '%s\n' 'ReplaceWithAStrongPassword!2027' | antigravity-turbo server setup \
  --username admin \
  --password-stdin \
  --domain antigravity.example.com \
  --bind-ip 127.0.0.1 \
  --port 43001 \
  --ttl 10080 \
  --trust-proxy=true \
  --strict-domain=true
```

**Useful optional flags:**
- `--electron-browser=true` — enable the live built-in Electron browser + AI browser subagent (under `Xvfb`).
- `--lock-device=true` — lock Server Mode to a single active device (IP + User-Agent) at a time.
- `--ttl 10080` — session lifetime in minutes (`10080` = 7 days; valid range `15..43200`).

---

### 5. Install the Always-On `systemd` Service

**Option A — User service (recommended for non-root users):**

```bash
antigravity-turbo server service install
sudo loginctl enable-linger "$USER"
antigravity-turbo server service status
```

**Option B — System-wide service (for `root` or dedicated VPS):**

```bash
antigravity-turbo server service print --system | sudo tee /etc/systemd/system/antigravity-server.service >/dev/null
sudo systemctl daemon-reload
sudo systemctl enable --now antigravity-server.service
sudo systemctl status antigravity-server.service
```

---

### 6. Configure Nginx + Let's Encrypt HTTPS

1. Point your DNS `A` record (`antigravity.example.com`) to your server IP (`203.0.113.10`).
2. Issue a free TLS certificate with Certbot:

```bash
sudo certbot certonly --nginx -d antigravity.example.com
```

3. Generate and install the hardened Nginx reverse-proxy configuration:

```bash
antigravity-turbo server nginx-config --domain antigravity.example.com | sudo tee /etc/nginx/sites-available/antigravity.example.com >/dev/null
sudo ln -sf /etc/nginx/sites-available/antigravity.example.com /etc/nginx/sites-enabled/antigravity.example.com
sudo nginx -t && sudo systemctl reload nginx
```

> Want Brotli compression (~75% smaller `main.js`), loopback keepalive pooling, rate-limiting on `/_auth/login`, and TCP BBR tuning? Copy the hardened config from [SERVER_DEPLOYMENT_AND_NGINX.md](SERVER_DEPLOYMENT_AND_NGINX.md#6-optimal-nginx-configuration-http2--brotli--keepalive--security).

---

### 7. First Login, Accounts, Mobile PWA & Built-in Browser

1. Open `https://antigravity.example.com` and sign in with the username and password from Step 4.
2. Open the **⚡ Turbo Control Center** inside the web UI:
   - **Accounts:** Add Google OAuth accounts (using built-in Remote OAuth login right from the browser), OpenAI Codex, Gemini API keys, or Custom Models.
   - **Network & Proxy:** If your server needs an outbound proxy/VPN, configure HTTP/SOCKS5/TUN and verify with the **Network Stress Tester & Auto-Analyzer**.
3. **Install Mobile PWA & Web Push:**
   - On Android (Chrome) or iOS (Safari → Share → Add to Home Screen), install Antigravity as an app.
   - Open the `⚡` Hub Sheet → **Notifications & Sound** → enable **Push Alerts (This Device)** and run **Test Push**.
4. **Built-in Browser (when `--electron-browser=true`):**
   - Browser tabs open natively in the Side Panel with live interactive streaming, Screenshot capture, Element Picker, and Downloads.
   - Logins inside the server browser are persisted in a single shared session across all accounts and chats.

---

### 8. Day-2 Operations, Updates & Troubleshooting

| Task | Command |
| :--- | :--- |
| Check server, daemon & LS status | `antigravity-turbo server status` |
| View live logs (user service) | `antigravity-turbo server service logs` |
| View live logs (system service) | `sudo journalctl -u antigravity-server.service -f` |
| Switch to Electron Browser Mode | `antigravity-turbo server setup --electron-browser=true && sudo systemctl restart antigravity-server.service` |
| Switch back to Lean Standalone Mode | `antigravity-turbo server setup --electron-browser=false && sudo systemctl restart antigravity-server.service` |
| Revoke all logged-in devices | `antigravity-turbo server revoke --all` |
| Temporarily disable Server Mode | `antigravity-turbo server disable` |
| Update Antigravity App & patches | `antigravity-turbo install app` *(or 1-click Update inside Turbo Control Center)* |
| Verify public HTTPS endpoint | `curl -sSI --http2 https://antigravity.example.com/healthz` |

**Common Issues:**
- **502 Bad Gateway:** Check `antigravity-turbo server status` and verify the service is active and listening on `127.0.0.1:43001`.
- **Browser subagent says Chrome/browser unavailable:** Enable `--electron-browser=true`, make sure `xvfb` is installed, and restart `antigravity-server.service`.
- **403 Host mismatch after Nginx setup:** Confirm `--domain` matches the exact `server_name` in Nginx and `--trust-proxy=true` is enabled.

---

<a id="-فارسی"></a>

<div dir="rtl">

## 🇮🇷 فارسی — راهنمای کامل راه‌اندازی آنتی‌گرویتی سرور

این راهنما مراحل صفر تا صد راه‌اندازی **Antigravity Turbo Server Mode** را روی سرور لینوکس (`Ubuntu 22.04 / 24.04` یا `Debian 12`) با HTTPS (Nginx + Let's Encrypt)، سرویس دائمی `systemd`، اپ موبایل (PWA)، نوتیفیکیشن پوش و **مرورگر داخلی زنده (Electron + Xvfb)** توضیح می‌دهد.

> تمام دامنه‌ها و IPها در مثال‌ها نمایشی هستند (`antigravity.example.com` و `203.0.113.10`)؛ آن‌ها را با دامنه و رمز خودتان جایگزین کنید.

---

### ۱. انتخاب حالت اجرا (سبک یا مرورگر داخلی کامل)

| حالت اجرا | مصرف رم | CPU بیکار | امکانات | سرور پیشنهادی |
| :--- | :--- | :--- | :--- | :--- |
| **حالت سبک Standalone (پیش‌فرض)** | حدود ۲۵۰ تا ۳۵۰ مگابایت | کمتر از ۲٪ | چت کامل، مولتی‌اکانت، Codex و کاستوم مدل‌ها، PWA موبایل، Web Push، چت صوتی و ابزارهای ترمینال/فایل | ۱ هسته، ۱ تا ۲ گیگ رم |
| **حالت مرورگر داخلی** (`--electron-browser=true`) | حدود ۹۰۰ مگابایت تا ۱.۴ گیگ | حدود ۱۰ تا ۱۵٪ | تمام امکانات بالا **به‌علاوه** مرورگر داخلی زنده در پنل کناری، ساب‌ایجنت مرورگر، اسکرین‌شات، انتخاب المنت (Element Picker)، دانلودها و سشن لاگین مشترک بین همه اکانت‌ها | ۲ هسته به بالا، ۲ تا ۴ گیگ رم |

---

### ۲. نصب پیش‌نیازها و بستن پورت‌های داخلی (فایروال)

```bash
sudo apt-get update
sudo apt-get install -y curl ca-certificates nginx certbot python3-certbot-nginx libnginx-mod-http-brotli-filter
```

*(اختیاری — فقط اگر می‌خواهید **مرورگر داخلی و ساب‌ایجنت مرورگر** روی سرور کار کند)*:

```bash
sudo apt-get install -y xvfb libgbm1 libnss3 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libpango-1.0-0 libcairo2 libasound2t64 || \
sudo apt-get install -y xvfb libgbm1 libnss3 libatk1.0-0 libatk-bridge2.0-0 libcups2 libdrm2 libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libpango-1.0-0 libcairo2 libasound2
```

پورت‌های داخلی `:41999` و `:43001` **هرگز** نباید به اینترنت باز باشند؛ فقط `22`، `80` و `443` باز بماند:

```bash
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw enable
```

---

### ۳. دانلود Antigravity Turbo و نصب خودکار Antigravity App

```bash
# برای سرورهای x86_64 (amd64):
sudo curl -fsSL https://github.com/RezaRashidi/antigravity-turbo/releases/latest/download/antigravity-turbo-linux-amd64 -o /usr/local/bin/antigravity-turbo

# برای سرورهای ARM64 از antigravity-turbo-linux-arm64 استفاده کنید.
sudo chmod +x /usr/local/bin/antigravity-turbo
antigravity-turbo version
```

دانلود، نصب و پچ خودکار اپ آنتی‌گرویتی در یک دستور:

```bash
antigravity-turbo install app
```

---

### ۴. پیکربندی حالت سرور (`server setup`)

یک رمز قوی (حداقل ۱۰ کاراکتر) انتخاب کنید؛ با `--password-stdin` رمز در تاریخچه ترمینال ذخیره نمی‌شود:

```bash
printf '%s\n' 'ReplaceWithAStrongPassword!2027' | antigravity-turbo server setup \
  --username admin \
  --password-stdin \
  --domain antigravity.example.com \
  --bind-ip 127.0.0.1 \
  --port 43001 \
  --ttl 10080 \
  --trust-proxy=true \
  --strict-domain=true
```

**فلگ‌های اختیاری مهم:**
- `--electron-browser=true`: فعال‌سازی مرورگر داخلی زنده و ساب‌ایجنت مرورگر زیر `Xvfb`.
- `--lock-device=true`: قفل کردن دسترسی روی یک دستگاه فعال (IP + User-Agent).
- `--ttl 10080`: مدت اعتبار لاگین بر حسب دقیقه (`10080` معادل ۷ روز).

---

### ۵. نصب سرویس دائمی `systemd`

**روش الف — سرویس کاربری (پیشنهادی برای کاربر غیر root):**

```bash
antigravity-turbo server service install
sudo loginctl enable-linger "$USER"
antigravity-turbo server service status
```

**روش ب — سرویس سیستمی (مناسب سرور با کاربر `root`):**

```bash
antigravity-turbo server service print --system | sudo tee /etc/systemd/system/antigravity-server.service >/dev/null
sudo systemctl daemon-reload
sudo systemctl enable --now antigravity-server.service
sudo systemctl status antigravity-server.service
```

---

### ۶. راه‌اندازی HTTPS با Nginx و Certbot

۱. رکورد `A` دامنه (`antigravity.example.com`) را به IP سرور (`203.0.113.10`) متصل کنید.
۲. گواهی SSL رایگان بگیرید:

```bash
sudo certbot certonly --nginx -d antigravity.example.com
```

۳. کانفیگ آماده و امن Nginx را بسازید و فعال کنید:

```bash
antigravity-turbo server nginx-config --domain antigravity.example.com | sudo tee /etc/nginx/sites-available/antigravity.example.com >/dev/null
sudo ln -sf /etc/nginx/sites-available/antigravity.example.com /etc/nginx/sites-enabled/antigravity.example.com
sudo nginx -t && sudo systemctl reload nginx
```

> برای فعال‌سازی فشرده‌سازی **Brotli** (کاهش حجم `main.js` از ۱۵.۵ به ۳.۵ مگابایت)، محدودسازی تلاش ورود (`limit_req`) و بهینه‌سازی **TCP BBR**، کانفیگ پیشرفته در [SERVER_DEPLOYMENT_AND_NGINX.md](SERVER_DEPLOYMENT_AND_NGINX.md) را ببینید.

---

### ۷. ورود اول، افزودن اکانت‌ها، اپ موبایل (PWA) و مرورگر داخلی

1. آدرس `https://antigravity.example.com` را در مرورگر باز کنید و با نام کاربری و رمز مرحله ۴ وارد شوید.
2. از آیکون **⚡ Turbo** وارد پنل مدیریت شوید:
   - **Accounts:** اکانت‌های گوگل (با لاگین ریموت مستقیم داخل مرورگر)، OpenAI Codex، کلید Gemini یا کاستوم مدل‌ها را اضافه کنید.
   - **Network & Proxy:** در صورت نیاز به پروکسی خروجی روی سرور، تنظیمات پروکسی را وارد و با **Network Stress Tester** تست کنید.
3. **نصب روی موبایل (PWA) و پوش نوتیفیکیشن:**
   - در اندروید (Chrome → Install app) یا آیفون (Safari → Share → Add to Home Screen) اپ را نصب کنید.
   - از منوی `⚡` وارد **Notifications & Sound** شوید، **Push Alerts** را روشن کنید و **Test Push** را بزنید.
4. **مرورگر داخلی سرور:** در صورت فعال بودن `--electron-browser=true`، تب مرورگر دقیقاً مثل دسکتاپ در پنل کناری باز می‌شود (با اسکرین‌شات، انتخاب المنت، دانلودها و لاگین مشترک بین همه اکانت‌ها و چت‌ها).

---

### ۸. دستورات مدیریتی و عیب‌یابی سریع

| عملیات | دستور |
| :--- | :--- |
| بررسی وضعیت سرور، دیمون و LS | `antigravity-turbo server status` |
| مشاهده لاگ زنده (سرویس سیستمی) | `sudo journalctl -u antigravity-server.service -f` |
| روشن کردن مرورگر داخلی (Xvfb) | `antigravity-turbo server setup --electron-browser=true && sudo systemctl restart antigravity-server.service` |
| برگشت به حالت سبک Standalone | `antigravity-turbo server setup --electron-browser=false && sudo systemctl restart antigravity-server.service` |
| قطع دسترسی همه دستگاه‌های لاگین‌شده | `antigravity-turbo server revoke --all` |
| غیرفعال کردن موقت سرور | `antigravity-turbo server disable` |
| آپدیت Antigravity App و پچ‌ها | `antigravity-turbo install app` (یا دکمه آپدیت داخل پنل وب) |
| تست سلامت HTTPS | `curl -sSI --http2 https://antigravity.example.com/healthz` |

**رفع خطاهای رایج:**
- **خطای `502 Bad Gateway`:** با `antigravity-turbo server status` مطمئن شوید سرویس روی `127.0.0.1:43001` فعال است.
- **باز نشدن مرورگر توسط ایجنت:** مطمئن شوید `xvfb` نصب و `--electron-browser=true` فعال است، سپس سرویس را ری‌استارت کنید.
- **خطای `403` پس از اتصال به Nginx:** بررسی کنید `--domain` دقیقاً با `server_name` در Nginx یکسان و `--trust-proxy=true` روشن باشد.

</div>
