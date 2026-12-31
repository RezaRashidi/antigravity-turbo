package gateway

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

type proxyConfigCache struct {
	mu        sync.Mutex
	path      string
	mtime     int64
	size      int64
	exists    bool
	mode      string
	enabled   bool
	url       string
	resilient bool
}

var cachedProxyCfg proxyConfigCache

func invalidateProxyConfigCache() {
	cachedProxyCfg.mu.Lock()
	cachedProxyCfg.path = ""
	cachedProxyCfg.mtime = 0
	cachedProxyCfg.size = -1
	cachedProxyCfg.mu.Unlock()
}

func readCachedProxyConfig() (mode string, enabled bool, rawURL string) {
	m, en, u, _ := readCachedProxyConfigFull()
	return m, en, u
}

func isResilientNetworkEnabled() bool {
	_, _, _, r := readCachedProxyConfigFull()
	return r
}

func readCachedProxyConfigFull() (mode string, enabled bool, rawURL string, resilient bool) {
	fp := paths.ProxyConfigPath()
	fi, statErr := os.Stat(fp)
	if statErr != nil {
		legacy := paths.LegacyProxyConfigPath()
		if lfi, lErr := os.Stat(legacy); lErr == nil {
			fp = legacy
			fi = lfi
			statErr = nil
		}
	}
	var mtime, size int64
	exists := statErr == nil
	if exists {
		mtime = fi.ModTime().UnixNano()
		size = fi.Size()
	}

	cachedProxyCfg.mu.Lock()
	if cachedProxyCfg.path == fp && cachedProxyCfg.exists == exists && cachedProxyCfg.mtime == mtime && cachedProxyCfg.size == size {
		m, en, u, res := cachedProxyCfg.mode, cachedProxyCfg.enabled, cachedProxyCfg.url, cachedProxyCfg.resilient
		cachedProxyCfg.mu.Unlock()
		return m, en, u, res
	}
	cachedProxyCfg.mu.Unlock()

	m, en, u, res := "auto", true, "", false
	if exists {
		if raw, err := os.ReadFile(fp); err == nil {
			var cfg struct {
				Enabled          *bool  `json:"enabled"`
				Mode             string `json:"mode"`
				URL              string `json:"url"`
				ResilientNetwork bool   `json:"resilientNetwork"`
			}
			if json.Unmarshal(raw, &cfg) == nil {
				if cfg.Mode != "" {
					m = strings.ToLower(strings.TrimSpace(cfg.Mode))
				}
				if cfg.Enabled != nil {
					en = *cfg.Enabled
				} else {
					en = m != "direct" && m != "tun"
				}
				u = strings.TrimSpace(cfg.URL)
				res = cfg.ResilientNetwork
			}
		}
	}

	cachedProxyCfg.mu.Lock()
	cachedProxyCfg.path = fp
	cachedProxyCfg.exists = exists
	cachedProxyCfg.mtime = mtime
	cachedProxyCfg.size = size
	cachedProxyCfg.mode = m
	cachedProxyCfg.enabled = en
	cachedProxyCfg.url = u
	cachedProxyCfg.resilient = res
	cachedProxyCfg.mu.Unlock()
	return m, en, u, res
}

func readActiveProxyClientOptions(allowUnauth bool) egress.ClientOptions {
	mode, enabled, rawURL, resilient := readCachedProxyConfigFull()
	if !enabled || mode == "direct" || mode == "tun" {
		return egress.ClientOptions{
			ProxyURL:         "direct",
			AutoProxy:        false,
			AllowLoopback:    true,
			InsecureTLS:      allowUnauth,
			ResilientNetwork: resilient,
		}
	}
	if rawURL != "" {
		return egress.ClientOptions{
			ProxyURL:         rawURL,
			AutoProxy:        false,
			AllowLoopback:    true,
			InsecureTLS:      allowUnauth,
			ResilientNetwork: resilient,
		}
	}
	return egress.ClientOptions{
		ProxyURL:         "",
		AutoProxy:        true,
		AllowLoopback:    true,
		InsecureTLS:      allowUnauth,
		ResilientNetwork: resilient,
	}
}

func readActiveProxyURL() string {
	mode, enabled, rawURL := readCachedProxyConfig()
	if !enabled || mode == "direct" || mode == "tun" {
		return ""
	}
	return rawURL
}

func buildProxyURLFromMap(m map[string]any) string {
	rawURL := strField(m, "url")
	if rawURL != "" {
		return rawURL
	}
	host := strField(m, "host")
	if host == "" {
		return ""
	}
	proto := strings.ToLower(strField(m, "protocol"))
	if proto == "" {
		proto = strings.ToLower(strField(m, "mode"))
	}
	if proto == "" || proto == "manual" || proto == "custom" {
		proto = "socks5"
	}
	u := &url.URL{Scheme: proto, Host: host}
	if p, ok := m["port"].(float64); ok && p > 0 {
		u.Host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(int(p)))
	} else if pi, ok := m["port"].(int); ok && pi > 0 {
		u.Host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(pi))
	} else if ps := strField(m, "port"); ps != "" {
		if pn, err := strconv.Atoi(ps); err == nil && pn > 0 {
			u.Host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(pn))
		}
	}
	if user := strField(m, "username"); user != "" {
		u.User = url.UserPassword(user, strField(m, "password"))
	}
	return u.String()
}

func validateProxyTestURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy protocol %q", scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("invalid proxy URL")
	}
	host := strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]")
	if host == "" {
		return nil, fmt.Errorf("invalid proxy host")
	}
	if host == "metadata.google.internal" || host == "metadata.goog" || host == "instance-data" {
		return nil, fmt.Errorf("refusing cloud metadata proxy host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || strings.EqualFold(ip.String(), "fd00:ec2::254") {
			return nil, fmt.Errorf("refusing cloud metadata or link-local proxy host")
		}
	}
	return u, nil
}

func normalizedProxyHostPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]")
	if host == "" {
		return ""
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		}
	}
	return net.JoinHostPort(host, port)
}
