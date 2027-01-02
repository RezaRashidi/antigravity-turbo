package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/enterprise"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/gateway"
	"github.com/spf13/cobra"
)

func newEnterpriseCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:   "enterprise",
		Short: "Manage Antigravity Enterprise Hub server and client login",
	}
	cmd.PersistentFlags().StringVar(&dataDir, "data-dir", "", "Override Enterprise Hub data directory (default ~/.config/antigravity-enterprise)")

	// setup
	var adminUser, adminPass, orgName, bindIP, publicURL, tlsCert, tlsKey string
	var port int
	var allowLANHTTP, no2FA, adminPassStdin bool
	setupCmd := &cobra.Command{
		Use:   "setup",
		Short: "Initialize Enterprise Hub admin credentials, mandatory TOTP 2FA, and config",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()

			if adminPassStdin {
				rawB, rErr := io.ReadAll(io.LimitReader(os.Stdin, 4096))
				if rErr != nil {
					return rErr
				}
				adminPass = strings.TrimRight(string(rawB), "\r\n")
			} else if strings.TrimSpace(adminPass) == "" {
				if envP := strings.TrimSpace(os.Getenv("AGY_ENTERPRISE_ADMIN_PASSWORD")); envP != "" {
					adminPass = envP
				}
			}

			if strings.TrimSpace(adminPass) == "" {
				rnd, err := enterprise.GenerateRandomHex(12) // 24 hex chars
				if err != nil {
					return err
				}
				adminPass = "Agy-" + rnd
				fmt.Printf("Generated one-time admin password (save securely!): %s\n", adminPass)
			}
			sec, uri, recCodes, err := hub.SetupAdmin(ctx, adminUser, adminPass, orgName)
			if err != nil {
				return err
			}
			cfg := hub.GetConfig()
			if strings.TrimSpace(bindIP) != "" {
				cfg.BindIP = strings.TrimSpace(bindIP)
			}
			if port > 0 {
				cfg.Port = port
			}
			if strings.TrimSpace(publicURL) != "" {
				cfg.PublicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
			}
			if strings.TrimSpace(tlsCert) != "" {
				cfg.TLSCertFile = strings.TrimSpace(tlsCert)
			}
			if strings.TrimSpace(tlsKey) != "" {
				cfg.TLSKeyFile = strings.TrimSpace(tlsKey)
			}
			cfg.AllowInsecureHTTPLAN = allowLANHTTP
			if err := hub.SaveConfig(ctx, cfg); err != nil {
				return err
			}
			hub.AutoSeedDiscoveredOAuthCreds(ctx)
			if no2FA {
				if err := hub.DisableAdmin2FA(ctx, cfg.AdminUsername, "local-cli"); err != nil {
					return err
				}
				fmt.Printf("Admin initialized: %s (Org: %s) [2FA disabled — enable anytime in Admin -> Security]\n", cfg.AdminUsername, cfg.OrgName)
				return nil
			}
			fmt.Printf("Admin initialized: %s (Org: %s)\n", cfg.AdminUsername, cfg.OrgName)
			fmt.Printf("TOTP Secret (add to authenticator app): %s\n", sec)
			fmt.Printf("TOTP URI: %s\n", uri)
			fmt.Println("Recovery Codes (one-time, save offline):")
			for _, rc := range recCodes {
				fmt.Println("  " + rc)
			}
			return nil
		},
	}
	setupCmd.Flags().StringVar(&adminUser, "admin-user", "admin", "Admin username")
	setupCmd.Flags().StringVar(&adminPass, "admin-password", "", "Admin password (min 16 chars; random 28-char password generated if omitted)")
	setupCmd.Flags().StringVar(&orgName, "org", "Antigravity Enterprise", "Organization display name")
	setupCmd.Flags().StringVar(&bindIP, "bind", enterprise.DefaultBindIP, "Listener bind IP (default 127.0.0.1)")
	setupCmd.Flags().IntVar(&port, "port", enterprise.DefaultPort, "Listener port (default 42000)")
	setupCmd.Flags().StringVar(&publicURL, "public-url", "", "Public HTTPS URL (e.g. https://hub.example.org)")
	setupCmd.Flags().StringVar(&tlsCert, "tls-cert", "", "Path to TLS certificate PEM file")
	setupCmd.Flags().StringVar(&tlsKey, "tls-key", "", "Path to TLS private key PEM file")
	setupCmd.Flags().BoolVar(&allowLANHTTP, "allow-lan-http", false, "Allow plain HTTP strictly on RFC1918 LAN IPs (rejects public IPs)")
	setupCmd.Flags().BoolVar(&no2FA, "no-2fa", false, "Disable Admin 2FA on initial setup (can be enabled later in Admin UI)")
	setupCmd.Flags().BoolVar(&adminPassStdin, "password-stdin", false, "Read admin password from stdin instead of CLI flag")

	// serve (uses strictly isolated enterprise_upstream_accounts inside enterprise.db)
	var serveWorker, serveNoSupervisor bool
	serveCmd := &cobra.Command{
		Use:   "serve",
		Short: "Run Antigravity Enterprise Hub server with zero-downtime reload supervision and graceful shutdown",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if serveWorker || enterprise.IsSupervisedWorker() {
				return enterprise.RunSupervisedWorker(ctx, enterprise.HubOptions{DataDir: dataDir})
			}
			if !serveNoSupervisor {
				return enterprise.RunSupervisor(ctx, enterprise.SupervisorOptions{DataDir: dataDir})
			}
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{
				DataDir: dataDir,
			})
			if err != nil {
				return err
			}
			if err := hub.Start(ctx); err != nil {
				_ = hub.Shutdown(context.Background())
				return err
			}
			cfg := hub.GetConfig()
			fmt.Printf("Antigravity Enterprise Hub listening on %s:%d (admin=%s/enterprise/admin portal=%s/enterprise/me)\n",
				cfg.BindIP, cfg.Port, cfg.PublicURL, cfg.PublicURL)
			waitCh := make(chan error, 1)
			go func() { waitCh <- hub.Wait() }()
			select {
			case <-ctx.Done():
				shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				return hub.Shutdown(shutCtx)
			case srvErr := <-waitCh:
				shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				_ = hub.Shutdown(shutCtx)
				return srvErr
			}
		},
	}
	serveCmd.Flags().BoolVar(&serveWorker, "worker", false, "Internal supervised worker mode")
	_ = serveCmd.Flags().MarkHidden("worker")
	serveCmd.Flags().BoolVar(&serveNoSupervisor, "no-supervisor", false, "Run directly without the zero-downtime reload supervisor")

	// status
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Print Enterprise Hub config, user count, and audit chain status",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir, ReadOnlyCLI: true})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			cfg := hub.GetConfig()
			users, _ := hub.Store().ListUsers(ctx)
			cnt, broken, vErr := hub.Audit().VerifyAuditChain(ctx)
			printJSON(map[string]any{
				"enabled":           cfg.Enabled,
				"org_name":          cfg.OrgName,
				"bind":              fmt.Sprintf("%s:%d", cfg.BindIP, cfg.Port),
				"public_url":        cfg.PublicURL,
				"admin_totp":        cfg.AdminTOTPEnabled,
				"users_count":       len(users),
				"audit_verified":    vErr == nil,
				"audit_entries":     cnt,
				"audit_broken_id":   broken,
				"upstream_accounts": cfg.UpstreamAccounts,
			})
			return nil
		},
	}

	// nginx & systemd templates
	nginxCmd := &cobra.Command{
		Use:   "nginx",
		Short: "Print hardened Nginx TLS reverse proxy config for Enterprise Hub",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir, ReadOnlyCLI: true})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			fmt.Print(enterprise.RenderNginxConfig(hub.GetConfig()))
			return nil
		},
	}
	systemdCmd := &cobra.Command{
		Use:   "systemd",
		Short: "Print hardened unprivileged Linux systemd unit for Enterprise Hub",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg := enterprise.DefaultConfig()
			if hub, err := enterprise.NewHub(context.Background(), enterprise.HubOptions{DataDir: dataDir, ReadOnlyCLI: true}); err == nil {
				cfg = hub.GetConfig()
				_ = hub.Shutdown(context.Background())
			}
			fmt.Print(enterprise.RenderSystemdUnit(cfg))
			return nil
		},
	}

	// audit verify
	auditCmd := &cobra.Command{Use: "audit", Short: "Audit chain operations"}
	auditCmd.AddCommand(&cobra.Command{
		Use:   "verify",
		Short: "Verify tamper-evident enterprise_audit_log hash chain",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir, ReadOnlyCLI: true})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			cnt, brokenID, err := hub.Audit().VerifyAuditChain(ctx)
			if err != nil {
				return fmt.Errorf("audit chain broken at id=%d after %d entries: %w", brokenID, cnt, err)
			}
			fmt.Printf("OK: %d audit log entries verified intact.\n", cnt)
			return nil
		},
	})

	// rotate-key
	var rotateApply bool
	rotateCmd := &cobra.Command{
		Use:   "rotate-key",
		Short: "Generate a new 32-byte Master Key hex value, or rotate & re-encrypt secrets offline with --apply",
		RunE: func(_ *cobra.Command, _ []string) error {
			k, err := enterprise.GenerateRandomHex(32)
			if err != nil {
				return err
			}
			keyBytes, err := hex.DecodeString(k)
			if err != nil {
				return err
			}
			if !rotateApply {
				fmt.Println(k)
				return nil
			}
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			ver, count, err := hub.RotateMasterKey(ctx, keyBytes)
			if err != nil {
				return err
			}
			fmt.Printf("OK: rotated master key to v%d and re-encrypted %d secret column(s).\n", ver, count)
			return nil
		},
	}
	rotateCmd.Flags().BoolVar(&rotateApply, "apply", false, "Install the new master key version and atomically re-encrypt all DB secrets offline")

	// user management subcommands
	userCmd := &cobra.Command{Use: "user", Short: "Manage enterprise users"}
	var uName, uDisp, uPass string
	var uToken, uPassStdin bool
	userCreate := &cobra.Command{
		Use:   "create",
		Short: "Create an enterprise user",
		RunE: func(_ *cobra.Command, _ []string) error {
			if uPassStdin {
				rawB, rErr := io.ReadAll(io.LimitReader(os.Stdin, 4096))
				if rErr != nil {
					return rErr
				}
				uPass = strings.TrimRight(string(rawB), "\r\n")
			} else if strings.TrimSpace(uPass) == "" {
				if envP := strings.TrimSpace(os.Getenv("AGY_ENTERPRISE_USER_PASSWORD")); envP != "" {
					uPass = envP
				}
			}
			if strings.TrimSpace(uPass) == "" {
				return fmt.Errorf("password is required (use --password, --password-stdin, or AGY_ENTERPRISE_USER_PASSWORD)")
			}
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			u, err := hub.Store().CreateUser(ctx, enterprise.CreateUserInput{
				Username: uName, DisplayName: uDisp, Password: uPass, UseBaseline: true,
			})
			if err != nil {
				return err
			}
			out := map[string]any{"user": u}
			if uToken {
				raw, tok, tErr := hub.Tokens().IssueToken(ctx, u.ID, "cli-initial", "cli", hub.GetConfig().Baseline.DefaultTokenTTLDays)
				if tErr == nil {
					out["initial_token"] = raw
					out["token_meta"] = tok
				}
			}
			printJSON(out)
			return nil
		},
	}
	userCreate.Flags().StringVar(&uName, "username", "", "Username (a-z0-9._-)")
	userCreate.Flags().StringVar(&uDisp, "name", "", "Display name")
	userCreate.Flags().StringVar(&uPass, "password", "", "Password (min 12 chars)")
	userCreate.Flags().BoolVar(&uToken, "issue-token", true, "Issue an initial bearer token")
	userCreate.Flags().BoolVar(&uPassStdin, "password-stdin", false, "Read user password from stdin instead of CLI flag")
	_ = userCreate.MarkFlagRequired("username")
	userCmd.AddCommand(userCreate)

	// token subcommand
	tokenCmd := &cobra.Command{Use: "token", Short: "Manage enterprise API tokens"}
	var tokUser, tokLabel string
	tokenIssue := &cobra.Command{
		Use:   "issue",
		Short: "Issue a new agy_ent_ API token for a username",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			u, err := hub.Store().GetUserByUsername(ctx, tokUser)
			if err != nil {
				return err
			}
			raw, tok, err := hub.Tokens().IssueToken(ctx, u.ID, tokLabel, "cli", hub.GetConfig().Baseline.DefaultTokenTTLDays)
			if err != nil {
				return err
			}
			printJSON(map[string]any{"raw_token": raw, "token": tok})
			return nil
		},
	}
	tokenIssue.Flags().StringVar(&tokUser, "username", "", "Target username")
	tokenIssue.Flags().StringVar(&tokLabel, "label", "cli", "Token label")
	_ = tokenIssue.MarkFlagRequired("username")
	tokenCmd.AddCommand(tokenIssue)

	// client login
	var lLink, lURL, lUser, lPass, lTOTP, lTok, lPin string
	var lLAN, lNoActivate bool
	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Connect this Antigravity client to an Enterprise Hub server",
		RunE: func(_ *cobra.Command, _ []string) error {
			if strings.TrimSpace(lLink) == "" && strings.TrimSpace(lURL) == "" {
				return fmt.Errorf("either --connect-link or --url is required")
			}
			acc, err := accounts.EnterpriseClientLogin(context.Background(), accounts.EnterpriseLoginRequest{
				ConnectLink:  lLink,
				ServerURL:    lURL,
				Username:     lUser,
				Password:     lPass,
				TOTPCode:     lTOTP,
				Token:        lTok,
				TLSPinSHA256: lPin,
				AllowLANHTTP: lLAN,
			})
			if err != nil {
				return err
			}
			if !lNoActivate && acc != nil && acc.Email != "" {
				_ = accounts.SetActiveTarget(acc.Email, "both")
				accounts.InvalidateCache()
				_, _ = accounts.EnsureSmartOnboardingBridge()
			}
			_ = gateway.EnsureLoopbackCAFiles()
			printJSON(map[string]any{"ok": true, "account": acc, "activated": !lNoActivate})
			return nil
		},
	}
	loginCmd.Flags().StringVar(&lLink, "connect-link", "", "One-click agy-ent://... invite link from Enterprise Hub Admin")
	loginCmd.Flags().StringVar(&lURL, "url", "", "Enterprise Hub HTTPS URL")
	loginCmd.Flags().StringVar(&lUser, "username", "", "Username")
	loginCmd.Flags().StringVar(&lPass, "password", "", "Password")
	loginCmd.Flags().StringVar(&lTOTP, "totp", "", "2FA TOTP code (if enabled)")
	loginCmd.Flags().StringVar(&lTok, "token", "", "Direct agy_ent_ bearer token")
	loginCmd.Flags().StringVar(&lPin, "tls-pin", "", "Optional LAN SPKI SHA-256 certificate pin")
	loginCmd.Flags().BoolVar(&lLAN, "allow-lan-http", false, "Allow plain HTTP strictly on RFC1918 LAN")
	loginCmd.Flags().BoolVar(&lNoActivate, "no-activate", false, "Do not set this Enterprise account as the active default")

	// admin subcommand (disable-2fa)
	adminCmd := &cobra.Command{Use: "admin", Short: "Admin security maintenance"}
	adminCmd.AddCommand(&cobra.Command{
		Use:   "disable-2fa",
		Short: "Disable TOTP 2FA on the admin account",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: dataDir})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()
			if err := hub.DisableAdmin2FA(ctx, "local-cli", "local-cli"); err != nil {
				return err
			}
			fmt.Println("OK: Admin TOTP 2FA disabled.")
			return nil
		},
	})

	// one-click connect (works before first Antigravity launch on Linux & Windows)
	var cPin string
	var cLAN, cNoActivate bool
	connectCmd := &cobra.Command{
		Use:   "connect <agy-ent://...>",
		Short: "Connect Antigravity to Enterprise Hub via a 24h invite link (works on fresh install before onboarding)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			acc, err := accounts.EnterpriseClientLogin(context.Background(), accounts.EnterpriseLoginRequest{
				ConnectLink:  strings.TrimSpace(args[0]),
				TLSPinSHA256: cPin,
				AllowLANHTTP: cLAN,
			})
			if err != nil {
				return err
			}
			if !cNoActivate && acc != nil && acc.Email != "" {
				_ = accounts.SetActiveTarget(acc.Email, "both")
				accounts.InvalidateCache()
				_, _ = accounts.EnsureSmartOnboardingBridge()
			}
			_ = gateway.EnsureLoopbackCAFiles()
			printJSON(map[string]any{"ok": true, "account": acc, "activated": !cNoActivate})
			return nil
		},
	}
	connectCmd.Flags().StringVar(&cPin, "tls-pin", "", "Optional LAN SPKI SHA-256 certificate pin")
	connectCmd.Flags().BoolVar(&cLAN, "allow-lan-http", false, "Allow plain HTTP strictly on RFC1918 LAN")
	connectCmd.Flags().BoolVar(&cNoActivate, "no-activate", false, "Do not set this Enterprise account as the active default")

	cmd.AddCommand(setupCmd, serveCmd, newEnterpriseUpdateCmd(&dataDir), newEnterpriseOAuthConfigCmd(&dataDir), statusCmd, nginxCmd, systemdCmd, auditCmd, rotateCmd, adminCmd, userCmd, tokenCmd, loginCmd, connectCmd)
	return cmd
}
