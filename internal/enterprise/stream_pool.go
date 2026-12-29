package enterprise

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

const (
	sseBufSize     = 32 * 1024
	maxSSELineCap  = 2 * 1024 * 1024 // 2 MiB cap for assembling >32 KiB SSE lines containing usageMetadata
	tailWindowSize = 8 * 1024
)

var (
	usageMetadataMarker = []byte("usageMetadata")
	claudeUsageMarker   = []byte(`"usage"`)
	claudeCacheReadMark = []byte("cache_read_input_tokens")
	claudeCacheCreMark  = []byte("cache_creation_input_tokens")

	bufioReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, sseBufSize)
		},
	}
)

func hasUsageMarker(b []byte) bool {
	return bytes.Contains(b, usageMetadataMarker) ||
		bytes.Contains(b, claudeCacheReadMark) ||
		bytes.Contains(b, claudeCacheCreMark) ||
		bytes.Contains(b, claudeUsageMarker)
}

// SSEMeterResult captures observed usageMetadata, latency, and raw byte throughput from a streamed response.
type SSEMeterResult struct {
	InputTokens         int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	OutputTokens        int64
	ThoughtsTokens      int64
	BytesStreamed       int64
	TTFTMs              int64
	DurationMs          int64
	HasUsageMeta        bool
	ClientAborted       bool
	UpstreamErr         bool
}

// StreamProgress carries throttled live phase and token progress for an in-flight SSE stream.
type StreamProgress struct {
	BytesStreamed int64
	AnswerTokens  int64
	ThoughtTokens int64
	ExactTokens   bool
	HasContent    bool
	HasAnswer     bool
	Phase         string // "waiting", "thinking", "streaming"
}

// StreamProgressFn receives throttled live stream progress (zero allocation/blocking on hot path).
type StreamProgressFn func(p StreamProgress)

// CopySSEAndMeter forwards an upstream SSE stream to w with zero response buffering,
// handling >32 KiB SSE lines cleanly so usageMetadata (including cachedContentTokenCount) is never dropped.
func CopySSEAndMeter(ctx context.Context, w http.ResponseWriter, body io.Reader) SSEMeterResult {
	return CopySSEAndMeterFromWithProgress(ctx, w, body, time.Now(), nil)
}

// CopySSEAndMeterFrom forwards an upstream SSE stream and computes TTFTMs/DurationMs relative to reqStart.
func CopySSEAndMeterFrom(ctx context.Context, w http.ResponseWriter, body io.Reader, reqStart time.Time) SSEMeterResult {
	return CopySSEAndMeterFromWithProgress(ctx, w, body, reqStart, nil)
}

