package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type enterpriseHTTPError struct {
	StatusCode int
	Message    string
}

func (e *enterpriseHTTPError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
}

func fetchEnterpriseQuotaAPI(ctx context.Context, client *http.Client, serverURL, bearer string) (*enterpriseQuotaAPIResp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serverURL+"/enterprise/api/me/quota", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out enterpriseQuotaAPIResp
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, &enterpriseHTTPError{StatusCode: http.StatusUnauthorized, Message: "invalid or revoked enterprise token"}
	}
	if resp.StatusCode == http.StatusForbidden {
		return nil, &enterpriseHTTPError{StatusCode: http.StatusForbidden, Message: nonEmptyOr(out.Error, "enterprise account suspended or IP denied")}
	}
	if resp.StatusCode != http.StatusOK || !out.OK {
		return nil, &enterpriseHTTPError{StatusCode: resp.StatusCode, Message: nonEmptyOr(out.Error, "enterprise quota check failed")}
	}
	return &out, nil
}

// RefreshEnterpriseQuota refreshes quotas, per-model token caps, and allowed models from Enterprise Hub.
func RefreshEnterpriseQuota(ctx context.Context, rec *RawAccountRecord) error {
	if rec == nil || rec.Provider != "enterprise_hub" {
		return nil
	}
	rawURL := strings.TrimSpace(rec.BaseURL)
	if rawURL == "" && rec.RawDoc != nil {
		rawURL, _ = rec.RawDoc["enterprise_url"].(string)
	}
	tok := rec.AccessToken.Raw()
	if rawURL == "" || tok == "" {
		return nil
	}
	allowLAN := false
	tlsPin := ""
	if rec.RawDoc != nil {
		allowLAN, _ = rec.RawDoc["allow_lan_http"].(bool)
		tlsPin, _ = rec.RawDoc["tls_pin_sha256"].(string)
	}
	serverURL, isLAN, err := ValidateEnterpriseServerURL(ctx, rawURL, allowLAN)
	if err != nil {
		return err
	}
	flightKey := "ent:" + strings.ToLower(strings.TrimSpace(rec.Email))
	_, err, _ = quotaFlight.Do(flightKey, func() (any, error) {
		client := BuildEnterpriseHTTPClient(tlsPin, isLAN, 10*time.Second)
		res, qErr := fetchEnterpriseQuotaAPI(ctx, client, serverURL, tok)
		if qErr != nil {
			var httpErr *enterpriseHTTPError
			if errors.As(qErr, &httpErr) {
				if httpErr.StatusCode == http.StatusUnauthorized {
					MarkAccountUnhealthyDisk(rec.Email, HealthDecision{Reason: "auth_failed", ReasonCode: "HTTP_401", ErrorBadge: "401", Message: qErr.Error(), Cooldown: 5 * time.Minute}, "enterprise_quota")
				} else if httpErr.StatusCode == http.StatusForbidden {
					MarkAccountUnhealthyDisk(rec.Email, HealthDecision{Reason: "no_license", ReasonCode: "SUSPENDED", ErrorBadge: "SUSPENDED", Message: qErr.Error(), Cooldown: 10 * time.Minute}, "enterprise_quota")
				}
			}
			return nil, qErr
		}
		nowISO := time.Now().UTC().Format(time.RFC3339)
		statusVal := "ok"
		if len(res.Quota.Quotas) > 0 && !HasRemainingQuota(Account{Provider: "enterprise_hub", Quotas: res.Quota.Quotas}) {
			statusVal = "exhausted"
		}
		mutateAccountDoc(rec.Email, func(doc map[string]any) bool {
			clearHealthFieldsInDoc(doc)
			doc["license_status"] = statusVal
			doc["quotas"] = res.Quota.Quotas
			doc["model_quotas"] = res.Quota.ModelQuotas
			doc["available_models"] = res.Quota.AllowedModels
			doc["available_model_ids"] = res.Quota.AllowedModels
			doc["model_count"] = len(res.Quota.AllowedModels)
			doc["boost_active"] = res.Quota.BoostActive
			doc["boost_expires_at"] = res.Quota.BoostExpiresAt
			doc["reserve_active"] = res.Quota.ReserveActive
			if res.Quota.DisplayName != "" {
				doc["name"] = res.Quota.DisplayName
				org := nonEmptyOr(res.Quota.OrgName, fmt.Sprint(doc["enterprise_org"]))
				doc["display_email"] = fmt.Sprintf("%s @ %s", res.Quota.DisplayName, org)
			}
			if res.Quota.OrgName != "" {
				doc["enterprise_org"] = res.Quota.OrgName
			}
			doc["quotas_updated_at"] = nowISO
			doc["updated_at"] = nowISO
			return true
		})
		InvalidateCache()
		notifyQuotaUpdated(rec.Email)
		return nil, nil
	})
	return err
}
