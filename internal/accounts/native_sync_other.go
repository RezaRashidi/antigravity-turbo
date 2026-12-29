//go:build !windows && !linux && !darwin

package accounts

func discoverOSKeyringCandidates() []nativeAccountCandidate {
	return nil
}
