package netlab

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const chatProbePayloadBytes = 12 * 1024

// BuildChatProbePayload constructs a realistic 12 KB JSON payload to test MTU/DPI/H2 upload health.
func BuildChatProbePayload() []byte {
	const header = `{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"`
	const footer = `"}]}]}}`
	padLen := chatProbePayloadBytes - len(header) - len(footer)
	if padLen < 1024 {
		padLen = 1024
	}
	var b bytes.Buffer
	b.Grow(chatProbePayloadBytes + 16)
	b.WriteString(header)
	unit := "network-mtu-and-http2-window-probe-segment "
	for b.Len() < len(header)+padLen {
		rem := len(header) + padLen - b.Len()
		if rem >= len(unit) {
			b.WriteString(unit)
		} else {
			b.WriteString(unit[:rem])
		}
	}
	b.WriteString(footer)
	return b.Bytes()
}

// RunChatShapedProbe sends a realistic 12 KB JSON POST payload (0 quota) to detect TUN MTU/MSS
// blackholes and DPI POST stalls, plus an optional live AI stream callback when requested.
func RunChatShapedProbe(ctx context.Context, targetURL, proxyURL string, timeout time.Duration, allowLoopback, insecureTLS bool, req BenchRequest, getSucceeded int, liveAIFn func(context.Context, *ChatProbeSummary)) ChatProbeSummary {
	out := ChatProbeSummary{
		Tested:          true,
		LiveAIRequested: req.IncludeLiveAIChat,
	}

	postURL := targetURL
	if strings.Contains(strings.ToLower(targetURL), "googleapis.com") && (strings.HasSuffix(targetURL, "/") || !strings.Contains(targetURL, "v1internal")) {
		postURL = strings.TrimRight(targetURL, "/") + "/v1internal:countTokens"
	}
	payload := BuildChatProbePayload()
	out.PostBytes = len(payload)

	cli, cleanup, err := NewIsolatedClient(proxyURL, timeout, allowLoopback, insecureTLS, false, "netlab-chat-post")
	if err != nil {
		out.PostError = TrimErrMsg(err.Error(), 120)
		return out
	}
	defer cleanup()

	pCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	hReq, _ := http.NewRequestWithContext(pCtx, http.MethodPost, postURL, bytes.NewReader(payload))
	hReq.Header.Set("Content-Type", "application/json")
	hReq.Header.Set("Cache-Control", "no-cache")
	started := time.Now()
	resp, doErr := cli.Do(hReq)
	out.PostUploadMs = int(time.Since(started).Milliseconds())
	if doErr != nil {
		out.PostError = TrimErrMsg(doErr.Error(), 120)
		if getSucceeded > 0 {
			out.MTUSuspected = true
		}
	} else {
		out.PostStatus = resp.StatusCode
		out.PostProto = resp.Proto
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusForbidden:
			out.GeoBlocked = true
			out.PostError = "HTTP 403 Geo-Blocked by Google"
		case resp.StatusCode == http.StatusProxyAuthRequired || resp.StatusCode >= 500:
			out.PostError = fmt.Sprintf("HTTP %d proxy/upstream error", resp.StatusCode)
		default:
			out.PostOK = true
		}
	}

	if req.IncludeLiveAIChat {
		if liveAIFn != nil {
			liveAIFn(ctx, &out)
		} else {
			out.LiveAIError = "Live AI stream probe unavailable"
		}
	}
	return out
}

// TTFTCaptureWriter is an in-memory http.ResponseWriter that measures SSE TTFT and chunk count.
type TTFTCaptureWriter struct {
	header      http.Header
	Code        int
	Started     time.Time
	FirstByteMs int
	Chunks      int
	Buf         bytes.Buffer
}

// Header returns the captured response header map.
func (w *TTFTCaptureWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

// WriteHeader records the first HTTP status code written.
func (w *TTFTCaptureWriter) WriteHeader(statusCode int) {
	if w.Code == 0 {
		w.Code = statusCode
	}
}

// Write captures SSE chunk timing and bounded diagnostic text.
func (w *TTFTCaptureWriter) Write(p []byte) (int, error) {
	if w.Code == 0 {
		w.Code = http.StatusOK
	}
	if len(p) > 0 {
		if w.FirstByteMs == 0 && bytes.Contains(p, []byte("data:")) {
			w.FirstByteMs = max(1, int(time.Since(w.Started).Milliseconds()))
		}
		w.Chunks += bytes.Count(p, []byte("data:"))
		if w.Buf.Len() < 32*1024 {
			w.Buf.Write(p)
		}
	}
	return len(p), nil
}

// Flush satisfies http.Flusher for streaming handlers.
func (w *TTFTCaptureWriter) Flush() {}
