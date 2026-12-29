package accounts

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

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
