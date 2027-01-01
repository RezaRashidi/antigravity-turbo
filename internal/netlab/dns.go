package netlab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/bench"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
)

type dohProviderSpec struct {
	Name string
	URL  string
}

var defaultDoHProviders = []dohProviderSpec{
	{Name: "Cloudflare DoH", URL: "https://cloudflare-dns.com/dns-query"},
	{Name: "Google DoH", URL: "https://dns.google/resolve"},
	{Name: "Quad9 DoH", URL: "https://dns.quad9.net:5053/dns-query"},
}

const fakeIPControlHost = "one.one.one.one"

// IsLoopbackHost reports whether raw (host or host:port) targets loopback.
func IsLoopbackHost(raw string) bool {
	h := strings.TrimSpace(strings.ToLower(raw))
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// NormalizedProxyHostPort returns host:port with default ports filled for http/https/socks schemes.
func NormalizedProxyHostPort(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "socks5", "socks5h", "socks":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

// NewIsolatedClient constructs a dedicated HTTP client whose connection pool can be torn down without affecting live traffic.
func NewIsolatedClient(proxyURL string, timeout time.Duration, allowLoopback, insecureTLS, disableH2 bool, key string) (*http.Client, func(), error) {
	acctKey := strings.ToLower(strings.TrimSpace(key))
	if acctKey == "" {
		acctKey = "netlab-probe"
	}
	pTrim := strings.TrimSpace(proxyURL)
	isDirect := strings.EqualFold(pTrim, "direct") || strings.EqualFold(pTrim, "tun")
	isAuto := strings.EqualFold(pTrim, "auto") || pTrim == ""
	actualProxy := pTrim
	if isDirect || isAuto {
		actualProxy = ""
	}
	cli, err := egress.NewHTTPClientWithOptions(egress.ClientOptions{
		AccountKey:    acctKey,
		ProxyURL:      actualProxy,
		AutoProxy:     isAuto,
		Timeout:       timeout,
		AllowLoopback: allowLoopback,
		InsecureTLS:   insecureTLS,
		DisableHTTP2:  disableH2,
	})
	if err != nil {
		return nil, func() {}, err
	}
	cleanup := func() {
		if tr, ok := cli.Transport.(*http.Transport); ok && tr != nil {
			tr.CloseIdleConnections()
		}
		egress.ResetTransportPool(acctKey)
	}
	return cli, cleanup, nil
}

// ProbeEncryptedDNSAndFakeIP compares OS DNS against Encrypted DNS (DoH) and checks 4 Fake-IP signals.
func ProbeEncryptedDNSAndFakeIP(ctx context.Context, targetURL, proxyURL string, allowLoopback, insecureTLS bool, req BenchRequest) DNSSummary {
	host := "daily-cloudcode-pa.googleapis.com"
	if u, err := url.Parse(strings.TrimSpace(targetURL)); err == nil && u.Hostname() != "" {
		host = strings.TrimSpace(u.Hostname())
	}
	out := DNSSummary{
		TargetHost:  host,
		ControlHost: fakeIPControlHost,
	}

	isTest := os.Getenv("ANTIGRAVITY_TEST") == "1"
	isLoopTarget := IsLoopbackHost(host)

	var wg sync.WaitGroup
	if isTest && strings.TrimSpace(req.TestSystemIP) != "" {
		out.SystemIP = strings.TrimSpace(req.TestSystemIP)
	} else if !isTest || !isLoopTarget {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if addrs, err := net.DefaultResolver.LookupNetIP(dCtx, "ip4", host); err == nil && len(addrs) > 0 {
				out.SystemIP = addrs[0].String()
			}
			if addrs6, err := net.DefaultResolver.LookupNetIP(dCtx, "ip6", host); err == nil && len(addrs6) > 0 {
				out.SystemIPv6 = addrs6[0].String()
				out.IPv6Supported = true
			}
		}()
	} else {
		out.SystemIP = host
	}

	if isTest && strings.TrimSpace(req.TestControlIP) != "" {
		out.ControlIP = strings.TrimSpace(req.TestControlIP)
	} else if !isTest {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			if addrs, err := net.DefaultResolver.LookupNetIP(cCtx, "ip4", fakeIPControlHost); err == nil && len(addrs) > 0 {
				out.ControlIP = addrs[0].String()
			}
		}()
	}

	var dohProviders []dohProviderSpec
	if isTest {
		if strings.TrimSpace(req.TestDoHURL) != "" {
			dohProviders = []dohProviderSpec{{Name: "Test DoH", URL: strings.TrimSpace(req.TestDoHURL)}}
		}
	} else {
		dohProviders = defaultDoHProviders
	}

	if len(dohProviders) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cli, cleanup, err := NewIsolatedClient(proxyURL, 4*time.Second, allowLoopback || isTest, insecureTLS || isTest, false, "netlab-doh")
			if err != nil {
				out.DoHError = err.Error()
				return
			}
			defer cleanup()
			var lastErr string
			for _, prov := range dohProviders {
				if ctx.Err() != nil {
					break
				}
				ms, ips, qErr := queryDoHJSON(ctx, cli, prov.URL, host, "A")
				if qErr == nil && len(ips) > 0 {
					out.DoHProvider = prov.Name
					out.DoHMs = ms
					out.RealIP = ips[0]
					if len(ips) > 4 {
						ips = ips[:4]
					}
					out.RealIPs = ips
					if _, ip6s, err6 := queryDoHJSON(ctx, cli, prov.URL, host, "AAAA"); err6 == nil && len(ip6s) > 0 {
						out.RealIPv6 = ip6s[0]
					}
					lastErr = ""
					break
				}
				if qErr != nil {
					lastErr = prov.Name + ": " + qErr.Error()
				}
			}
			if out.RealIP == "" && lastErr != "" {
				out.DoHError = TrimErrMsg(lastErr, 120)
			}
		}()
	}
	wg.Wait()

	if !isLoopTarget || (isTest && strings.TrimSpace(req.TestSystemIP) != "") {
		EvaluateFakeIPSignals(&out)
	}
	return out
}

