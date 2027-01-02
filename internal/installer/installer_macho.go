package installer

import (
	"debug/macho"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func machoCPUToGoArch(cpu macho.Cpu) string {
	switch cpu {
	case macho.CpuArm64:
		return "arm64"
	case macho.CpuAmd64:
		return "amd64"
	default:
		return ""
	}
}

func inspectMachOFileArches(binPath string) ([]string, bool) {
	if fat, err := macho.OpenFat(binPath); err == nil {
		defer fat.Close()
		var out []string
		for _, a := range fat.Arches {
			if ga := machoCPUToGoArch(a.Cpu); ga != "" && !slices.Contains(out, ga) {
				out = append(out, ga)
			}
		}
		return out, len(out) > 0
	}
	f, err := macho.Open(binPath)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if ga := machoCPUToGoArch(f.Cpu); ga != "" {
		return []string{ga}, true
	}
	return nil, false
}

// inspectMacOSBundleArches inspects the main Mach-O executable inside <bundleDir>/Contents/MacOS/
// and returns the supported Go architectures ("arm64", "amd64", or both for Universal binaries).
func inspectMacOSBundleArches(bundleDir string) []string {
	macosDir := filepath.Join(bundleDir, "Contents", "MacOS")
	for _, preferred := range []string{"Antigravity", "Antigravity IDE", "Electron"} {
		cand := filepath.Join(macosDir, preferred)
		if arches, ok := inspectMachOFileArches(cand); ok {
			return arches
		}
	}
	entries, err := os.ReadDir(macosDir)
	if err != nil {
		return nil
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		if arches, ok := inspectMachOFileArches(filepath.Join(macosDir, ent.Name())); ok {
			return arches
		}
	}
	return nil
}

// verifyMacOSBundleArch rejects swapping a macOS .app bundle whose Mach-O executable does not match wantArch.
func verifyMacOSBundleArch(bundleDir, wantArch string) error {
	want := strings.ToLower(strings.TrimSpace(wantArch))
	if want != "arm64" && want != "amd64" {
		return nil
	}
	arches := inspectMacOSBundleArches(bundleDir)
	if len(arches) == 0 {
		return nil
	}
	if slices.Contains(arches, want) {
		return nil
	}
	return fmt.Errorf("macOS CPU architecture mismatch: %s contains %s binary, expected %s for this Mac", filepath.Base(bundleDir), strings.Join(arches, "/"), want)
}
