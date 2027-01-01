package sharegw

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"
	"golang.org/x/sync/singleflight"
)

const (
	// mainJSPatchVersion is bumped ONLY when mainjspatch changes /main.js behavior.
	// Keeping it decoupled from suiteAssetBundleVersion prevents unrelated Turbo UI/CSS
	// updates from busting the 15+ MB /main.js browser and Service Worker cache.
	mainJSPatchVersion     = "mjp9"
	maxCachedLSStaticBytes = 32 << 20 // 32 MiB ceiling for LS static assets
	largeLSStaticThreshold = 2 << 20  // 2 MiB: omit uncompressed copy in RAM & upgrade br async
	maxLSStaticCacheItems  = 48
)

func mainJSSuiteVersion() string {
	return mainJSPatchVersion
}

func isCacheableLSStaticPath(upPath string) bool {
	switch upPath {
	case "/main.js", "/prism_bundle.js", "/compiled_tailwind.css", "/jetbox.css":
		return true
	}
	if strings.Contains(upPath, "..") {
		return false
	}
	if strings.HasPrefix(upPath, "/i18n/") && strings.HasSuffix(upPath, ".json") {
		return true
	}
	if strings.HasPrefix(upPath, "/prism/components/") && strings.HasSuffix(upPath, ".js") {
		return true
	}
	return false
}

// acceptsEncoding reports whether the client's Accept-Encoding header accepts enc with q > 0.
func acceptsEncoding(r *http.Request, enc string) bool {
	if r == nil || enc == "" {
		return false
	}
	ae := strings.ToLower(r.Header.Get("Accept-Encoding"))
	if ae == "" {
		return false
	}
	for _, part := range strings.Split(ae, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, params, _ := strings.Cut(part, ";")
		if strings.TrimSpace(name) != enc {
			continue
		}
		rejected := false
		for _, p := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.TrimSpace(k) == "q" {
				if q, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && q <= 0 {
					rejected = true
				}
			}
		}
		return !rejected
	}
	return false
}

func compressBrotli(raw []byte, level int) []byte {
	var buf bytes.Buffer
	bw := brotli.NewWriterLevel(&buf, level)
	_, err := bw.Write(raw)
	cErr := bw.Close()
	if err != nil || cErr != nil {
		return nil
	}
	return buf.Bytes()
}

func compressGzip(raw []byte, level int) []byte {
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, level)
	if err != nil {
		return nil
	}
	_, wErr := gw.Write(raw)
	cErr := gw.Close()
	if wErr != nil || cErr != nil {
		return nil
	}
	return buf.Bytes()
}

func compressBrAndGz(raw []byte, brLevel, gzLevel int) (brBytes, gzBytes []byte) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) >= 512<<10 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			brBytes = compressBrotli(raw, brLevel)
		}()
		go func() {
			defer wg.Done()
			gzBytes = compressGzip(raw, gzLevel)
		}()
		wg.Wait()
		return brBytes, gzBytes
	}
	return compressBrotli(raw, brLevel), compressGzip(raw, gzLevel)
}

