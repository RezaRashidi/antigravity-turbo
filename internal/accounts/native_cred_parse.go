package accounts

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

func readWindowsAppStorageEmail(appDataDir string) string {
	if strings.TrimSpace(appDataDir) == "" {
		return ""
	}
	return readNativeFallbackEmail([]string{appDataDir})
}

func readNativeFallbackEmail(configRoots []string) string {
	appDirs := []string{"Antigravity", "Antigravity IDE", "Antigravity - Insiders", "antigravity", "antigravity-ide"}
	return readNativeFallbackEmailInDirs(configRoots, appDirs)
}

func readNativeFallbackEmailForSource(sourcePath string) string {
	low := strings.ToLower(filepath.ToSlash(sourcePath))
	roots := nativeConfigRoots()
	var preferred []string
	switch {
	case strings.Contains(low, "antigravity ide") || strings.Contains(low, "antigravity-ide"):
		preferred = []string{"Antigravity IDE", "antigravity-ide"}
	case strings.Contains(low, "/antigravity/") || strings.Contains(low, "/.gemini/"):
		preferred = []string{"Antigravity", "antigravity"}
	}
	if len(preferred) > 0 {
		if em := readNativeFallbackEmailInDirs(roots, preferred); em != "" {
			return em
		}
	}
	return readNativeFallbackEmail(roots)
}

func readNativeFallbackEmailInDirs(configRoots, appDirs []string) string {
	for _, root := range configRoots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		// 1. Explicit onboarding/login keys in app_storage.json (never scan arbitrary strings containing '@').
		for _, appName := range appDirs {
			p := filepath.Join(root, appName, "app_storage.json")
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
			var obj map[string]any
			if json.Unmarshal(raw, &obj) != nil || obj == nil {
				continue
			}
			for _, k := range []string{
				"agy.onboarding.lastLoginUsername",
				"jetski.onboarding.lastLoginUsername",
				"antigravity.onboarding.lastLoginUsername",
				"lastLoginUsername",
				"email",
			} {
				if v, ok := obj[k].(string); ok {
					em := strings.TrimSpace(v)
					if strings.Contains(em, "@") {
						return em
					}
				}
			}
		}
		// 2. state.vscdb: modern userStatus protobuf first, legacy antigravityAuthStatus only if missing.
		for _, appName := range appDirs {
			dbPath := filepath.Join(root, appName, "User", "globalStorage", "state.vscdb")
			items, err := readSQLiteItemTableKeys(dbPath, []string{"antigravityAuthStatus", "antigravityUnifiedStateSync.userStatus"})
			if err != nil {
				continue
			}
			if usB64 := strings.TrimSpace(items["antigravityUnifiedStateSync.userStatus"]); usB64 != "" {
				if _, em := decodeUnifiedUserStatusProtobuf(usB64); strings.Contains(em, "@") {
					return em
				}
			}
			if authRaw := strings.TrimSpace(items["antigravityAuthStatus"]); authRaw != "" {
				var authObj struct{ Email string }
				if json.Unmarshal([]byte(authRaw), &authObj) == nil && strings.Contains(strings.TrimSpace(authObj.Email), "@") {
					return strings.TrimSpace(authObj.Email)
				}
			}
		}
	}
	return ""
}

func decodeCredentialTextCandidates(blob []byte) []string {
	if len(blob) == 0 {
		return nil
	}
	var out []string
	trimUtf8 := strings.TrimSpace(strings.TrimPrefix(string(bytes.TrimRight(blob, "\x00")), "\ufeff"))
	if trimUtf8 != "" {
		out = append(out, trimUtf8)
	}
	// Try UTF-16LE decoding if blob has even byte count and NUL interleaving typical of Win32 UTF-16 blobs.
	if len(blob) >= 4 && len(blob)%2 == 0 {
		hasNul := false
		for i := 1; i < len(blob) && i < 64; i += 2 {
			if blob[i] == 0 {
				hasNul = true
				break
			}
		}
		if hasNul {
			u16 := make([]uint16, len(blob)/2)
			for i := 0; i < len(u16); i++ {
				u16[i] = uint16(blob[2*i]) | (uint16(blob[2*i+1]) << 8)
			}
			trimU16 := strings.TrimSpace(strings.TrimPrefix(strings.TrimRight(string(utf16.Decode(u16)), "\x00"), "\ufeff"))
			if trimU16 != "" && trimU16 != trimUtf8 {
				out = append(out, trimU16)
			}
		}
	}
	return out
}

