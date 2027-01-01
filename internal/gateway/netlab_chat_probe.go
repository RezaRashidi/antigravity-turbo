package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const chatProbePayloadBytes = 12 * 1024

func buildChatProbePayload() []byte {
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

// runChatShapedProbe sends a realistic 12 KB JSON POST payload (0 quota) to catch TUN MTU/MSS blackholes
// and DPI/HTTP2 upload stalls, plus an optional opt-in live streaming AI turn when IncludeLiveAIChat is true.
func (d *DaemonServer) runChatShapedProbe(ctx context.Context, targetURL, proxyURL string, timeout time.Duration, allowLoopback, insecureTLS bool, req NetLabBenchRequest, getSucceeded int) NetLabChatProbeSummary {
	out := NetLabChatProbeSummary{
		Tested:          true,
		LiveAIRequested: req.IncludeLiveAIChat,
	}

	postURL := targetURL
	if strings.Contains(strings.ToLower(targetURL), "googleapis.com") && (strings.HasSuffix(targetURL, "/") || !strings.Contains(targetURL, "v1internal")) {
		postURL = strings.TrimRight(targetURL, "/") + "/v1internal:countTokens"
	}
	payload := buildChatProbePayload()
	out.PostBytes = len(payload)

	cli, cleanup, err := newIsolatedNetLabClient(proxyURL, timeout, allowLoopback, insecureTLS, false, "netlab-chat-post")
	if err != nil {
		out.PostError = trimErrMsg(err.Error(), 120)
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
		out.PostError = trimErrMsg(doErr.Error(), 120)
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
			// 200/400/401/404 confirms the full 12 KB TLS+HTTP/2 upload reached Google cleanly.
			out.PostOK = true
		}
	}

	if req.IncludeLiveAIChat {
		d.runLiveAIChatStreamProbe(ctx, &out)
	}
	return out
}

type ttftCaptureWriter struct {
	header      http.Header
	code        int
	started     time.Time
	firstByteMs int
	chunks      int
	buf         bytes.Buffer
}

func (w *ttftCaptureWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *ttftCaptureWriter) WriteHeader(statusCode int) {
	if w.code == 0 {
		w.code = statusCode
	}
}

func (w *ttftCaptureWriter) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	if len(p) > 0 {
		if w.firstByteMs == 0 && bytes.Contains(p, []byte("data:")) {
			w.firstByteMs = max(1, int(time.Since(w.started).Milliseconds()))
		}
		w.chunks += bytes.Count(p, []byte("data:"))
		if w.buf.Len() < 32*1024 {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func (w *ttftCaptureWriter) Flush() {}

func (d *DaemonServer) runLiveAIChatStreamProbe(ctx context.Context, out *NetLabChatProbeSummary) {
	const probeModel = "gemini-2.5-flash"
	out.LiveAIModel = probeModel

	bodyObj := map[string]any{
		"model": probeModel,
		"request": map[string]any{
			"contents": []any{
				map[string]any{
					"role":  "user",
					"parts": []any{map[string]any{"text": "Reply with only OK."}},
				},
			},
			"generationConfig": map[string]any{
				"maxOutputTokens": 24,
				"temperature":     0,
			},
		},
	}
	raw, _ := json.Marshal(bodyObj)

	lCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(lCtx, http.MethodPost, "http://127.0.0.1:41999/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(raw))
	if err != nil {
		out.LiveAIError = trimErrMsg(err.Error(), 120)
		return
	}
	req.Host = "127.0.0.1:41999"
	req.Header.Set("Content-Type", "application/json")

	cw := &ttftCaptureWriter{started: time.Now()}
	d.Handler().ServeHTTP(cw, req)
	durMs := max(1, int(time.Since(cw.started).Milliseconds()))
	out.LiveAIDurationMs = durMs

	if cw.code != http.StatusOK {
		msg := strings.TrimSpace(cw.buf.String())
		if cw.code == http.StatusUnauthorized || strings.Contains(strings.ToLower(msg), "no account") {
			out.LiveAIError = "No active signed-in Google account available"
		} else if cw.code == http.StatusForbidden {
			out.GeoBlocked = true
			out.LiveAIError = "HTTP 403 Geo-Blocked during live AI stream"
		} else {
			out.LiveAIError = trimErrMsg(fmt.Sprintf("HTTP %d: %s", cw.code, msg), 120)
		}
		return
	}
	out.LiveAIChunks = cw.chunks
	if cw.firstByteMs > 0 {
		out.LiveAITTFTMs = cw.firstByteMs
	} else {
		out.LiveAITTFTMs = durMs
	}
	if cw.chunks > 0 || cw.buf.Len() > 0 {
		out.LiveAICompleted = true
		estTokens := max(4, cw.chunks*4)
		streamSec := float64(max(50, durMs-out.LiveAITTFTMs)) / 1000.0
		out.LiveAITokPerSec = math.Round((float64(estTokens)/streamSec)*10) / 10
	} else {
		out.LiveAIError = "Empty SSE stream received from router"
	}
}
