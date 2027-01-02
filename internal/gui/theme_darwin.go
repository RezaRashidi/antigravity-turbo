//go:build darwin

package gui

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// DetectSystemDarkTheme queries macOS user appearance via `defaults read -g AppleInterfaceStyle`.
func DetectSystemDarkTheme() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleInterfaceStyle").Output()
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(string(out))), "dark")
}