func isAntigravityCredTarget(targetName string) bool {
	low := strings.ToLower(strings.TrimSpace(targetName))
	// Reject third-party plugin / MCP OAuth tokens stored under antigravity.plugins:*
	// (e.g. Figma/GitHub/Notion/Slack MCP OAuth) so they never poison Google OAuth accounts.
	for _, deny := range []string{
		"antigravity.plugins",
		"mcp-oauth",
		"/mcp",
		":plugins:",
		":plugin:",
		"figma",
		"notion",
		"linear",
		"slack",
		"stripe",
		"sentry",
		"atlassian",
		"jira",
		"gitlab",
		"github",
		"vercel",
		"supabase",
		"cosyauth",
		"semgrep",
		"microsoft-authentication",
	} {
		if strings.Contains(low, deny) {
			return false
		}
	}
	return strings.Contains(low, "antigravity") ||
		strings.Contains(low, "jetski") ||
		strings.Contains(low, "agy") ||
		strings.Contains(low, "google-oauth") ||
		strings.Contains(low, "codeassist")
}

func isValidGoogleOAuthAccessToken(tok string) bool {
	return strings.HasPrefix(strings.TrimSpace(tok), "ya29.")
}

func isValidGoogleOAuthRefreshToken(tok string) bool {
	return strings.HasPrefix(strings.TrimSpace(tok), "1//")
}

func parseOSKeyringBlob(sourcePrefix, targetName string, blob []byte, userHint string, fallbackEmail string) (nativeAccountCandidate, bool) {
	cand, ok := parseWindowsCredBlob(targetName, blob, userHint, fallbackEmail)
	if !ok {
		return nativeAccountCandidate{}, false
	}
	if sourcePrefix != "" {
		cand.SourcePath = sourcePrefix + ":" + targetName
		if sourcePrefix != "wincred" && cand.AuthMethod == "native_credman" {
			cand.AuthMethod = "native_keyring"
		}
	}
	return cand, true
}

