package sharegw

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
)

func TestAcceptsEncodingAndPrecompressedServing(t *testing.T) {
	reqBr := httptest.NewRequest(http.MethodGet, "/main.js", nil)
	reqBr.Header.Set("Accept-Encoding", "gzip, deflate, br")
	if !acceptsEncoding(reqBr, "br") || !acceptsEncoding(reqBr, "gzip") || acceptsEncoding(reqBr, "zstd") {
		t.Fatalf("unexpected acceptsEncoding result for gzip, deflate, br")
	}

	reqQ0 := httptest.NewRequest(http.MethodGet, "/main.js", nil)
	reqQ0.Header.Set("Accept-Encoding", "br;q=0, gzip;q=0.8")
	if acceptsEncoding(reqQ0, "br") || !acceptsEncoding(reqQ0, "gzip") {
		t.Fatalf("expected br;q=0 rejected and gzip;q=0.8 accepted")
	}

	sample := bytes.Repeat([]byte("function antigravityTurboFastBoot(x){return x+1;}\n"), 120)
	brBytes, gzBytes := compressBrAndGz(sample, 9, gzip.BestCompression)
	if len(brBytes) == 0 || len(gzBytes) == 0 || len(brBytes) >= len(sample) {
		t.Fatalf("expected valid compressed bytes: raw=%d br=%d gz=%d", len(sample), len(brBytes), len(gzBytes))
	}

	// 1. Brotli response
	rrBr := httptest.NewRecorder()
	servePrecompressedBytes(rrBr, reqBr, "text/javascript; charset=utf-8", "private, max-age=31536000, immutable", `"abc"`, sample, brBytes, gzBytes)
	if rrBr.Code != http.StatusOK || rrBr.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("expected 200 br, got code=%d enc=%q", rrBr.Code, rrBr.Header().Get("Content-Encoding"))
	}
	decBr, err := io.ReadAll(brotli.NewReader(bytes.NewReader(rrBr.Body.Bytes())))
	if err != nil || !bytes.Equal(decBr, sample) {
		t.Fatalf("brotli payload mismatch: err=%v len=%d", err, len(decBr))
	}

	// 2. If-None-Match 304
	req304 := httptest.NewRequest(http.MethodGet, "/main.js", nil)
	req304.Header.Set("If-None-Match", `"abc"`)
	rr304 := httptest.NewRecorder()
	servePrecompressedBytes(rr304, req304, "text/javascript; charset=utf-8", "no-cache", `"abc"`, sample, brBytes, gzBytes)
	if rr304.Code != http.StatusNotModified || rr304.Body.Len() != 0 {
		t.Fatalf("expected 304 empty body, got code=%d len=%d", rr304.Code, rr304.Body.Len())
	}

	// 3. Large-asset identity fallback decompresses gz when raw == nil (RAM savings)
	reqID := httptest.NewRequest(http.MethodGet, "/main.js", nil)
	rrID := httptest.NewRecorder()
	servePrecompressedBytes(rrID, reqID, "text/javascript; charset=utf-8", "no-cache", `"abc"`, nil, brBytes, gzBytes)
	if rrID.Code != http.StatusOK || rrID.Header().Get("Content-Encoding") != "" || !bytes.Equal(rrID.Body.Bytes(), sample) {
		t.Fatalf("expected identity gunzip fallback matching raw sample, got code=%d enc=%q len=%d", rrID.Code, rrID.Header().Get("Content-Encoding"), rrID.Body.Len())
	}

	// 4. HEAD returns headers with zero body
	reqHead := httptest.NewRequest(http.MethodHead, "/main.js", nil)
	reqHead.Header.Set("Accept-Encoding", "br")
	rrHead := httptest.NewRecorder()
	servePrecompressedBytes(rrHead, reqHead, "text/javascript; charset=utf-8", "no-cache", `"abc"`, sample, brBytes, gzBytes)
	if rrHead.Code != http.StatusOK || rrHead.Header().Get("Content-Encoding") != "br" || rrHead.Body.Len() != 0 {
		t.Fatalf("expected HEAD 200 br with empty body, got code=%d len=%d", rrHead.Code, rrHead.Body.Len())
	}
}

