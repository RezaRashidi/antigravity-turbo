package accounts

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	_ "modernc.org/sqlite"
)

func TestSyncNativeAntigravityOAuthUnifiedAndActiveBinding(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_SYNC_NATIVE_IN_TEST", "1")
	InvalidateCache()

	gemDir := filepath.Join(tmp, ".gemini")
	if err := os.MkdirAll(gemDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokFile := filepath.Join(gemDir, "antigravity-oauth-token-unified")
	payload := `{
		"token": {
			"access_token": "ya29.test-unified-token",
			"refresh_token": "1//0g-test-unified-refresh",
			"token_type": "Bearer",
			"expiry": "2028-01-01T00:00:00Z"
		},
		"auth_method": "consumer",
		"unified": true,
		"id_token_email": "native.user@example.com"
	}`
	if err := os.WriteFile(tokFile, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}

	imp, err := SyncNativeAccounts()
	if err != nil {
		t.Fatalf("SyncNativeAccounts failed: %v", err)
	}
	if imp != 1 {
		t.Fatalf("expected 1 imported native account, got %d", imp)
	}
	snap := ReadDiskSnapshot()
	if len(snap.Accounts) != 1 || snap.Accounts[0].Email != "native.user@example.com" {
		t.Fatalf("unexpected synced accounts: %+v", snap.Accounts)
	}
	if snap.ActiveDefault != "native.user@example.com" || snap.ActiveApp != "native.user@example.com" || snap.ActiveIde != "native.user@example.com" {
		t.Fatalf("expected active bindings seeded for App & IDE, got default=%q app=%q ide=%q", snap.ActiveDefault, snap.ActiveApp, snap.ActiveIde)
	}
}

func TestReadNativeFallbackEmailFromStateVscdbAndKeyringParse(t *testing.T) {
	tmp := t.TempDir()
	dbDir := filepath.Join(tmp, "Antigravity IDE", "User", "globalStorage")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dbDir, "state.vscdb")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT);
		INSERT INTO ItemTable VALUES ('antigravityAuthStatus', '{"name":"IDE User","email":"vscdb.user@example.com"}');`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}

	gotEmail := readNativeFallbackEmail([]string{tmp})
	if gotEmail != "vscdb.user@example.com" {
		t.Fatalf("readNativeFallbackEmail = %q, want vscdb.user@example.com", gotEmail)
	}

	cand, ok := parseOSKeyringBlob("linux-keyring", "antigravity-oauth-token-unified", []byte("1//0g-keyring-refresh-token"), "", gotEmail)
	if !ok {
		t.Fatal("expected parseOSKeyringBlob to succeed with state.vscdb fallback email")
	}
	if cand.Email != "vscdb.user@example.com" || cand.RefreshToken != "1//0g-keyring-refresh-token" || cand.AuthMethod != "native_keyring" {
		t.Fatalf("unexpected keyring candidate: %+v", cand)
	}
}

func buildUnifiedStateSyncBlob(entries map[string][]byte) string {
	var outer []byte
	for k, innerBytes := range entries {
		innerB64 := base64.StdEncoding.EncodeToString(innerBytes)
		var rowMsg []byte
		rowMsg = protowire.AppendTag(rowMsg, 1, protowire.BytesType)
		rowMsg = protowire.AppendString(rowMsg, innerB64)

		var entryMsg []byte
		entryMsg = protowire.AppendTag(entryMsg, 1, protowire.BytesType)
		entryMsg = protowire.AppendString(entryMsg, k)
		entryMsg = protowire.AppendTag(entryMsg, 2, protowire.BytesType)
		entryMsg = protowire.AppendBytes(entryMsg, rowMsg)

		outer = protowire.AppendTag(outer, 1, protowire.BytesType)
		outer = protowire.AppendBytes(outer, entryMsg)
	}
	return base64.StdEncoding.EncodeToString(outer)
}

func TestSyncNativeModernIDEStateVscdbWithoutLegacyAuthStatus(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_SYNC_NATIVE_IN_TEST", "1")
	InvalidateCache()

	// Modern Antigravity IDE (v1.107.0+) writes ONLY antigravityUnifiedStateSync.oauthToken
	// and antigravityUnifiedStateSync.userStatus without legacy antigravityAuthStatus.
	dbDir := filepath.Join(tmp, ".config", "Antigravity IDE", "User", "globalStorage")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var oauthInner []byte
	oauthInner = protowire.AppendTag(oauthInner, 1, protowire.BytesType)
	oauthInner = protowire.AppendString(oauthInner, "ya29.modern-ide-access-token")
	oauthInner = protowire.AppendTag(oauthInner, 2, protowire.BytesType)
	oauthInner = protowire.AppendString(oauthInner, "Bearer")
	oauthInner = protowire.AppendTag(oauthInner, 3, protowire.BytesType)
	oauthInner = protowire.AppendString(oauthInner, "1//0g-modern-ide-refresh-token")
	oauthBlob := buildUnifiedStateSyncBlob(map[string][]byte{
		"oauthTokenInfoSentinelKey": oauthInner,
	})

	var userStatusInner []byte
	userStatusInner = protowire.AppendTag(userStatusInner, 3, protowire.BytesType)
	userStatusInner = protowire.AppendString(userStatusInner, "Modern IDE User")
	userStatusInner = protowire.AppendTag(userStatusInner, 7, protowire.BytesType)
	userStatusInner = protowire.AppendString(userStatusInner, "modern.ide@example.com")
	userStatusBlob := buildUnifiedStateSyncBlob(map[string][]byte{
		"userStatusSentinelKey": userStatusInner,
	})

	dbPath := filepath.Join(dbDir, "state.vscdb")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO ItemTable VALUES ('antigravityUnifiedStateSync.oauthToken', ?)`, oauthBlob); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO ItemTable VALUES ('antigravityUnifiedStateSync.userStatus', ?)`, userStatusBlob); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	imp, err := SyncNativeAccounts()
	if err != nil {
		t.Fatalf("SyncNativeAccounts failed: %v", err)
	}
	if imp != 1 {
		t.Fatalf("expected 1 imported modern IDE account, got %d", imp)
	}
	snap := ReadDiskSnapshot()
	if len(snap.Accounts) != 1 || snap.Accounts[0].Email != "modern.ide@example.com" {
		t.Fatalf("expected modern.ide@example.com imported, got %+v", snap.Accounts)
	}
	if snap.ActiveDefault != "modern.ide@example.com" || snap.ActiveApp != "modern.ide@example.com" || snap.ActiveIde != "modern.ide@example.com" {
		t.Fatalf("expected active bindings seeded, got default=%q app=%q ide=%q", snap.ActiveDefault, snap.ActiveApp, snap.ActiveIde)
	}
}

func TestSyncNativeJetskiTokenFallsBackToAppStorageEmailAndPreservesClientID(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_SYNC_NATIVE_IN_TEST", "1")
	InvalidateCache()

	appDir := filepath.Join(tmp, ".config", "Antigravity")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "app_storage.json"), []byte(`{"agy.onboarding.lastLoginUsername":"fallback.app@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tokPayload := `{"token":{"access_token":"ya29.app-only-tok","refresh_token":"1//0g-app-refresh","client_id":"884354919052-test.apps.googleusercontent.com"},"auth_method":"consumer","unified":true}`
	if err := os.WriteFile(filepath.Join(appDir, "jetski-standalone-oauth-token"), []byte(tokPayload), 0o600); err != nil {
		t.Fatal(err)
	}

	imp, err := SyncNativeAccounts()
	if err != nil || imp != 1 {
		t.Fatalf("expected 1 imported App account with fallback email, got imp=%d err=%v", imp, err)
	}
	store := GetCachedStore()
	rec := store.ByID["fallback.app@example.com"]
	if rec == nil || rec.ClientID != "884354919052-test.apps.googleusercontent.com" || !NeedsConsumerAccountTrack(rec) {
		t.Fatalf("expected client_id and consumer track preserved, got %+v", rec)
	}
}

