package accounts

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

func readAccountPersistentRestriction(email string) (reason, src, until string) {
	fp, err := safeAccountFilePath(email)
	if err != nil {
		return "", "", ""
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		return "", "", ""
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return "", "", ""
	}
	ls := strings.ToLower(strings.TrimSpace(stringField(doc, "license_status")))
	if ls != "tos_violation" && ls != "verify_required" {
		return "", "", ""
	}
	return ls, stringField(doc, "unhealthy_source"), stringField(doc, "unhealthy_until")
}

func stringField(doc map[string]any, key string) string {
	v, _ := doc[key].(string)
	return v
}

func pickTOSProbeModel(modelIDs []string) string {
	for _, id := range modelIDs {
		low := strings.ToLower(id)
		if strings.Contains(low, "flash") && !strings.Contains(low, "image") {
			return id
		}
	}
	if len(modelIDs) > 0 && strings.TrimSpace(modelIDs[0]) != "" {
		return modelIDs[0]
	}
	return "gemini-2.5-flash"
}

func buildTOSProbeBody(project, modelID string) []byte {
	raw, _ := json.Marshal(map[string]any{
		"project": project,
		"model":   modelID,
		"request": map[string]any{
			"contents":         []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "."}}}},
			"generationConfig": map[string]any{"maxOutputTokens": 1},
		},
	})
	return raw
}

// resolvePersistentRestrictionOnRefresh prevents metadata/quota 200 responses from clearing
// active tos_violation or verify_required locks returned by generation endpoints.
// Background refreshes within the cooldown window preserve the lock without probing;
// forced refreshes or expired cooldowns send a minimal generateContent probe via doCC.
func resolvePersistentRestrictionOnRefresh(
	email, proj string,
	modelIDs []string,
	force bool,
	doCC func(path string, body []byte) (int, []byte, error),
) (active HealthDecision, preserveReason string) {
	curReason, _, curUntil := readAccountPersistentRestriction(email)
	if curReason == "" {
		return HealthDecision{}, ""
	}
	if !force && !isUnhealthyExpired(curUntil, time.Now()) {
		return HealthDecision{}, curReason
	}
	pCode, pRaw, pErr := doCC("/v1internal:generateContent", buildTOSProbeBody(proj, pickTOSProbeModel(modelIDs)))
	if pErr != nil {
		return HealthDecision{}, curReason
	}
	if pCode == http.StatusForbidden {
		pDec := ClassifyGoogleHTTPStatus(pCode, pRaw)
		switch pDec.Reason {
		case "tos_violation":
			pDec.ErrorBadge = "TOS DISABLED"
			pDec.AppealURL = nonEmptyOr(pDec.AppealURL, "https://antigravity.google.com/appeal")
			pDec.ActionURL = pDec.AppealURL
			pDec.ActionLabel = nonEmptyOr(pDec.ActionLabel, "Submit Appeal")
			return pDec, ""
		case "verify_required":
			pDec.ErrorBadge = "VERIFY"
			pDec.VerifyURL = nonEmptyOr(pDec.VerifyURL, "https://accounts.google.com/ServiceLogin")
			pDec.ActionURL = pDec.VerifyURL
			pDec.ActionLabel = nonEmptyOr(pDec.ActionLabel, "Verify Account")
			return pDec, ""
		default:
			return HealthDecision{}, curReason
		}
	}
	if pCode != http.StatusOK {
		return HealthDecision{}, curReason
	}
	return HealthDecision{}, ""
}
