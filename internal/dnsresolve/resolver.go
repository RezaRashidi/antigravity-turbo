package dnsresolve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"golang.org/x/sync/singleflight"
)

const (
	minCacheTTL    = 30 * time.Second
	maxCacheTTL    = 300 * time.Second
	maxCacheSize   = 512
	defaultDialSec = 10 * time.Second
)

type namedUpstream struct {
	addr  string
	proto string
	up    upstream.Upstream
}

type cacheEntry struct {
	ips      []net.IP
	proto    string
	server   string
	expires  time.Time
	inserted time.Time
}

// LookupMeta describes which DNS upstream answered a lookup.
type LookupMeta struct {
	Server   string `json:"server"`
	Protocol string `json:"protocol"`
	Cached   bool   `json:"cached"`
	Latency  int64  `json:"latency_ms"`
}

// HostProbeResult reports live DNS or Custom Host resolution diagnostics for a single hostname.
type HostProbeResult struct {
	Host      string   `json:"host"`
	IPs       []string `json:"ips,omitempty"`
	Server    string   `json:"server,omitempty"`
	Protocol  string   `json:"protocol,omitempty"`
	LatencyMs int64    `json:"latency_ms"`
	RouteKind string   `json:"route_kind,omitempty"`
	RouteHint string   `json:"route_hint,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// Resolver resolves hostnames through configured multi-protocol DNS upstreams with failover and TTL caching.
type Resolver struct {
	upstreams         []namedUpstream
	bootstrap         *upstream.UpstreamResolver
	servers           []string
	bootstrapAddr     string
	preferIPv4        bool
	timeout           time.Duration
	dialTimeout       time.Duration
	allowTestLoopback bool

	cacheMu sync.RWMutex
	cache   map[string]cacheEntry
	sf      singleflight.Group
}

// NewResolver builds a multi-protocol DNS resolver using AdguardTeam/dnsproxy/upstream.
func NewResolver(cfg Config) (*Resolver, error) {
	servers, err := NormalizeServers(cfg.Servers)
	if err != nil {
		return nil, err
	}
	bootAddr, err := ValidateBootstrap(cfg.Bootstrap)
	if err != nil {
		return nil, err
	}
	qTimeout := cfg.Timeout
	if qTimeout <= 0 {
		qTimeout = defaultQueryTimeout
	}
	dTimeout := cfg.DialTimeout
	if dTimeout <= 0 {
		dTimeout = defaultDialSec
	}

	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	var bootRes *upstream.UpstreamResolver
	if bootAddr != "" {
		br, bErr := upstream.NewUpstreamResolver(bootAddr, &upstream.Options{
			Logger:  discardLog,
			Timeout: qTimeout,
		})
		if bErr != nil {
			var nbErr *upstream.NotBootstrapError
			if !errors.As(bErr, &nbErr) {
				return nil, fmt.Errorf("init bootstrap DNS %s: %w", bootAddr, bErr)
			}
		}
		bootRes = br
	}

	ups := make([]namedUpstream, 0, len(servers))
	for _, s := range servers {
		canon, proto, nErr := NormalizeEndpoint(s)
		if nErr != nil {
			closeUpstreams(ups, bootRes)
			return nil, nErr
		}
		uOpts := &upstream.Options{
			Logger:             discardLog,
			Timeout:            qTimeout,
			InsecureSkipVerify: cfg.InsecureSkipTLS,
		}
		if bootRes != nil {
			uOpts.Bootstrap = bootRes
		}
		u, uErr := upstream.AddressToUpstream(canon, uOpts)
		if uErr != nil {
			closeUpstreams(ups, bootRes)
			return nil, fmt.Errorf("init DNS upstream %s (%s): %w", canon, proto, uErr)
		}
		ups = append(ups, namedUpstream{addr: canon, proto: proto, up: u})
	}

	return &Resolver{
		upstreams:         ups,
		bootstrap:         bootRes,
		servers:           servers,
		bootstrapAddr:     bootAddr,
		preferIPv4:        cfg.PreferIPv4,
		timeout:           qTimeout,
		dialTimeout:       dTimeout,
		allowTestLoopback: cfg.AllowTestLoopback,
		cache:             make(map[string]cacheEntry, 64),
	}, nil
}

func closeUpstreams(ups []namedUpstream, boot *upstream.UpstreamResolver) {
	for _, u := range ups {
		if u.up != nil {
			_ = u.up.Close()
		}
	}
	if boot != nil && boot.Upstream != nil {
		_ = boot.Upstream.Close()
	}
}

// Close releases underlying UDP/TCP/TLS/QUIC connections cleanly.
func (r *Resolver) Close() error {
	if r == nil {
		return nil
	}
	closeUpstreams(r.upstreams, r.bootstrap)
	return nil
}

// Summary returns a redacted human-readable summary of the active DNS route.
func (r *Resolver) Summary() string {
	if r == nil {
		return "dns://unconfigured"
	}
	return Summary(r.servers)
}

// LookupIP resolves host using the configured custom DNS upstreams (with TTL cache and singleflight).
func (r *Resolver) LookupIP(ctx context.Context, host string) ([]net.IP, LookupMeta, error) {
	return r.lookupIP(ctx, host, false)
}

func (r *Resolver) lookupIP(ctx context.Context, host string, bypassCache bool) ([]net.IP, LookupMeta, error) {
	if r == nil || len(r.upstreams) == 0 {
		return nil, LookupMeta{}, fmt.Errorf("custom DNS resolver is not initialized")
	}
	clean := strings.TrimSuffix(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if clean == "" {
		return nil, LookupMeta{}, fmt.Errorf("empty hostname")
	}
	if ip := net.ParseIP(clean); ip != nil {
		if IsDisallowedTargetIP(ip, r.allowTestLoopback) {
			return nil, LookupMeta{}, fmt.Errorf("refusing disallowed IP %s", ip.String())
		}
		return []net.IP{ip}, LookupMeta{Server: "literal", Protocol: "IP"}, nil
	}
	if !r.allowTestLoopback && (clean == "localhost" || strings.HasSuffix(clean, ".localhost") || strings.HasSuffix(clean, ".local") || strings.HasSuffix(clean, ".internal")) {
		return nil, LookupMeta{}, fmt.Errorf("refusing local/internal hostname %q", host)
	}

	if !bypassCache {
		if ips, proto, srv, ok := r.getCached(clean); ok {
			return ips, LookupMeta{Server: srv, Protocol: proto, Cached: true}, nil
		}
	}

	type sfRes struct {
		ips   []net.IP
		meta  LookupMeta
		ttl   time.Duration
		valid bool
	}
	sfKey := clean
	if bypassCache {
		sfKey = clean + ":nocache:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	val, err, _ := r.sf.Do(sfKey, func() (any, error) {
		ips, meta, ttl, qErr := r.exchangeAll(ctx, clean)
		if qErr != nil {
			return nil, qErr
		}
		r.putCached(clean, ips, meta.Protocol, meta.Server, ttl)
		return sfRes{ips: ips, meta: meta, ttl: ttl, valid: true}, nil
	})
	if err != nil {
		return nil, LookupMeta{}, err
	}
	res := val.(sfRes)
	return cloneIPs(res.ips), res.meta, nil
}

func (r *Resolver) exchangeAll(ctx context.Context, host string) ([]net.IP, LookupMeta, time.Duration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	qTypes := []uint16{dns.TypeA, dns.TypeAAAA}
	if !r.preferIPv4 {
		qTypes = []uint16{dns.TypeAAAA, dns.TypeA}
	}

	var lastErr error
	for _, nu := range r.upstreams {
		if ctx.Err() != nil {
			return nil, LookupMeta{}, 0, ctx.Err()
		}
		t0 := time.Now()
		var collected []net.IP
		minTTL := maxCacheTTL
		gotAnswer := false
		for _, qt := range qTypes {
			ips, ttl, err := r.exchangeOne(ctx, nu, host, qt)
			if err != nil {
				lastErr = fmt.Errorf("%s (%s): %w", nu.addr, nu.proto, err)
				continue
			}
			if len(ips) > 0 {
				gotAnswer = true
				collected = append(collected, ips...)
				if ttl > 0 && ttl < minTTL {
					minTTL = ttl
				}
				// When PreferIPv4 is true and A returned valid IPs, skip AAAA round-trip for low latency & SNI-proxy reliability.
				if r.preferIPv4 && qt == dns.TypeA {
					break
				}
			}
		}
		if gotAnswer && len(collected) > 0 {
			if minTTL < minCacheTTL {
				minTTL = minCacheTTL
			}
			if minTTL > maxCacheTTL {
				minTTL = maxCacheTTL
			}
			return dedupeIPs(collected), LookupMeta{
				Server:   nu.addr,
				Protocol: nu.proto,
				Latency:  time.Since(t0).Milliseconds(),
			}, minTTL, nil
		}
	}
	if lastErr != nil {
		return nil, LookupMeta{}, 0, fmt.Errorf("DNS lookup failed for %q: %w", host, lastErr)
	}
	return nil, LookupMeta{}, 0, fmt.Errorf("DNS lookup returned no valid IPs for %q", host)
}

func (r *Resolver) exchangeOne(ctx context.Context, nu namedUpstream, host string, qType uint16) ([]net.IP, time.Duration, error) {
	req := new(dns.Msg)
	req.SetQuestion(dns.Fqdn(host), qType)
	req.RecursionDesired = true

	type exOut struct {
		resp *dns.Msg
		err  error
	}
	ch := make(chan exOut, 1)
	go func() {
		resp, err := nu.up.Exchange(req)
		ch <- exOut{resp: resp, err: err}
	}()

	var resp *dns.Msg
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case out := <-ch:
		if out.err != nil {
			return nil, 0, out.err
		}
		resp = out.resp
	}
	if resp == nil {
		return nil, 0, fmt.Errorf("empty DNS response")
	}
	if resp.Rcode != dns.RcodeSuccess {
		return nil, 0, fmt.Errorf("DNS RCODE %s", dns.RcodeToString[resp.Rcode])
	}

	var ips []net.IP
	var blocked []string
	minTTL := maxCacheTTL
	for _, ans := range resp.Answer {
		var ip net.IP
		var ttlSec uint32
		switch rr := ans.(type) {
		case *dns.A:
			ip = rr.A
			ttlSec = rr.Hdr.Ttl
		case *dns.AAAA:
			ip = rr.AAAA
			ttlSec = rr.Hdr.Ttl
		default:
			continue
		}
		if ip == nil {
			continue
		}
		if IsDisallowedTargetIP(ip, r.allowTestLoopback) {
			blocked = append(blocked, ip.String())
			continue
		}
		ips = append(ips, ip)
		if ttlSec > 0 {
			d := time.Duration(ttlSec) * time.Second
			if d < minTTL {
				minTTL = d
			}
		}
	}
	if len(ips) == 0 && len(blocked) > 0 {
		return nil, 0, fmt.Errorf("resolved only disallowed/poisoned IP(s): %s", strings.Join(blocked, ","))
	}
	return ips, minTTL, nil
}

// DialContext resolves addr's host through custom DNS and dials the validated IP while preserving TLS SNI.
func (r *Resolver) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
	}
	if _, pErr := strconv.Atoi(port); pErr != nil {
		return nil, fmt.Errorf("invalid port in %q", addr)
	}
	ips, _, err := r.LookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: r.dialTimeout, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dErr == nil {
			return conn, nil
		}
		lastErr = dErr
	}
	if lastErr == nil {
		return nil, fmt.Errorf("no reachable IP for %q", host)
	}
	return nil, lastErr
}

// Probe performs uncached DNS resolution checks in parallel for diagnostic UI display (Test Connection).
func (r *Resolver) Probe(ctx context.Context, hosts []string) []HostProbeResult {
	out := make([]HostProbeResult, len(hosts))
	var wg sync.WaitGroup
	for i, h := range hosts {
		wg.Add(1)
		go func(idx int, dom string) {
			defer wg.Done()
			t0 := time.Now()
			ips, meta, err := r.lookupIP(ctx, dom, true)
			item := HostProbeResult{
				Host:      dom,
				Server:    meta.Server,
				Protocol:  meta.Protocol,
				LatencyMs: time.Since(t0).Milliseconds(),
			}
			if err != nil {
				item.Error = err.Error()
				if strings.Contains(err.Error(), "10.10.34.") {
					item.RouteKind = RouteKindSinkhole
					item.RouteHint = "ISP filter sinkhole (10.10.34.x) — switch to DoH/DoT/DoQ + Bootstrap IP"
				} else {
					item.RouteKind = RouteKindError
					item.RouteHint = err.Error()
				}
			} else {
				for _, ip := range ips {
					item.IPs = append(item.IPs, ip.String())
				}
				item.RouteKind, item.RouteHint = ClassifyResolvedIPs(dom, ips, false)
			}
			out[idx] = item
		}(i, h)
	}
	wg.Wait()
	return out
}

func (r *Resolver) getCached(host string) ([]net.IP, string, string, bool) {
	r.cacheMu.RLock()
	ent, ok := r.cache[host]
	r.cacheMu.RUnlock()
	if !ok || time.Now().After(ent.expires) || len(ent.ips) == 0 {
		return nil, "", "", false
	}
	return cloneIPs(ent.ips), ent.proto, ent.server, true
}

func (r *Resolver) putCached(host string, ips []net.IP, proto, server string, ttl time.Duration) {
	if len(ips) == 0 {
		return
	}
	now := time.Now()
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	if len(r.cache) >= maxCacheSize {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range r.cache {
			if now.After(v.expires) {
				delete(r.cache, k)
				continue
			}
			if oldestKey == "" || v.inserted.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.inserted
			}
		}
		if len(r.cache) >= maxCacheSize && oldestKey != "" {
			delete(r.cache, oldestKey)
		}
	}
	r.cache[host] = cacheEntry{
		ips:      cloneIPs(ips),
		proto:    proto,
		server:   server,
		expires:  now.Add(ttl),
		inserted: now,
	}
}

func cloneIPs(src []net.IP) []net.IP {
	out := make([]net.IP, len(src))
	for i, ip := range src {
		cp := make(net.IP, len(ip))
		copy(cp, ip)
		out[i] = cp
	}
	return out
}

func dedupeIPs(src []net.IP) []net.IP {
	seen := make(map[string]bool, len(src))
	out := make([]net.IP, 0, len(src))
	for _, ip := range src {
		k := ip.String()
		if !seen[k] {
			seen[k] = true
			out = append(out, ip)
		}
	}
	return out
}
