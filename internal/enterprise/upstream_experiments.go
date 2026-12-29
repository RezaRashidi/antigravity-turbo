package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const upstreamExperimentsTTL = 30 * time.Minute

// sanitizeExperimentsJSON keeps strictly non-PII experiment flag arrays so Enterprise users
// receive authentic Antigravity feature flags (GEMINI.md/rules discovery, MCP, skills, workflows)
// without ever leaking upstream account email, project ID, or user metadata.
func sanitizeExperimentsJSON(raw []byte, isFetchConfig bool) ([]byte, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, false
	}
	if isFetchConfig {
		clean := map[string]any{}
		if ec, ok := doc["experimentConfig"].(map[string]any); ok && ec != nil {
			ecClean := map[string]any{}
			if arr, okA := ec["experimentFlags"].([]any); okA {
				ecClean["experimentFlags"] = arr
			} else {
				ecClean["experimentFlags"] = []any{}
			}
			clean["experimentConfig"] = ecClean
		} else if arr, okA := doc["experimentFlags"].([]any); okA {
			clean["experimentConfig"] = map[string]any{"experimentFlags": arr}
		} else {
			return nil, false
		}
		out, err := marshalNoEscapeHTML(clean)
		return out, err == nil && len(out) > 0
	}

	clean := map[string]any{}
	if ids, ok := doc["experimentIds"].([]any); ok {
		clean["experimentIds"] = ids
	} else {
		clean["experimentIds"] = []any{}
	}
	if flags, ok := doc["flags"].([]any); ok {
		clean["flags"] = flags
	} else {
		clean["flags"] = []any{}
	}
	if ff, ok := doc["filteredFlags"].([]any); ok {
		clean["filteredFlags"] = ff
	}
	out, err := marshalNoEscapeHTML(clean)
	return out, err == nil && len(out) > 0
}

// GetExperimentsJSON returns a cached, PII-stripped upstream /v1internal:listExperiments snapshot
// (or /v1internal:fetchConfig when isFetchConfig is true) refreshed via singleflight every 30m.
func (p *IsolatedUpstreamPool) GetExperimentsJSON(ctx context.Context, preferred []string, isFetchConfig bool) []byte {
	if p == nil || p.store == nil {
		return nil
	}
	p.expMu.RLock()
	var cached []byte
	var cachedAt time.Time
	if isFetchConfig {
		cached, cachedAt = p.expCfgRaw, p.expCfgAt
	} else {
		cached, cachedAt = p.expListRaw, p.expListAt
	}
	if len(cached) > 0 && time.Since(cachedAt) < upstreamExperimentsTTL {
		cp := make([]byte, len(cached))
		copy(cp, cached)
		p.expMu.RUnlock()
		return cp
	}
	staleCopy := make([]byte, len(cached))
	copy(staleCopy, cached)
	p.expMu.RUnlock()

	sfKey := "exp:list"
	rpcPath := "/v1internal:listExperiments"
	if isFetchConfig {
		sfKey = "exp:config"
		rpcPath = "/v1internal:fetchConfig"
	}

	v, _, _ := p.sf.Do(sfKey, func() (any, error) {
		opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		cands, err := p.activeOrderedAccounts(opCtx, preferred, "")
		if err != nil || len(cands) == 0 {
			return staleCopy, nil
		}
		for _, cand := range cands {
			tok, tErr := p.getCachedAccessToken(opCtx, cand.ID, false)
			if tErr != nil || tok == "" {
				continue
			}
			proj := strings.TrimSpace(cand.ProjectID)
			if proj == "" {
				proj = "aicode-consumers"
			}
			reqBody, _ := json.Marshal(map[string]any{
				"project": proj,
				"metadata": map[string]string{
					"ideType":  "ANTIGRAVITY",
					"platform": canonicalClientPlatform(),
				},
			})
			req, rErr := http.NewRequestWithContext(opCtx, http.MethodPost, cloudCodeDailyOrigin+rpcPath, bytes.NewReader(reqBody))
			if rErr != nil {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", canonicalEnterpriseUA())
			req.Header.Set("Accept-Encoding", "gzip")
			if strings.EqualFold(cand.AuthMethod, "consumer") || strings.HasPrefix(cand.ClientID, "884354919052-") || strings.HasPrefix(cand.ClientID, "1071006060591-") {
				req.Header.Set("X-Aicode-Account-Track", "consumer")
			}
			resp, dErr := p.client().Do(req)
			if dErr != nil {
				continue
			}
			raw, _ := readDecodedBodyBounded(resp, 2<<20)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				continue
			}
			if clean, ok := sanitizeExperimentsJSON(raw, isFetchConfig); ok {
				p.expMu.Lock()
				if isFetchConfig {
					p.expCfgRaw = clean
					p.expCfgAt = time.Now()
				} else {
					p.expListRaw = clean
					p.expListAt = time.Now()
				}
				p.expMu.Unlock()
				return clean, nil
			}
		}
		return staleCopy, nil
	})
	out, _ := v.([]byte)
	return out
}
