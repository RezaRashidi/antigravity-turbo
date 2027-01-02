package enterprise

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/tidwall/gjson"
)

const minEnterpriseOutboundGzipBytes = 8192

var (
	retryDelayRe = regexp.MustCompile(`"retryDelay"\s*:\s*"(\d+(?:\.\d+)?)s"`)

	enterpriseGzipPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
			return w
		},
	}
)

// canonicalEnterpriseUA always emits the server's single consistent Antigravity User-Agent so
// multiple client OSes/versions never fan into one upstream Google consumer OAuth account.
func canonicalEnterpriseUA() string {
	return accounts.AuthenticUserAgent()
}

// canonicalClientPlatform returns the CloudCode ClientMetadata platform enum for this Hub host.
func canonicalClientPlatform() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "darwin/arm64":
		return "DARWIN_ARM64"
	case "darwin/amd64":
		return "DARWIN_AMD64"
	case "windows/amd64":
		return "WINDOWS_AMD64"
	case "windows/arm64":
		return "WINDOWS_ARM64"
	case "linux/arm64":
		return "LINUX_ARM64"
	default:
		return "LINUX_AMD64"
	}
}

// copySafeEnterpriseLSHeaders forwards ONLY an exact, non-fingerprinting allowlist of request headers
// (dropping X-Goog-User-Project, X-Goog-Api-Client, X-Goog-Ext-*, X-Client-*, Accept-Language,
// Authorization, Cookie, and X-Aicode-Account-Track) and namespaces X-Aicode-Trajectory-Id via HMAC UUIDv4.
func copySafeEnterpriseLSHeaders(dst, src http.Header, keys *KeyRing, accountID, userID string) {
	if dst == nil || src == nil {
		return
	}
	exactSafe := []string{
		"X-Goog-Request-Reason",
		"X-Vertex-Ai-Llm-Shared-Request-Type",
	}
	for _, hdr := range exactSafe {
		if v := strings.TrimSpace(src.Get(hdr)); v != "" {
			dst.Set(hdr, v)
		}
	}
	if keys != nil {
		for _, idHdr := range []string{
			"X-Aicode-Trajectory-Id",
			"X-Aicode-Conversation-Id",
			"X-Aicode-Request-Id",
			"X-Aicode-Prompt-Id",
			"X-Cloudaicompanion-Trace-Id",
		} {
			if v := strings.TrimSpace(src.Get(idHdr)); v != "" {
				dst.Set(idHdr, keys.HMACSessionUUID(accountID, userID, v))
			}
		}
	}
	dst.Set("Accept-Language", "en-US")
}

func setOptionalTimestamp(m map[string]any, key, val string) {
	if s := strings.TrimSpace(val); s != "" {
		m[key] = s
	}
}

func marshalNoEscapeHTML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// rewriteCloudCodeBodyForAccount normalizes client identity fields (userAgent, metadata, sessionId),
// strips client-only/snake_case bypass fields, rewrites project ONLY when schema permits,
// and injects/clamps maxOutputTokens & thinkingBudget while preserving exact unescaped JSON bytes
// (including thoughtSignature for Gemini 3/4 & Claude tool-calling) for Prompt Cache parity.
func rewriteCloudCodeBodyForAccount(rawBody []byte, targetProject string, maxOutputCap int, isGen bool, keys *KeyRing, accountID, userID string, convID ...string) []byte {
	return rewriteCloudCodeBodyForAccountWithUA(rawBody, targetProject, maxOutputCap, isGen, keys, accountID, userID, canonicalEnterpriseUA(), convID...)
}

