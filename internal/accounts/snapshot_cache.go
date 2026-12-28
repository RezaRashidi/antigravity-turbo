package accounts

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

// RawAccountRecord holds in-memory full account metadata including Secret credentials
// (kept off wire responses via redact.Secret) for lock-free proxy hot paths.
type RawAccountRecord struct {
	Email                string
	DisplayEmail         string
	Provider             string
	Label                string
	BaseURL              string
	APIFormat            string
	ProviderPreset       string
	ChatGPTAccountID     string
	CloudAICompanionProj string
	AllowUnauth          bool
	PaidMetered          bool
	IsPrimary            bool
	IsBypassed           bool
	LicenseStatus        string
	AccessToken          redact.Secret
	RefreshToken         redact.Secret
	IDToken              redact.Secret
	APIKey               redact.Secret
	ClientID             string
	AuthMethod           string
	Expiry               time.Time
	ContextWindow        int
	ModelContextWindows  map[string]int
	AvailableModels      []string
	CustomHeaders        map[string]string
	RawDoc               map[string]any
}

// CachedStore is an immutable snapshot swapped atomically for lock-free request routing.
type CachedStore struct {
	Snapshot   Snapshot
	ByID       map[string]*RawAccountRecord
	Ordered    []*RawAccountRecord
	Bindings   map[string]any
	Policy     RouterPolicy
	Order      []string
	LoadedAt   time.Time
	DirStamp   string
	AccountsAt string
}

var (
	liveCachePtr atomic.Pointer[CachedStore]
	liveCacheMu  sync.Mutex
	bindingsMu   sync.Mutex
)

// InvalidateCache clears the lock-free snapshot cache so the next read reloads from disk.
func InvalidateCache() {
	liveCachePtr.Store(nil)
}

func computeAccountsStamp(accDir string) string {
	fi, err := os.Stat(accDir)
	if err != nil {
		return "missing"
	}
	bFi, _ := os.Stat(filepath.Join(accDir, "bindings.json"))
	oFi, _ := os.Stat(filepath.Join(accDir, "account_order.json"))
	pFi, _ := os.Stat(filepath.Join(accDir, "router_policy.json"))
	var b strings.Builder
	b.WriteString(accDir)
	b.WriteByte('|')
	b.WriteString(strconv.FormatInt(fi.ModTime().UnixNano(), 10))
	for _, s := range []os.FileInfo{bFi, oFi, pFi} {
		b.WriteByte('|')
		if s != nil {
			b.WriteString(strconv.FormatInt(s.ModTime().UnixNano(), 10))
		}
	}
	return b.String()
}

// NeedsConsumerAccountTrack reports whether an account uses Antigravity's unified/consumer OAuth track
// requiring X-Aicode-Account-Track: consumer on CloudCode requests.
func NeedsConsumerAccountTrack(rec *RawAccountRecord) bool {
	if rec == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(rec.AuthMethod), "consumer") {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(rec.ClientID), "884354919052-") {
		return true
	}
	if rec.RawDoc != nil {
		if _, hasUnified := rec.RawDoc["unified"]; hasUnified {
			return true
		}
	}
	return false
}

func cachedStoreValid(cur *CachedStore, accDir, stamp string) bool {
	if cur == nil || cur.AccountsAt != accDir || cur.DirStamp != stamp {
		return false
	}
	ttl := 10 * time.Second
	if len(cur.Snapshot.Accounts) == 0 {
		ttl = 2 * time.Second
	}
	return time.Since(cur.LoadedAt) < ttl
}

// GetCachedStore returns an immutable account/bindings/policy snapshot in ~100ns when warm.
func GetCachedStore() *CachedStore {
	accDir := AccountsDir()
	cur := liveCachePtr.Load()
	stamp := computeAccountsStamp(accDir)
	if cachedStoreValid(cur, accDir, stamp) {
		return cur
	}
	liveCacheMu.Lock()
	defer liveCacheMu.Unlock()
	cur = liveCachePtr.Load()
	if cachedStoreValid(cur, accDir, stamp) {
		return cur
	}
	if !isTestProcess() || os.Getenv("ANTIGRAVITY_SYNC_NATIVE_IN_TEST") == "1" {
		if imp, err := SyncNativeAccounts(); err == nil && imp > 0 {
			stamp = computeAccountsStamp(accDir)
		}
	}
	loaded := buildCachedStore(accDir, stamp)
	liveCachePtr.Store(loaded)
	return loaded
}