func parseWindowsCredBlob(targetName string, blob []byte, userHint string, fallbackEmail string) (nativeAccountCandidate, bool) {
	if len(blob) == 0 {
		return nativeAccountCandidate{}, false
	}
	texts := decodeCredentialTextCandidates(blob)
	targetMatchesApp := isAntigravityCredTarget(targetName)

	pickEmail := func(explicit string) string {
		em := strings.TrimSpace(explicit)
		if strings.Contains(em, "@") {
			return em
		}
		if strings.Contains(userHint, "@") && targetMatchesApp {
			return strings.TrimSpace(userHint)
		}
		if strings.Contains(fallbackEmail, "@") {
			return strings.TrimSpace(fallbackEmail)
		}
		return ""
	}

	for _, txt := range texts {
		if targetMatchesApp && strings.HasPrefix(txt, "{") {
			var doc map[string]any
			if json.Unmarshal([]byte(txt), &doc) == nil && doc != nil {
				tokMap, _ := doc["token"].(map[string]any)
				if tokMap == nil {
					tokMap = doc
				}
				accTok, _ := tokMap["access_token"].(string)
				if accTok == "" {
					accTok, _ = tokMap["accessToken"].(string)
				}
				refTok, _ := tokMap["refresh_token"].(string)
				if refTok == "" {
					refTok, _ = tokMap["refreshToken"].(string)
				}
				idTok, _ := doc["id_token"].(string)
				if idTok == "" {
					idTok, _ = tokMap["id_token"].(string)
				}
				if idTok == "" {
					idTok, _ = tokMap["idToken"].(string)
				}
				tokType, _ := tokMap["token_type"].(string)
				if tokType == "" {
					tokType = "Bearer"
				}
				// Defense in depth: ignore non-Google OAuth tokens (e.g. figu_/figur_ Figma tokens) and bridge tokens.
				if accTok != "" && (!isValidGoogleOAuthAccessToken(accTok) || IsEnterpriseBridgeToken(accTok)) {
					accTok = ""
				}
				if refTok != "" && !isValidGoogleOAuthRefreshToken(refTok) {
					refTok = ""
				}
				if accTok == "" && refTok == "" {
					continue
				}
				exp := parseAnyExpiryTimestamp(tokMap["expiry_timestamp"])
				if exp == 0 {
					exp = parseAnyExpiryTimestamp(tokMap["expiry"])
				}
				if exp == 0 {
					exp = parseAnyExpiryTimestamp(tokMap["expiryTimestamp"])
				}
				em, _ := doc["email"].(string)
				if em == "" {
					em, _ = doc["id_token_email"].(string)
				}
				if em == "" {
					em, _ = tokMap["email"].(string)
				}
				if em == "" && idTok != "" {
					em = extractEmailFromJWT(idTok)
				}
				em = pickEmail(em)
				if em == "" || IsEnterpriseBridgeEmail(em) {
					continue
				}
				name, _ := doc["name"].(string)
				authMethod, _ := doc["auth_method"].(string)
				if authMethod == "" {
					authMethod = "native_credman"
				}
				return nativeAccountCandidate{
					Email:           em,
					Name:            strings.TrimSpace(name),
					AccessToken:     strings.TrimSpace(accTok),
					RefreshToken:    strings.TrimSpace(refTok),
					TokenType:       strings.TrimSpace(tokType),
					ExpiryTimestamp: exp,
					IDToken:         strings.TrimSpace(idTok),
					AuthMethod:      authMethod,
					SourcePath:      "wincred:" + targetName,
				}, true
			}
		}

		// Try unified OAuth protobuf base64 stored directly inside Windows Credential Manager.
		if targetMatchesApp && (strings.HasPrefix(txt, "Cg") || strings.Contains(txt, "1//")) {
			if accTok, tokType, refTok, exp := decodeUnifiedOAuthProtobuf(txt); accTok != "" || refTok != "" {
				em := pickEmail("")
				if em != "" {
					return nativeAccountCandidate{
						Email:           em,
						AccessToken:     accTok,
						RefreshToken:    refTok,
						TokenType:       tokType,
						ExpiryTimestamp: exp,
						AuthMethod:      "native_credman",
						SourcePath:      "wincred:" + targetName,
					}, true
				}
			}
		}

		if targetMatchesApp && strings.HasPrefix(txt, "ya29.") && !strings.ContainsAny(txt, " \r\n\t") {
			if em := pickEmail(""); em != "" {
				return nativeAccountCandidate{
					Email:       em,
					AccessToken: txt,
					TokenType:   "Bearer",
					AuthMethod:  "native_credman",
					SourcePath:  "wincred:" + targetName,
				}, true
			}
		}
		if targetMatchesApp && strings.HasPrefix(txt, "1//") && !strings.ContainsAny(txt, " \r\n\t") {
			if em := pickEmail(""); em != "" {
				return nativeAccountCandidate{
					Email:        em,
					RefreshToken: txt,
					TokenType:    "Bearer",
					AuthMethod:   "native_credman",
					SourcePath:   "wincred:" + targetName,
				}, true
			}
		}
	}
	return nativeAccountCandidate{}, false
}

