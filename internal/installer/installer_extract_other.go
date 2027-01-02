//go:build !darwin

package installer

import (
	"context"
	"fmt"
)

func installMacOSZipWithDitto(_ context.Context, _, _, _, _ string, _ ProgressCallback) error {
	return fmt.Errorf("ditto extraction is only supported on macOS")
}

func installMacOSDMG(_ context.Context, _, _, _ string, _ ProgressCallback) error {
	return fmt.Errorf(".dmg installation is only supported on macOS")
}
