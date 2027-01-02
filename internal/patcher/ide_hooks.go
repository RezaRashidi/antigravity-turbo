package patcher

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

var (
	reAgyBuildEnv   = regexp.MustCompile(`return\s+([a-zA-Z_$][\w$]*)\}([a-zA-Z_$][\w$]*\.buildServerEnvironment=[a-zA-Z_$][\w$]*;)`)
	reAgySpawnPort  = regexp.MustCompile(`(async spawnAndWaitForPort\(([a-zA-Z_$][\w$]*)\)\{)`)
	reAgyBuildStrip = regexp.MustCompile(`/\* AGY_IDE_ROUTER_BUILD_ENV_START \*/[\s\S]*?/\* AGY_IDE_ROUTER_BUILD_ENV_END \*/`)
	reAgySpawnStrip = regexp.MustCompile(`/\* AGY_IDE_ROUTER_SPAWN_ENV_START \*/[\s\S]*?/\* AGY_IDE_ROUTER_SPAWN_ENV_END \*/`)
	reExtLsEnvStrip = regexp.MustCompile(`/\* AGY_EXT_LS_ENV_START \*/[\s\S]*?/\* AGY_EXT_LS_ENV_END \*/\r?\n?`)
)

func patchIdeSelector(ideDir, outDir, ver string) error {
	_ = os.RemoveAll(filepath.Join(outDir, "router"))
	_ = os.Remove(filepath.Join(outDir, "multi_account_router.cjs"))
	_ = os.Remove(filepath.Join(outDir, "multi_account_router.js"))
	if err := copyEmbeddedFile("bin/lib/patch/agy_turbo_client.js", filepath.Join(outDir, "agy_turbo_client.js"), 0o644); err != nil {
		return err
	}
	if err := copyEmbeddedFile("bin/lib/patch/agy_turbo_client.js", filepath.Join(outDir, "agy_turbo_client.cjs"), 0o644); err != nil {
		return err
	}
	if err := copyEmbeddedFile("bin/lib/patch/experiments_catalog.js", filepath.Join(outDir, "experiments_catalog.cjs"), 0o644); err != nil {
		return err
	}
	if err := copyEmbeddedFile("bin/lib/patch/relaunch_helper.js", filepath.Join(outDir, "relaunch_helper.cjs"), 0o644); err != nil {
		return err
	}
	if err := writeJoinedEmbeddedBundle("multi_account_ui", filepath.Join(outDir, "multi_account_ui.js"), 0o644); err != nil {
		return err
	}
	for _, uiFile := range []string{"styles.css", "flyout.js", "mount.js", "vpn_banner.js"} {
		if err := copyEmbeddedFile("bin/lib/patch/ui/"+uiFile, filepath.Join(outDir, "ui", uiFile), 0o644); err != nil {
			return err
		}
	}
	if err := copyEmbeddedFile("bin/lib/patch/antigravity-multi-account-ide.js", filepath.Join(outDir, "antigravity-multi-account-ide.js"), 0o644); err != nil {
		return err
	}

	if err := prependImportIfMissing(filepath.Join(outDir, "main.js"), "import './antigravity-multi-account-ide.js';\n"); err != nil {
		return err
	}
	if err := patchIdeCloudCodeEndpoints(outDir); err != nil {
		return err
	}
	if err := patchIdeLanguageServerWrapper(ideDir); err != nil {
		return err
	}
	if err := patchIdeAgyExtension(ideDir); err != nil {
		return err
	}
	if err := syncSecondaryIdeSettingsCloudCodeURL("http://127.0.0.1:41999"); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(outDir, "antigravity_ide_selector_patch.marker"), []byte("ANTIGRAVITY_SUITE_IDE_SELECTOR_PATCH_V1|VER="+ver+"\n"), 0o644); err != nil {
		return err
	}
	return RecordManifestApplied("ide", outDir, "selector", ver)
}

