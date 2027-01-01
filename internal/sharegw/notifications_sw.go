package sharegw

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strings"
	"sync"

	suiteassets "github.com/RezaRashidi/antigravity-suite-manager"
)

func buildManifestJSON() string {
	v := pwaIconVersion()
	return fmt.Sprintf(`{
  "id": "/",
  "name": "Antigravity Server",
  "short_name": "Antigravity",
  "description": "Remote Antigravity workspace",
  "start_url": "/",
  "scope": "/",
  "display": "standalone",
  "orientation": "any",
  "theme_color": "#ffffff",
  "background_color": "#ffffff",
  "prefer_related_applications": false,
  "icons": [
    {
      "src": "/_suite/icon-192.png?v=%s",
      "sizes": "192x192",
      "type": "image/png",
      "purpose": "any"
    },
    {
      "src": "/_suite/icon-192.png?v=%s",
      "sizes": "192x192",
      "type": "image/png",
      "purpose": "maskable"
    },
    {
      "src": "/_suite/icon-512.png?v=%s",
      "sizes": "512x512",
      "type": "image/png",
      "purpose": "any"
    },
    {
      "src": "/_suite/icon-512.png?v=%s",
      "sizes": "512x512",
      "type": "image/png",
      "purpose": "maskable"
    }
  ]
}
`, v, v, v, v)
}

var (
	iconCacheMu    sync.Mutex
	iconCache      = map[int][]byte{}
	badgeCacheMu   sync.Mutex
	badgeCache     = map[int][]byte{}
	faviconCacheMu sync.Mutex
	faviconCache   = map[int][]byte{}
	faviconURIMu   sync.Mutex
	faviconURIStr  string
	iconVerOnce    sync.Once
	iconVerStr     string
)

func pwaIconVersion() string {
	iconVerOnce.Do(func() {
		src := suiteassets.ServerIconPNG
		if len(src) == 0 {
			src = suiteassets.MasterIconPNG
		}
		sum := sha256.Sum256(src)
		iconVerStr = hex.EncodeToString(sum[:6])
	})
	return iconVerStr
}

// renderPWABadgePNG produces a transparent-background silhouette of the Antigravity logo
// (extracted from the dark official ServerIconPNG) for Android status-bar notification badges.
// Android uses only the alpha channel and tints the silhouette for light/dark status bars.
func renderPWABadgePNG(size int) []byte {
	badgeCacheMu.Lock()
	defer badgeCacheMu.Unlock()
	if cached, ok := badgeCache[size]; ok {
		return cached
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	srcBytes := suiteassets.ServerIconPNG
	fromDark := len(srcBytes) > 0
	if !fromDark {
		srcBytes = suiteassets.MasterIconPNG
	}
	if len(srcBytes) > 0 {
		if src, err := png.Decode(bytes.NewReader(srcBytes)); err == nil {
			pad := int(math.Round(float64(size) * 0.08))
			sb := src.Bounds()
			sw, sh := sb.Dx(), sb.Dy()
			dw, dh := size-2*pad, size-2*pad
			if sw > 0 && sh > 0 && dw > 0 && dh > 0 {
				for dy := 0; dy < dh; dy++ {
					sy0 := sb.Min.Y + (dy*sh)/dh
					sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((dy+1)*sh+dh-1)/dh))
					for dx := 0; dx < dw; dx++ {
						sx0 := sb.Min.X + (dx*sw)/dw
						sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((dx+1)*sw+dw-1)/dw))
						var aSum, lumSum, cnt uint64
						for sy := sy0; sy < sy1; sy++ {
							for sx := sx0; sx < sx1; sx++ {
								r, g, b, a := src.At(sx, sy).RGBA()
								aSum += uint64(a >> 8)
								lumSum += uint64((r>>8)*30+(g>>8)*59+(b>>8)*11) / 100
								cnt++
							}
						}
						if cnt == 0 || aSum == 0 {
							continue
						}
						avgA := float64(aSum) / float64(cnt)
						avgLum := float64(lumSum) / float64(cnt)
						var rawAlpha float64
						if fromDark {
							// Strip #121317 dark square background (lum ~18) so only the arch logo stays opaque.
							if avgLum > 30 {
								rawAlpha = math.Min(avgA, (avgLum-28.0)*2.4)
							}
						} else {
							rawAlpha = math.Min(avgA, 255.0-avgLum)
						}
						alpha := uint8(math.Min(255, math.Max(0, math.Round(rawAlpha))))
						if alpha > 24 {
							img.SetNRGBA(pad+dx, pad+dy, color.NRGBA{R: 255, G: 255, B: 255, A: alpha})
						}
					}
				}
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	out := buf.Bytes()
	badgeCache[size] = out
	return out
}

