package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

type clientReqCtxKey struct{}

func withClientRequestCtx(ctx, clientCtx context.Context) context.Context {
	return context.WithValue(ctx, clientReqCtxKey{}, clientCtx)
}

func clientRequestCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	if c, ok := ctx.Value(clientReqCtxKey{}).(context.Context); ok {
		return c
	}
	return nil
}

// isClientCanceled distinguishes user/client request cancellation from internal Stall Watchdog aborts.
func isClientCanceled(ctx context.Context, err error, wd *StreamWatchdog) bool {
	if wd != nil && wd.Reason() != "" {
		return false
	}
	if cCtx := clientRequestCtx(ctx); cCtx != nil && cCtx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) && ctx != nil && ctx.Err() != nil
}

func isAiCodeRPC(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, ":fetchConfig") || strings.Contains(p, "/FetchConfig") ||
		strings.Contains(p, ":fetchDefaultConfig") ||
		strings.Contains(p, ":fetchLicenses") || strings.HasPrefix(p, "/v1alpha")
}

func isCloudCodeGenRPC(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, "streamGenerateContent") ||
		strings.Contains(p, "generateContent") ||
		strings.Contains(p, "streamGenerateChat") ||
		strings.Contains(p, "generateChat") ||
		strings.Contains(p, "generateCode") ||
		strings.Contains(p, "transformCode") ||
		strings.Contains(p, "internalAtomicAgenticChat") ||
		strings.Contains(p, "completeCode") ||
		strings.Contains(p, "tabChat")
}

// isNetworkTransportFailoverBlocker reports whether err is a transport/network/DNS/VPN failure
// rather than an account-specific HTTP response. All accounts share the same internet/VPN route,
// so failing over to another account cannot fix a network outage and would wrongly rebind chats.
func isNetworkTransportFailoverBlocker(err error) bool {
	if err == nil {
		return false
	}
	var upErr *UpstreamHTTPError
	if errors.As(err, &upErr) {
		return false
	}
	if isRetryableNetworkErr(nil, err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

func shouldRebindAfterFailover(primaryErr error) bool {
	if errors.Is(primaryErr, context.Canceled) || errors.Is(primaryErr, context.DeadlineExceeded) || isNetworkTransportFailoverBlocker(primaryErr) {
		return false
	}
	var upErr *UpstreamHTTPError
	if errors.As(primaryErr, &upErr) && (upErr.Decision.StatusCode >= 500 || upErr.Decision.StatusCode == http.StatusRequestTimeout) {
		return false
	}
	return true
}

// shouldRebindTierSafe keeps Paid chats anchored to Paid accounts on transient failovers to Free accounts.
func shouldRebindTierSafe(primaryErr error, fromTierRank, toTierRank int) bool {
	if !shouldRebindAfterFailover(primaryErr) {
		return false
	}
	if fromTierRank >= 2 && toTierRank < 2 {
		return false
	}
	return true
}

func inferAccountTierRank(rec *accounts.RawAccountRecord) int {
	if rec == nil || rec.RawDoc == nil {
		return 1
	}
	t1, _ := rec.RawDoc["tier_id"].(string)
	t2, _ := rec.RawDoc["tier_type"].(string)
	t3, _ := rec.RawDoc["tier"].(string)
	combo := strings.ToLower(t1 + " " + t2 + " " + t3)
	switch {
	case strings.Contains(combo, "ultra"):
		return 3
	case strings.Contains(combo, "pro") || strings.Contains(combo, "plus") || strings.Contains(combo, "paid"):
		return 2
	case strings.Contains(combo, "free") || strings.Contains(combo, "starter"):
		return 0
	default:
		return 1
	}
}

func shouldRetryTransient5xx(status int) bool {
	return status == http.StatusServiceUnavailable || status == http.StatusBadGateway || status == http.StatusGatewayTimeout
}

func waitTransientBackoff(ctx context.Context, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
