//go:build linux

package netprobe

import (
	"encoding/hex"
	"net"
	"os"
	"strings"
	"syscall"
)

func checkPhysicalDefaultRoute(nic physicalNICInfo) (bool, string) {
	raw, err := os.ReadFile("/proc/net/route")
	if err == nil {
		if ok, gw := parseLinuxProcRoute(string(raw)); ok {
			return true, gw
		}
		// If /proc/net/route exists and has zero non-TUN default routes, confirm the physical NIC
		// actually has carrier/operstate up (avoiding false positives from TUN default routes when Wi-Fi is off).
		if nic.IPv4 == nil || !linuxNICCarrierUp(nic.IfName) {
			return false, ""
		}
	}
	if nic.IPv4 != nil {
		c, dErr := (&net.Dialer{LocalAddr: &net.UDPAddr{IP: nic.IPv4}}).Dial("udp4", "8.8.8.8:53")
		if dErr == nil {
			_ = c.Close()
			return true, ""
		}
	}
	return false, ""
}

func linuxNICCarrierUp(ifName string) bool {
	name := strings.TrimSpace(ifName)
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "..") {
		return false
	}
	if b, err := os.ReadFile("/sys/class/net/" + name + "/carrier"); err == nil {
		if strings.TrimSpace(string(b)) == "0" {
			return false
		}
	}
	if b, err := os.ReadFile("/sys/class/net/" + name + "/operstate"); err == nil {
		st := strings.ToLower(strings.TrimSpace(string(b)))
		if st == "down" || st == "notpresent" || st == "lowerlayerdown" {
			return false
		}
	}
	return true
}

func parseLinuxProcRoute(content string) (bool, string) {
	lines := strings.Split(content, "\n")
	for i, ln := range lines {
		if i == 0 {
			continue
		}
		fields := strings.Fields(ln)
		if len(fields) < 4 {
			continue
		}
		iface, dest, gwHex, flagsHex := fields[0], fields[1], fields[2], fields[3]
		if dest != "00000000" || isVirtualNonPhysicalInterface(iface) {
			continue
		}
		// Require RTF_UP (0x1).
		if flagsHex == "0000" || flagsHex == "0" {
			continue
		}
		gw := parseProcRouteHexIPv4(gwHex)
		return true, gw
	}
	return false, ""
}

func parseProcRouteHexIPv4(h string) string {
	b, err := hex.DecodeString(strings.TrimSpace(h))
	if err != nil || len(b) != 4 {
		return ""
	}
	// /proc/net/route stores IPv4 addresses in host byte order (little-endian on x86/arm64 Linux).
	ip := net.IPv4(b[3], b[2], b[1], b[0])
	if ip.IsUnspecified() {
		return ""
	}
	return ip.String()
}

func platformDirectDialControl(_ int, ifName string) func(network, address string, c syscall.RawConn) error {
	name := strings.TrimSpace(ifName)
	if name == "" {
		return nil
	}
	return func(_, _ string, c syscall.RawConn) error {
		_ = c.Control(func(fd uintptr) {
			// Best-effort SO_BINDTODEVICE to bypass Linux TUN policy routing when permitted; ignores EPERM cleanly.
			_ = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, name)
		})
		return nil
	}
}