func buildCachedStore(accDir, stamp string) *CachedStore {
	snap := Snapshot{Bindings: readBindingsFile(), SharedAppIde: true}
	policy := ReadRouterPolicy()
	order := readOrderFile()
	snap.RouterPolicy = policy
	snap.Order = order
	if sh, ok := snap.Bindings["__shared_app_ide"].(bool); ok {
		snap.SharedAppIde = sh
	}
	if act, ok := snap.Bindings["__active_account"].(string); ok {
		snap.ActiveDefault = act
	}
	if actApp, ok := snap.Bindings["__active_app_account"].(string); ok && actApp != "" {
		snap.ActiveApp = actApp
	}
	if actIde, ok := snap.Bindings["__active_ide_account"].(string); ok && actIde != "" {
		snap.ActiveIde = actIde
	}
	orderIdx := map[string]int{}
	for i, em := range order {
		orderIdx[strings.ToLower(em)] = i
	}

	files := findAccountFiles()
	byID := make(map[string]*RawAccountRecord, len(files))
	snap.Accounts = make([]Account, 0, len(files))
	now := time.Now()
	nowMs := now.UnixMilli()
	for _, path := range files {
		rawBytes, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var acc Account
		if json.Unmarshal(rawBytes, &acc) != nil || strings.TrimSpace(acc.Email) == "" {
			continue
		}
		if sanitizeLiveEmail(acc.Email) == "" && !isTestProcess() {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(rawBytes, &doc) != nil || doc == nil {
			continue
		}
		acc.Provider = inferAccountProvider(acc.Provider, acc.Email)
		if acc.RateLimitError != nil && acc.RateLimitError.ExpiresAtMs > 0 && nowMs >= acc.RateLimitError.ExpiresAtMs {
			acc.RateLimitError = nil
		}
		if acc.UnhealthyUntil != "" && isUnhealthyExpired(acc.UnhealthyUntil, now) && !isStickyRestrictionStatus(acc.LicenseStatus) {
			clearSnapshotAccountHealth(&acc)
		}
		if acc.Provider != "" && acc.Provider != "google_oauth" && acc.LicenseStatus == "ok" && strings.HasPrefix(acc.RefreshError, "Refresh failed") {
			acc.RefreshError = ""
		}
		if acc.ModelCount == 0 {
			if arr, ok := doc["available_models"].([]any); ok {
				acc.ModelCount = len(arr)
			}
		}
		snap.Accounts = append(snap.Accounts, acc)
		rec := rawDocToRecord(acc.Email, doc)
		byID[strings.ToLower(acc.Email)] = rec
	}

	slices.SortStableFunc(snap.Accounts, func(a, b Account) int {
		oi, okI := orderIdx[strings.ToLower(a.Email)]
		oj, okJ := orderIdx[strings.ToLower(b.Email)]
		if okI && okJ {
			return cmp.Compare(oi, oj)
		}
		if okI != okJ {
			if okI {
				return -1
			}
			return 1
		}
		if a.IsPrimary != b.IsPrimary {
			if a.IsPrimary {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Email, b.Email)
	})
	if snap.ActiveDefault == "" && len(snap.Accounts) > 0 {
		for _, a := range snap.Accounts {
			if a.IsPrimary {
				snap.ActiveDefault = a.Email
				break
			}
		}
		if snap.ActiveDefault == "" {
			snap.ActiveDefault = snap.Accounts[0].Email
		}
	}
	if snap.SharedAppIde {
		snap.ActiveApp = snap.ActiveDefault
		snap.ActiveIde = snap.ActiveDefault
	} else {
		if snap.ActiveApp == "" {
			snap.ActiveApp = snap.ActiveDefault
		}
		if snap.ActiveIde == "" {
			snap.ActiveIde = snap.ActiveDefault
		}
	}
	sanitizeSnapshotEmails(&snap)
	snap.RouterOnline = true

	ordered := make([]*RawAccountRecord, 0, len(snap.Accounts))
	for _, a := range snap.Accounts {
		if r, ok := byID[strings.ToLower(a.Email)]; ok {
			ordered = append(ordered, r)
		}
	}
	return &CachedStore{
		Snapshot:   snap,
		ByID:       byID,
		Ordered:    ordered,
		Bindings:   snap.Bindings,
		Policy:     policy,
		Order:      order,
		LoadedAt:   time.Now(),
		DirStamp:   stamp,
		AccountsAt: accDir,
	}
}

// ResolveAccountForCascade picks the active/bound account for cascadeID + clientTarget ("app"|"ide").
func (cs *CachedStore) ResolveAccountForCascade(cascadeID, clientTarget string) (*RawAccountRecord, string) {
	if cs == nil {
		return nil, ""
	}
	var chosenEmail string
	if cascadeID != "" && cs.Bindings != nil {
		if rawB, ok := cs.Bindings[cascadeID]; ok {
			switch v := rawB.(type) {
			case string:
				chosenEmail = strings.TrimSpace(v)
			case map[string]any:
				chosenEmail, _ = v["email"].(string)
				chosenEmail = strings.TrimSpace(chosenEmail)
			}
		}
	}
	if chosenEmail == "" {
		if strings.EqualFold(clientTarget, "ide") && cs.Snapshot.ActiveIde != "" {
			chosenEmail = cs.Snapshot.ActiveIde
		} else if strings.EqualFold(clientTarget, "app") && cs.Snapshot.ActiveApp != "" {
			chosenEmail = cs.Snapshot.ActiveApp
		} else {
			chosenEmail = cs.Snapshot.ActiveDefault
		}
	}
	if chosenEmail != "" {
		if rec, ok := cs.ByID[strings.ToLower(chosenEmail)]; ok {
			return rec, rec.Email
		}
	}
	if len(cs.Ordered) > 0 {
		return cs.Ordered[0], cs.Ordered[0].Email
	}
	return nil, chosenEmail
}
