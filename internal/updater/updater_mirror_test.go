package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

func mockExecutablePayload() []byte {
	var hdr []byte
	switch runtime.GOOS {
	case "windows":
		hdr = []byte{'M', 'Z', 0x90, 0x00}
	case "darwin":
		hdr = []byte{0xcf, 0xfa, 0xed, 0xfe}
	default:
		hdr = []byte{0x7f, 'E', 'L', 'F'}
	}
	return append(hdr, bytes.Repeat([]byte("ANTIGRAVITY-MIRROR-BIN"), 64)...)
}

func TestUpdaterMirrorOriginAllowlistAndDownloadSHA256(t *testing.T) {
	defer netprobe.EnableTestLoopback()()

	validBin := mockExecutablePayload()
	sumBytes := sha256.Sum256(validBin)
	validSHA := hex.EncodeToString(sumBytes[:])
	badMagicBin := bytes.Repeat([]byte("NOT-AN-EXECUTABLE"), 64)
	badMagicSum := sha256.Sum256(badMagicBin)
	badMagicSHA := hex.EncodeToString(badMagicSum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer agy_ent_mirror_tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/enterprise/api/client/update/turbo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"latest_version":"99.8.0","asset_name":"antigravity-turbo-test","sha256":"` + validSHA + `","download_url":"` + srv.URL + `/enterprise/api/client/update/download?asset=antigravity-turbo-test","release_notes_url":"https://github.com/example/repo/releases/tag/v99.8.0"}`))
		case "/enterprise/api/client/update/patch-versions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"patches":{"selector":{"label":"Selector","version":"99.0.0","targets":["app","ide"]}}}`))
		case "/enterprise/api/client/update/download":
			switch r.URL.Query().Get("asset") {
			case "antigravity-turbo-test":
				_, _ = w.Write(validBin)
			case "bad-magic":
				_, _ = w.Write(badMagicBin)
			case "redirect-evil":
				http.Redirect(w, r, "https://evil.example.org/enterprise/api/client/update/download?asset=x", http.StatusFound)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	opts := Options{
		MirrorBaseURL:      srv.URL,
		MirrorBearerToken:  "agy_ent_mirror_tok",
		MirrorAllowLANHTTP: true,
	}

	// 1. CheckSelfWithOptions queries Enterprise Hub mirror directly (zero GitHub access).
	res := CheckSelfWithOptions(context.Background(), opts)
	if !res.UpdateAvailable || res.LatestVersion != "99.8.0" || res.AssetName != "antigravity-turbo-test" ||
		res.SHA256 != validSHA || res.Source != "enterprise_mirror" || !strings.HasPrefix(res.DownloadURL, srv.URL) {
		t.Fatalf("unexpected mirror CheckSelf result: %+v", res)
	}

	// 2. FetchRemotePatchRegistryWithOptions uses mirror patch-versions endpoint.
	reg, err := FetchRemotePatchRegistryWithOptions(context.Background(), opts)
	if err != nil || reg["selector"].Version != "99.0.0" {
		t.Fatalf("unexpected mirror patch registry: %+v err=%v", reg, err)
	}

	// 3. Mirror URL validation allowlists ONLY exact configured Hub origin + /enterprise/api/client/update/.
	hubOpts := Options{MirrorBaseURL: "https://hub.example.org:8443"}
	mCtx := withUpdateTransportContext(context.Background(), hubOpts)
	if err := validateUpdateFetchURLWithProxy(mCtx, "https://hub.example.org:8443/enterprise/api/client/update/download?asset=a", ""); err != nil {
		t.Fatalf("expected exact mirror origin allowed, got err=%v", err)
	}
	for _, bad := range []string{
		"http://hub.example.org:8443/enterprise/api/client/update/download?asset=a",  // scheme downgrade
		"https://hub.example.org:8443/enterprise/v1internal:generateContent",         // wrong path prefix
		"https://evil.example.org/enterprise/api/client/update/download?asset=a",     // wrong host
		"https://hub.example.org:9443/enterprise/api/client/update/download?asset=a", // wrong port
	} {
		if err := validateUpdateFetchURLWithProxy(mCtx, bad, ""); err == nil {
			t.Fatalf("expected mirror validator to reject %q", bad)
		}
	}

	// 4. DownloadMirrorBinary enforces mandatory SHA-256, executable magic, safe asset name, and same-origin redirects.
	dst := filepath.Join(t.TempDir(), "antigravity-turbo")
	if err := DownloadMirrorBinary(context.Background(), opts, "antigravity-turbo-test", validSHA, dst); err != nil {
		t.Fatalf("DownloadMirrorBinary valid failed: %v", err)
	}
	gotBytes, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(gotBytes, validBin) {
		t.Fatalf("downloaded binary content mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// Mismatched SHA-256 must fail and leave no partial output.
	badDst := filepath.Join(t.TempDir(), "bad-sha")
	if err := DownloadMirrorBinary(context.Background(), opts, "antigravity-turbo-test", strings.Repeat("0", 64), badDst); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	if _, err := os.Stat(badDst); !os.IsNotExist(err) {
		t.Fatal("expected failed SHA-256 download not to create destination")
	}

	// Missing SHA-256 must fail closed.
	if err := DownloadMirrorBinary(context.Background(), opts, "antigravity-turbo-test", "", badDst); err == nil {
		t.Fatal("expected missing SHA-256 rejected")
	}

	// Non-executable magic must fail.
	if err := DownloadMirrorBinary(context.Background(), opts, "bad-magic", badMagicSHA, badDst); err == nil {
		t.Fatal("expected invalid executable magic rejected")
	}

	// Path traversal asset name must fail.
	if err := DownloadMirrorBinary(context.Background(), opts, "../escape", validSHA, badDst); err == nil {
		t.Fatal("expected path traversal asset rejected")
	}

	// Cross-origin redirect must fail.
	if err := DownloadMirrorBinary(context.Background(), opts, "redirect-evil", validSHA, badDst); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected cross-origin redirect rejected, got %v", err)
	}

	// 5. Sinkhole error rewriting recognizes 10.10.34.34-36 cleanly.
	for _, ip := range []string{"10.10.34.34", "10.10.34.35", "10.10.34.36"} {
		wrapped := rewriteSinkholeError(errors.New("refusing SSRF dial to disallowed IP " + ip))
		if wrapped == nil || !strings.Contains(wrapped.Error(), "international internet unreachable (ISP sinkhole)") {
			t.Fatalf("expected sinkhole rewrite for %s, got %v", ip, wrapped)
		}
	}
}
