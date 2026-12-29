package accounts

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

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
}
