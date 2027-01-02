package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/enterprise"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
	"github.com/spf13/cobra"
)

func redactProxyForLog(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "auto/env"
	}
	if strings.EqualFold(p, "direct") || strings.EqualFold(p, "none") || strings.EqualFold(p, "off") {
		return "direct"
	}
	u, err := url.Parse(p)
	if err != nil || u.Host == "" {
		return "configured-proxy"
	}
	return fmt.Sprintf("%s://%s", u.Scheme, u.Host)
}

func newEnterpriseUpdateCmd(dataDir *string) *cobra.Command {
	var checkOnly, force bool
	var proxyOverride, masterKeyPath string
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check or apply a SHA-256 verified Enterprise Hub binary update (use with `systemctl reload` for zero-downtime)",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()

			effDataDir := strings.TrimSpace(*dataDir)
			if effDataDir == "" {
				if _, err := os.Stat("/var/lib/antigravity-hub/enterprise.db"); err == nil {
					effDataDir = "/var/lib/antigravity-hub"
				}
			}
			effKeyPath := strings.TrimSpace(masterKeyPath)
			if effKeyPath == "" && strings.TrimSpace(os.Getenv("CREDENTIALS_DIRECTORY")) == "" && strings.TrimSpace(os.Getenv("ANTIGRAVITY_HUB_MASTER_KEY_FILE")) == "" {
				if _, err := os.Stat("/etc/antigravity-hub/master.key"); err == nil {
					effKeyPath = "/etc/antigravity-hub/master.key"
				}
			}

			opts := updater.Options{
				ProxyURL:       "",
				SkipPatchCheck: true,
				SkipLocalRepo:  true,
			}
			if hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: effDataDir, KeyPath: effKeyPath, ReadOnlyCLI: true}); err == nil {
				hubOpts := hub.BuildUpdaterOptions(ctx)
				_ = hub.Shutdown(context.Background())
				// Use Hub's configured outbound proxy or custom DNS; if Hub is set to direct, still allow env HTTPS_PROXY/ALL_PROXY unless explicitly forced.
				if (hubOpts.ProxyURL != "" && !strings.EqualFold(hubOpts.ProxyURL, "direct")) || len(hubOpts.DNSServers) > 0 || strings.TrimSpace(hubOpts.HostIP) != "" || len(hubOpts.HostRules) > 0 {
					opts = hubOpts
				}
			}
			if p := strings.TrimSpace(proxyOverride); p != "" {
				opts.ProxyURL = p
				opts.DNSServers = nil
				opts.DNSBootstrap = ""
				opts.HostIP = ""
				opts.HostRules = nil
			}
			routeDesc := redactProxyForLog(opts.ProxyURL)
			if len(opts.DNSServers) > 0 && (opts.ProxyURL == "" || strings.EqualFold(opts.ProxyURL, "direct")) {
				routeDesc = dnsresolve.Summary(opts.DNSServers)
			} else if (strings.TrimSpace(opts.HostIP) != "" || len(opts.HostRules) > 0) && (opts.ProxyURL == "" || strings.EqualFold(opts.ProxyURL, "direct")) {
				parsed, _ := dnsresolve.ParseHostRuleLines(opts.HostRules, false)
				routeDesc = dnsresolve.HostsSummary(opts.HostIP, parsed)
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

			fmt.Fprintf(os.Stderr, "[  2%%] Update proxy route: %s\n", routeDesc)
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
					"proxy_route":     routeDesc,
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
				"proxy_route":     redactProxyForLog(opts.ProxyURL),
				"next_step":       "Run `sudo systemctl reload antigravity-hub` (or send SIGHUP to supervisor PID) for zero-downtime worker switchover.",
			})
			return nil
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check for newer releases without modifying the binary")
	cmd.Flags().BoolVar(&force, "force", false, "Re-download and install even if already on the latest version")
	cmd.Flags().StringVar(&proxyOverride, "proxy", "", "Explicit proxy URL override (e.g. socks5h://host:port or http://host:port)")
	cmd.Flags().StringVar(&masterKeyPath, "master-key", "", "Path to master.key for reading encrypted Hub proxy credentials")
	return cmd
}