func TestReadNativeFallbackEmailPriorityOrder(t *testing.T) {
	tmp := t.TempDir()
	// App has an unrelated loose email field in app_storage.json (NO explicit key).
	appDir := filepath.Join(tmp, "Antigravity")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "app_storage.json"), []byte(`{"unrelated_note":"noise@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// IDE has a modern userStatus email in state.vscdb -> MUST win over loose app_storage.json string.
	ideDBDir := filepath.Join(tmp, "Antigravity IDE", "User", "globalStorage")
	if err := os.MkdirAll(ideDBDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var usInner []byte
	usInner = protowire.AppendTag(usInner, 7, protowire.BytesType)
	usInner = protowire.AppendString(usInner, "priority.ide@example.com")
	usBlob := buildUnifiedStateSyncBlob(map[string][]byte{"userStatusSentinelKey": usInner})
	db, err := sql.Open("sqlite", filepath.Join(ideDBDir, "state.vscdb"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO ItemTable VALUES ('antigravityUnifiedStateSync.userStatus', ?)`, usBlob); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	if got := readNativeFallbackEmail([]string{tmp}); got != "priority.ide@example.com" {
		t.Fatalf("expected state.vscdb userStatus to beat loose app_storage.json string, got %q", got)
	}
	// Verify unrelated loose strings containing '@' are never returned even when no other source exists.
	looseOnly := t.TempDir()
	looseApp := filepath.Join(looseOnly, "Antigravity")
	_ = os.MkdirAll(looseApp, 0o700)
	_ = os.WriteFile(filepath.Join(looseApp, "app_storage.json"), []byte(`{"unrelated_note":"noise@example.com"}`), 0o600)
	if got := readNativeFallbackEmail([]string{looseOnly}); got != "" {
		t.Fatalf("expected loose unrelated string ignored, got %q", got)
	}
}