func TestLSStaticCache_BrotliSingleflightLargeAssetAndServerHTML(t *testing.T) {
	var mainHits atomic.Int32
	smallPayload := bytes.Repeat([]byte("console.log('antigravity-server-mode');\n"), 400)
	largePayload := bytes.Repeat([]byte("var agyBigChunk = '0123456789abcdef_antigravity_devui_bundle';\n"), 42000) // ~2.6 MiB > largeLSStaticThreshold

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/main.js":
			mainHits.Add(1)
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			if strings.Contains(r.URL.RawQuery, "big") {
				_, _ = w.Write(largePayload)
				return
			}
			_, _ = w.Write(smallPayload)
		case "/prism_bundle.js":
			// Simulates response with Set-Cookie that must not be cached.
			w.Header().Set("Set-Cookie", "sid=1")
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("var prism=1;"))
		case "/i18n/en.json":
			mainHits.Add(1)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(bytes.Repeat([]byte(`{"hello":"world","antigravity":"turbo"},`), 400))
		case "/prism/components/prism-php.min.js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			_, _ = w.Write([]byte("Prism.languages.php={comment:/\\/\\/.*/};"))
		case "/auth/mint":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"bootstrapToken":"minted-tok-xyz"}`))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>App</title><script src="/main.js?v=20270101"></script></head><body><div id="root"></div></body></html>`))
		}
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	port, _ := strconv.Atoi(u.Port())

	s := NewServer(Config{Enabled: true, ElectronBrowser: false, Port: 43011})
	ls := LSAuthInfo{Port: port, CSRFToken: "csrf-static-test"}

	// 1. Concurrent requests to /main.js?v=20270101-mjp9 deduplicate via singleflight and serve Brotli + immutable
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/main.js?v=20270101-mjp9", nil)
			if idx%2 == 0 {
				req.Header.Set("Accept-Encoding", "br, gzip")
			} else {
				req.Header.Set("Accept-Encoding", "gzip")
			}
			rr := httptest.NewRecorder()
			s.proxyToLSWithShare(rr, req, ls, nil)
			if rr.Code != http.StatusOK {
				t.Errorf("req %d status=%d", idx, rr.Code)
				return
			}
			if !strings.Contains(rr.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("req %d expected immutable Cache-Control, got %q", idx, rr.Header().Get("Cache-Control"))
			}
			if idx%2 == 0 {
				if rr.Header().Get("Content-Encoding") != "br" {
					t.Errorf("req %d expected br, got %q", idx, rr.Header().Get("Content-Encoding"))
				}
				dec, err := io.ReadAll(brotli.NewReader(bytes.NewReader(rr.Body.Bytes())))
				if err != nil || !bytes.Equal(dec, smallPayload) {
					t.Errorf("req %d brotli decode mismatch: err=%v", idx, err)
				}
			} else {
				if rr.Header().Get("Content-Encoding") != "gzip" {
					t.Errorf("req %d expected gzip, got %q", idx, rr.Header().Get("Content-Encoding"))
				}
				gr, err := gzip.NewReader(bytes.NewReader(rr.Body.Bytes()))
				if err != nil {
					t.Errorf("req %d gzip reader err: %v", idx, err)
					return
				}
				dec, _ := io.ReadAll(gr)
				_ = gr.Close()
				if !bytes.Equal(dec, smallPayload) {
					t.Errorf("req %d gzip decode mismatch", idx)
				}
			}
		}(i)
	}
	wg.Wait()
	if got := mainHits.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream fetch for /main.js via singleflight+cache, got %d", got)
	}

	// 2. Large (>2 MiB) asset drops uncompressed raw copy in RAM while still supporting br & identity
	reqBig := httptest.NewRequest(http.MethodGet, "/main.js?v=big1", nil)
	reqBig.Header.Set("Accept-Encoding", "br")
	rrBig := httptest.NewRecorder()
	s.proxyToLSWithShare(rrBig, reqBig, ls, nil)
	if rrBig.Code != http.StatusOK || rrBig.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("large main.js expected 200 br, got code=%d enc=%q", rrBig.Code, rrBig.Header().Get("Content-Encoding"))
	}
	lsSum := sha256.Sum256([]byte(ls.CSRFToken))
	ent, ok := s.getStaticCache().get(fmt.Sprintf("%d:%x:/main.js?v=big1", port, lsSum[:4]))
	if !ok || ent.raw != nil || len(ent.br) == 0 || len(ent.gz) == 0 {
		t.Fatalf("expected large cached entry to omit raw bytes in RAM: ok=%v rawLen=%d brLen=%d gzLen=%d", ok, len(ent.raw), len(ent.br), len(ent.gz))
	}
	// Identity client still receives full original payload via on-the-fly gunzip
	reqBigID := httptest.NewRequest(http.MethodGet, "/main.js?v=big1", nil)
	rrBigID := httptest.NewRecorder()
	s.proxyToLSWithShare(rrBigID, reqBigID, ls, nil)
	if rrBigID.Code != http.StatusOK || !bytes.Equal(rrBigID.Body.Bytes(), largePayload) {
		t.Fatalf("large identity fallback mismatch: code=%d len=%d want=%d", rrBigID.Code, rrBigID.Body.Len(), len(largePayload))
	}

	// 3. Response with Set-Cookie is not cached by tryServeCachedLSStaticAsset and falls back safely
	reqSC := httptest.NewRequest(http.MethodGet, "/prism_bundle.js?v=1", nil)
	rrSC := httptest.NewRecorder()
	if s.tryServeCachedLSStaticAsset(rrSC, reqSC, ls, "/prism_bundle.js", "v=1") {
		t.Fatalf("expected Set-Cookie upstream response to bypass static cache")
	}

	// 4. Server Mode HTML sets X-Agy-Shell-Ver, Cache-Control: no-store, inline boot skeleton, and gates browser_panel.js
	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	rrHTML := httptest.NewRecorder()
	s.proxyToLSWithShare(rrHTML, reqHTML, ls, nil)
	if rrHTML.Code != http.StatusOK {
		t.Fatalf("HTML proxy status=%d", rrHTML.Code)
	}
	if cc := rrHTML.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on Server Mode HTML, got %q", cc)
	}
	if sv := rrHTML.Header().Get("X-Agy-Shell-Ver"); !strings.Contains(sv, "20270101-"+mainJSSuiteVersion()) || !strings.Contains(sv, "-eb0-") {
		t.Fatalf("unexpected X-Agy-Shell-Ver=%q", sv)
	}
	bodyHTML := rrHTML.Body.String()
	if !strings.Contains(bodyHTML, `<body><style id="agy-boot-splash-css">`) || !strings.Contains(bodyHTML, `id="agy-boot-splash"`) {
		t.Fatalf("expected inline zero-flash boot skeleton right after <body>")
	}
	if strings.Contains(bodyHTML, `/_suite/browser_panel.js`) {
		t.Fatalf("expected browser_panel.js omitted when ElectronBrowser=false")
	}

	// With ElectronBrowser=true, browser_panel.js is included and X-Agy-Shell-Ver flips to -eb1-
	s.SetConfig(Config{Enabled: true, ElectronBrowser: true, Port: 43011})
	rrHTML2 := httptest.NewRecorder()
	s.proxyToLSWithShare(rrHTML2, httptest.NewRequest(http.MethodGet, "/", nil), ls, nil)
	if !strings.Contains(rrHTML2.Header().Get("X-Agy-Shell-Ver"), "-eb1-") || !strings.Contains(rrHTML2.Body.String(), `/_suite/browser_panel.js`) {
		t.Fatalf("expected browser_panel.js & -eb1- shell version when ElectronBrowser=true, got ver=%q", rrHTML2.Header().Get("X-Agy-Shell-Ver"))
	}

	// 5. /i18n/en.json?v=... and /prism/components/*.js are Brotli-cached via static_cache.go
	if !isCacheableLSStaticPath("/i18n/en.json") || !isCacheableLSStaticPath("/prism/components/prism-php.min.js") || isCacheableLSStaticPath("/i18n/../secret.json") {
		t.Fatalf("unexpected isCacheableLSStaticPath results for i18n/prism")
	}
	hitsBefore := mainHits.Load()
	for i := 0; i < 2; i++ {
		reqI18n := httptest.NewRequest(http.MethodGet, "/i18n/en.json?v=ab5ba791-mjp9", nil)
		reqI18n.Header.Set("Accept-Encoding", "br, gzip")
		rrI18n := httptest.NewRecorder()
		s.proxyToLSWithShare(rrI18n, reqI18n, ls, nil)
		if rrI18n.Code != http.StatusOK || rrI18n.Header().Get("Content-Encoding") != "br" || !strings.Contains(rrI18n.Header().Get("Cache-Control"), "immutable") {
			t.Fatalf("i18n pass %d expected 200 br immutable, got code=%d enc=%q cc=%q", i, rrI18n.Code, rrI18n.Header().Get("Content-Encoding"), rrI18n.Header().Get("Cache-Control"))
		}
	}
	if mainHits.Load()-hitsBefore != 1 {
		t.Fatalf("expected /i18n/en.json fetched once from LS and cached, got %d fetches", mainHits.Load()-hitsBefore)
	}

	// 6. SW revalidation (Sec-Fetch-Mode: same-origin/cors) MUST still mint bootstrap token so SHELL_CACHE never stores token-less HTML
	reqSWReval := httptest.NewRequest(http.MethodGet, "/", nil)
	reqSWReval.Header.Set("Sec-Fetch-Mode", "same-origin")
	reqSWReval.Header.Set("Accept", "text/html,application/xhtml+xml")
	rrSWReval := httptest.NewRecorder()
	s.proxyToLSWithShare(rrSWReval, reqSWReval, ls, nil)
	if !strings.Contains(rrSWReval.Body.String(), "minted-tok-xyz") {
		t.Fatalf("expected SW revalidation GET / to ALWAYS mint bootstrap token")
	}
	// Changing LS CSRF token (e.g. server restart) changes X-Agy-Shell-Ver so SW auto-refreshes stale App Shell
	lsRestarted := LSAuthInfo{Port: port, CSRFToken: "csrf-after-restart"}
	rrRestarted := httptest.NewRecorder()
	s.proxyToLSWithShare(rrRestarted, httptest.NewRequest(http.MethodGet, "/", nil), lsRestarted, nil)
	if rrRestarted.Header().Get("X-Agy-Shell-Ver") == rrSWReval.Header().Get("X-Agy-Shell-Ver") {
		t.Fatalf("expected X-Agy-Shell-Ver to change after LS restart, stayed %q", rrRestarted.Header().Get("X-Agy-Shell-Ver"))
	}

	// 7. /api/server/browser-status supports ETag + 304 Not Modified
	rrBS1 := httptest.NewRecorder()
	s.handleBrowserStatusAPI(rrBS1, httptest.NewRequest(http.MethodGet, "/api/server/browser-status", nil))
	if rrBS1.Code != http.StatusOK || rrBS1.Header().Get("ETag") == "" {
		t.Fatalf("expected 200 + ETag on browser-status, got code=%d etag=%q", rrBS1.Code, rrBS1.Header().Get("ETag"))
	}
	reqBS2 := httptest.NewRequest(http.MethodGet, "/api/server/browser-status", nil)
	reqBS2.Header.Set("If-None-Match", rrBS1.Header().Get("ETag"))
	rrBS2 := httptest.NewRecorder()
	s.handleBrowserStatusAPI(rrBS2, reqBS2)
	if rrBS2.Code != http.StatusNotModified || rrBS2.Body.Len() != 0 {
		t.Fatalf("expected 304 empty body on conditional browser-status, got code=%d len=%d", rrBS2.Code, rrBS2.Body.Len())
	}
}