// CopySSEAndMeterFromWithProgress forwards an upstream SSE stream while tracking true first-content TTFT
// and emitting throttled live token/speed progress callbacks.
func CopySSEAndMeterFromWithProgress(ctx context.Context, w http.ResponseWriter, body io.Reader, reqStart time.Time, onProgress StreamProgressFn) (res SSEMeterResult) {
	start := reqStart
	if start.IsZero() {
		start = time.Now()
	}
	var firstByteAt time.Time
	var lastEmit time.Time
	var answerChars, thoughtChars int64
	phase := "waiting"
	rc := http.NewResponseController(w)
	flusher, hasFlusher := w.(http.Flusher)

	br := bufioReaderPool.Get().(*bufio.Reader)
	br.Reset(body)
	defer func() {
		br.Reset(nil)
		bufioReaderPool.Put(br)
		res.DurationMs = time.Since(start).Milliseconds()
		if !firstByteAt.IsZero() {
			res.TTFTMs = firstByteAt.Sub(start).Milliseconds()
		}
	}()

	emitProgress := func(force bool) {
		if onProgress == nil {
			return
		}
		now := time.Now()
		if !force && !lastEmit.IsZero() && now.Sub(lastEmit) < 250*time.Millisecond {
			return
		}
		lastEmit = now
		ansTok := answerChars / 4
		if answerChars > 0 && ansTok == 0 {
			ansTok = 1
		}
		thTok := thoughtChars / 4
		if thoughtChars > 0 && thTok == 0 {
			thTok = 1
		}
		exact := false
		if res.OutputTokens > 0 || res.ThoughtsTokens > 0 {
			if res.OutputTokens > 0 {
				ansTok = res.OutputTokens
			}
			if res.ThoughtsTokens > 0 {
				thTok = res.ThoughtsTokens
			}
			exact = true
		}
		onProgress(StreamProgress{
			BytesStreamed: res.BytesStreamed,
			AnswerTokens:  ansTok,
			ThoughtTokens: thTok,
			ExactTokens:   exact,
			HasContent:    !firstByteAt.IsZero(),
			HasAnswer:     phase == "streaming",
			Phase:         phase,
		})
	}

	var longLine []byte
	var tail []byte
	assembling := false

	for {
		if ctx.Err() != nil {
			res.ClientAborted = true
			return res
		}
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			if _, wErr := w.Write(line); wErr != nil {
				res.ClientAborted = true
				return res
			}
			res.BytesStreamed += int64(len(line))

			// Maintain a small rolling tail across chunk boundaries to catch >32 KiB lines or boundary-split markers.
			tail = appendTail(tail, line, tailWindowSize)

			if err == bufio.ErrBufferFull {
				if !assembling {
					assembling = true
					longLine = append(longLine[:0], line...)
				} else if len(longLine)+len(line) <= maxSSELineCap {
					longLine = append(longLine, line...)
				}
				emitProgress(false)
				if rc.Flush() != nil && hasFlusher {
					flusher.Flush()
				}
				continue
			}

			completed := line
			if assembling {
				if len(longLine)+len(line) <= maxSSELineCap {
					longLine = append(longLine, line...)
					completed = longLine
					if hasUsageMarker(longLine) {
						extractUsageMetadata(longLine, &res)
					}
				} else if hasUsageMarker(tail) {
					extractUsageMetadataFromTail(tail, &res)
				}
				longLine = longLine[:0]
				assembling = false
			} else if hasUsageMarker(line) {
				extractUsageMetadata(line, &res)
			} else if hasUsageMarker(tail) {
				extractUsageMetadataFromTail(tail, &res)
			}

			ansC, thC := countSSEPartChars(completed)
			prevPhase := phase
			if ansC > 0 || res.OutputTokens > 0 {
				answerChars += ansC
				thoughtChars += thC
				phase = "streaming"
				if firstByteAt.IsZero() {
					firstByteAt = time.Now()
				}
				emitProgress(prevPhase != phase)
			} else if thC > 0 || res.ThoughtsTokens > 0 {
				thoughtChars += thC
				if phase == "waiting" {
					phase = "thinking"
				}
				if firstByteAt.IsZero() {
					firstByteAt = time.Now()
				}
				emitProgress(prevPhase != phase)
			} else if firstByteAt.IsZero() && res.HasUsageMeta {
				firstByteAt = time.Now()
				emitProgress(true)
			} else {
				emitProgress(false)
			}

			if rc.Flush() != nil && hasFlusher {
				flusher.Flush()
			}
		}
		if err != nil {
			if assembling && len(longLine) > 0 {
				if hasUsageMarker(longLine) {
					extractUsageMetadata(longLine, &res)
				} else if hasUsageMarker(tail) {
					extractUsageMetadataFromTail(tail, &res)
				}
			}
			if err != io.EOF {
				if ctx.Err() != nil {
					res.ClientAborted = true
				} else {
					res.UpstreamErr = true
				}
			}
			return res
		}
	}
}

