package sharegw

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/gorilla/websocket"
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

func TestAuth401Recovery_WSPriming204_ArtifactCache_AndNotificationClickFallback(t *testing.T) {
	isolateShareTestEnv(t)

	var mintSeq atomic.Int32
	var validMu sync.Mutex
	validTokens := map[string]bool{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/mint":
			id := mintSeq.Add(1)
			tok := fmt.Sprintf("one-time-tok-%d", id)
			validMu.Lock()
			validTokens[tok] = true
			validMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"bootstrapToken":%q}`, tok)
		case "/auth":
			var reqDoc struct {
				BootstrapToken string `json:"bootstrapToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqDoc)
			validMu.Lock()
			ok := validTokens[reqDoc.BootstrapToken]
			if ok {
				delete(validTokens, reqDoc.BootstrapToken)
			}
			validMu.Unlock()
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"sessionToken":"sess-for-%s"}`, reqDoc.BootstrapToken)
		case "/static/artifacts/conv-1/preview.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNGDATA"))
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>AG</title></head><body><div id="root"></div></body></html>`))
		}
	}))
	defer upstream.Close()
	uUp, _ := url.Parse(upstream.URL)
	upPort, _ := strconv.Atoi(uUp.Port())

	srv := NewServer(DefaultConfig())
	en := true
	pw := "StrongPass!999"
	if _, _, err := srv.UpdateServerConfig(ServerUpdateInput{Enabled: &en, Password: &pw}); err != nil {
		t.Fatalf("enable server mode: %v", err)
	}
	ls := LSAuthInfo{Port: upPort, CSRFToken: "ls-csrf-1"}
	srv.RegisterLS(ls)

	rawSID := "srv-auth-prime-sid-0123456789abcdef"
	srv.mu.Lock()
	srv.srvSessions[hashServerSessionID(rawSID)] = ServerSessionInfo{
		ID:        hashServerSessionID(rawSID),
		ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	}
	srv.mu.Unlock()
	srvGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.serveGatewayHTTP(w, r, "server")
	}))
	defer srvGW.Close()

	// 1. Concurrent mintLSBootstrapToken returns distinct single-use tokens (no singleflight sharing)
	var wg sync.WaitGroup
	toks := make([]string, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			toks[idx] = srv.mintLSBootstrapToken(context.Background(), ls)
		}(i)
	}
	wg.Wait()
	seenToks := map[string]bool{}
	for _, tk := range toks {
		if tk == "" || seenToks[tk] {
			t.Fatalf("expected distinct non-empty one-time bootstrap tokens, got %v", toks)
		}
		seenToks[tk] = true
	}

	// 2. Non-Upgrade GET /connect-websocket priming probe returns instant 204 with zero /auth/mint calls
	mintsBefore := mintSeq.Load()
	reqPrime, _ := http.NewRequest(http.MethodGet, srvGW.URL+"/connect-websocket", nil)
	reqPrime.AddCookie(&http.Cookie{Name: serverSessionCookieName, Value: rawSID})
	resPrime, err := http.DefaultClient.Do(reqPrime)
	if err != nil {
		t.Fatalf("GET /connect-websocket priming failed: %v", err)
	}
	bodyPrime, _ := io.ReadAll(resPrime.Body)
	_ = resPrime.Body.Close()
	if resPrime.StatusCode != http.StatusNoContent || len(bodyPrime) != 0 {
		t.Fatalf("expected 204 empty priming response, got code=%d bodyLen=%d", resPrime.StatusCode, len(bodyPrime))
	}
	if mintSeq.Load() != mintsBefore {
		t.Fatalf("WS priming probe must not mint bootstrap tokens")
	}

	// Also verify Guest Share non-Upgrade GET /connect-websocket returns 204 (not 400 Bad Request)
	chatSh, err := srv.CreateShare(CreateShareInput{Scope: "chat", CascadeID: "conv-1", Mode: "readonly"})
	if err != nil {
		t.Fatalf("create chat share: %v", err)
	}
	guestSID := srv.IssueBoundedGuestSession(chatSh.Token, "127.0.0.1", "TestUA")
	guestGW := httptest.NewServer(srv)
	defer guestGW.Close()
	reqGPrime, _ := http.NewRequest(http.MethodGet, guestGW.URL+"/s/"+chatSh.Token+"/connect-websocket", nil)
	reqGPrime.AddCookie(&http.Cookie{Name: guestSessionCookieName, Value: chatSh.Token + ":" + guestSID})
	resGPrime, err := http.DefaultClient.Do(reqGPrime)
	if err != nil {
		t.Fatalf("guest GET /connect-websocket priming failed: %v", err)
	}
	_ = resGPrime.Body.Close()
	if resGPrime.StatusCode != http.StatusNoContent {
		t.Fatalf("guest WS priming expected 204, got %d", resGPrime.StatusCode)
	}

	// 3. POST /auth with expired/stale cached token transparently recovers to 200 {sessionToken} on Server Mode
	for _, payload := range []string{`{"bootstrapToken":"expired-cached-token"}`, `{}`} {
		reqAuth, _ := http.NewRequest(http.MethodPost, srvGW.URL+"/auth", strings.NewReader(payload))
		reqAuth.Header.Set("Content-Type", "application/json")
		reqAuth.Header.Set("Origin", srvGW.URL)
		reqAuth.AddCookie(&http.Cookie{Name: serverSessionCookieName, Value: rawSID})
		resAuth, err := http.DefaultClient.Do(reqAuth)
		if err != nil {
			t.Fatalf("POST /auth failed: %v", err)
		}
		var doc map[string]string
		_ = json.NewDecoder(resAuth.Body).Decode(&doc)
		_ = resAuth.Body.Close()
		if resAuth.StatusCode != http.StatusOK || !strings.HasPrefix(doc["sessionToken"], "sess-for-one-time-tok-") {
			t.Fatalf("POST /auth payload=%s expected 200 recovered sessionToken, got code=%d doc=%+v", payload, resAuth.StatusCode, doc)
		}
	}

	// Chat-scoped guest share remains fail-closed 403 on POST /auth
	reqGAuth, _ := http.NewRequest(http.MethodPost, guestGW.URL+"/s/"+chatSh.Token+"/auth", strings.NewReader(`{}`))
	reqGAuth.Header.Set("Content-Type", "application/json")
	reqGAuth.Header.Set("Origin", guestGW.URL)
	reqGAuth.AddCookie(&http.Cookie{Name: guestSessionCookieName, Value: chatSh.Token + ":" + guestSID})
	resGAuth, err := http.DefaultClient.Do(reqGAuth)
	if err != nil {
		t.Fatalf("guest POST /auth req err: %v", err)
	}
	_ = resGAuth.Body.Close()
	if resGAuth.StatusCode != http.StatusForbidden {
		t.Fatalf("expected chat guest POST /auth blocked with 403, got %d", resGAuth.StatusCode)
	}

	// 4. Artifact images receive private 5-minute Cache-Control so mobile chat switching avoids re-downloads
	reqArt, _ := http.NewRequest(http.MethodGet, srvGW.URL+"/static/artifacts/conv-1/preview.png", nil)
	reqArt.AddCookie(&http.Cookie{Name: serverSessionCookieName, Value: rawSID})
	resArt, err := http.DefaultClient.Do(reqArt)
	if err != nil {
		t.Fatalf("GET artifact failed: %v", err)
	}
	_ = resArt.Body.Close()
	if resArt.StatusCode != http.StatusOK || resArt.Header.Get("Cache-Control") != "private, max-age=300" {
		t.Fatalf("artifact expected 200 private max-age=300, got code=%d cc=%q", resArt.StatusCode, resArt.Header.Get("Cache-Control"))
	}

	// 5. Real Node execution of SW notificationclick: rejected focus() MUST fall back to openWindow(targetHref) & skip /_auth/login
	if nodePath, err := exec.LookPath("node"); err == nil {
		swSrc := buildServiceWorkerJS()
		harness := `
const listeners = {};
let opened = [];
let badgeCleared = false;
globalThis.self = {
  location: { origin: 'https://anti.example.org' },
  navigator: { setAppBadge: async () => {}, clearAppBadge: async () => { badgeCleared = true; } },
  addEventListener: (ev, fn) => { listeners[ev] = fn; },
  skipWaiting: async () => {},
  clients: {
    matchAll: async () => [
      { url: 'https://anti.example.org/_auth/login', frameType: 'top-level', focus: async () => { throw new Error('must not pick login'); }, postMessage: () => {} },
      { url: 'https://anti.example.org/c/old-chat', frameType: 'top-level', visibilityState: 'hidden', focus: async () => { throw new Error('frozen tab focus rejected'); }, postMessage: () => {} },
    ],
    openWindow: async (u) => { opened.push(u); return { url: u }; }
  }
};
new Function(process.env.SW_SRC)();
(async () => {
  let waitP = null;
  listeners.notificationclick({
    notification: { close: () => {}, data: { url: '/c/target-123' } },
    waitUntil: (p) => { waitP = p; }
  });
  await waitP;
  if (!badgeCleared) throw new Error('badge not cleared');
  if (opened.length !== 1 || opened[0] !== 'https://anti.example.org/c/target-123') {
    throw new Error('expected openWindow fallback, got ' + JSON.stringify(opened));
  }
})().catch((e) => { console.error(e); process.exit(1); });
`
		cmd := exec.Command(nodePath, "-e", harness)
		cmd.Env = append(cmd.Environ(), "SW_SRC="+swSrc)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("SW notificationclick fallback runtime test failed: %v\n%s", err, string(out))
		}
	}
}

