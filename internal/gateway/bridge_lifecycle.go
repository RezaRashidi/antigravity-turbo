package gateway

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func (d *DaemonServer) registerBridgeLifecycleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/multi-account/ensure-onboarding-bypass", d.handleEnsureOnboardingBypass)
}

func (d *DaemonServer) handleEnsureOnboardingBypass(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	activated, err := accounts.EnsureSmartOnboardingBridge()
	if err != nil {
		writeJSONDaemon(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if activated {
		d.notifyOnboardingBridgeActivated("api_ensure_bypass")
	}
	snap := d.accountsLoad()
	writeJSONDaemon(w, http.StatusOK, map[string]any{
		"ok":            true,
		"activated":     activated,
		"bridgeActive":  accounts.IsEnterpriseBridgeTokenActive(),
		"accountsCount": len(snap.Accounts),
	})
}

func (d *DaemonServer) notifyOnboardingBridgeActivated(reason string) {
	accounts.InvalidateCache()
	d.EmitUIEvent(UIEvent{Type: "accounts_updated", Reason: reason})
	d.EmitUIEvent(UIEvent{Type: "ls_restart_requested", Reason: reason})
	d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "bridge"})
	_ = d.refreshLSModelsAsync()
}

// startBridgeJanitor periodically heals native null-token tombstones written mid-session
// by language_server whenever >= 1 account/provider is configured in Turbo.
func (d *DaemonServer) startBridgeJanitor(ctx context.Context) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if activated, err := accounts.EnsureSmartOnboardingBridge(); err == nil && activated {
				d.notifyOnboardingBridgeActivated("bridge_janitor_heal")
			}
		}
	}
}
