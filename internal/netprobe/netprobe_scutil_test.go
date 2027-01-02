package netprobe

import "testing"

func TestParseScutilProxyOutput(t *testing.T) {
	sample := `<dictionary> {
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 10808
  SOCKSProxy : 127.0.0.1
}`
	got := parseScutilProxyOutput(sample)
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated system proxies (socks5 + http), got %d: %+v", len(got), got)
	}
	if got[0].Scheme != "socks5" || got[0].URL != "socks5://127.0.0.1:10808" {
		t.Fatalf("unexpected first proxy: %+v", got[0])
	}
	if got[1].Scheme != "http" || got[1].URL != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected second proxy: %+v", got[1])
	}

	disabled := `<dictionary> {
  HTTPEnable : 0
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  SOCKSEnable : 0
  SOCKSPort : 10808
  SOCKSProxy : 127.0.0.1
}`
	if len(parseScutilProxyOutput(disabled)) != 0 {
		t.Fatalf("disabled proxies must not be returned")
	}
}