func TestSuiteAssets_BrotliCompressionRuntimeCoreDedupAndWCVMissCache(t *testing.T) {
	s := NewServer(Config{Enabled: true, Port: 43012})

	// 1. /_suite/multi_account.js serves Brotli and includes runtime_core.bundle.js ONLY once
	reqMA := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43012/_suite/multi_account.js?v=testbr", nil)
	reqMA.Header.Set("Accept-Encoding", "br, gzip")
	rrMA := httptest.NewRecorder()
	if !s.ServeSuiteAsset(rrMA, reqMA, ShareEntry{Scope: "full"}, true) {
		t.Fatal("expected ServeSuiteAsset to handle /_suite/multi_account.js")
	}
	if rrMA.Code != http.StatusOK || rrMA.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("expected 200 br for multi_account.js, got code=%d enc=%q", rrMA.Code, rrMA.Header().Get("Content-Encoding"))
	}
	decMA, err := io.ReadAll(brotli.NewReader(bytes.NewReader(rrMA.Body.Bytes())))
	if err != nil {
		t.Fatalf("brotli decode multi_account.js: %v", err)
	}
	maTxt := string(decMA)
	if !strings.Contains(maTxt, "__AntigravityQrSvg") {
		t.Fatal("deduped multi_account.js missing __AntigravityQrSvg from share_parts")
	}
	if cnt := strings.Count(maTxt, "__AntigravityRuntimeTS"); cnt == 0 {
		t.Fatal("multi_account.js missing runtime_core.bundle.js")
	}
	if dupCnt := strings.Count(maTxt, "globalThis.__AntigravityRuntimeTS ="); dupCnt > 1 {
		t.Fatalf("expected runtime_core.bundle.js embedded at most once in multi_account.js, found %d", dupCnt)
	}

	// 2. Font woff2 is NOT re-compressed with br/gzip
	reqFont := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43012/_suite/Vazirmatn-Variable.woff2", nil)
	reqFont.Header.Set("Accept-Encoding", "br, gzip")
	rrFont := httptest.NewRecorder()
	s.ServeSuiteAsset(rrFont, reqFont, ShareEntry{Scope: "full"}, true)
	if rrFont.Code != http.StatusOK || rrFont.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected uncompressed woff2 font (already brotli), got code=%d enc=%q", rrFont.Code, rrFont.Header().Get("Content-Encoding"))
	}

	// 3. Static cache evicts oldest item past maxLSStaticCacheItems and upgradeBrotli replaces larger payload
	sc := newLSStaticCache()
	for i := 0; i < maxLSStaticCacheItems+3; i++ {
		sc.put(&lsStaticCacheEntry{
			key:       fmt.Sprintf("k-%d", i),
			etag:      fmt.Sprintf(`"e-%d"`, i),
			br:        []byte("longer-brotli-bytes"),
			brQuality: 6,
			createdAt: time.Now().Add(time.Duration(i) * time.Millisecond),
		})
	}
	if len(sc.entries) > maxLSStaticCacheItems {
		t.Fatalf("expected cache bounded to %d, got %d", maxLSStaticCacheItems, len(sc.entries))
	}
	lastKey := fmt.Sprintf("k-%d", maxLSStaticCacheItems+2)
	lastETag := fmt.Sprintf(`"e-%d"`, maxLSStaticCacheItems+2)
	sc.upgradeBrotli(lastKey, lastETag, []byte("short"), 9)
	if cur, ok := sc.get(lastKey); !ok || string(cur.br) != "short" || cur.brQuality != 9 {
		t.Fatalf("expected upgradeBrotli to upgrade entry to q9: ok=%v cur=%+v", ok, cur)
	}

	// 4. ensureWCVHubWindowID caches negative probe miss for 5s so HTML requests don't repeatedly stall
	var wcvCalls atomic.Int32
	wcvSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wcvCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer wcvSrv.Close()
	wu, _ := url.Parse(wcvSrv.URL)
	wPort, _ := strconv.Atoi(wu.Port())
	s.RegisterWCV(WCVBridgeInfo{Port: wPort, Token: "0123456789abcdef0123456789abcdef"})
	_, _ = s.ensureWCVHubWindowID(context.Background())
	_, _ = s.ensureWCVHubWindowID(context.Background())
	_, _ = s.ensureWCVHubWindowID(context.Background())
	if got := wcvCalls.Load(); got != 1 {
		t.Fatalf("expected negative WCV probe cached so only 1 call fires within 5s, got %d", got)
	}
}