func countSSEPartChars(line []byte) (answerChars, thoughtChars int64) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] == ':' {
		return 0, 0
	}
	if bytes.HasPrefix(trimmed, []byte("data:")) {
		trimmed = bytes.TrimSpace(trimmed[5:])
	}
	if len(trimmed) < 2 || trimmed[0] != '{' || bytes.Equal(trimmed, []byte("[DONE]")) {
		return 0, 0
	}
	if !bytes.Contains(trimmed, []byte(`"text"`)) &&
		!bytes.Contains(trimmed, []byte(`"thinking"`)) &&
		!bytes.Contains(trimmed, []byte(`"functionCall"`)) &&
		!bytes.Contains(trimmed, []byte(`"partial_json"`)) {
		return 0, 0
	}
	root := gjson.ParseBytes(trimmed)
	parts := root.Get("response.candidates.0.content.parts")
	if !parts.Exists() {
		parts = root.Get("candidates.0.content.parts")
	}
	if parts.IsArray() {
		parts.ForEach(func(_, p gjson.Result) bool {
			isThought := p.Get("thought").Bool()
			if t := p.Get("text").String(); t != "" {
				if isThought {
					thoughtChars += int64(len(t))
				} else {
					answerChars += int64(len(t))
				}
			}
			if fc := p.Get("functionCall"); fc.Exists() {
				answerChars += int64(len(fc.Raw))
			}
			return true
		})
	}
	if d := root.Get("delta"); d.Exists() {
		answerChars += int64(len(d.Get("text").String()))
		thoughtChars += int64(len(d.Get("thinking").String()))
		answerChars += int64(len(d.Get("partial_json").String()))
	}
	return answerChars, thoughtChars
}

func appendTail(tail, chunk []byte, maxLen int) []byte {
	if len(chunk) >= maxLen {
		return append(tail[:0], chunk[len(chunk)-maxLen:]...)
	}
	if len(tail)+len(chunk) > maxLen {
		drop := len(tail) + len(chunk) - maxLen
		copy(tail, tail[drop:])
		tail = tail[:len(tail)-drop]
	}
	return append(tail, chunk...)
}

// ExtractUsageFromJSON parses usageMetadata from a non-streaming JSON object or JSON array payload.
func ExtractUsageFromJSON(raw []byte) SSEMeterResult {
	var res SSEMeterResult
	res.BytesStreamed = int64(len(raw))
	if !hasUsageMarker(raw) {
		return res
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// Handle JSON-array CloudCode responses (e.g. streamGenerateContent without ?alt=sse).
		gjson.ParseBytes(trimmed).ForEach(func(_, item gjson.Result) bool {
			extractUsageFromGJSON(item, &res)
			return true
		})
		if !res.HasUsageMeta {
			extractUsageMetadataFromTail(trimmed, &res)
		}
		return res
	}
	extractUsageMetadata(trimmed, &res)
	if !res.HasUsageMeta {
		extractUsageMetadataFromTail(trimmed, &res)
	}
	return res
}

func extractUsageMetadata(line []byte, res *SSEMeterResult) {
	trimmed := bytes.TrimSpace(line)
	if bytes.HasPrefix(trimmed, []byte("data:")) {
		trimmed = bytes.TrimSpace(trimmed[5:])
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		extractUsageMetadataFromTail(trimmed, res)
		return
	}
	extractUsageFromGJSON(gjson.ParseBytes(trimmed), res)
}

func extractUsageMetadataFromTail(buf []byte, res *SSEMeterResult) {
	idx := bytes.LastIndex(buf, usageMetadataMarker)
	if idx < 0 {
		return
	}
	sub := buf[idx:]
	braceStart := bytes.IndexByte(sub, '{')
	if braceStart < 0 {
		return
	}
	depth := 0
	inStr := false
	esc := false
	for i := braceStart; i < len(sub); i++ {
		c := sub[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				applyUsageMetadataObj(gjson.ParseBytes(sub[braceStart:i+1]), res)
				return
			}
		}
	}
}