type jetskiTokenFields struct {
	Email        string `json:"email"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ClientID     string `json:"client_id"`
	ExpiryTS     int64  `json:"expiry_timestamp"`
	ExpiryAny    any    `json:"expiry"`
}

func parseJetskiTokenFile(fp string) (nativeAccountCandidate, bool) {
	raw, err := os.ReadFile(fp)
	if err != nil {
		return nativeAccountCandidate{}, false
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var obj struct {
		jetskiTokenFields
		IDTokenEmail string             `json:"id_token_email"`
		WriterID     string             `json:"writer_id"`
		Name         string             `json:"name"`
		IDToken      string             `json:"id_token"`
		AuthMethod   string             `json:"auth_method"`
		Unified      any                `json:"unified"`
		Token        *jetskiTokenFields `json:"token"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return nativeAccountCandidate{}, false
	}
	if obj.WriterID == EnterpriseBridgeWriterID || IsEnterpriseBridgeEmail(obj.Email) || IsEnterpriseBridgeEmail(obj.IDTokenEmail) {
		return nativeAccountCandidate{}, false
	}
	em := nonEmptyOr(obj.Email, obj.IDTokenEmail)
	if em == "" && obj.Token != nil {
		em = strings.TrimSpace(obj.Token.Email)
	}
	if em == "" && obj.IDToken != "" {
		em = extractEmailFromJWT(obj.IDToken)
	}
	accTok, refTok, tokType, cid, exp := obj.AccessToken, obj.RefreshToken, obj.TokenType, obj.ClientID, obj.ExpiryTS
	if exp == 0 && obj.ExpiryAny != nil {
		exp = parseAnyExpiryTimestamp(obj.ExpiryAny)
	}
	if t := obj.Token; t != nil {
		accTok, refTok, tokType, cid = nonEmptyOr(t.AccessToken, accTok), nonEmptyOr(t.RefreshToken, refTok), nonEmptyOr(t.TokenType, tokType), nonEmptyOr(t.ClientID, cid)
		if t.ExpiryTS > 0 {
			exp = t.ExpiryTS
		} else if t.ExpiryAny != nil {
			if e := parseAnyExpiryTimestamp(t.ExpiryAny); e > 0 {
				exp = e
			}
		}
	}
	if accTok == "" && refTok == "" {
		return nativeAccountCandidate{}, false
	}
	if IsEnterpriseBridgeToken(accTok) {
		return nativeAccountCandidate{}, false
	}
	if em == "" {
		em = readNativeFallbackEmailForSource(fp)
	}
	if em == "" {
		return nativeAccountCandidate{}, false
	}
	if exp > 1e12 {
		exp /= 1000
	}
	isUnified := false
	switch uv := obj.Unified.(type) {
	case bool:
		isUnified = uv
	case map[string]any:
		isUnified = true
	}
	var modTime int64
	if st, sErr := os.Stat(fp); sErr == nil {
		modTime = st.ModTime().UnixNano()
	}
	return nativeAccountCandidate{Email: em, Name: strings.TrimSpace(obj.Name), AccessToken: accTok, RefreshToken: refTok, TokenType: tokType, ExpiryTimestamp: exp, IDToken: obj.IDToken, AuthMethod: obj.AuthMethod, ClientID: strings.TrimSpace(cid), Unified: isUnified, ModTime: modTime, SourcePath: fp}, true
}

func parseStateVscdbAccount(dbPath string) (nativeAccountCandidate, bool) {
	items, err := readSQLiteItemTableKeys(dbPath, []string{"antigravityAuthStatus", "antigravityUnifiedStateSync.oauthToken", "antigravityUnifiedStateSync.userStatus"})
	if err != nil {
		return nativeAccountCandidate{}, false
	}
	cand := nativeAccountCandidate{SourcePath: dbPath, AuthMethod: "oauth"}
	if st, sErr := os.Stat(dbPath); sErr == nil {
		cand.ModTime = st.ModTime().UnixNano()
	}
	// Modern userStatus protobuf MUST win over legacy antigravityAuthStatus so switching accounts
	// in newer IDE builds never pairs a fresh oauthToken with a stale legacy email.
	if usB64 := items["antigravityUnifiedStateSync.userStatus"]; usB64 != "" {
		if nm, em := decodeUnifiedUserStatusProtobuf(usB64); em != "" || nm != "" {
			cand.Email, cand.Name = strings.TrimSpace(em), strings.TrimSpace(nm)
		}
	}
	if authRaw := items["antigravityAuthStatus"]; authRaw != "" {
		var authObj struct{ Name, Email, APIKey string }
		if json.Unmarshal([]byte(authRaw), &authObj) == nil {
			cand.Email = nonEmptyOr(cand.Email, strings.TrimSpace(authObj.Email))
			cand.Name = nonEmptyOr(cand.Name, strings.TrimSpace(authObj.Name))
			if strings.HasPrefix(authObj.APIKey, "ya29.") {
				cand.AccessToken = authObj.APIKey
			}
		}
	}
	if oauthB64 := items["antigravityUnifiedStateSync.oauthToken"]; oauthB64 != "" {
		applyUnifiedOAuthValue(&cand, oauthB64)
	}
	if cand.AccessToken == "" && cand.RefreshToken == "" {
		return nativeAccountCandidate{}, false
	}
	if cand.Email == "" {
		cand.Email = readNativeFallbackEmailForSource(dbPath)
	}
	if cand.Email == "" {
		return nativeAccountCandidate{}, false
	}
	return cand, true
}