func rewriteCloudCodeBodyForAccountWithUA(rawBody []byte, targetProject string, maxOutputCap int, isGen bool, keys *KeyRing, accountID, userID, effectiveUA string, convID ...string) []byte {
	if len(rawBody) == 0 {
		return rawBody
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &top); err != nil || top == nil {
		return rawBody
	}
	changed := false
	tp := strings.TrimSpace(targetProject)
	uaVal := strings.TrimSpace(effectiveUA)
	if uaVal == "" {
		uaVal = canonicalEnterpriseUA()
	}

	for _, stripKey := range []string{
		"cascadeId", "cascade_id", "conversationId", "conversation_id",
		"requestId", "request_id", "user_prompt_id", "trajectoryId",
		"clientMetadata", "client_metadata",
		"cloudaicompanionProject", "cloudaicompanion_project", "user_agent",
	} {
		if _, ok := top[stripKey]; ok {
			delete(top, stripKey)
			changed = true
		}
	}
	if tp != "" {
		if _, hasProj := top["project"]; isGen || hasProj {
			quoted, _ := marshalNoEscapeHTML(tp)
			top["project"] = json.RawMessage(quoted)
			changed = true
		}
	}
	if _, hasUA := top["userAgent"]; hasUA {
		uaQ, _ := marshalNoEscapeHTML(uaVal)
		top["userAgent"] = json.RawMessage(uaQ)
		changed = true
	}
	if metaRaw, hasMeta := top["metadata"]; hasMeta {
		trimmedMeta := bytes.TrimSpace(metaRaw)
		if len(trimmedMeta) > 0 && trimmedMeta[0] == '{' {
			// Replace metadata with ONLY canonical server fields so heterogeneous user OS/ideVersion/pluginVersion/cascadeId never leak.
			canonMeta := map[string]string{
				"ideType":  "ANTIGRAVITY",
				"platform": canonicalClientPlatform(),
			}
			if mb, err := marshalNoEscapeHTML(canonMeta); err == nil {
				top["metadata"] = json.RawMessage(mb)
				changed = true
			}
		}
	}

	cid := ""
	if len(convID) > 0 {
		cid = strings.TrimSpace(convID[0])
	}
	if reqRaw, ok := top["request"]; ok && len(reqRaw) > 0 {
		hasInnerProj := tp != "" && (gjson.GetBytes(reqRaw, "project").Exists() || gjson.GetBytes(reqRaw, "cloudaicompanionProject").Exists() || gjson.GetBytes(reqRaw, "cloudaicompanion_project").Exists())
		hasInnerSess := keys != nil && (gjson.GetBytes(reqRaw, "sessionId").Exists() || gjson.GetBytes(reqRaw, "session_id").Exists() || cid != "")
		hasInnerMetaLeak := gjson.GetBytes(reqRaw, "cascadeId").Exists() || gjson.GetBytes(reqRaw, "cascade_id").Exists() || gjson.GetBytes(reqRaw, "metadata").Exists() || gjson.GetBytes(reqRaw, "clientMetadata").Exists() || gjson.GetBytes(reqRaw, "client_metadata").Exists() || gjson.GetBytes(reqRaw, "requestId").Exists() || gjson.GetBytes(reqRaw, "request_id").Exists()
		hasSnakeBypass := gjson.GetBytes(reqRaw, "generation_config").Exists() || gjson.GetBytes(reqRaw, "thinking_config").Exists() || (isGen && gjson.GetBytes(reqRaw, "model").Exists())
		needCap := isGen && maxOutputCap > 0
		if hasInnerProj || hasInnerSess || hasInnerMetaLeak || hasSnakeBypass || needCap {
			var inner map[string]json.RawMessage
			if json.Unmarshal(reqRaw, &inner) == nil && inner != nil {
				if isGen {
					delete(inner, "model")
				}
				for _, k := range []string{"cloudaicompanion_project", "cascadeId", "cascade_id", "metadata", "clientMetadata", "client_metadata", "requestId", "request_id"} {
					delete(inner, k)
				}
				if hasInnerProj {
					quoted, _ := marshalNoEscapeHTML(tp)
					if _, exists := inner["project"]; exists {
						inner["project"] = json.RawMessage(quoted)
					}
					if _, exists := inner["cloudaicompanionProject"]; exists {
						inner["cloudaicompanionProject"] = json.RawMessage(quoted)
					}
				}
				if hasInnerSess {
					rawSID := strings.TrimSpace(gjson.GetBytes(reqRaw, "sessionId").String())
					if rawSID == "" {
						rawSID = strings.TrimSpace(gjson.GetBytes(reqRaw, "session_id").String())
					}
					if rawSID == "" {
						rawSID = cid
					}
					delete(inner, "session_id")
					if rawSID != "" {
						nsQ, _ := marshalNoEscapeHTML(keys.HMACSessionUUID(accountID, userID, rawSID))
						inner["sessionId"] = json.RawMessage(nsQ)
					}
				}
				// Merge/remove snake_case generation_config & thinking_config aliases and strictly enforce maxOutputCap.
				if needCap || hasSnakeBypass {
					gc := map[string]any{}
					if gcRaw, ok := inner["generationConfig"]; ok {
						_ = json.Unmarshal(gcRaw, &gc)
					}
					if gcSnake, ok := inner["generation_config"]; ok {
						var sc map[string]any
						if json.Unmarshal(gcSnake, &sc) == nil {
							for k, v := range sc {
								if _, exists := gc[k]; !exists {
									gc[k] = v
								}
							}
						}
						delete(inner, "generation_config")
					}
					if v, ok := gc["max_output_tokens"]; ok {
						if _, exists := gc["maxOutputTokens"]; !exists {
							gc["maxOutputTokens"] = v
						}
						delete(gc, "max_output_tokens")
					}
					if needCap {
						curMax := 0
						if v, ok := gc["maxOutputTokens"].(float64); ok {
							curMax = int(v)
						}
						if curMax <= 0 || curMax > maxOutputCap {
							gc["maxOutputTokens"] = maxOutputCap
						}
						// Clamp thinkingBudget / thinking_budget as well so thinking cannot bypass output cap.
						for _, tk := range []string{"thinkingConfig", "thinking_config"} {
							if tc, ok := gc[tk].(map[string]any); ok {
								for _, bk := range []string{"thinkingBudget", "thinking_budget"} {
									if bv, ok := tc[bk].(float64); ok && int(bv) > maxOutputCap {
										tc[bk] = maxOutputCap
									}
								}
								if tk == "thinking_config" {
									if _, exists := gc["thinkingConfig"]; !exists {
										gc["thinkingConfig"] = tc
									}
									delete(gc, tk)
								}
							}
						}
					}
					if len(gc) > 0 {
						if b, err := marshalNoEscapeHTML(gc); err == nil {
							inner["generationConfig"] = json.RawMessage(b)
						}
					}
					delete(inner, "thinking_config")
				}
				if b, err := marshalNoEscapeHTML(inner); err == nil {
					top["request"] = json.RawMessage(b)
					changed = true
				}
			}
		}
	}
	if !changed {
		return rawBody
	}
	out, err := marshalNoEscapeHTML(top)
	if err != nil {
		return rawBody
	}
	return out
}

