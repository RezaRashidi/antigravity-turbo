package netprobe

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
)

func TestDiagnoseConnectivityClassification(t *testing.T) {
	ResetDiagCache()
	defer ResetDiagCache()

	lanUp := physicalNICInfo{IfName: "wlan0", IfIndex: 2, IPv4: net.IPv4(192, 168, 1, 20), LANUp: true, DefaultRoute: true, GatewayIP: "192.168.1.1"}
	lanDown := physicalNICInfo{LANUp: false}

	t.Run("upstream_ok", func(t *testing.T) {
		res := diagnoseWithDeps(context.Background(), DiagInput{UpstreamOK: true}, diagProberDeps{})
		if res.State != DiagOK || !res.LANUp || !res.WANUp {
			t.Fatalf("expected DiagOK, got %+v", res)
		}
	})

	t.Run("local_network_down", func(t *testing.T) {
		wanCalled := false
		res := diagnoseWithDeps(context.Background(), DiagInput{Mode: "auto", ActiveProxy: "http://127.0.0.1:10809"}, diagProberDeps{
			checkLAN:   func() physicalNICInfo { return lanDown },
			checkProxy: func(string) bool { return false },
			probeWAN: func(context.Context, physicalNICInfo, bool) (bool, string) {
				wanCalled = true
				return false, ""
			},
		})
		if res.State != DiagLocalNetworkDown || res.LANUp || wanCalled {
			t.Fatalf("expected local_network_down without WAN probe, got %+v wanCalled=%v", res, wanCalled)
		}
	})

	t.Run("internet_down_isp_outage", func(t *testing.T) {
		res := diagnoseWithDeps(context.Background(), DiagInput{
			Mode:        "auto",
			ActiveProxy: "http://127.0.0.1:10809",
		}, diagProberDeps{
			checkLAN:   func() physicalNICInfo { return lanUp },
			checkProxy: func(string) bool { return true },
			probeWAN:   func(context.Context, physicalNICInfo, bool) (bool, string) { return false, "" },
		})
		if res.State != DiagInternetDown || !res.LANUp || res.WANUp || !res.ProxyPortOpen {
			t.Fatalf("expected internet_down even when local proxy port is open, got %+v", res)
		}
	})

	t.Run("proxy_local_down_with_suggestion", func(t *testing.T) {
		res := diagnoseWithDeps(context.Background(), DiagInput{
			Mode:        "auto",
			ActiveProxy: "socks5://127.0.0.1:10808",
			Report: Report{
				Candidates: []Candidate{
					{Label: "V2Ray", URL: "socks5://127.0.0.1:10808", Running: false},
					{Label: "Clash", URL: "http://127.0.0.1:7890", Running: true},
				},
			},
		}, diagProberDeps{
			checkLAN:   func() physicalNICInfo { return lanUp },
			checkProxy: func(string) bool { return false },
			probeWAN:   func(context.Context, physicalNICInfo, bool) (bool, string) { return true, "msft_captive" },
		})
		if res.State != DiagProxyLocalDown || !res.WANUp || res.ProxyPortOpen || res.SuggestedProxy != "http://127.0.0.1:7890" {
			t.Fatalf("expected proxy_local_down with suggested proxy, got %+v", res)
		}
	})

	t.Run("vpn_tunnel_down_via_open_proxy", func(t *testing.T) {
		res := diagnoseWithDeps(context.Background(), DiagInput{
			Mode:        "auto",
			ActiveProxy: "http://127.0.0.1:10809",
		}, diagProberDeps{
			checkLAN:   func() physicalNICInfo { return lanUp },
			checkProxy: func(string) bool { return true },
			probeWAN:   func(context.Context, physicalNICInfo, bool) (bool, string) { return true, "tls_9999" },
		})
		if res.State != DiagVPNTunnelDown || res.SubReason != "tunnel_unreachable" || !res.WANUp || !res.ProxyPortOpen {
			t.Fatalf("expected vpn_tunnel_down/tunnel_unreachable, got %+v", res)
		}
	})

	t.Run("vpn_exit_blocked_403_via_tun", func(t *testing.T) {
		wanCalled := false
		res := diagnoseWithDeps(context.Background(), DiagInput{
			Mode:       "auto",
			Blocked403: true,
			Report:     Report{TunActive: true},
		}, diagProberDeps{
			checkLAN:   func() physicalNICInfo { return lanUp },
			checkProxy: func(string) bool { return false },
			probeWAN: func(context.Context, physicalNICInfo, bool) (bool, string) {
				wanCalled = true
				return true, "should_skip"
			},
		})
		if res.State != DiagVPNTunnelDown || res.SubReason != "vpn_exit_blocked_403" || wanCalled {
			t.Fatalf("expected vpn_exit_blocked_403 without extra WAN probe, got %+v wanCalled=%v", res, wanCalled)
		}
	})

	t.Run("google_geo_or_filter_blocked_direct", func(t *testing.T) {
		res := diagnoseWithDeps(context.Background(), DiagInput{
			Mode:       "direct",
			Blocked403: true,
		}, diagProberDeps{
			checkLAN:   func() physicalNICInfo { return lanUp },
			checkProxy: func(string) bool { return false },
			probeWAN:   func(context.Context, physicalNICInfo, bool) (bool, string) { return true, "apple_captive" },
		})
		if res.State != DiagGoogleBlocked || res.SubReason != "geo_403" {
			t.Fatalf("expected google_geo_or_filter_blocked/geo_403, got %+v", res)
		}
	})
}

