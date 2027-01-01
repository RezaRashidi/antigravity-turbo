package bench

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestFakeIPAndLocalTLSHandshake(t *testing.T) {
	sub := 0.4
	if !IsSyntheticFakeIP("198.18.0.1", nil) || !IsSyntheticFakeIP("10.0.0.1", &sub) {
		t.Fatalf("expected synthetic fake IP detection")
	}
	for _, tc := range []struct {
		ip   string
		want string
	}{
		{"192.19.2.103", "custom_fake_ip_192_19"},
		{"198.18.0.1", "rfc2544_fake_ip_198_18"},
		{"28.0.0.5", "surge_fake_ip_28"},
		{"10.10.34.35", "dns_poison_10_10_34"},
		{"100.64.1.2", "cgnat_fake_ip_100_64"},
	} {
		ok, reason := ClassifyFakeIP(tc.ip)
		if !ok || reason != tc.want {
			t.Fatalf("ClassifyFakeIP(%q) = (%v, %q), want (true, %q)", tc.ip, ok, reason, tc.want)
		}
		if !IsSyntheticFakeIP(tc.ip, nil) {
			t.Fatalf("expected IsSyntheticFakeIP(%q) == true", tc.ip)
		}
	}
	realLatency := 18.5
	if IsSyntheticFakeIP("142.250.180.14", &realLatency) {
		t.Fatalf("did not expect real public IP + 18.5ms flagged as fake IP")
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	tcpMs, tErr := MeasureTCP(context.Background(), "tcp4", u.Hostname(), port)
	if tErr != nil || tcpMs == nil {
		t.Fatalf("MeasureTCP failed: %v", tErr)
	}
	tlsMs, _, tlsErr := MeasureTLS(context.Background(), u.Hostname(), port, &tls.Config{InsecureSkipVerify: true})
	if tlsErr != "" || tlsMs == nil {
		t.Fatalf("MeasureTLS failed: %s", tlsErr)
	}

	dohSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		_, _ = w.Write([]byte(`{"Answer":[{"type":28,"data":"::1"},{"type":1,"data":"142.250.180.14"}]}`))
	}))
	defer dohSrv.Close()

	lat, ip := resolveDoH(context.Background(), dohSrv.Client(), dohSrv.URL, "example.org")
	if lat == nil || ip != "142.250.180.14" {
		t.Fatalf("expected DoH A record 142.250.180.14, got ip=%q lat=%v", ip, lat)
	}
	m := BenchmarkHostWithDoH(context.Background(), "127.0.0.1", dohSrv.URL, dohSrv.Client())
	if m.RealIP != "142.250.180.14" || m.DNSIPv4Ms == nil {
		t.Fatalf("unexpected BenchmarkHostWithDoH result: %+v", m)
	}
}