// compressEnterpriseGzip compresses large CloudCode generation payloads using a pooled gzip.Writer.
func compressEnterpriseGzip(raw []byte) ([]byte, bool) {
	if len(raw) < minEnterpriseOutboundGzipBytes {
		return nil, false
	}
	var buf bytes.Buffer
	buf.Grow(len(raw) / 4)
	gz := enterpriseGzipPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, wErr := gz.Write(raw)
	cErr := gz.Close()
	gz.Reset(io.Discard)
	enterpriseGzipPool.Put(gz)
	if wErr != nil || cErr != nil || buf.Len() >= len(raw) {
		return nil, false
	}
	return buf.Bytes(), true
}

func parseRetryCooldown(body []byte, fallback time.Duration) time.Duration {
	if m := retryDelayRe.FindSubmatch(body); len(m) == 2 {
		if secs, err := strconv.ParseFloat(string(m[1]), 64); err == nil && secs > 0 && secs <= 3600 {
			return time.Duration(secs*1000) * time.Millisecond
		}
	}
	return fallback
}

func capRuntime429Cooldown(d time.Duration) time.Duration {
	if d <= 0 {
		return 30 * time.Second
	}
	if d < 5*time.Second {
		return 5 * time.Second
	}
	if d > 10*time.Minute {
		return 10 * time.Minute
	}
	return d
}

