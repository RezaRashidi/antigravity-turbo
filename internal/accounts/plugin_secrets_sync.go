package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

func isPluginSecretUserPrefix(prefix string) bool {
	if len(prefix) != 17 || prefix[0] != 'u' {
		return false
	}
	for i := 1; i < 17; i++ {
		c := prefix[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isLocalOAuthPluginSecret(val any) bool {
	m, ok := val.(map[string]any)
	if !ok || m == nil {
		return false
	}
	// Never mirror remote broker pointers; only mirror true local OAuth2 logins that hold a refresh_token.
	if rp, _ := m["remote_plugin_id"].(string); strings.TrimSpace(rp) != "" {
		return false
	}
	rt, _ := m["refresh_token"].(string)
	return strings.TrimSpace(rt) != ""
}

// PluginSecretsPath returns the path to Antigravity's plugin-secrets.json file.
func PluginSecretsPath() string {
	return filepath.Join(paths.ConfigDir(), "plugin-secrets.json")
}

// SyncPluginSecretsNamespaces copies local OAuth2 plugin credentials (those holding a real refresh_token)
// across u<16-hex>/ identity namespaces in plugin-secrets.json when absent in target namespaces.
// Remote broker entries (remote_plugin_id) and existing keys are never overwritten.
func SyncPluginSecretsNamespaces() (int, error) {
	if shouldSkipNativeSyncForIsolatedTest() && os.Getenv("ANTIGRAVITY_ENABLE_BRIDGE_IN_TEST") != "1" {
		return 0, nil
	}
	fp := PluginSecretsPath()
	raw, err := os.ReadFile(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) == 0 {
		return 0, nil
	}

	prefixSet := map[string]struct{}{}
	type localEntry struct {
		prefix     string
		suffix     string
		baseSuffix string
	}
	var locals []localEntry

	for k, v := range doc {
		slash := strings.IndexByte(k, '/')
		if slash <= 0 {
			continue
		}
		prefix := k[:slash]
		if !isPluginSecretUserPrefix(prefix) {
			continue
		}
		prefixSet[prefix] = struct{}{}
		suffix := k[slash+1:]
		if strings.HasSuffix(suffix, "_IDENTITY") || strings.HasSuffix(suffix, "_ACCOUNTS") {
			continue
		}
		if !isLocalOAuthPluginSecret(v) {
			continue
		}
		base := suffix
		if at := strings.LastIndexByte(suffix, '@'); at > 0 {
			base = suffix[:at]
		}
		locals = append(locals, localEntry{
			prefix:     prefix,
			suffix:     suffix,
			baseSuffix: base,
		})
	}

	if len(prefixSet) < 2 || len(locals) == 0 {
		return 0, nil
	}

	copied := 0
	for targetPrefix := range prefixSet {
		for _, le := range locals {
			if le.prefix == targetPrefix {
				continue
			}
			srcKey := le.prefix + "/" + le.suffix
			dstKey := targetPrefix + "/" + le.suffix
			if _, exists := doc[dstKey]; exists {
				continue
			}
			doc[dstKey] = doc[srcKey]
			copied++

			// Copy sibling identity/accounts metadata keys only when absent in target namespace.
			idSrc := le.prefix + "/" + le.suffix + "_IDENTITY"
			idDst := targetPrefix + "/" + le.suffix + "_IDENTITY"
			if idVal, ok := doc[idSrc]; ok {
				if _, exists := doc[idDst]; !exists {
					doc[idDst] = idVal
				}
			}
			accSrc := le.prefix + "/" + le.baseSuffix + "_ACCOUNTS"
			accDst := targetPrefix + "/" + le.baseSuffix + "_ACCOUNTS"
			if accVal, ok := doc[accSrc]; ok {
				if _, exists := doc[accDst]; !exists {
					doc[accDst] = accVal
				}
			}
		}
	}

	if copied == 0 {
		return 0, nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := safefs.WriteFileAtomic(fp, append(out, '\n'), 0o600); err != nil {
		return 0, err
	}
	return copied, nil
}
