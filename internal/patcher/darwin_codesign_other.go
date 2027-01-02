//go:build !darwin

package patcher

func convertBinaryPlistToXML(_ string) error { return nil }

func codesignAppBundle(_ string) error { return nil }
