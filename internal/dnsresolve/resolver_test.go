package dnsresolve

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestNormalizeEndpointAndSecurityValidation(t *testing.T) {
	cases := []struct {
		in    string
		want  string
		proto string
	}{
		{"178.22.122.100", "178.22.122.100:53", "UDP"},
		{"udp://185.51.200.2:53", "185.51.200.2:53", "UDP"},
		{"tcp://78.157.42.100", "tcp://78.157.42.100:53", "TCP"},
		{"https://free.shecan.ir/dns-query", "https://free.shecan.ir/dns-query", "DoH"},
		{"https://cloudflare-dns.com", "https://cloudflare-dns.com/dns-query", "DoH"},
		{"h3://dns.google/dns-query", "h3://dns.google/dns-query", "DoH3"},
		{"tls://1.1.1.1:853", "tls://1.1.1.1:853", "DoT"},
		{"tls://free.shecan.ir", "tls://free.shecan.ir:853", "DoT"},
		{"quic://dns.adguard-dns.com", "quic://dns.adguard-dns.com:853", "DoQ"},
		{"sdns://AgcAAAAAAAAABzEuMC4wLjGgENk8mGSlIfMGXMOlIlCcKvq7AVgcrZxtjon911-ep0cg63Ul-I8NlFj4GplQGb_TTLiczclX57DvMV8Q-JdjgRgSZG5zLmNsb3VkZmxhcmUuY29tCi9kbnMtcXVlcnk", "sdns://AgcAAAAAAAAABzEuMC4wLjGgENk8mGSlIfMGXMOlIlCcKvq7AVgcrZxtjon911-ep0cg63Ul-I8NlFj4GplQGb_TTLiczclX57DvMV8Q-JdjgRgSZG5zLmNsb3VkZmxhcmUuY29tCi9kbnMtcXVlcnk", "DNSCrypt"},
	}
	for _, tc := range cases {
		got, proto, err := NormalizeEndpoint(tc.in)
		if err != nil || got != tc.want || proto != tc.proto {
			t.Fatalf("NormalizeEndpoint(%q) = (%q, %q, %v), want (%q, %q, nil)", tc.in, got, proto, err, tc.want, tc.proto)
		}
	}

	bad := []string{
		"",
		"http://1.1.1.1/dns-query",
		"169.254.169.254",
		"udp://0.0.0.0:53",
		"https://metadata.google.internal/dns-query",
		"ftp://1.1.1.1",
		"not-a-valid-host",
	}
	for _, b := range bad {
		if _, _, err := NormalizeEndpoint(b); err == nil {
			t.Fatalf("expected NormalizeEndpoint(%q) to fail", b)
		}
	}

	if got := Summary([]string{"178.22.122.100", "185.51.200.2"}); got != "dns://178.22.122.100 (UDP) +1" {
		t.Fatalf("unexpected Summary: %q", got)
	}
	if !IsDisallowedTargetIP(net.ParseIP("10.10.34.35"), false) {
		t.Fatal("Iranian sinkhole 10.10.34.35 must always be rejected")
	}
	if !IsDisallowedTargetIP(net.ParseIP("10.0.0.1"), false) {
		t.Fatal("RFC1918 private IP must always be blocked")
	}
	if IsDisallowedTargetIP(net.ParseIP("178.22.122.100"), false) {
		t.Fatal("public IP must be permitted")
	}
}

func startLocalUDPServer(t *testing.T, answerIP string, calls *atomic.Int32) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{
		PacketConn: pc,
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
			if calls != nil {
				calls.Add(1)
			}
			resp := new(dns.Msg)
			resp.SetReply(req)
			for _, q := range req.Question {
				if q.Qtype == dns.TypeA && answerIP != "" {
					resp.Answer = append(resp.Answer, &dns.A{
						Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 120},
						A:   net.ParseIP(answerIP).To4(),
					})
				}
			}
			_ = w.WriteMsg(resp)
		}),
	}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return pc.LocalAddr().String()
}

func startLocalTCPServer(t *testing.T, answerIP string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{
		Listener: ln,
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
			resp := new(dns.Msg)
			resp.SetReply(req)
			for _, q := range req.Question {
				if q.Qtype == dns.TypeA && answerIP != "" {
					resp.Answer = append(resp.Answer, &dns.A{
						Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 90},
						A:   net.ParseIP(answerIP).To4(),
					})
				}
			}
			_ = w.WriteMsg(resp)
		}),
	}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return "tcp://" + ln.Addr().String()
}

