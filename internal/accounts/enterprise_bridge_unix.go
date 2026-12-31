//go:build !windows

package accounts

func ensurePlatformBridgeTrust(_ string, _ Snapshot) bool {
	return false
}