func compositeBoxDownsampledMaster(dst *image.NRGBA, src image.Image, padPx int) {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	db := dst.Bounds()
	dw := db.Dx() - 2*padPx
	dh := db.Dy() - 2*padPx
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return
	}
	for dy := 0; dy < dh; dy++ {
		sy0 := sb.Min.Y + (dy*sh)/dh
		sy1 := sb.Min.Y + ((dy+1)*sh+dh-1)/dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > sb.Max.Y {
			sy1 = sb.Max.Y
		}
		for dx := 0; dx < dw; dx++ {
			sx0 := sb.Min.X + (dx*sw)/dw
			sx1 := sb.Min.X + ((dx+1)*sw+dw-1)/dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > sb.Max.X {
				sx1 = sb.Max.X
			}
			var rSum, gSum, bSum, aSum, cnt uint64
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					r, g, b, a := src.At(sx, sy).RGBA()
					rSum += uint64(r >> 8)
					gSum += uint64(g >> 8)
					bSum += uint64(b >> 8)
					aSum += uint64(a >> 8)
					cnt++
				}
			}
			if cnt == 0 || aSum == 0 {
				continue
			}
			alpha := float64(aSum) / float64(cnt*255)
			// RGBA() returns alpha-premultiplied values; recover non-premultiplied src RGB safely.
			sr := math.Min(255, float64(rSum)/float64(cnt)/alpha)
			sg := math.Min(255, float64(gSum)/float64(cnt)/alpha)
			sbCol := math.Min(255, float64(bSum)/float64(cnt)/alpha)
			cur := dst.NRGBAAt(padPx+dx, padPx+dy)
			inv := 1.0 - alpha
			dst.SetNRGBA(padPx+dx, padPx+dy, color.NRGBA{
				R: uint8(math.Round(sr*alpha + float64(cur.R)*inv)),
				G: uint8(math.Round(sg*alpha + float64(cur.G)*inv)),
				B: uint8(math.Round(sbCol*alpha + float64(cur.B)*inv)),
				A: 255,
			})
		}
	}
}

func renderServerSquareIconPNG(size int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := color.NRGBA{R: 18, G: 19, B: 23, A: 255}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetNRGBA(x, y, bg)
		}
	}
	rawSrc := suiteassets.ServerIconPNG
	if len(rawSrc) == 0 {
		rawSrc = suiteassets.MasterIconPNG
	}
	if len(rawSrc) > 0 {
		if src, err := png.Decode(bytes.NewReader(rawSrc)); err == nil {
			compositeBoxDownsampledMaster(img, src, 0)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func renderPWAIconPNG(size int) []byte {
	iconCacheMu.Lock()
	defer iconCacheMu.Unlock()
	if cached, ok := iconCache[size]; ok {
		return cached
	}
	out := renderServerSquareIconPNG(size)
	iconCache[size] = out
	return out
}

// renderPWAFaviconPNG produces a downsampled official dark Antigravity icon for favicons, login, & splash.
func renderPWAFaviconPNG(size int) []byte {
	faviconCacheMu.Lock()
	defer faviconCacheMu.Unlock()
	if cached, ok := faviconCache[size]; ok {
		return cached
	}
	out := renderServerSquareIconPNG(size)
	faviconCache[size] = out
	return out
}

func officialFaviconDataURI() string {
	faviconURIMu.Lock()
	defer faviconURIMu.Unlock()
	if faviconURIStr != "" {
		return faviconURIStr
	}
	raw := renderPWAFaviconPNG(64)
	faviconURIStr = "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
	return faviconURIStr
}

func writeCachedPNG(w http.ResponseWriter, r *http.Request, data []byte) {
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("Content-Type", "image/png")
	if strings.TrimSpace(r.URL.Query().Get("v")) != "" {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("ETag", etag)
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && strings.Contains(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func buildServiceWorkerJS() string {
	suiteVer := suiteAssetBundleVersion()
	assetVer := suiteVer + "-" + pwaIconVersion() + "-b9"
	out := strings.ReplaceAll(serverServiceWorkerJS, "__ICON_VER__", fmt.Sprintf("%q", pwaIconVersion()))
	out = strings.ReplaceAll(out, "__MAIN_VER__", fmt.Sprintf("%q", mainJSSuiteVersion()))
	out = strings.ReplaceAll(out, "__SUITE_ASSET_VER__", fmt.Sprintf("%q", suiteVer))
	return strings.ReplaceAll(out, "__ASSET_VER__", fmt.Sprintf("%q", assetVer))
}

func writeETagText(w http.ResponseWriter, r *http.Request, contentType, body string, extraHeaders map[string]string) {
	raw := []byte(body)
	sum := sha256.Sum256(raw)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", etag)
	for k, v := range extraHeaders {
		w.Header().Set(k, v)
	}
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && strings.Contains(inm, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(raw)
}

func (s *Server) serveServiceWorkerJS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeETagText(w, r, "application/javascript; charset=utf-8", buildServiceWorkerJS(), map[string]string{
		"Service-Worker-Allowed": "/",
	})
}

func (s *Server) serveWebManifest(w http.ResponseWriter, r *http.Request) {
	writeETagText(w, r, "application/manifest+json; charset=utf-8", buildManifestJSON(), nil)
}

func (s *Server) servePWABadge(w http.ResponseWriter, r *http.Request, size int) {
	writeCachedPNG(w, r, renderPWABadgePNG(size))
}

func (s *Server) servePWAIcon(w http.ResponseWriter, r *http.Request, size int) {
	writeCachedPNG(w, r, renderPWAIconPNG(size))
}

func (s *Server) servePWAFavicon(w http.ResponseWriter, r *http.Request, size int) {
	writeCachedPNG(w, r, renderPWAFaviconPNG(size))
}
