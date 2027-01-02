package serverctl

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestBuildLaunchdPlistValidXMLAndEscaping(t *testing.T) {
	t.Setenv("REAL_HOME", "/Users/dev&test")
	raw := BuildLaunchdPlist("/usr/local/bin/antigravity-turbo", 41999, true, "/Applications/Antigravity.app")
	if !strings.Contains(raw, "<string>"+LaunchdServiceLabel+"</string>") {
		t.Fatalf("missing launchd label in plist")
	}
	if !strings.Contains(raw, "--with-app=true") || !strings.Contains(raw, "/Applications/Antigravity.app") {
		t.Fatalf("missing server run args in plist:\n%s", raw)
	}
	if !strings.Contains(raw, "/Users/dev&amp;test/Library/Logs/Antigravity/server.log") {
		t.Fatalf("expected XML-escaped home path in plist:\n%s", raw)
	}
	var doc any
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("BuildLaunchdPlist produced invalid XML: %v", err)
	}
}