func extractUsageFromGJSON(root gjson.Result, res *SSEMeterResult) {
	um := root.Get("response.usageMetadata")
	if !um.Exists() {
		um = root.Get("usageMetadata")
	}
	if !um.Exists() {
		um = root.Get("message.usage")
	}
	if !um.Exists() {
		um = root.Get("usage")
	}
	if !um.Exists() {
		return
	}
	applyUsageMetadataObj(um, res)
}

func applyUsageMetadataObj(um gjson.Result, res *SSEMeterResult) {
	if !um.Exists() || !um.IsObject() {
		return
	}
	res.HasUsageMeta = true
	if v := um.Get("promptTokenCount").Int(); v > res.InputTokens {
		res.InputTokens = v
	}
	if v := um.Get("cachedContentTokenCount").Int(); v > res.CacheReadTokens {
		res.CacheReadTokens = v
	}
	if v := um.Get("cacheReadInputTokens").Int(); v > res.CacheReadTokens {
		res.CacheReadTokens = v
	}
	if v := um.Get("cache_read_input_tokens").Int(); v > res.CacheReadTokens {
		res.CacheReadTokens = v
	}
	if v := um.Get("cacheCreationInputTokens").Int(); v > res.CacheCreationTokens {
		res.CacheCreationTokens = v
	}
	if v := um.Get("cache_creation_input_tokens").Int(); v > res.CacheCreationTokens {
		res.CacheCreationTokens = v
	}
	// Claude native usage reports uncached input_tokens separately from cache_read_input_tokens.
	if inU := um.Get("input_tokens").Int(); inU > 0 {
		totalIn := inU + um.Get("cache_read_input_tokens").Int() + um.Get("cache_creation_input_tokens").Int()
		if totalIn > res.InputTokens {
			res.InputTokens = totalIn
		}
	}
	if v := um.Get("candidatesTokenCount").Int(); v > res.OutputTokens {
		res.OutputTokens = v
	}
	if v := um.Get("output_tokens").Int(); v > res.OutputTokens {
		res.OutputTokens = v
	}
	if v := um.Get("thoughtsTokenCount").Int(); v > res.ThoughtsTokens {
		res.ThoughtsTokens = v
	}
}

// ModelCatalogCache caches upstream available models for 60s using singleflight to prevent thundering herds.
type ModelCatalogCache struct {
	mu       sync.RWMutex
	models   []UpstreamModelMeta
	loadedAt time.Time
	ttl      time.Duration
	sf       singleflight.Group
}

// NewModelCatalogCache creates a new ModelCatalogCache with the given TTL.
func NewModelCatalogCache(ttl time.Duration) *ModelCatalogCache {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &ModelCatalogCache{ttl: ttl}
}

// Get returns cached upstream models or loads them via singleflight.
func (c *ModelCatalogCache) Get(ctx context.Context, up UpstreamProvider, preferred []string) ([]UpstreamModelMeta, error) {
	c.mu.RLock()
	if len(c.models) > 0 && time.Since(c.loadedAt) < c.ttl {
		out := make([]UpstreamModelMeta, len(c.models))
		copy(out, c.models)
		c.mu.RUnlock()
		return out, nil
	}
	c.mu.RUnlock()
	if up == nil {
		return nil, nil
	}
	v, err, _ := c.sf.Do("models", func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		m, lErr := up.ListUpstreamModels(loadCtx, preferred)
		if lErr != nil {
			return nil, lErr
		}
		c.mu.Lock()
		c.models = m
		c.loadedAt = time.Now()
		c.mu.Unlock()
		return m, nil
	})
	if err != nil {
		return nil, err
	}
	res, _ := v.([]UpstreamModelMeta)
	out := make([]UpstreamModelMeta, len(res))
	copy(out, res)
	return out, nil
}

// Invalidate forces the next Get to refresh from upstream.
func (c *ModelCatalogCache) Invalidate() {
	c.mu.Lock()
	c.loadedAt = time.Time{}
	c.mu.Unlock()
}
