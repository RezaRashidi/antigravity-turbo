package gateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func (d *DaemonServer) googleRefreshHTTPClient() *http.Client {
	return d.googleRefreshHTTPClientFor("")
}

func (d *DaemonServer) googleRefreshHTTPClientFor(accountKey string) *http.Client {
	if hc, ok := d.upstreamHTTPClientForAccount("https://oauth2.googleapis.com", accountKey, false, false).(*http.Client); ok && hc != nil {
		return hc
	}
	return nil
}

func (d *DaemonServer) writeGoogleControlNonSSEResponse(w http.ResponseWriter, reqPath string, cand *accounts.RawAccountRecord, resp *http.Response, dec io.Reader, disableHTTP2 bool) (handled, retry bool, err error) {
	if isLoadCodeAssistRPC(reqPath) {
		lcaRaw, rErr := io.ReadAll(io.LimitReader(dec, 1<<20))
		if rErr != nil {
			if !disableHTTP2 && isTransientHTTP2Err(rErr) {
				return false, true, nil
			}
			return false, false, rErr
		}
		if recBody, ok := recoverNativeLoadCodeAssistJSONWithMeta(lcaRaw, cand, resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Encoding")); ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(recBody)
			return true, false, nil
		}
		for k, vals := range resp.Header {
			if !strings.EqualFold(k, "Content-Encoding") && !strings.EqualFold(k, "Content-Length") && !strings.EqualFold(k, "Transfer-Encoding") {
				w.Header()[k] = vals
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(lcaRaw)
		return true, false, nil
	}
	expRaw, rErr := io.ReadAll(io.LimitReader(dec, 4<<20))
	if rErr != nil {
		if !disableHTTP2 && isTransientHTTP2Err(rErr) {
			return false, true, nil
		}
		return false, false, rErr
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(injectExperimentsOverrides(expRaw, reqPath))
	return true, false, nil
}

func isRetryableNetworkErr(reqCtx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if reqCtx != nil && reqCtx.Err() != nil {
		return false
	}
	if isTransientHTTP2Err(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && (ne.Timeout() || ne.Temporary()) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "i/o timeout") ||
		strings.Contains(low, "tls handshake") ||
		strings.Contains(low, "socks") ||
		strings.Contains(low, "proxyconnect") ||
		strings.Contains(low, "wsarecv") ||
		strings.Contains(low, "wsasend") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "no route to host") ||
		strings.Contains(low, "host is unreachable") ||
		strings.Contains(low, "network is unreachable") ||
		strings.Contains(low, "no such host")
}

func maxNetworkRetries(resilient bool) int {
	if resilient {
		return 3
	}
	return 2
}

func effectiveMaxNetworkRetries() int {
	res, tun := readCachedNetworkTuning()
	if tun.MaxRetries > 0 {
		return tun.MaxRetries
	}
	return maxNetworkRetries(res)
}

func effectiveSSEKeepalive() time.Duration {
	_, tun := readCachedNetworkTuning()
	if tun.SSEKeepaliveSec >= 5 && tun.SSEKeepaliveSec <= 45 {
		return time.Duration(tun.SSEKeepaliveSec) * time.Second
	}
	return 18 * time.Second
}

func networkRetryDelay(attempt int, resilient bool) time.Duration {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return 0
	}
	if resilient {
		switch attempt {
		case 0:
			return 1000 * time.Millisecond
		case 1:
			return 2500 * time.Millisecond
		default:
			return 5000 * time.Millisecond
		}
	}
	switch attempt {
	case 0:
		return 600 * time.Millisecond
	default:
		return 1500 * time.Millisecond
	}
}

func waitNetworkRetry(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx == nil || ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// startSSEKeepalive emits standard SSE comment heartbeats (: keepalive\n\n) during long thinking or
// choppy-network pauses so language_server never aborts its loopback read prematurely.
func startSSEKeepalive(ctx context.Context, w http.ResponseWriter, fl http.Flusher, writeMu *sync.Mutex, wroteHeaders *bool, lastWriteUnixMs *atomic.Int64, interval time.Duration) func() {
	if interval <= 0 || os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return func() {}
	}
	stopCh := make(chan struct{})
	var once sync.Once
	go func() {
		tk := time.NewTicker(interval)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-tk.C:
				if last := lastWriteUnixMs.Load(); last > 0 && time.Since(time.UnixMilli(last)) < interval-time.Second {
					continue
				}
				writeMu.Lock()
				if *wroteHeaders {
					if _, err := w.Write([]byte(": keepalive\n\n")); err == nil {
						if fl != nil {
							fl.Flush()
						}
						lastWriteUnixMs.Store(time.Now().UnixMilli())
					}
				}
				writeMu.Unlock()
			}
		}
	}()
	return func() { once.Do(func() { close(stopCh) }) }
}
