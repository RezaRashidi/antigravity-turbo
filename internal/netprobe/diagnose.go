package netprobe

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Connectivity diagnostic state values emitted by DiagnoseConnectivity.
const (
	DiagOK               = "ok"
	DiagLocalNetworkDown = "local_network_down"
	DiagInternetDown     = "internet_down"
	DiagProxyLocalDown   = "proxy_local_down"
	DiagVPNTunnelDown    = "vpn_tunnel_down"
	DiagGoogleBlocked    = "google_geo_or_filter_blocked"
)

const diagCacheTTL = 5 * time.Second

// DiagInput describes the failing or active proxy route to classify.
type DiagInput struct {
	Mode            string
	ActiveProxy     string
	Report          Report
	UpstreamOK      bool
	Blocked403      bool
	UpstreamCode    int
	UpstreamError   string
	SkipExternalWAN bool
}

// DiagResult separates physical LAN, direct WAN/ISP, local proxy app, and VPN tunnel health.
type DiagResult struct {
	State          string `json:"diagState"`
	SubReason      string `json:"diagSubReason,omitempty"`
	Summary        string `json:"diagSummary,omitempty"`
	LANUp          bool   `json:"lanUp"`
	WANUp          bool   `json:"wanUp"`
	ProxyPortOpen  bool   `json:"proxyPortOpen"`
	SuggestedProxy string `json:"suggestedProxy,omitempty"`
	WANProbeSource string `json:"wanProbeSource,omitempty"`
	CheckedAt      int64  `json:"diagCheckedAt,omitempty"`
}

type physicalNICInfo struct {
	IfName         string
	IfIndex        int
	IPv4           net.IP
	LANUp          bool
	DefaultRoute   bool
	HasUnicastAddr bool
	GatewayIP      string
}

type diagProberDeps struct {
	checkLAN       func() physicalNICInfo
	checkAirGapNIC func() bool
	checkProxy     func(addr string) bool
	probeWAN       func(ctx context.Context, nic physicalNICInfo, tunActive bool) (bool, string)
}

var (
	diagCacheMu  sync.Mutex
	diagCacheKey string
	diagCacheRes DiagResult
	diagCacheAt  time.Time

	defaultDiagDeps = diagProberDeps{
		checkLAN:       inspectPhysicalLAN,
		checkAirGapNIC: hasAnyUpUnicastInterface,
		checkProxy:     dialLoopbackProxyTCP,
		probeWAN:       probeDirectWAN,
	}
)

// ResetDiagCache clears the short diagnostic result cache (used on topology changes and tests).
func ResetDiagCache() {
	diagCacheMu.Lock()
	diagCacheKey = ""
	diagCacheAt = time.Time{}
	diagCacheMu.Unlock()
}

func isVirtualNonPhysicalInterface(name string) bool {
	ln := strings.ToLower(strings.TrimSpace(name))
	if ln == "" || isTunInterfaceName(ln) {
		return true
	}
	for _, pfx := range []string{"lo", "docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "wsl", "tailscale", "cni", "flannel", "podman", "cali", "kube"} {
		if strings.HasPrefix(ln, pfx) {
			return true
		}
	}
	return false
}

func isFakeOrLinkLocalIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		// Reject known TUN Fake-IP pools (198.18.0.0/15, 192.19.0.0/16, 28.0.0.0/8)
		// and DNS sinkhole range (10.10.34.0/24) without rejecting normal LAN RFC1918 NICs.
		if (ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)) ||
			(ip4[0] == 192 && ip4[1] == 19) ||
			ip4[0] == 28 ||
			(ip4[0] == 10 && ip4[1] == 10 && ip4[2] == 34) {
			return true
		}
	}
	return false
}

func isPublicRoutableIP(ip net.IP) bool {
	if isFakeOrLinkLocalIP(ip) || ip.IsPrivate() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		// Reject CGNAT 100.64.0.0/10 and reserved 0.0.0.0/8.
		if ip4[0] == 0 || (ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127) {
			return false
		}
	}
	return true
}

func inspectPhysicalLAN() physicalNICInfo {
	ifaces, err := net.Interfaces()
	if err != nil {
		return physicalNICInfo{}
	}
	var chosen physicalNICInfo
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualNonPhysicalInterface(iface.Name) {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet == nil || isFakeOrLinkLocalIP(ipNet.IP) {
				continue
			}
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				chosen = physicalNICInfo{
					IfName:         iface.Name,
					IfIndex:        iface.Index,
					IPv4:           append(net.IP(nil), ip4...),
					LANUp:          true,
					HasUnicastAddr: true,
				}
				break
			}
			if !chosen.LANUp {
				chosen = physicalNICInfo{
					IfName:         iface.Name,
					IfIndex:        iface.Index,
					LANUp:          true,
					HasUnicastAddr: true,
				}
			}
		}
		if chosen.IPv4 != nil {
			break
		}
	}
	if !chosen.LANUp {
		return chosen
	}
	hasRoute, gw := checkPhysicalDefaultRoute(chosen)
	chosen.DefaultRoute = hasRoute
	chosen.GatewayIP = gw
	if !hasRoute {
		chosen.LANUp = false
	}
	return chosen
}