func startLocalDoHServer(t *testing.T, answerIP string) string {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw []byte
		if r.Method == http.MethodPost {
			raw, _ = io.ReadAll(r.Body)
		} else {
			raw, _ = base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
		}
		req := new(dns.Msg)
		if err := req.Unpack(raw); err != nil {
			http.Error(w, "bad dns", http.StatusBadRequest)
			return
		}
		resp := new(dns.Msg)
		resp.SetReply(req)
		for _, q := range req.Question {
			if q.Qtype == dns.TypeA {
				resp.Answer = append(resp.Answer, &dns.A{
					Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
					A:   net.ParseIP(answerIP).To4(),
				})
			}
		}
		packed, _ := resp.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(packed)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/dns-query"
}

func startLocalDoTServer(t *testing.T, answerIP string) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{
		Listener: ln,
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
			resp := new(dns.Msg)
			resp.SetReply(req)
			for _, q := range req.Question {
				if q.Qtype == dns.TypeA {
					resp.Answer = append(resp.Answer, &dns.A{
						Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
						A:   net.ParseIP(answerIP).To4(),
					})
				}
			}
			_ = w.WriteMsg(resp)
		}),
	}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return "tls://" + ln.Addr().String()
}

func TestResolverUDP_TCP_DoH_DoT_Failover_PoisonAndCache(t *testing.T) {
	ctx := context.Background()

	// 1. UDP + TTL cache deduplication.
	var udpCalls atomic.Int32
	udpAddr := startLocalUDPServer(t, "185.51.200.2", &udpCalls)
	rUDP, err := NewResolver(Config{Servers: []string{udpAddr}, PreferIPv4: true, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("NewResolver UDP: %v", err)
	}
	defer rUDP.Close()
	ips, meta, err := rUDP.LookupIP(ctx, "example.org")
	if err != nil || len(ips) != 1 || ips[0].String() != "185.51.200.2" || meta.Protocol != "UDP" || meta.Cached {
		t.Fatalf("unexpected UDP LookupIP: ips=%v meta=%+v err=%v", ips, meta, err)
	}
	ips2, meta2, err := rUDP.LookupIP(ctx, "example.org")
	if err != nil || len(ips2) != 1 || !meta2.Cached || udpCalls.Load() != 1 {
		t.Fatalf("expected cached hit with 1 upstream call, got calls=%d meta=%+v err=%v", udpCalls.Load(), meta2, err)
	}

	// 2. Poisoned primary (10.10.34.35) MUST automatically fail over to TCP secondary.
	poisonUDP := startLocalUDPServer(t, "10.10.34.35", nil)
	cleanTCP := startLocalTCPServer(t, "178.22.122.100")
	rFailover, err := NewResolver(Config{Servers: []string{poisonUDP, cleanTCP}, PreferIPv4: true, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("NewResolver failover: %v", err)
	}
	defer rFailover.Close()
	ipsF, metaF, err := rFailover.LookupIP(ctx, "api.example.org")
	if err != nil || len(ipsF) != 1 || ipsF[0].String() != "178.22.122.100" || metaF.Protocol != "TCP" {
		t.Fatalf("expected poison failover to TCP secondary, got ips=%v meta=%+v err=%v", ipsF, metaF, err)
	}

	// 3. DoH (RFC 8484 over HTTPS).
	dohURL := startLocalDoHServer(t, "78.157.42.100")
	rDoH, err := NewResolver(Config{Servers: []string{dohURL}, PreferIPv4: true, Timeout: 3 * time.Second, InsecureSkipTLS: true})
	if err != nil {
		t.Fatalf("NewResolver DoH: %v", err)
	}
	defer rDoH.Close()
	ipsH, metaH, err := rDoH.LookupIP(ctx, "doh.example.org")
	if err != nil || len(ipsH) != 1 || ipsH[0].String() != "78.157.42.100" || metaH.Protocol != "DoH" {
		t.Fatalf("unexpected DoH LookupIP: ips=%v meta=%+v err=%v", ipsH, metaH, err)
	}

	// 4. DoT (RFC 7858 over TLS).
	dotAddr := startLocalDoTServer(t, "142.250.180.14")
	rDoT, err := NewResolver(Config{Servers: []string{dotAddr}, PreferIPv4: true, Timeout: 3 * time.Second, InsecureSkipTLS: true})
	if err != nil {
		t.Fatalf("NewResolver DoT: %v", err)
	}
	defer rDoT.Close()
	ipsT, metaT, err := rDoT.LookupIP(ctx, "dot.example.org")
	if err != nil || len(ipsT) != 1 || ipsT[0].String() != "142.250.180.14" || metaT.Protocol != "DoT" {
		t.Fatalf("unexpected DoT LookupIP: ips=%v meta=%+v err=%v", ipsT, metaT, err)
	}

	// 5. Probe reports per-host resolved IPs & protocol.
	probes := rDoT.Probe(ctx, []string{"probe.example.org"})
	if len(probes) != 1 || probes[0].Error != "" || len(probes[0].IPs) != 1 || probes[0].IPs[0] != "142.250.180.14" {
		t.Fatalf("unexpected Probe result: %+v", probes)
	}

	// 6. DialContext connects to resolved loopback server when AllowTestLoopback is set.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, aErr := ln.Accept(); aErr == nil {
			_ = c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	loopUDP := startLocalUDPServer(t, "127.0.0.1", nil)
	rDial, err := NewResolver(Config{Servers: []string{loopUDP}, PreferIPv4: true, AllowTestLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rDial.Close()
	conn, err := rDial.DialContext(ctx, "tcp", "dialtest.example.org:"+port)
	if err != nil {
		t.Fatalf("DialContext failed: %v", err)
	}
	_ = conn.Close()
	if strings.TrimSpace(rDial.Summary()) == "" {
		t.Fatal("expected non-empty resolver summary")
	}
}

func TestHostsResolverAndDNSRouteClassification(t *testing.T) {
	// 1. Validate SSRF/private/sinkhole rejection in NormalizeHostIP & ParseHostRuleLines.
	for _, bad := range []string{"127.0.0.1", "10.0.0.5", "10.10.34.35", "169.254.169.254", "not-an-ip"} {
		if _, err := NormalizeHostIP(bad, false); err == nil {
			t.Fatalf("expected NormalizeHostIP(%q) to fail", bad)
		}
	}
	rules, err := ParseHostRuleLines([]string{
		"198.51.100.20 oauth2.googleapis.com # comment",
		"custom.example.org=203.0.113.55",
	}, false)
	if err != nil || len(rules) != 2 {
		t.Fatalf("ParseHostRuleLines failed: rules=%+v err=%v", rules, err)
	}

	hres, err := NewHostsResolver(HostsConfig{
		DefaultIP:    "203.0.113.10",
		Rules:        rules,
		ExcludeHosts: []string{"hub.example.org"},
	})
	if err != nil {
		t.Fatalf("NewHostsResolver failed: %v", err)
	}
	// Specific rule overrides DefaultIP; default pattern matches *.googleapis.com; Enterprise Hub / unknown domain is NOT overridden.
	if ip, ok := hres.Match("oauth2.googleapis.com"); !ok || ip.String() != "198.51.100.20" {
		t.Fatalf("expected explicit rule override 198.51.100.20, got %v ok=%v", ip, ok)
	}
	if ip, ok := hres.Match("daily-cloudcode-pa.googleapis.com"); !ok || ip.String() != "203.0.113.10" {
		t.Fatalf("expected default SNI IP 203.0.113.10 for googleapis, got %v ok=%v", ip, ok)
	}
	if ip, ok := hres.Match("hub.example.org"); ok || ip != nil {
		t.Fatalf("excluded Enterprise Hub must NEVER match HostsResolver, got %v", ip)
	}
	if ip, ok := hres.Match("unrelated.example.org"); ok || ip != nil {
		t.Fatalf("unrelated non-Google domain must NOT match default patterns, got %v", ip)
	}

	// Probe returns RouteKindCustomHost for all default probe domains.
	probes := hres.Probe(context.Background(), DefaultProbeDomains())
	if len(probes) != len(DefaultProbeDomains()) {
		t.Fatalf("expected %d probe entries, got %d", len(DefaultProbeDomains()), len(probes))
	}
	for _, pr := range probes {
		if pr.RouteKind != RouteKindCustomHost || len(pr.IPs) != 1 {
			t.Fatalf("expected custom_host probe result, got %+v", pr)
		}
	}

	// 2. Verify ClassifyResolvedIPs distinguishes SNI proxy, direct Google, and ISP sinkhole.
	if k, _ := ClassifyResolvedIPs("daily-cloudcode-pa.googleapis.com", []net.IP{net.ParseIP("178.22.122.100")}, false); k != RouteKindSNIProxy {
		t.Fatalf("expected Shecan IP classified as sni_proxy, got %q", k)
	}
	if k, _ := ClassifyResolvedIPs("daily-cloudcode-pa.googleapis.com", []net.IP{net.ParseIP("78.157.42.100")}, false); k != RouteKindSNIProxy {
		t.Fatalf("expected Electro IP classified as sni_proxy, got %q", k)
	}
	if k, _ := ClassifyResolvedIPs("daily-cloudcode-pa.googleapis.com", []net.IP{net.ParseIP("142.250.180.14")}, false); k != RouteKindGoogleDirect {
		t.Fatalf("expected Google IP classified as google_direct, got %q", k)
	}
	if k, _ := ClassifyResolvedIPs("daily-cloudcode-pa.googleapis.com", []net.IP{net.ParseIP("10.10.34.35")}, false); k != RouteKindSinkhole {
		t.Fatalf("expected Iranian sinkhole classified as sinkhole, got %q", k)
	}
}
