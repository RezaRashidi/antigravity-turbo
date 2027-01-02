//go:build darwin

package paths

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// HostArch returns the real hardware CPU architecture of this macOS host.
// Under Rosetta 2 on Apple Silicon, an amd64 binary reports runtime.GOARCH=="amd64",
// so querying hw.optional.arm64 and sysctl.proc_translated ensures we still resolve "arm64".
func HostArch() string {
	if runtime.GOARCH == "arm64" {
		return "arm64"
	}
	if v, err := unix.SysctlUint32("hw.optional.arm64"); err == nil && v == 1 {
		return "arm64"
	}
	if v, err := unix.SysctlUint32("sysctl.proc_translated"); err == nil && v == 1 {
		return "arm64"
	}
	return runtime.GOARCH
}