func unpatchIdeSelector(ideDir, outDir string) {
	removeImportLine(filepath.Join(outDir, "main.js"), "antigravity-multi-account-ide.js")
	unpatchIdeCloudCodeEndpoints(outDir)
	unpatchIdeLanguageServerWrapper(ideDir)
	unpatchIdeAgyExtension(ideDir)
	_ = syncSecondaryIdeSettingsCloudCodeURL("")
	_ = CleanupIdeManifest(outDir, "selector")
}

func patchIdeCloudCodeEndpoints(outDir string) error {
	const (
		modMarker       = `"out-build/vs/base/common/cloudCode.js"`
		dailyTag        = `/* AGY_CLOUDCODE_DAILY */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`
		prodTag         = `/* AGY_CLOUDCODE_PROD */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`
		overrideOrig    = `cloudCodeUrlOverride:this._configurationService.getValue("jetski.cloudCodeUrl")`
		overridePatched = `cloudCodeUrlOverride:/* AGY_CLOUDCODE_OVERRIDE */(globalThis.__agyResolveCloudCodeUrl?globalThis.__agyResolveCloudCodeUrl(this._configurationService.getValue("jetski.cloudCodeUrl")):this._configurationService.getValue("jetski.cloudCodeUrl"))`
		postOrig        = `const u=this.getBaseUrl(l);try{const f=await DKe(l,`
		postPatched     = `const u=/* AGY_CC_POST_URL */(globalThis.__agySelectCloudCodeUrl?globalThis.__agySelectCloudCodeUrl(this.getBaseUrl(l),t):this.getBaseUrl(l));try{const f=await DKe(l,`
		getOrig         = `const o=this.getBaseUrl(s);try{const u=await DKe(s,`
		getPatched      = `const o=/* AGY_CC_GET_URL */(globalThis.__agySelectCloudCodeUrl?globalThis.__agySelectCloudCodeUrl(this.getBaseUrl(s),t):this.getBaseUrl(s));try{const u=await DKe(s,`
	)
	for _, rel := range []string{"main.js", filepath.Join("jetskiAgent", "main.js")} {
		fp := filepath.Join(outDir, rel)
		raw, err := os.ReadFile(fp)
		if err != nil {
			continue
		}
		code := string(raw)
		orig := code
		if at := strings.Index(code, modMarker); at != -1 {
			winEnd := at + 700
			if winEnd > len(code) {
				winEnd = len(code)
			}
			sl := code[at:winEnd]
			sl2 := strings.ReplaceAll(sl, `"https://daily-cloudcode-pa.googleapis.com"`, dailyTag)
			sl2 = strings.ReplaceAll(sl2, `"https://cloudcode-pa.googleapis.com"`, prodTag)
			if sl2 != sl {
				code = code[:at] + sl2 + code[winEnd:]
			}
		}
		if strings.Contains(code, overrideOrig) && !strings.Contains(code, "AGY_CLOUDCODE_OVERRIDE") {
			code = strings.ReplaceAll(code, overrideOrig, overridePatched)
		}
		if strings.Contains(code, postOrig) && !strings.Contains(code, "AGY_CC_POST_URL") {
			code = strings.ReplaceAll(code, postOrig, postPatched)
		}
		if strings.Contains(code, getOrig) && !strings.Contains(code, "AGY_CC_GET_URL") {
			code = strings.ReplaceAll(code, getOrig, getPatched)
		}
		if code != orig {
			if err := os.WriteFile(fp, []byte(code), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func unpatchIdeCloudCodeEndpoints(outDir string) {
	const (
		dailyTag        = `/* AGY_CLOUDCODE_DAILY */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`
		prodTag         = `/* AGY_CLOUDCODE_PROD */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`
		overrideOrig    = `cloudCodeUrlOverride:this._configurationService.getValue("jetski.cloudCodeUrl")`
		overridePatched = `cloudCodeUrlOverride:/* AGY_CLOUDCODE_OVERRIDE */(globalThis.__agyResolveCloudCodeUrl?globalThis.__agyResolveCloudCodeUrl(this._configurationService.getValue("jetski.cloudCodeUrl")):this._configurationService.getValue("jetski.cloudCodeUrl"))`
		postOrig        = `const u=this.getBaseUrl(l);try{const f=await DKe(l,`
		postPatched     = `const u=/* AGY_CC_POST_URL */(globalThis.__agySelectCloudCodeUrl?globalThis.__agySelectCloudCodeUrl(this.getBaseUrl(l),t):this.getBaseUrl(l));try{const f=await DKe(l,`
		getOrig         = `const o=this.getBaseUrl(s);try{const u=await DKe(s,`
		getPatched      = `const o=/* AGY_CC_GET_URL */(globalThis.__agySelectCloudCodeUrl?globalThis.__agySelectCloudCodeUrl(this.getBaseUrl(s),t):this.getBaseUrl(s));try{const u=await DKe(s,`
	)
	for _, rel := range []string{"main.js", filepath.Join("jetskiAgent", "main.js")} {
		fp := filepath.Join(outDir, rel)
		raw, err := os.ReadFile(fp)
		if err != nil {
			continue
		}
		code := string(raw)
		code = strings.ReplaceAll(code, dailyTag, `"https://daily-cloudcode-pa.googleapis.com"`)
		code = strings.ReplaceAll(code, prodTag, `"https://cloudcode-pa.googleapis.com"`)
		code = strings.ReplaceAll(code, overridePatched, overrideOrig)
		code = strings.ReplaceAll(code, postPatched, postOrig)
		code = strings.ReplaceAll(code, getPatched, getOrig)
		_ = os.WriteFile(fp, []byte(code), 0o644)
	}
}

func patchLegacyExtensionJS(extJs string) error {
	raw, err := os.ReadFile(extJs)
	if err != nil {
		return nil
	}
	code := reExtLsEnvStrip.ReplaceAllString(string(raw), "")
	orig := string(raw)
	code = strings.ReplaceAll(code, `"https://daily-cloudcode-pa.googleapis.com"`, `/* AGY_EXT_DAILY */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`)
	code = strings.ReplaceAll(code, `'https://daily-cloudcode-pa.googleapis.com'`, `/* AGY_EXT_DAILY */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||'http://127.0.0.1:41999')`)
	code = strings.ReplaceAll(code, `"https://cloudcode-pa.googleapis.com"`, `/* AGY_EXT_PROD */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`)
	code = strings.ReplaceAll(code, `'https://cloudcode-pa.googleapis.com'`, `/* AGY_EXT_PROD */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||'http://127.0.0.1:41999')`)
	if strings.Contains(code, "child_process") || strings.Contains(code, "language_server") {
		if err := copyEmbeddedFile("bin/lib/patch/agy_router_env.js", filepath.Join(filepath.Dir(extJs), "agy_router_env.cjs"), 0o644); err != nil {
			return err
		}
		hook := "/* AGY_EXT_LS_ENV_START */try{if(typeof require==='function'){const __cp=require('child_process');if(__cp&&typeof __cp.spawn==='function'&&!__cp.__agyLsSpawnWrapped){const __oS=__cp.spawn.bind(__cp);__cp.__agyLsSpawnWrapped=true;__cp.spawn=function(cmd,a,o){try{if(String(cmd||'').toLowerCase().includes('language_server')){const __re=require('./agy_router_env.cjs');if(Array.isArray(a)){const __opts=(o&&typeof o==='object')?{...o}:{};__opts.env=__re.applyRouterEnv(__opts.env||process.env,__re.resolveRouterTarget(__opts.env||process.env,process.env));return __oS(cmd,a,__opts);}const __opts=(a&&typeof a==='object')?{...a}:{};__opts.env=__re.applyRouterEnv(__opts.env||process.env,__re.resolveRouterTarget(__opts.env||process.env,process.env));return __oS(cmd,__opts);}}catch(_){}return __oS(cmd,a,o);};}}}catch(_){}/* AGY_EXT_LS_ENV_END */\n"
		if strings.HasPrefix(code, `"use strict";`) || strings.HasPrefix(code, `'use strict';`) {
			if nl := strings.IndexByte(code, '\n'); nl != -1 {
				code = code[:nl+1] + hook + code[nl+1:]
			} else {
				code = code + "\n" + hook
			}
		} else {
			code = hook + code
		}
	}
	if code != orig {
		return os.WriteFile(extJs, []byte(code), 0o644)
	}
	return nil
}

func unpatchLegacyExtensionJS(extJs string) {
	if raw, err := os.ReadFile(extJs); err == nil {
		code := reExtLsEnvStrip.ReplaceAllString(string(raw), "")
		code = strings.ReplaceAll(code, `/* AGY_EXT_DAILY */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`, `"https://daily-cloudcode-pa.googleapis.com"`)
		code = strings.ReplaceAll(code, `/* AGY_EXT_DAILY */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||'http://127.0.0.1:41999')`, `'https://daily-cloudcode-pa.googleapis.com'`)
		code = strings.ReplaceAll(code, `/* AGY_EXT_PROD */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`, `"https://cloudcode-pa.googleapis.com"`)
		code = strings.ReplaceAll(code, `/* AGY_EXT_PROD */(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||'http://127.0.0.1:41999')`, `'https://cloudcode-pa.googleapis.com'`)
		code = strings.ReplaceAll(code, `(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||"http://127.0.0.1:41999")`, `"https://daily-cloudcode-pa.googleapis.com"`)
		code = strings.ReplaceAll(code, `(process.env.ANTIGRAVITY_CLOUD_CODE_ENDPOINT||'http://127.0.0.1:41999')`, `'https://daily-cloudcode-pa.googleapis.com'`)
		_ = os.WriteFile(extJs, []byte(code), 0o644)
	}
	_ = os.Remove(filepath.Join(filepath.Dir(extJs), "agy_router_env.cjs"))
}

func patchIdeLanguageServerWrapper(ideDir string) error {
	appDir := paths.ResolveIDEAppDir(ideDir)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		// On Windows and macOS, patch extension JS directly so signed Mach-O/PE language_server binaries stay untouched.
		return patchLegacyExtensionJS(filepath.Join(appDir, "extensions", "antigravity", "dist", "extension.js"))
	}

	binDir := filepath.Join(appDir, "extensions", "antigravity", "bin")
	if _, err := os.Stat(binDir); err != nil {
		return nil
	}
	for _, binName := range []string{"language_server_linux_x64", "language_server_linux_arm64", "language_server_linux_arm"} {
		lsScript := filepath.Join(binDir, binName)
		lsBin := filepath.Join(binDir, binName+".bin")
		lsOrig := filepath.Join(binDir, binName+".bin.orig")
		if _, err := os.Stat(lsScript); err != nil {
			if _, bErr := os.Stat(lsBin); bErr != nil {
				if _, oErr := os.Stat(lsOrig); oErr != nil {
					continue
				}
			}
		}

		if isElfBinaryFile(lsScript) {
			if _, err := os.Stat(lsOrig); err != nil {
				data, err := os.ReadFile(lsScript)
				if err != nil {
					return err
				}
				if err := os.WriteFile(lsOrig, data, 0o755); err != nil {
					return err
				}
			}
			_ = os.Remove(lsBin)
			if err := os.Rename(lsScript, lsBin); err != nil {
				return err
			}
			if err := os.Chmod(lsBin, 0o755); err != nil {
				return err
			}
		} else if isElfBinaryFile(lsBin) {
			if _, err := os.Stat(lsOrig); err != nil {
				data, err := os.ReadFile(lsBin)
				if err != nil {
					return err
				}
				if err := os.WriteFile(lsOrig, data, 0o755); err != nil {
					return err
				}
			}
		} else if isElfBinaryFile(lsOrig) {
			data, err := os.ReadFile(lsOrig)
			if err != nil {
				return err
			}
			if err := os.WriteFile(lsBin, data, 0o755); err != nil {
				return err
			}
		}

		if _, err := os.Stat(lsBin); err == nil {
			wrapper := strings.Replace(`#!/usr/bin/env bash
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN="$DIR/__BIN_NAME__.bin"
[ ! -f "$BIN" ] && exit 1
EFF_HOME="${REAL_HOME:-${HOME}}"
CFG_DIR="${ANTIGRAVITY_CONFIG_DIR:-${EFF_HOME}/.config/antigravity}"
PROXY_PORT="${ANTIGRAVITY_ROUTER_PORT:-41999}"
PROXY_ENDPOINT="${ANTIGRAVITY_CLOUD_CODE_ENDPOINT:-http://127.0.0.1:${PROXY_PORT}}"
PROXY_ENDPOINT="${PROXY_ENDPOINT%%/}"
PROXY_ALIVE=0
_probe_proxy() { (exec 3<>/dev/tcp/127.0.0.1/${PROXY_PORT}) 2>/dev/null; }
if _probe_proxy; then
    PROXY_ALIVE=1
else
    for _dbin in "${CFG_DIR}/bin/antigravity-daemon" "${EFF_HOME}/.local/bin/antigravity-daemon"; do
        if [[ -x "$_dbin" ]]; then nohup "$_dbin" --port "${PROXY_PORT}" --auto-exit >/dev/null 2>&1 & break; fi
    done
    for _i in 1 2 3 4 5 6 7 8 9 10; do
        sleep 0.15
        if _probe_proxy; then PROXY_ALIVE=1; break; fi
    done
fi
ARGS=(); HAS_ENDPOINT=0; SKIP_NEXT=0
for arg in "$@"; do
    if [[ $SKIP_NEXT -eq 1 ]]; then
        if [[ $PROXY_ALIVE -eq 1 ]]; then ARGS+=("${PROXY_ENDPOINT}"); else ARGS+=("$arg"); fi
        SKIP_NEXT=0; continue
    fi
    if [[ "$arg" == --cloud_code_endpoint=* ]] || [[ "$arg" == -cloud_code_endpoint=* ]]; then
        if [[ $PROXY_ALIVE -eq 1 ]]; then ARGS+=("--cloud_code_endpoint=${PROXY_ENDPOINT}"); else ARGS+=("$arg"); fi
        HAS_ENDPOINT=1
    elif [[ "$arg" == "--cloud_code_endpoint" ]] || [[ "$arg" == "-cloud_code_endpoint" ]]; then
        ARGS+=("$arg"); SKIP_NEXT=1; HAS_ENDPOINT=1
    else
        ARGS+=("$arg")
    fi
done
if [[ $HAS_ENDPOINT -eq 0 && $PROXY_ALIVE -eq 1 ]]; then ARGS+=("--cloud_code_endpoint=${PROXY_ENDPOINT}"); fi
TLS_EP="${PROXY_ENDPOINT/http:\/\/127.0.0.1:/https:\/\/localhost:}"
_is_def_ca() { case "$1" in ""|/etc/ssl/cert.pem|/etc/ssl/certs/ca-certificates.crt|/etc/ssl/ca-bundle.pem|/etc/pki/*) return 0 ;; *) return 1 ;; esac; }
_set_ep() { local k="$1" v="$2" cur="${!1:-}"; if [[ -z "$cur" || "$cur" == *".googleapis.com"* ]]; then export "$k=$v"; fi; }
if [[ $PROXY_ALIVE -eq 1 ]]; then
    _set_ep CLOUD_CODE_URL "$PROXY_ENDPOINT"
    for _k in AICODE_ENDPOINT_URL AICODE_PREDICTION_ENDPOINT_URL AICODE_MANAGEMENT_ENDPOINT_URL AICODE_REMOTE_AGENT_ENDPOINT_URL AICODE_TELEMETRY_ENDPOINT_URL BAICODE_ENDPOINT_URL BAICODE_PREDICTION_ENDPOINT_URL BAICODE_MANAGEMENT_ENDPOINT_URL BAICODE_REMOTE_AGENT_ENDPOINT_URL BAICODE_TELEMETRY_ENDPOINT_URL; do
        _set_ep "$_k" "$TLS_EP"
    done
    _set_ep GOOGLE_GEMINI_BASE_URL "${PROXY_ENDPOINT}/gemini-native"
    CA_BUNDLE="${CFG_DIR}/local_ca_bundle.pem"
    CA_CERT="${CFG_DIR}/local_ca.pem"
    CA_MERGED="${CFG_DIR}/local_ca_merged.pem"
    if [[ -f "$CA_CERT" ]]; then
        EFF_CA="$CA_CERT"
        if [[ -n "${AGY_CA_CERT:-}" && "$AGY_CA_CERT" != "$CA_CERT" && "$AGY_CA_CERT" != "$CA_MERGED" && -f "$AGY_CA_CERT" ]] && ! _is_def_ca "$AGY_CA_CERT"; then
            { cat "$AGY_CA_CERT"; printf '\n'; cat "$CA_CERT"; } > "$CA_MERGED" 2>/dev/null && EFF_CA="$CA_MERGED"
        fi
        export AGY_CA_CERT="$EFF_CA" AGY_LLM_GATEWAY_CA_CERT="$EFF_CA"
        if _is_def_ca "${NODE_EXTRA_CA_CERTS:-}"; then export NODE_EXTRA_CA_CERTS="$EFF_CA"; fi
        if _is_def_ca "${SSL_CERT_FILE:-}" && [[ -f "$CA_BUNDLE" ]]; then export SSL_CERT_FILE="$CA_BUNDLE"; fi
    fi
    BRIDGE_ACTIVE=0
    for __tf in "${EFF_HOME}/.gemini/jetski-standalone-oauth-token" "${EFF_HOME}/.gemini/jetski-standalone-oauth-token-unified"; do
        if [[ -f "$__tf" ]] && grep -Eq "antigravity-enterprise-bridge|agy-enterprise-bridge-token" "$__tf" 2>/dev/null; then
            BRIDGE_ACTIVE=1; break
        fi
    done
    ENT_ACTIVE=0
    ACC_DIR="${ANTIGRAVITY_ACCOUNTS_DIR:-${CFG_DIR}/accounts}"
    if [[ -d "$ACC_DIR" ]] && grep -ql '"enterprise_hub"' "$ACC_DIR"/*.json 2>/dev/null; then ENT_ACTIVE=1; fi
    if [[ $BRIDGE_ACTIVE -eq 1 || $ENT_ACTIVE -eq 1 ]]; then
        export AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1
        if [[ -n "${HTTPS_PROXY:-}" && "${HTTPS_PROXY}" != "${PROXY_ENDPOINT}" ]]; then export ANTIGRAVITY_UPSTREAM_PROXY="${HTTPS_PROXY}"; fi
        export HTTPS_PROXY="${PROXY_ENDPOINT}" https_proxy="${PROXY_ENDPOINT}"
        _NP_RAW="${NO_PROXY:-${no_proxy:-}}"; _NP_CLEAN=""
        IFS=',' read -ra _NP_ITEMS <<< "$_NP_RAW"
        for _it in "${_NP_ITEMS[@]}"; do
            _it="${_it#"${_it%%[![:space:]]*}"}"; _it="${_it%"${_it##*[![:space:]]}"}"
            [[ -z "$_it" || "$_it" == "*" ]] && continue
            case ",${_NP_CLEAN}," in *,"$_it",*) ;; *) _NP_CLEAN="${_NP_CLEAN:+${_NP_CLEAN},}${_it}" ;; esac
        done
        for _h in 127.0.0.1 localhost ::1; do
            case ",${_NP_CLEAN}," in *,"$_h",*) ;; *) _NP_CLEAN="${_NP_CLEAN:+${_NP_CLEAN},}${_h}" ;; esac
        done
        export NO_PROXY="${_NP_CLEAN}" no_proxy="${_NP_CLEAN}"
    fi
fi
exec "$BIN" "${ARGS[@]}"
`, "__BIN_NAME__", binName, 1)
			if err := os.WriteFile(lsScript, []byte(wrapper), 0o755); err != nil {
				_ = os.Rename(lsBin, lsScript)
				return err
			}
			if err := os.Chmod(lsScript, 0o755); err != nil {
				return err
			}
		}
	}
	return nil
}

func unpatchIdeLanguageServerWrapper(ideDir string) {
	appDir := paths.ResolveIDEAppDir(ideDir)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		unpatchLegacyExtensionJS(filepath.Join(appDir, "extensions", "antigravity", "dist", "extension.js"))
		return
	}
	binDir := filepath.Join(appDir, "extensions", "antigravity", "bin")
	for _, binName := range []string{"language_server_linux_x64", "language_server_linux_arm64", "language_server_linux_arm"} {
		lsScript := filepath.Join(binDir, binName)
		lsBin := filepath.Join(binDir, binName+".bin")
		lsOrig := filepath.Join(binDir, binName+".bin.orig")
		if isElfBinaryFile(lsBin) {
			_ = os.Remove(lsScript)
			_ = os.Rename(lsBin, lsScript)
			_ = os.Chmod(lsScript, 0o755)
		} else if isElfBinaryFile(lsOrig) {
			if data, err := os.ReadFile(lsOrig); err == nil {
				_ = os.Remove(lsScript)
				_ = os.WriteFile(lsScript, data, 0o755)
			}
			_ = os.Remove(lsBin)
		}
	}
}

func patchIdeAgyExtension(ideDir string) error {
	appDir := paths.ResolveIDEAppDir(ideDir)
	vscodeDir := filepath.Join(appDir, "extensions", "agy", "vscode")
	extJs := filepath.Join(vscodeDir, "extension.js")
	if _, err := os.Stat(extJs); err != nil {
		return nil
	}
	if err := copyEmbeddedFile("bin/lib/patch/agy_router_env.js", filepath.Join(vscodeDir, "agy_router_env.cjs"), 0o644); err != nil {
		return err
	}
	raw, err := os.ReadFile(extJs)
	if err != nil {
		return err
	}
	code := reAgyBuildStrip.ReplaceAllString(string(raw), "")
	code = reAgySpawnStrip.ReplaceAllString(code, "")
	if reAgyBuildEnv.MatchString(code) {
		code = replaceFirstSubmatch(reAgyBuildEnv, code, `/* AGY_IDE_ROUTER_BUILD_ENV_START */try{$1=require("./agy_router_env.cjs").applySync($1)}catch(_){}/* AGY_IDE_ROUTER_BUILD_ENV_END */return $1}$2`)
	}
	if reAgySpawnPort.MatchString(code) {
		code = replaceFirstSubmatch(reAgySpawnPort, code, `$1/* AGY_IDE_ROUTER_SPAWN_ENV_START */try{if($2&&$2.serverEnv)$2.serverEnv=await require("./agy_router_env.cjs").prepareServerEnv($2.serverEnv,{extensionDir:__dirname})}catch(_){}/* AGY_IDE_ROUTER_SPAWN_ENV_END */`)
	}
	return os.WriteFile(extJs, []byte(code), 0o644)
}

func unpatchIdeAgyExtension(ideDir string) {
	appDir := paths.ResolveIDEAppDir(ideDir)
	vscodeDir := filepath.Join(appDir, "extensions", "agy", "vscode")
	extJs := filepath.Join(vscodeDir, "extension.js")
	if raw, err := os.ReadFile(extJs); err == nil {
		code := reAgyBuildStrip.ReplaceAllString(string(raw), "")
		code = reAgySpawnStrip.ReplaceAllString(code, "")
		_ = os.WriteFile(extJs, []byte(code), 0o644)
	}
	_ = os.Remove(filepath.Join(vscodeDir, "agy_router_env.cjs"))
}