func TestParseStateVscdbPrefersModernUserStatusOverLegacyAuthStatus(t *testing.T) {
	tmp := t.TempDir()
	dbDir := filepath.Join(tmp, "Antigravity IDE", "User", "globalStorage")
	if err := os.MkdirAll(dbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var oauthInner []byte
	oauthInner = protowire.AppendTag(oauthInner, 1, protowire.BytesType)
	oauthInner = protowire.AppendString(oauthInner, "ya29.fresh-token")
	oauthBlob := buildUnifiedStateSyncBlob(map[string][]byte{"oauthTokenInfoSentinelKey": oauthInner})

	var usInner []byte
	usInner = protowire.AppendTag(usInner, 3, protowire.BytesType)
	usInner = protowire.AppendString(usInner, "Current User")
	usInner = protowire.AppendTag(usInner, 7, protowire.BytesType)
	usInner = protowire.AppendString(usInner, "current.modern@example.com")
	usBlob := buildUnifiedStateSyncBlob(map[string][]byte{"userStatusSentinelKey": usInner})

	dbPath := filepath.Join(dbDir, "state.vscdb")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_, _ = db.Exec(`INSERT INTO ItemTable VALUES ('antigravityAuthStatus', '{"name":"Old User","email":"stale.legacy@example.com"}')`)
	_, _ = db.Exec(`INSERT INTO ItemTable VALUES ('antigravityUnifiedStateSync.userStatus', ?)`, usBlob)
	_, _ = db.Exec(`INSERT INTO ItemTable VALUES ('antigravityUnifiedStateSync.oauthToken', ?)`, oauthBlob)
	_ = db.Close()

	cand, ok := parseStateVscdbAccount(dbPath)
	if !ok {
		t.Fatal("expected parseStateVscdbAccount ok")
	}
	if cand.Email != "current.modern@example.com" || cand.Name != "Current User" {
		t.Fatalf("expected modern userStatus email/name to win over legacy authStatus, got %+v", cand)
	}
}

func TestSyncNativePrefersNewestUnifiedTokenOverStaleLegacyMirror(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_SYNC_NATIVE_IN_TEST", "1")
	InvalidateCache()

	gemDir := filepath.Join(tmp, ".gemini")
	appDir := filepath.Join(tmp, ".config", "Antigravity")
	_ = os.MkdirAll(gemDir, 0o700)
	_ = os.MkdirAll(appDir, 0o700)

	// Stale legacy token file (older mtime).
	stalePath := filepath.Join(appDir, "jetski-standalone-oauth-token")
	_ = os.WriteFile(stalePath, []byte(`{"email":"stale@example.com","token":{"access_token":"ya29.stale","refresh_token":"1//stale"}}`), 0o600)
	oldTime := time.Now().Add(-7 * 24 * time.Hour)
	_ = os.Chtimes(stalePath, oldTime, oldTime)

	// Current unified token file (newer mtime).
	freshPath := filepath.Join(gemDir, "jetski-standalone-oauth-token-unified")
	_ = os.WriteFile(freshPath, []byte(`{"id_token_email":"primary@example.com","unified":true,"token":{"access_token":"ya29.fresh","refresh_token":"1//fresh"}}`), 0o600)
	newTime := time.Now()
	_ = os.Chtimes(freshPath, newTime, newTime)

	imp, err := SyncNativeAccounts()
	if err != nil || imp < 1 {
		t.Fatalf("SyncNativeAccounts failed: imp=%d err=%v", imp, err)
	}
	snap := ReadDiskSnapshot()
	if snap.ActiveDefault != "primary@example.com" || snap.ActiveApp != "primary@example.com" {
		t.Fatalf("expected newest unified account primary@example.com active, got default=%q app=%q", snap.ActiveDefault, snap.ActiveApp)
	}
	var primaryFound bool
	for _, a := range snap.Accounts {
		if a.Email == "primary@example.com" && a.IsPrimary {
			primaryFound = true
		}
	}
	if !primaryFound {
		t.Fatalf("expected primary@example.com marked is_primary, got %+v", snap.Accounts)
	}
}

func TestParseOSKeyringRejectsPluginMCPAndNonGoogleTokensAndRepairsPoisonedDoc(t *testing.T) {
	// 1. Plugin / MCP OAuth target (Figma) MUST be rejected even though target contains "antigravity".
	figmaTarget := "antigravity.plugins:deadbeef1234/mcp-oauth:figma:https://mcp.figma.com/mcp"
	figmaBlob := []byte(`{"access_token":"figu_TEST_FAKE_FIGMA_TOKEN_1234567890","refresh_token":"figur_TEST_FAKE_REFRESH_1234567890","expiry_timestamp":1804515393}`)
	if _, ok := parseOSKeyringBlob("wincred", figmaTarget, figmaBlob, "", "user@example.com"); ok {
		t.Fatal("expected antigravity.plugins MCP OAuth target rejected")
	}

	// 2. Even on genuine gemini:antigravity target, non-Google token prefixes MUST be rejected.
	if _, ok := parseOSKeyringBlob("wincred", "gemini:antigravity", figmaBlob, "", "user@example.com"); ok {
		t.Fatal("expected non-Google figu_/figur_ tokens rejected on gemini:antigravity target")
	}

	// 3. Genuine gemini:antigravity target with id_token_email and ya29./1// Google tokens MUST succeed even without fallbackEmail.
	realBlob := []byte(`{"token":{"access_token":"ya29.TEST_GOOGLE_ACCESS_TOKEN","refresh_token":"1//0g-TEST_GOOGLE_REFRESH_TOKEN","expiry":"2026-12-29T11:06:36.9598732+03:30"},"auth_method":"consumer","id_token_email":"user@example.com","writer_id":"w1"}`)
	cand, ok := parseOSKeyringBlob("wincred", "gemini:antigravity", realBlob, "antigravity", "")
	if !ok || cand.Email != "user@example.com" || cand.AccessToken != "ya29.TEST_GOOGLE_ACCESS_TOKEN" || cand.RefreshToken != "1//0g-TEST_GOOGLE_REFRESH_TOKEN" || cand.ExpiryTimestamp == 0 {
		t.Fatalf("expected genuine Google id_token_email cred accepted without fallback, got ok=%v cand=%+v", ok, cand)
	}

	// 3b. Legacy jetski.onboarding.lastLoginUsername key in app_storage.json MUST be recognized by readNativeFallbackEmail.
	jsDir := t.TempDir()
	jsApp := filepath.Join(jsDir, "Antigravity")
	_ = os.MkdirAll(jsApp, 0o700)
	_ = os.WriteFile(filepath.Join(jsApp, "app_storage.json"), []byte(`{"jetski.onboarding.lastLoginUsername":"jetski.user@example.com"}`), 0o600)
	if got := readNativeFallbackEmail([]string{jsDir}); got != "jetski.user@example.com" {
		t.Fatalf("expected jetski.onboarding.lastLoginUsername recognized, got %q", got)
	}

	// 4. mergeNativeCandidateIntoDoc MUST repair a poisoned account even when poisoned expiry is far in the future.
	poisoned := map[string]any{
		"email":          "user@example.com",
		"provider":       "google_oauth",
		"license_status": "auth_failed",
		"error_badge":    "401",
		"reason_code":    "HTTP_401",
		"token": map[string]any{
			"access_token":     "figu_TEST_FAKE_FIGMA_TOKEN_1234567890",
			"refresh_token":    "figur_TEST_FAKE_REFRESH_1234567890",
			"expiry_timestamp": int64(1804515393),
		},
	}
	if !mergeNativeCandidateIntoDoc(poisoned, cand) {
		t.Fatal("expected poisoned non-Google token repaired by valid Google candidate")
	}
	tokMap := poisoned["token"].(map[string]any)
	if tokMap["access_token"] != "ya29.TEST_GOOGLE_ACCESS_TOKEN" || tokMap["refresh_token"] != "1//0g-TEST_GOOGLE_REFRESH_TOKEN" {
		t.Fatalf("expected real Google tokens written, got %+v", tokMap)
	}
	if poisoned["license_status"] != "ok" {
		t.Fatalf("expected license_status repaired to ok, got %v", poisoned["license_status"])
	}
	if _, hasErr := poisoned["error_badge"]; hasErr {
		t.Fatalf("expected error_badge cleared, got %v", poisoned["error_badge"])
	}
}