// filterAuthenticCatalogJSON takes Google's full authentic /v1internal:fetchAvailableModels response,
// preserves all model capabilities, sorts, and tiered routes, filters strictly to snap.AllowedModels,
// and rewrites ONLY each model's quotaInfo with the user's personal quota.
func filterAuthenticCatalogJSON(rawCatalog []byte, snap UserQuotaSnapshot) ([]byte, bool) {
	if len(rawCatalog) == 0 {
		return nil, false
	}
	var doc map[string]any
	if err := json.Unmarshal(rawCatalog, &doc); err != nil || doc == nil {
		return nil, false
	}
	rawModels, ok := doc["models"].(map[string]any)
	if !ok || len(rawModels) == 0 {
		return nil, false
	}
	allowedSet := make(map[string]bool, len(snap.AllowedModels))
	for _, id := range snap.AllowedModels {
		allowedSet[id] = true
	}
	mqByID := make(map[string]ModelQuotaView, len(snap.ModelQuotas))
	for _, mq := range snap.ModelQuotas {
		mqByID[mq.ModelID] = mq
	}

	filteredModels := make(map[string]any, len(allowedSet))
	firstAllowed := ""
	for id, val := range rawModels {
		if !allowedSet[id] {
			continue
		}
		if firstAllowed == "" {
			firstAllowed = id
		}
		entry, _ := val.(map[string]any)
		if entry == nil {
			entry = map[string]any{"displayName": id}
		}
		cloned := make(map[string]any, len(entry)+1)
		for k, v := range entry {
			cloned[k] = v
		}
		if mq, hasMQ := mqByID[id]; hasMQ {
			qi := map[string]any{
				"remainingFraction": mq.RemainingFraction,
			}
			setOptionalTimestamp(qi, "resetTime", mq.ResetTime)
			cloned["quotaInfo"] = qi
		}
		filteredModels[id] = cloned
	}
	doc["models"] = filteredModels

	if defID, ok := doc["defaultAgentModelId"].(string); ok && defID != "" && !allowedSet[defID] && firstAllowed != "" {
		doc["defaultAgentModelId"] = firstAllowed
	}

	filterSorts := func(key string) {
		sorts, ok := doc[key].([]any)
		if !ok {
			return
		}
		keptSorts := make([]any, 0, len(sorts))
		for _, sRaw := range sorts {
			sMap, ok := sRaw.(map[string]any)
			if !ok {
				continue
			}
			groups, ok := sMap["groups"].([]any)
			if !ok {
				keptSorts = append(keptSorts, sMap)
				continue
			}
			keptGroups := make([]any, 0, len(groups))
			for _, gRaw := range groups {
				gMap, ok := gRaw.(map[string]any)
				if !ok {
					continue
				}
				mids, ok := gMap["modelIds"].([]any)
				if !ok {
					continue
				}
				keptMids := make([]any, 0, len(mids))
				for _, mRaw := range mids {
					if mid, ok := mRaw.(string); ok && allowedSet[mid] {
						keptMids = append(keptMids, mid)
					}
				}
				if len(keptMids) > 0 {
					gc := make(map[string]any, len(gMap))
					for k, v := range gMap {
						gc[k] = v
					}
					gc["modelIds"] = keptMids
					keptGroups = append(keptGroups, gc)
				}
			}
			if len(keptGroups) > 0 {
				sc := make(map[string]any, len(sMap))
				for k, v := range sMap {
					sc[k] = v
				}
				sc["groups"] = keptGroups
				keptSorts = append(keptSorts, sc)
			}
		}
		doc[key] = keptSorts
	}
	filterSorts("agentModelSorts")
	filterSorts("battleModeModelSorts")

	filterStrList := func(key string, fallbackFirst bool) {
		arr, ok := doc[key].([]any)
		if !ok {
			return
		}
		out := make([]any, 0, len(arr))
		for _, x := range arr {
			if s, ok := x.(string); ok && allowedSet[s] {
				out = append(out, s)
			}
		}
		if fallbackFirst && len(arr) > 0 && len(out) == 0 && firstAllowed != "" {
			out = append(out, firstAllowed)
		}
		doc[key] = out
	}
	for _, k := range []string{
		"commandModelIds", "tabModelIds", "commitMessageModelIds", "mqueryModelIds",
		"imageGenerationModelIds", "audioTranscriptionModelIds",
		"musicGenerationModelIds", "ttsModelIds",
	} {
		filterStrList(k, false)
	}
	filterStrList("webSearchModelIds", true)

	if tiered, ok := doc["tieredModelIds"].(map[string]any); ok {
		for tierK, v := range tiered {
			if arr, isArr := v.([]any); isArr {
				kept := make([]any, 0, len(arr))
				for _, item := range arr {
					if s, ok := item.(string); ok && allowedSet[s] {
						kept = append(kept, s)
					}
				}
				if len(kept) == 0 && firstAllowed != "" {
					kept = append(kept, firstAllowed)
				}
				tiered[tierK] = kept
			} else if s, isStr := v.(string); isStr && s != "" && !allowedSet[s] && firstAllowed != "" {
				tiered[tierK] = firstAllowed
			}
		}
	}
	if gm, ok := doc["groupedModels"].(map[string]any); ok {
		for gk := range gm {
			if !allowedSet[gk] {
				delete(gm, gk)
			}
		}
	}

	outBytes, err := json.Marshal(doc)
	if err != nil {
		return nil, false
	}
	return outBytes, true
}
