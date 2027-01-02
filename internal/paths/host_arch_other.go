//go:build !darwin

package paths

import "runtime"

// HostArch returns the host CPU architecture (runtime.GOARCH on non-macOS platforms).
func HostArch() string {
	return runtime.GOARCH
}
