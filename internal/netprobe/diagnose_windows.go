//go:build windows

package netprobe

import (
	"encoding/binary"
	"net"
	"syscall"
)

const winIPUnicastIf = 31 // IP_UNICAST_IF on Windows Winsock2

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

func platformDirectDialControl(ifIndex int, _ string) func(network, address string, c syscall.RawConn) error {
	if ifIndex <= 0 {
		return nil
	}
	var raw [4]byte
	binary.BigEndian.PutUint32(raw[:], uint32(ifIndex))
	netOrderIdx := int(binary.LittleEndian.Uint32(raw[:]))
	return func(_, _ string, c syscall.RawConn) error {
		_ = c.Control(func(fd uintptr) {
			// Unprivileged Winsock IP_UNICAST_IF routes direct WAN probe out the physical NIC, bypassing Wintun.
			_ = syscall.SetsockoptInt(syscall.Handle(fd), syscall.IPPROTO_IP, winIPUnicastIf, netOrderIdx)
		})
		return nil
	}
}