// hasAnyUpUnicastInterface reports whether any non-loopback UP interface carries a valid
// unicast IPv4/IPv6 address, supporting air-gapped corporate LANs without a 0.0.0.0/0 default route.
func hasAnyUpUnicastInterface() bool {
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isTunInterfaceName(strings.ToLower(strings.TrimSpace(iface.Name))) {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet == nil || isFakeOrLinkLocalIP(ipNet.IP) {
				continue
			}
			return true
		}
	}
	return false
}

func extractLoopbackProxyHostPort(rawProxy string) (string, bool) {
	s := strings.TrimSpace(rawProxy)
	low := strings.ToLower(s)
	if s == "" || low == "direct" || low == "auto" || low == "tun" || low == "dns" || low == "hosts" ||
		strings.HasPrefix(low, "dns://") || strings.HasPrefix(low, "hosts://") {
		return "", false
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		return "", false
	}
	return net.JoinHostPort(host, port), true
}

func dialLoopbackProxyTCP(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 120*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// QuickCheckLocalNetworkAndProxy performs a fast (<125ms, zero external traffic) check of physical LAN
// and loopback proxy port liveness so runtime errors on dead Wi-Fi never quarantine healthy proxies.
func QuickCheckLocalNetworkAndProxy(proxyURL string) (lanUp, proxyPortOpen bool) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return true, true
	}
	nic := inspectPhysicalLAN()
	lanUp = nic.LANUp
	if addr, ok := extractLoopbackProxyHostPort(proxyURL); ok {
		proxyPortOpen = dialLoopbackProxyTCP(addr)
	}
	return lanUp, proxyPortOpen
}

func pickSuggestedProxy(rep Report, activeProxy string) string {
	actRed := strings.ToLower(strings.TrimSpace(RedactProxyURL(activeProxy)))
	for _, c := range rep.Candidates {
		if !c.Running {
			continue
		}
		red := RedactProxyURL(c.URL)
		if red == "" || strings.ToLower(red) == actRed {
			continue
		}
		return red
	}
	return ""
}

// DiagnoseConnectivity runs the 4-layer LAN -> local proxy -> direct WAN -> classifier check.
// Results are cached for 5s per failure signature so status polls stay fast and non-blocking.
func DiagnoseConnectivity(ctx context.Context, in DiagInput) DiagResult {
	if in.UpstreamOK {
		return DiagResult{
			State:         DiagOK,
			Summary:       "Connected",
			LANUp:         true,
			WANUp:         true,
			ProxyPortOpen: true,
			CheckedAt:     time.Now().UnixMilli(),
		}
	}
	key := fmt.Sprintf("%s|%s|%v|%v|%d|%v", strings.ToLower(strings.TrimSpace(in.Mode)), RedactProxyURL(in.ActiveProxy), in.Report.TunActive, in.Blocked403, in.UpstreamCode, in.SkipExternalWAN)
	diagCacheMu.Lock()
	if diagCacheKey == key && time.Since(diagCacheAt) < diagCacheTTL {
		res := diagCacheRes
		diagCacheMu.Unlock()
		return res
	}
	diagCacheMu.Unlock()

	res := diagnoseWithDeps(ctx, in, defaultDiagDeps)
	diagCacheMu.Lock()
	diagCacheKey = key
	diagCacheRes = res
	diagCacheAt = time.Now()
	diagCacheMu.Unlock()
	return res
}

