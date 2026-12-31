package netprobe

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

func probeDirectWAN(ctx context.Context, nic physicalNICInfo, tunActive bool) (bool, string) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return false, ""
	}
	pCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type hit struct {
		src string
	}
	win := make(chan hit, 6)
	var wg sync.WaitGroup
	run := func(name string, fn func(context.Context) bool) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if fn(pCtx) {
				select {
				case win <- hit{src: name}:
					cancel()
				default:
				}
			}
		}()
	}

	run("msft_captive", func(c context.Context) bool {
		return checkCaptiveHTTP(c, nic, "http://www.msftconnecttest.com/connecttest.txt", http.StatusOK, "Microsoft Connect Test")
	})
	run("ubuntu_captive", func(c context.Context) bool {
		return checkCaptiveHTTP(c, nic, "http://connectivity-check.ubuntu.com/", http.StatusNoContent, "")
	})
	run("apple_captive", func(c context.Context) bool {
		return checkCaptiveHTTP(c, nic, "http://captive.apple.com/hotspot-detect.html", http.StatusOK, "Success")
	})
	run("tls_9999", func(c context.Context) bool {
		return checkDirectIPTLS(c, nic, "9.9.9.9:443", "9.9.9.9")
	})
	run("tls_8888", func(c context.Context) bool {
		return checkDirectIPTLS(c, nic, "8.8.8.8:443", "8.8.8.8")
	})
	if tunActive && nic.GatewayIP != "" {
		run("lan_gw_dns", func(c context.Context) bool {
			return checkGatewayNXDomainWAN(c, nic.GatewayIP)
		})
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case h := <-win:
		return true, h.src
	case <-done:
		select {
		case h := <-win:
			return true, h.src
		default:
			return false, ""
		}
	case <-ctx.Done():
		return false, ""
	}
}

func newDirectPhysicalDialer(nic physicalNICInfo, timeout time.Duration) *net.Dialer {
	d := &net.Dialer{Timeout: timeout}
	if nic.IPv4 != nil {
		d.LocalAddr = &net.TCPAddr{IP: nic.IPv4}
	}
	if ctrl := platformDirectDialControl(nic.IfIndex, nic.IfName); ctrl != nil {
		d.Control = ctrl
	}
	return d
}

func checkCaptiveHTTP(ctx context.Context, nic physicalNICInfo, rawURL string, wantStatus int, wantSubstr string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "80"
	}
	res := &net.Resolver{PreferGo: true}
	if nic.GatewayIP != "" {
		gw := net.JoinHostPort(nic.GatewayIP, "53")
		res.Dial = func(c context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 400 * time.Millisecond}).DialContext(c, network, gw)
		}
	}
	ips, err := res.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return false
	}
	var pubIP net.IP
	for _, ia := range ips {
		if isPublicRoutableIP(ia.IP) {
			pubIP = ia.IP
			break
		}
	}
	if pubIP == nil {
		return false
	}
	dialer := newDirectPhysicalDialer(nic, 900*time.Millisecond)
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(c context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(c, network, net.JoinHostPort(pubIP.String(), port))
		},
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	cli := &http.Client{
		Transport: tr,
		Timeout:   1100 * time.Millisecond,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	resp, err := cli.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		return false
	}
	if wantStatus == http.StatusNoContent {
		return resp.ContentLength <= 0
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return strings.Contains(string(body), wantSubstr)
}

func checkDirectIPTLS(ctx context.Context, nic physicalNICInfo, addr, serverName string) bool {
	dialer := newDirectPhysicalDialer(nic, 1000*time.Millisecond)
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(1000 * time.Millisecond))
	tc := tls.Client(rawConn, &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	})
	if err := tc.HandshakeContext(ctx); err != nil {
		return false
	}
	_ = tc.Close()
	return true
}

// checkGatewayNXDomainWAN queries a unique nonexistent subdomain via the LAN router DNS (RFC1918,
// bypassing VPN TUN) and checks for an authoritative NXDOMAIN (RCODE=3 + NSCOUNT>0), proving the
// router itself has live upstream WAN reachability even when an unprivileged TUN blackholes TCP.
func checkGatewayNXDomainWAN(ctx context.Context, gatewayIP string) bool {
	if strings.TrimSpace(gatewayIP) == "" {
		return false
	}
	conn, err := (&net.Dialer{Timeout: 400 * time.Millisecond}).DialContext(ctx, "udp4", net.JoinHostPort(gatewayIP, "53"))
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	txID := uint16(time.Now().UnixNano() & 0xffff)
	nonce := fmt.Sprintf("ag%06x", time.Now().UnixNano()&0xffffff)
	pkt := buildDNSQueryPacket(txID, []string{nonce, "microsoft", "com"})
	if _, err := conn.Write(pkt); err != nil {
		return false
	}
	var resp [512]byte
	n, err := conn.Read(resp[:])
	if err != nil || n < 12 {
		return false
	}
	if binary.BigEndian.Uint16(resp[0:2]) != txID {
		return false
	}
	flags := binary.BigEndian.Uint16(resp[2:4])
	isResp := (flags & 0x8000) != 0
	rcode := flags & 0x000f
	nsCount := binary.BigEndian.Uint16(resp[8:10])
	return isResp && rcode == 3 && nsCount > 0
}

func buildDNSQueryPacket(txID uint16, labels []string) []byte {
	buf := make([]byte, 12, 64)
	binary.BigEndian.PutUint16(buf[0:2], txID)
	binary.BigEndian.PutUint16(buf[2:4], 0x0100)
	binary.BigEndian.PutUint16(buf[4:6], 1)
	for _, lbl := range labels {
		buf = append(buf, byte(len(lbl)))
		buf = append(buf, lbl...)
	}
	buf = append(buf, 0x00, 0x00, 0x01, 0x00, 0x01)
	return buf
}
