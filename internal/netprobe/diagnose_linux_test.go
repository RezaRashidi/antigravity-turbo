//go:build linux

package netprobe

import "testing"

func TestParseLinuxProcRoute(t *testing.T) {
	sample := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"tun0\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0\n" +
		"wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"wlan0\t0001A8C0\t00000000\t0001\t0\t0\t600\t00FFFFFF\t0\t0\t0\n"
	ok, gw := parseLinuxProcRoute(sample)
	if !ok || gw != "192.168.1.1" {
		t.Fatalf("parseLinuxProcRoute = (%v, %q), want (true, 192.168.1.1)", ok, gw)
	}

	tunOnly := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"tun0\t00000000\t00000000\t0001\t0\t0\t0\t00000000\t0\t0\t0\n"
	ok2, gw2 := parseLinuxProcRoute(tunOnly)
	if ok2 || gw2 != "" {
		t.Fatalf("expected false when only tun0 default route exists, got (%v, %q)", ok2, gw2)
	}
}