func diagnoseWithDeps(ctx context.Context, in DiagInput, deps diagProberDeps) DiagResult {
	nowMs := time.Now().UnixMilli()
	if in.UpstreamOK {
		return DiagResult{State: DiagOK, Summary: "Connected", LANUp: true, WANUp: true, CheckedAt: nowMs}
	}
	nic := deps.checkLAN()
	if !nic.LANUp && in.SkipExternalWAN && (nic.HasUnicastAddr || (deps.checkAirGapNIC != nil && deps.checkAirGapNIC())) {
		nic.LANUp = true
	}
	if !nic.LANUp {
		return DiagResult{
			State:     DiagLocalNetworkDown,
			SubReason: "no_physical_network",
			Summary:   "No Wi-Fi / LAN connection detected on this device",
			LANUp:     false,
			WANUp:     false,
			CheckedAt: nowMs,
		}
	}

	loopAddr, expectsLocalProxy := extractLoopbackProxyHostPort(in.ActiveProxy)
	var proxyOpen bool
	var wanUp bool
	var wanSrc string

	var wg sync.WaitGroup
	if expectsLocalProxy && !in.SkipExternalWAN {
		wg.Add(1)
		go func() {
			defer wg.Done()
			proxyOpen = deps.checkProxy(loopAddr)
		}()
	}

	if !in.SkipExternalWAN {
		if in.Blocked403 {
			wanUp = true
			wanSrc = "google_http_403"
		} else {
			wg.Add(1)
			go func() {
				defer wg.Done()
				pCtx, cancel := context.WithTimeout(ctx, 1300*time.Millisecond)
				defer cancel()
				wanUp, wanSrc = deps.probeWAN(pCtx, nic, in.Report.TunActive)
			}()
		}
	}
	wg.Wait()

	return classifyConnectivity(in, nic.LANUp, wanUp, wanSrc, expectsLocalProxy, proxyOpen, loopAddr, nowMs)
}

func classifyConnectivity(in DiagInput, lanUp, wanUp bool, wanSrc string, expectsLocalProxy, proxyOpen bool, loopAddr string, nowMs int64) DiagResult {
	res := DiagResult{
		LANUp:          lanUp,
		WANUp:          wanUp,
		ProxyPortOpen:  proxyOpen,
		WANProbeSource: wanSrc,
		SuggestedProxy: pickSuggestedProxy(in.Report, in.ActiveProxy),
		CheckedAt:      nowMs,
	}
	if !lanUp {
		res.State = DiagLocalNetworkDown
		res.SubReason = "no_physical_network"
		res.Summary = "No Wi-Fi / LAN connection detected"
		return res
	}
	if in.SkipExternalWAN {
		res.State = DiagInternetDown
		res.SubReason = "enterprise_hub_unreachable"
		res.Summary = "Enterprise Hub unreachable — check Hub URL, network/intranet link, or server health"
		if msg := strings.TrimSpace(in.UpstreamError); msg != "" {
			res.Summary = "Enterprise Hub unreachable (" + msg + ")"
		}
		res.WANProbeSource = "skipped_enterprise"
		return res
	}
	if !wanUp && !in.SkipExternalWAN {
		res.State = DiagInternetDown
		res.SubReason = "wan_unreachable"
		res.Summary = "Internet outage — ISP/WAN unreachable (not a VPN/proxy error)"
		return res
	}
	if expectsLocalProxy && !proxyOpen {
		res.State = DiagProxyLocalDown
		res.SubReason = "local_port_closed"
		res.Summary = fmt.Sprintf("Local proxy app closed (%s) — internet is online", loopAddr)
		return res
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	act := strings.ToLower(strings.TrimSpace(in.ActiveProxy))
	if mode == "dns" || strings.HasPrefix(act, "dns://") {
		res.State = DiagVPNTunnelDown
		if in.Blocked403 {
			res.SubReason = "dns_not_bypassed_403"
			res.Summary = "Custom DNS did not bypass Google geo-block (HTTP 403) — check DNS IP table or switch preset"
		} else {
			res.SubReason = "dns_route_unreachable"
			res.Summary = "Custom DNS route unreachable — verify DNS server/protocol or add Bootstrap IP"
		}
		return res
	}
	if mode == "hosts" || strings.HasPrefix(act, "hosts://") {
		res.State = DiagVPNTunnelDown
		if in.Blocked403 {
			res.SubReason = "host_ip_blocked_403"
			res.Summary = "Custom Host SNI IP returned HTTP 403 — switch SNI proxy IP"
		} else {
			res.SubReason = "host_ip_unreachable"
			res.Summary = "Custom Host SNI IP unreachable — verify target IP accepts TLS on port 443"
		}
		return res
	}
	hasRemoteExplicit := act != "" && act != "direct" && act != "auto" && act != "tun" && !expectsLocalProxy
	viaVPN := in.Report.TunActive || proxyOpen || hasRemoteExplicit || mode == "tun"
	if viaVPN {
		res.State = DiagVPNTunnelDown
		if in.Blocked403 {
			res.SubReason = "vpn_exit_blocked_403"
			res.Summary = "VPN exit IP blocked by Google (HTTP 403) — switch VPN server/location"
		} else {
			res.SubReason = "tunnel_unreachable"
			res.Summary = "VPN / proxy tunnel unreachable — direct internet is online"
		}
		return res
	}

	res.State = DiagGoogleBlocked
	if in.Blocked403 {
		res.SubReason = "geo_403"
		res.Summary = "Internet is online, but VPN is off and Google returned HTTP 403"
	} else {
		res.SubReason = "direct_blocked"
		res.Summary = "Internet is online, but Google is unreachable without VPN/proxy"
	}
	return res
}