func servePrecompressedBytes(w http.ResponseWriter, r *http.Request, contentType, cacheControl, etag string, raw, br, gz []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", etag)
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && strings.Contains(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	isHead := r != nil && strings.EqualFold(r.Method, http.MethodHead)
	if len(br) > 0 && (len(raw) == 0 || len(br) < len(raw)) && acceptsEncoding(r, "br") {
		w.Header().Set("Content-Encoding", "br")
		w.Header().Set("Content-Length", strconv.Itoa(len(br)))
		w.WriteHeader(http.StatusOK)
		if !isHead {
			_, _ = w.Write(br)
		}
		return
	}
	if len(gz) > 0 && (len(raw) == 0 || len(gz) < len(raw)) && acceptsEncoding(r, "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(gz)))
		w.WriteHeader(http.StatusOK)
		if !isHead {
			_, _ = w.Write(gz)
		}
		return
	}
	if len(raw) > 0 {
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(http.StatusOK)
		if !isHead {
			_, _ = w.Write(raw)
		}
		return
	}
	// Large cached asset omits raw copy in RAM: decompress gz on the fly for rare identity clients.
	if len(gz) > 0 {
		if gr, err := gzip.NewReader(bytes.NewReader(gz)); err == nil {
			defer gr.Close()
			w.WriteHeader(http.StatusOK)
			if !isHead {
				_, _ = io.Copy(w, gr)
			}
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

type lsStaticCacheEntry struct {
	key         string
	contentType string
	etag        string
	raw         []byte
	br          []byte
	gz          []byte
	brQuality   int
	createdAt   time.Time
}

type lsStaticCache struct {
	mu      sync.RWMutex
	entries map[string]*lsStaticCacheEntry
	flight  singleflight.Group
}

func newLSStaticCache() *lsStaticCache {
	return &lsStaticCache{entries: map[string]*lsStaticCacheEntry{}}
}

func (s *Server) getStaticCache() *lsStaticCache {
	s.mu.RLock()
	sc := s.staticCache
	s.mu.RUnlock()
	if sc != nil {
		return sc
	}
	s.mu.Lock()
	if s.staticCache == nil {
		s.staticCache = newLSStaticCache()
	}
	sc = s.staticCache
	s.mu.Unlock()
	return sc
}

func (c *lsStaticCache) get(key string) (*lsStaticCacheEntry, bool) {
	c.mu.RLock()
	ent, ok := c.entries[key]
	c.mu.RUnlock()
	return ent, ok
}

func (c *lsStaticCache) put(ent *lsStaticCacheEntry) {
	c.mu.Lock()
	if len(c.entries) >= maxLSStaticCacheItems {
		var oldestKey string
		var oldestAt time.Time
		for k, v := range c.entries {
			if oldestKey == "" || v.createdAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = v.createdAt
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[ent.key] = ent
	c.mu.Unlock()
}

func (c *lsStaticCache) upgradeBrotli(key, etag string, br []byte, quality int) {
	if len(br) == 0 {
		return
	}
	c.mu.Lock()
	if cur, ok := c.entries[key]; ok && cur.etag == etag && quality > cur.brQuality {
		if len(cur.br) == 0 || len(br) < len(cur.br) {
			cp := *cur
			cp.br = br
			cp.brQuality = quality
			c.entries[key] = &cp
		}
	}
	c.mu.Unlock()
}

func fetchLSStaticUpstream(ctx context.Context, ls LSAuthInfo, upPath, upQuery string) (raw []byte, contentType string, ok bool) {
	if ls.Port <= 0 {
		return nil, "", false
	}
	fCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	qSuffix := ""
	if upQuery != "" {
		qSuffix = "?" + upQuery
	}
	for _, sc := range getLSSchemeOrder(ls.Port) {
		u := fmt.Sprintf("%s://127.0.0.1:%d%s%s", sc, ls.Port, upPath, qSuffix)
		req, err := http.NewRequestWithContext(fCtx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Origin", fmt.Sprintf("%s://127.0.0.1:%d", sc, ls.Port))
		req.Header.Set("Accept-Encoding", "identity")
		if ls.CSRFToken != "" {
			req.Header.Set("x-codeium-csrf-token", ls.CSRFToken)
		}
		resp, err := lsSharedTransport.RoundTrip(req)
		if err != nil {
			continue
		}
		if sc == "http" && resp.StatusCode == http.StatusBadRequest {
			peek, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			_ = resp.Body.Close()
			if strings.Contains(strings.ToLower(string(peek)), "https server") {
				continue
			}
			return nil, "", false
		}
		setLSSchemeCached(ls.Port, sc)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Content-Encoding") != "" {
			_ = resp.Body.Close()
			return nil, "", false
		}
		body, rErr := io.ReadAll(io.LimitReader(resp.Body, maxCachedLSStaticBytes+1))
		_ = resp.Body.Close()
		if rErr != nil || len(body) == 0 || len(body) > maxCachedLSStaticBytes {
			return nil, "", false
		}
		ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if ct == "" {
			if strings.HasSuffix(upPath, ".css") {
				ct = "text/css; charset=utf-8"
			} else if strings.HasSuffix(upPath, ".json") {
				ct = "application/json; charset=utf-8"
			} else {
				ct = "text/javascript; charset=utf-8"
			}
		}
		return body, ct, true
	}
	return nil, "", false
}

// tryServeCachedLSStaticAsset serves pre-compressed (Brotli + Gzip) Language Server static
// assets (/main.js, /prism_bundle.js, /compiled_tailwind.css, /jetbox.css) after caller auth.
func (s *Server) tryServeCachedLSStaticAsset(w http.ResponseWriter, r *http.Request, ls LSAuthInfo, upPath, upQuery string) bool {
	if !isCacheableLSStaticPath(upPath) || ls.Port <= 0 {
		return false
	}
	sc := s.getStaticCache()
	lsSum := sha256.Sum256([]byte(ls.CSRFToken))
	key := fmt.Sprintf("%d:%x:%s?%s", ls.Port, lsSum[:4], upPath, upQuery)
	ent, hit := sc.get(key)
	if !hit {
		v, err, _ := sc.flight.Do(key, func() (any, error) {
			if cur, ok := sc.get(key); ok {
				return cur, nil
			}
			raw, ct, ok := fetchLSStaticUpstream(r.Context(), ls, upPath, upQuery)
			if !ok {
				return nil, fmt.Errorf("upstream static asset unavailable")
			}
			sum := sha256.Sum256(raw)
			etag := `"` + hex.EncodeToString(sum[:12]) + `"`
			brLvl := 9
			gzLvl := gzip.BestCompression
			keepRaw := raw
			upgradeAsync := false
			if len(raw) > largeLSStaticThreshold {
				brLvl = 6
				gzLvl = gzip.DefaultCompression
				keepRaw = nil
				upgradeAsync = !isTestRuntime()
			}
			brBytes, gzBytes := compressBrAndGz(raw, brLvl, gzLvl)
			e := &lsStaticCacheEntry{
				key:         key,
				contentType: ct,
				etag:        etag,
				raw:         keepRaw,
				br:          brBytes,
				gz:          gzBytes,
				brQuality:   brLvl,
				createdAt:   time.Now(),
			}
			sc.put(e)
			if upgradeAsync {
				rawCopy := raw
				// Quality 9 saves ~140 KB vs q6 using ~30 MB heap (q11 allocates ~150 MB and risks GC thrashing under GOMEMLIMIT=256MiB).
				go func() {
					if better := compressBrotli(rawCopy, 9); len(better) > 0 {
						sc.upgradeBrotli(key, etag, better, 9)
					}
				}()
			}
			return e, nil
		})
		if err != nil || v == nil {
			return false
		}
		ent = v.(*lsStaticCacheEntry)
	}
	cc := suiteAssetCacheControl(r)
	servePrecompressedBytes(w, r, ent.contentType, cc, ent.etag, ent.raw, ent.br, ent.gz)
	return true
}