type countingConn struct {
	net.Conn
	written *atomic.Int64
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.written.Add(int64(n))
	return n, err
}

type countingListener struct {
	net.Listener
	written *atomic.Int64
}

func (l *countingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: c, written: l.written}, nil
}

func TestWSCompressionWireSavings_PushSettingsETag304_AndSWPushSubChange(t *testing.T) {
	isolateShareTestEnv(t)

	// 1. Adaptive WS write deadline scales cleanly for large frames
	if got := wsAdaptiveWriteDeadline(128); got != 15*time.Second {
		t.Fatalf("small payload write deadline = %v, want 15s", got)
	}
	if got := wsAdaptiveWriteDeadline(2 * 1024 * 1024); got != 45*time.Second {
		t.Fatalf("large 2MB payload write deadline = %v, want 45s", got)
	}

	// 2. Real TCP wire-byte proof that sharegw compresses large WS JSON frames via permessage-deflate level 5
	bigJSON := `{"streamId":"s1","type":"data","payload":{"skills":[` + strings.Repeat(`{"name":"skill","content":"`+strings.Repeat("markdown documentation body ", 40)+`"},`, 160) + `{"name":"last"}]}}`
	upWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, _, _ = c.ReadMessage()
		_ = c.WriteMessage(websocket.TextMessage, []byte(bigJSON))
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"end","streamId":"s1"}`))
		time.Sleep(150 * time.Millisecond)
	}))
	defer upWS.Close()
	uUp, _ := url.Parse(upWS.URL)
	upPort, _ := strconv.Atoi(uUp.Port())

	srv := NewServer(DefaultConfig())
	en := true
	pw := "StrongPass!999"
	if _, _, err := srv.UpdateServerConfig(ServerUpdateInput{Enabled: &en, Password: &pw}); err != nil {
		t.Fatalf("enable server mode: %v", err)
	}
	srv.RegisterLS(LSAuthInfo{Port: upPort, CSRFToken: "ls-csrf-ws"})
	rawSID := "srv-ws-comp-sid-0123456789abcdef"
	srv.mu.Lock()
	srv.srvSessions[hashServerSessionID(rawSID)] = ServerSessionInfo{
		ID:        hashServerSessionID(rawSID),
		ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	}
	srv.mu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var wireWritten atomic.Int64
	gwSrv := &httptest.Server{
		Listener: &countingListener{Listener: ln, written: &wireWritten},
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srv.serveGatewayHTTP(w, r, "server")
		})},
	}
	gwSrv.Start()
	defer gwSrv.Close()

	dialer := websocket.Dialer{EnableCompression: true, HandshakeTimeout: 5 * time.Second}
	hdr := http.Header{
		"Origin": {gwSrv.URL},
		"Cookie": {serverSessionCookieName + "=" + rawSID},
	}
	wsURL := "ws" + strings.TrimPrefix(gwSrv.URL, "http") + "/connect-websocket"
	cConn, resp, err := dialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("ws dial failed: %v", err)
	}
	defer cConn.Close()
	if !strings.Contains(strings.ToLower(resp.Header.Get("Sec-WebSocket-Extensions")), "permessage-deflate") {
		t.Fatalf("expected negotiated permessage-deflate, got %q", resp.Header.Get("Sec-WebSocket-Extensions"))
	}
	_ = cConn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ping"}`))
	_, got1, err := cConn.ReadMessage()
	if err != nil || string(got1) != bigJSON {
		t.Fatalf("first WS payload mismatch: err=%v len=%d want=%d", err, len(got1), len(bigJSON))
	}
	_, got2, err := cConn.ReadMessage()
	if err != nil || !strings.Contains(string(got2), `"type":"end"`) {
		t.Fatalf("second tiny WS frame mismatch: err=%v got=%q", err, string(got2))
	}
	if wired := wireWritten.Load(); wired >= int64(len(bigJSON))/5 {
		t.Fatalf("expected >80%% TCP wire compression on %dB JSON frame, wrote %dB", len(bigJSON), wired)
	}

	// 3. GET /api/server/push/settings supports ETag 304 and includes vapidTag
	reqSet1, _ := http.NewRequest(http.MethodGet, gwSrv.URL+"/api/server/push/settings", nil)
	reqSet1.AddCookie(&http.Cookie{Name: serverSessionCookieName, Value: rawSID})
	resSet1, err := http.DefaultClient.Do(reqSet1)
	if err != nil {
		t.Fatalf("GET push/settings failed: %v", err)
	}
	var setDoc PushSettingsView
	_ = json.NewDecoder(resSet1.Body).Decode(&setDoc)
	_ = resSet1.Body.Close()
	etag := resSet1.Header.Get("ETag")
	if resSet1.StatusCode != http.StatusOK || etag == "" || len(setDoc.VAPIDTag) != 8 {
		t.Fatalf("push/settings expected 200+ETag+8-char vapidTag, got code=%d etag=%q tag=%q", resSet1.StatusCode, etag, setDoc.VAPIDTag)
	}
	reqSet2, _ := http.NewRequest(http.MethodGet, gwSrv.URL+"/api/server/push/settings", nil)
	reqSet2.AddCookie(&http.Cookie{Name: serverSessionCookieName, Value: rawSID})
	reqSet2.Header.Set("If-None-Match", etag)
	resSet2, err := http.DefaultClient.Do(reqSet2)
	if err != nil {
		t.Fatalf("conditional GET push/settings failed: %v", err)
	}
	bSet2, _ := io.ReadAll(resSet2.Body)
	_ = resSet2.Body.Close()
	if resSet2.StatusCode != http.StatusNotModified || len(bSet2) != 0 {
		t.Fatalf("conditional push/settings expected 304 empty body, got code=%d len=%d", resSet2.StatusCode, len(bSet2))
	}

	// 4. Real Node execution of SW pushsubscriptionchange: re-subscribes on rotation and falls back to agy-push-resync on 401
	if nodePath, err := exec.LookPath("node"); err == nil {
		swSrc := buildServiceWorkerJS()
		harness := `
const listeners = {};
let posted = [];
let clientMsgs = [];
let failSubPost = false;
globalThis.fetch = async (url, opts) => {
  if (url === '/api/server/push/vapid-key') return { ok: true, json: async () => ({ publicKey: 'BAECAwQFBgcICQoLDA0ODw' }) };
  if (url === '/api/server/push/subscribe') {
    if (failSubPost) return { ok: false, status: 401 };
    posted.push(JSON.parse(opts.body));
    return { ok: true };
  }
  return { ok: false, status: 404 };
};
globalThis.self = {
  location: { origin: 'https://anti.example.org' },
  addEventListener: (ev, fn) => { listeners[ev] = fn; },
  registration: {
    pushManager: {
      subscribe: async () => ({ toJSON: () => ({ endpoint: 'https://fcm.example.org/ep-2', keys: { p256dh: 'k1', auth: 'a1' } }) })
    }
  },
  clients: { matchAll: async () => [{ postMessage: (m) => clientMsgs.push(m) }] }
};
new Function(process.env.SW_SRC)();
(async () => {
  let w1 = null;
  listeners.pushsubscriptionchange({ waitUntil: (p) => { w1 = p; } });
  await w1;
  if (posted.length !== 1 || posted[0].endpoint !== 'https://fcm.example.org/ep-2') throw new Error('expected resubscribe POST');
  failSubPost = true;
  let w2 = null;
  listeners.pushsubscriptionchange({ waitUntil: (p) => { w2 = p; } });
  await w2;
  if (!clientMsgs.some(m => m && m.type === 'agy-push-resync')) throw new Error('expected agy-push-resync on 401');
})().catch((e) => { console.error(e); process.exit(1); });
`
		cmd := exec.Command(nodePath, "-e", harness)
		cmd.Env = append(cmd.Environ(), "SW_SRC="+swSrc)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("SW pushsubscriptionchange runtime test failed: %v\n%s", err, string(out))
		}
	}
}
