package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/enterprise"
	"github.com/spf13/cobra"
)

func newEnterpriseOAuthConfigCmd(dataDir *string) *cobra.Command {
	var clientID, clientSecret, fromFile string
	var secretStdin, clearFlag, statusOnly bool

	cmd := &cobra.Command{
		Use:   "oauth-config",
		Short: "Configure or inspect encrypted Google OAuth client credentials for headless Enterprise Hub",
		RunE: func(_ *cobra.Command, _ []string) error {
			ctx := context.Background()
			hub, err := enterprise.NewHub(ctx, enterprise.HubOptions{DataDir: *dataDir})
			if err != nil {
				return err
			}
			defer func() { _ = hub.Shutdown(context.Background()) }()

			if statusOnly || (!clearFlag && fromFile == "" && clientID == "" && !secretStdin) {
				st := hub.UpstreamOAuthStatus(ctx)
				printJSON(map[string]any{"ok": true, "oauth_status": st})
				return nil
			}
			var rawJSON string
			if strings.TrimSpace(fromFile) != "" {
				b, rErr := os.ReadFile(strings.TrimSpace(fromFile))
				if rErr != nil {
					return fmt.Errorf("read oauth credentials file: %w", rErr)
				}
				rawJSON = string(b)
			} else if secretStdin {
				b, rErr := io.ReadAll(io.LimitReader(os.Stdin, 4096))
				if rErr != nil {
					return rErr
				}
				clientSecret = strings.TrimRight(string(b), "\r\n")
			}
			st, err := hub.ConfigureOAuthCredentials(ctx, clientID, clientSecret, rawJSON, clearFlag)
			if err != nil {
				return err
			}
			printJSON(map[string]any{"ok": true, "oauth_status": st})
			return nil
		},
	}
	cmd.Flags().StringVar(&fromFile, "from-file", "", "Import client_id & client_secret from oauth_credentials.json")
	cmd.Flags().StringVar(&clientID, "client-id", "", "Google OAuth client_id")
	cmd.Flags().StringVar(&clientSecret, "client-secret", "", "Google OAuth client_secret (prefer --from-file or --client-secret-stdin)")
	cmd.Flags().BoolVar(&secretStdin, "client-secret-stdin", false, "Read Google OAuth client_secret from stdin")
	cmd.Flags().BoolVar(&clearFlag, "clear", false, "Clear stored DB Google OAuth client credentials")
	cmd.Flags().BoolVar(&statusOnly, "status", false, "Print current OAuth credential discovery status")
	return cmd
}