func TestPublicRoutableIPAndVirtualInterfaces(t *testing.T) {
	blockedIPs := []string{
		"10.10.34.35",   // ISP filter private sinkhole
		"198.18.0.1",    // Clash / Sing-box TUN Fake-IP
		"198.19.255.10", // TUN Fake-IP upper /15
		"100.64.10.2",   // CGNAT
		"127.0.0.1",
		"169.254.1.1",
		"192.168.1.1",
	}
	for _, raw := range blockedIPs {
		if isPublicRoutableIP(net.ParseIP(raw)) {
			t.Fatalf("expected %s rejected as non-public IP", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "9.9.9.9", "203.0.113.42"} {
		if !isPublicRoutableIP(net.ParseIP(raw)) {
			t.Fatalf("expected %s accepted as public IP", raw)
		}
	}

	for _, name := range []string{"lo", "tun0", "utun4", "singbox_tun", "docker0", "veth9a8b", "br-1234", "tailscale0"} {
		if !isVirtualNonPhysicalInterface(name) {
			t.Fatalf("expected %q treated as virtual interface", name)
		}
	}
	for _, name := range []string{"eth0", "enp3s0", "wlan0", "wlp2s0"} {
		if isVirtualNonPhysicalInterface(name) {
			t.Fatalf("expected %q treated as physical interface", name)
		}
	}
}

func TestDNSQueryPacketAndLoopbackExtractor(t *testing.T) {
	pkt := buildDNSQueryPacket(0x42ab, []string{"ag0001", "example", "org"})
	if len(pkt) < 12+7+8+4+5 {
		t.Fatalf("unexpected DNS query length %d", len(pkt))
	}
	if got := binary.BigEndian.Uint16(pkt[0:2]); got != 0x42ab {
		t.Fatalf("txID = 0x%x, want 0x42ab", got)
	}
	if got := binary.BigEndian.Uint16(pkt[2:4]); got != 0x0100 {
		t.Fatalf("flags = 0x%x, want 0x0100", got)
	}
	if got := binary.BigEndian.Uint16(pkt[4:6]); got != 1 {
		t.Fatalf("qdcount = %d, want 1", got)
	}

	addr, ok := extractLoopbackProxyHostPort("socks5://127.0.0.1:10808")
	if !ok || addr != "127.0.0.1:10808" {
		t.Fatalf("extractLoopbackProxyHostPort(socks5) = (%q, %v)", addr, ok)
	}
	if _, ok := extractLoopbackProxyHostPort("http://proxy.example.org:8080"); ok {
		t.Fatal("expected remote proxy host rejected by loopback extractor")
	}
	if _, ok := extractLoopbackProxyHostPort("direct"); ok {
		t.Fatal("expected direct rejected by loopback extractor")
	}
}