func queryDoHJSON(ctx context.Context, cli *http.Client, baseURL, host, qType string) (int, []string, error) {
	sep := "?"
	if strings.Contains(baseURL, "?") {
		sep = "&"
	}
	reqURL := baseURL + sep + "name=" + url.QueryEscape(host) + "&type=" + url.QueryEscape(qType)
	qCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(qCtx, http.MethodGet, reqURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	started := time.Now()
	resp, err := cli.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return 0, nil, err
	}
	var payload struct {
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return 0, nil, err
	}
	wantType := 1
	if strings.EqualFold(qType, "AAAA") {
		wantType = 28
	}
	ips := make([]string, 0, len(payload.Answer))
	seen := map[string]bool{}
	for _, a := range payload.Answer {
		if a.Type != wantType {
			continue
		}
		d := strings.TrimSpace(a.Data)
		if net.ParseIP(d) == nil || seen[d] {
			continue
		}
		seen[d] = true
		ips = append(ips, d)
	}
	if len(ips) == 0 {
		return 0, nil, fmt.Errorf("no %s records", qType)
	}
	return int(time.Since(started).Milliseconds()), ips, nil
}

// EvaluateFakeIPSignals evaluates CIDR, cross-domain /16 collision, and DoH real-IP contradiction signals.
func EvaluateFakeIPSignals(d *DNSSummary) {
	if d == nil {
		return
	}
	addReason := func(msg string) {
		for _, r := range d.FakeIPReasons {
			if r == msg {
				return
			}
		}
		d.FakeIPReasons = append(d.FakeIPReasons, msg)
	}

	sysIP := net.ParseIP(strings.TrimSpace(d.SystemIP))
	ctrlIP := net.ParseIP(strings.TrimSpace(d.ControlIP))
	realIP := net.ParseIP(strings.TrimSpace(d.RealIP))

	if isFake, code := bench.ClassifyFakeIP(d.SystemIP); isFake {
		d.FakeIPDetected = true
		if code == "dns_poison_10_10_34" {
			d.DNSPoisoned = true
			addReason(fmt.Sprintf("System DNS returned sinkhole IP %s (DNS poisoning)", d.SystemIP))
		} else {
			addReason(fmt.Sprintf("System DNS returned synthetic/non-public IP %s (%s)", d.SystemIP, code))
		}
	}

	if sysIP != nil && ctrlIP != nil {
		s4 := sysIP.To4()
		c4 := ctrlIP.To4()
		if s4 != nil && c4 != nil && !strings.EqualFold(d.TargetHost, d.ControlHost) {
			if s4[0] == c4[0] && s4[1] == c4[1] {
				d.FakeIPDetected = true
				addReason(fmt.Sprintf("Cross-domain /16 Fake-IP pool (%s & %s share %d.%d.0.0/16)", d.SystemIP, d.ControlIP, s4[0], s4[1]))
			}
		}
	}

	if sysIP != nil && realIP != nil && !sysIP.Equal(realIP) {
		s4 := sysIP.To4()
		r4 := realIP.To4()
		if s4 != nil && r4 != nil {
			bothGoogle := isGoogleHostname(d.TargetHost) && isKnownGoogleIPv4(s4) && isKnownGoogleIPv4(r4)
			sameSlash8 := s4[0] == r4[0]
			if !bothGoogle && !sameSlash8 {
				if isGoogleHostname(d.TargetHost) && !isKnownGoogleIPv4(s4) {
					d.FakeIPDetected = true
					addReason(fmt.Sprintf("OS DNS (%s) contradicts Encrypted DoH real IP (%s)", d.SystemIP, d.RealIP))
				} else if d.FakeIPDetected {
					addReason(fmt.Sprintf("Real IP via %s is %s (OS saw %s)", d.DoHProvider, d.RealIP, d.SystemIP))
				}
			}
		}
	}
}

