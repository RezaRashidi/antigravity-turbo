package netprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

type cachedDNSState struct {
	mu            sync.Mutex
	path          string
	mtime         int64
	size          int64
	exists        bool
	active        bool
	cfg           dnsresolve.Config
	resolver      *dnsresolve.Resolver
	hostsActive   bool
	hostsCfg      dnsresolve.HostsConfig
	hostsResolver *dnsresolve.HostsResolver
}

var activeDNSCache cachedDNSState

// ResetDNSCache invalidates and closes any cached custom DNS or custom Hosts resolver built from proxy.json.
func ResetDNSCache() {
	activeDNSCache.mu.Lock()
	old := activeDNSCache.resolver
	activeDNSCache.path = ""
	activeDNSCache.mtime = 0
	activeDNSCache.size = -1
	activeDNSCache.exists = false
	activeDNSCache.active = false
	activeDNSCache.cfg = dnsresolve.Config{}
	activeDNSCache.resolver = nil
	activeDNSCache.hostsActive = false
	activeDNSCache.hostsCfg = dnsresolve.HostsConfig{}
	activeDNSCache.hostsResolver = nil
	activeDNSCache.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

func loadActiveRouteCached() (dnsresolve.Config, *dnsresolve.Resolver, bool, dnsresolve.HostsConfig, *dnsresolve.HostsResolver, bool) {
	fp := paths.ProxyConfigPath()
	fi, err := os.Stat(fp)
	if err != nil {
		legacy := paths.LegacyProxyConfigPath()
		if lfi, lErr := os.Stat(legacy); lErr == nil {
			fp = legacy
			fi = lfi
			err = nil
		}
	}
	var mtime, size int64
	exists := err == nil
	if exists {
		mtime = fi.ModTime().UnixNano()
		size = fi.Size()
	}

	activeDNSCache.mu.Lock()
	if activeDNSCache.path == fp && activeDNSCache.exists == exists && activeDNSCache.mtime == mtime && activeDNSCache.size == size {
		cfg, res, ok := activeDNSCache.cfg, activeDNSCache.resolver, activeDNSCache.active
		hCfg, hRes, hOK := activeDNSCache.hostsCfg, activeDNSCache.hostsResolver, activeDNSCache.hostsActive
		activeDNSCache.mu.Unlock()
		return cfg, res, ok, hCfg, hRes, hOK
	}
	oldRes := activeDNSCache.resolver
	activeDNSCache.path = fp
	activeDNSCache.exists = exists
	activeDNSCache.mtime = mtime
	activeDNSCache.size = size
	activeDNSCache.active = false
	activeDNSCache.cfg = dnsresolve.Config{}
	activeDNSCache.resolver = nil
	activeDNSCache.hostsActive = false
	activeDNSCache.hostsCfg = dnsresolve.HostsConfig{}
	activeDNSCache.hostsResolver = nil

	var nextCfg dnsresolve.Config
	var nextRes *dnsresolve.Resolver
	nextActive := false
	var nextHCfg dnsresolve.HostsConfig
	var nextHRes *dnsresolve.HostsResolver
	nextHActive := false

	if exists {
		if raw, rErr := os.ReadFile(fp); rErr == nil {
			var doc struct {
				Mode          string   `json:"mode"`
				Enabled       *bool    `json:"enabled"`
				DNSServers    []string `json:"dns_servers"`
				DNSBootstrap  string   `json:"dns_bootstrap"`
				DNSPreferIPv4 *bool    `json:"dns_prefer_ipv4"`
				HostIP        string   `json:"host_ip"`
				HostRules     []string `json:"host_rules"`
			}
			if json.Unmarshal(raw, &doc) == nil {
				enabled := doc.Enabled == nil || *doc.Enabled
				mode := strings.ToLower(strings.TrimSpace(doc.Mode))
				allowLoopback := isGoTestBinary() && allowLoopbackForTest.Load()
				if enabled && mode == "dns" && len(doc.DNSServers) > 0 {
					preferV4 := true
					if doc.DNSPreferIPv4 != nil {
						preferV4 = *doc.DNSPreferIPv4
					}
					candCfg := dnsresolve.Config{
						Servers:           doc.DNSServers,
						Bootstrap:         strings.TrimSpace(doc.DNSBootstrap),
						PreferIPv4:        preferV4,
						Timeout:           4 * time.Second,
						DialTimeout:       10 * time.Second,
						AllowTestLoopback: allowLoopback,
					}
					if built, bErr := dnsresolve.NewResolver(candCfg); bErr == nil {
						nextCfg = candCfg
						nextRes = built
						nextActive = true
					}
				} else if enabled && (mode == "hosts" || mode == "sni" || mode == "custom_hosts") && (strings.TrimSpace(doc.HostIP) != "" || len(doc.HostRules) > 0) {
					parsedRules, pErr := dnsresolve.ParseHostRuleLines(doc.HostRules, allowLoopback)
					if pErr == nil {
						candHCfg := dnsresolve.HostsConfig{
							DefaultIP:         strings.TrimSpace(doc.HostIP),
							Rules:             parsedRules,
							DialTimeout:       10 * time.Second,
							AllowTestLoopback: allowLoopback,
						}
						if built, bErr := dnsresolve.NewHostsResolver(candHCfg); bErr == nil {
							nextHCfg = candHCfg
							nextHRes = built
							nextHActive = true
						}
					}
				}
			}
		}
	}
	activeDNSCache.cfg = nextCfg
	activeDNSCache.resolver = nextRes
	activeDNSCache.active = nextActive
	activeDNSCache.hostsCfg = nextHCfg
	activeDNSCache.hostsResolver = nextHRes
	activeDNSCache.hostsActive = nextHActive
	activeDNSCache.mu.Unlock()

	if oldRes != nil {
		_ = oldRes.Close()
	}
	return nextCfg, nextRes, nextActive, nextHCfg, nextHRes, nextHActive
}

// ActiveDNSConfig returns the active custom DNS configuration from proxy.json when mode=="dns".
func ActiveDNSConfig() (dnsresolve.Config, bool) {
	cfg, _, ok, _, _, _ := loadActiveRouteCached()
	return cfg, ok
}

// ActiveDNSResolver returns the cached custom DNS resolver when proxy.json is in mode=="dns", or nil otherwise.
func ActiveDNSResolver() *dnsresolve.Resolver {
	_, res, ok, _, _, _ := loadActiveRouteCached()
	if !ok {
		return nil
	}
	return res
}

// ActiveDNSSummary returns a redacted summary of the active custom DNS route (or empty string if inactive).
func ActiveDNSSummary() string {
	cfg, _, ok, _, _, _ := loadActiveRouteCached()
	if !ok {
		return ""
	}
	return dnsresolve.Summary(cfg.Servers)
}

// ActiveHostsConfig returns the active custom Host SNI IP configuration from proxy.json when mode=="hosts".
func ActiveHostsConfig() (dnsresolve.HostsConfig, bool) {
	_, _, _, cfg, _, ok := loadActiveRouteCached()
	return cfg, ok
}

// ActiveHostsResolver returns the cached custom Host SNI IP resolver when proxy.json is in mode=="hosts", or nil otherwise.
func ActiveHostsResolver() *dnsresolve.HostsResolver {
	_, _, _, _, res, ok := loadActiveRouteCached()
	if !ok {
		return nil
	}
	return res
}

// ActiveHostsSummary returns a concise summary of the active custom Host SNI IP override (or empty string if inactive).
func ActiveHostsSummary() string {
	_, _, _, cfg, _, ok := loadActiveRouteCached()
	if !ok {
		return ""
	}
	return dnsresolve.HostsSummary(cfg.DefaultIP, cfg.Rules)
}

// ActiveCustomRouteSummary returns either the active custom DNS summary or custom Host SNI summary (empty if neither is active).
func ActiveCustomRouteSummary() string {
	if s := ActiveDNSSummary(); s != "" {
		return s
	}
	return ActiveHostsSummary()
}

func resolveHostIPs(ctx context.Context, cleanHost, rawHost string, bypassCustomDNS bool, checkIP func(net.IP) error) ([]net.IP, error) {
	isLocalName := cleanHost == "localhost" || strings.HasSuffix(cleanHost, ".localhost") || strings.HasSuffix(cleanHost, ".local") || strings.HasSuffix(cleanHost, ".internal")
	if !bypassCustomDNS && !isLocalName {
		if res := ActiveDNSResolver(); res != nil {
			ips, _, err := res.LookupIP(ctx, cleanHost)
			if err != nil {
				return nil, fmt.Errorf("custom DNS resolve %q: %w", rawHost, err)
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("no IP addresses for %q", rawHost)
			}
			out := make([]net.IP, 0, len(ips))
			for _, ip := range ips {
				if err := checkIP(ip); err != nil {
					return nil, fmt.Errorf("host %q resolved to blocked IP: %w", rawHost, err)
				}
				out = append(out, ip)
			}
			return out, nil
		}
		if hres := ActiveHostsResolver(); hres != nil {
			if ip, matched := hres.Match(cleanHost); matched {
				if err := checkIP(ip); err != nil {
					return nil, fmt.Errorf("host %q mapped to blocked IP: %w", rawHost, err)
				}
				return []net.IP{ip}, nil
			}
		}
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, cleanHost)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", rawHost, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no IP addresses for %q", rawHost)
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if err := checkIP(a.IP); err != nil {
			return nil, fmt.Errorf("host %q resolved to blocked IP: %w", rawHost, err)
		}
		out = append(out, a.IP)
	}
	return out, nil
}
