//go:build !linux && !windows

package netprobe

import (
	"net"
	"syscall"
)

func checkPhysicalDefaultRoute(nic physicalNICInfo) (bool, string) {
	if nic.IPv4 != nil {
		c, err := (&net.Dialer{LocalAddr: &net.UDPAddr{IP: nic.IPv4}}).Dial("udp4", "8.8.8.8:53")
		if err == nil {
			_ = c.Close()
			return true, ""
		}
	}
	c, err := net.Dial("udp", "8.8.8.8:53")
	if err != nil {
		return false, ""
	}
	_ = c.Close()
	return true, ""
}

func platformDirectDialControl(_ int, _ string) func(network, address string, c syscall.RawConn) error {
	return nil
}