// FinalizeDNSAndHopSignals correlates TCP vs TLS timings to detect local proxy/TUN hops and estimate real RTT.
func FinalizeDNSAndHopSignals(dns *DNSSummary, h2, h1 *ProtoSummary) {
	if dns == nil {
		return
	}
	applyHop := func(p *ProtoSummary) {
		if p == nil || p.Succeeded == 0 {
			return
		}
		if (p.TCP.P50Ms <= 3 && p.TLS.P50Ms >= 80) || (dns.FakeIPDetected && p.TCP.P50Ms <= 5 && p.TLS.P50Ms >= 20) {
			p.TCPLocalHop = true
			dns.LocalProxyHop = true
			est := p.WarmTTFB.P50Ms
			if est <= 0 {
				est = p.TLS.P50Ms / 2
			}
			if est < 1 {
				est = 1
			}
			p.EstimatedRTTMs = est
			if dns.EstimatedRealRTTMs == 0 {
				dns.EstimatedRealRTTMs = est
			}
		}
	}
	applyHop(h2)
	applyHop(h1)
}

func isGoogleHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.HasSuffix(h, ".googleapis.com") || strings.HasSuffix(h, ".google.com") || h == "google.com"
}

func isKnownGoogleIPv4(ip4 net.IP) bool {
	if len(ip4) != 4 {
		return false
	}
	a, b := ip4[0], ip4[1]
	switch {
	case a == 142 && (b == 250 || b == 251):
		return true
	case a == 172 && (b == 217 || b == 253):
		return true
	case a == 216 && (b == 58 || b == 239):
		return true
	case a == 74 && b == 125:
		return true
	case a == 173 && b == 194:
		return true
	case a == 209 && b == 85:
		return true
	case a == 64 && b == 233:
		return true
	case a == 108 && b == 177:
		return true
	case a == 34 || a == 35:
		return true
	default:
		return false
	}
}

// TrimErrMsg strips whitespace and truncates error text safely for JSON reports.
func TrimErrMsg(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen > 0 && len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}
