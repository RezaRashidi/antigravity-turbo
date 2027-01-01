package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/enterprise"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
	"github.com/spf13/cobra"
)

func newEnterpriseUpdateCmd(dataDir *string) *cobra.Command {
	var checkOnly, force bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check or apply a SHA-256 verified Enterprise Hub binary update (use with `systemctl reload` for zero-downtime)",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()

			opts := updater.Options{
				ProxyURL:       "direct",
				SkipPatchCheck: true,
				SkipLocalRepo:  true,
			}
			if hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: *dataDir, ReadOnlyCLI: true}); err == nil {
				opts = hub.BuildUpdaterOptions(ctx)
				_ = hub.Shutdown(context.Background())
			}

			if checkOnly {
				res := updater.CheckSelfWithOptions(ctx, opts)
				printJSON(res)
				return nil
			}

			exePath, err := os.Executable()
			if err != nil {
				return fmt.Errorf("resolve executable: %w", err)
			}
			exePath = updater.CleanExecutablePath(exePath)
			if writable, reason := updater.IsExecutableWritable(exePath); !writable {
				return fmt.Errorf("cannot update binary: %s (re-run with sudo)", reason)
			}

			stagedFile, err := os.CreateTemp(filepath.Dir(exePath), ".antigravity-turbo-staged-*")
			if err != nil {
				return fmt.Errorf("create staged binary: %w", err)
			}
			stagedPath := stagedFile.Name()
			_ = stagedFile.Close()
			defer os.Remove(stagedPath)

			res, err := updater.DownloadVerifiedReleaseBinary(ctx, opts, stagedPath, force, func(pct int, stage string) {
				fmt.Fprintf(os.Stderr, "[%3d%%] %s\n", pct, stage)
			})
			if err != nil {
				return err
			}
			if res != nil && !res.UpdateAvailable && !force {
				printJSON(map[string]any{
					"ok":              true,
					"updated":         false,
					"current_version": version.Current(),
					"latest_version":  res.LatestVersion,
					"message":         "Already up to date",
				})
				return nil
			}

			fmt.Fprintln(os.Stderr, "[ 88%] Running smoke test on staged binary...")
			if _, err := updater.SmokeTestBinary(ctx, stagedPath); err != nil {
				return err
			}
			backupPath := exePath + ".prev"
			if err := updater.SwapExecutableWithBackup(stagedPath, exePath, backupPath); err != nil {
				return err
			}
			_ = os.Remove(backupPath)

			targetVer := version.Current()
			if res != nil && res.LatestVersion != "" {
				targetVer = res.LatestVersion
			}
			printJSON(map[string]any{
				"ok":              true,
				"updated":         true,
				"current_version": version.Current(),
				"target_version":  targetVer,
				"binary_path":     exePath,
				"next_step":       "Run `sudo systemctl reload antigravity-enterprise` (or send SIGHUP to supervisor PID) for zero-downtime worker switchover.",
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check for newer releases without modifying the binary")
	cmd.Flags().BoolVar(&force, "force", false, "Re-download and install even if already on the latest version")
	return cmd
}
