package enterprise

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
)

func (h *Hub) mountNetworkAndLogRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/enterprise/api/admin/org", h.handleAdminOrgUpdate)
	mux.HandleFunc("/enterprise/api/admin/proxy", h.handleAdminProxy)
	mux.HandleFunc("/enterprise/api/admin/proxy/test", h.handleAdminProxyTest)
	mux.HandleFunc("/enterprise/api/admin/proxy/scan", h.handleAdminProxyScan)
	mux.HandleFunc("/enterprise/api/admin/logs", h.handleAdminLogs)
	mux.HandleFunc("/enterprise/api/admin/logs/level", h.handleAdminLogsLevel)
	mux.HandleFunc("/enterprise/api/admin/logs/clear", h.handleAdminLogsClear)
	mux.HandleFunc("/enterprise/api/admin/logs/download", h.handleAdminLogsDownload)
	h.mountQuotaProfileRoutes(mux)
	h.mountUpdateAndNetLabRoutes(mux)
}

func (h *Hub) handleAdminOrgUpdate(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		OrgName string `json:"org_name"`
	}
	if err := DecodeStrictJSON(w, r, 4<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(in.OrgName)
	if name == "" || len(name) > 80 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "org_name must be 1..80 chars"})
		return
	}
	cfg := h.GetConfig()
	cfg.OrgName = name
	if err := h.SaveConfig(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	_ = h.audit.Append(r.Context(), sess.Username, "org_name_updated", name, clientIP, nil)
	h.hubLog.Info("system", "organization display name updated", map[string]any{"org_name": name, "actor": sess.Username})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "org_name": name})
}

func (h *Hub) handleAdminProxy(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		cfg := h.GetConfig()
		summary := "direct"
		if h.isoPool != nil {
			summary = h.isoPool.ProxySummary()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                    true,
			"mode":                  cfg.ProxyMode,
			"host":                  cfg.ProxyHost,
			"port":                  cfg.ProxyPort,
			"username":              cfg.ProxyUsername,
			"has_password":          cfg.ProxyHasPassword,
			"dns_servers":           cfg.DNSServers,
			"dns_bootstrap":         cfg.DNSBootstrap,
			"dns_prefer_ipv4":       cfg.EffectiveDNSPreferIPv4(),
			"dns_presets":           dnsresolve.Presets(),
			"host_ip":               cfg.HostIP,
			"host_rules":            cfg.HostRules,
			"default_host_patterns": dnsresolve.DefaultAntigravityHostPatterns(),
			"summary":               summary,
			"org_name":              cfg.OrgName,
			"log_level":             h.hubLog.GetLevel(),
		})
	case http.MethodPost:
		var in struct {
			Mode           string   `json:"mode"`
			Host           string   `json:"host"`
			Port           int      `json:"port"`
			Username       string   `json:"username"`
			Password       string   `json:"password"`
			ClearPassword  bool     `json:"clear_password"`
			DNSServers     []string `json:"dns_servers"`
			DNSBootstrap   string   `json:"dns_bootstrap"`
			DNSPreferIPv4  *bool    `json:"dns_prefer_ipv4"`
			HostIP         string   `json:"host_ip"`
			HostRules      []string `json:"host_rules"`
			StepUpPassword string   `json:"step_up_password"`
			StepUpTOTP     string   `json:"step_up_totp"`
		}
		if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		cfg := h.GetConfig()
		if !h.verifyStepUpReauth(r, clientIP, cfg, in.StepUpPassword, in.StepUpTOTP) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
			return
		}
		normMode, err := NormalizeProxyMode(in.Mode)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		pass := in.Password
		if in.ClearPassword {
			pass = ""
		} else if pass == "" && cfg.ProxyHasPassword {
			if existing, gErr := h.store.GetSecret(r.Context(), secretKeyUpstreamProxyPass); gErr == nil {
				pass = string(existing)
				existing.Clear()
			}
		}
		if normMode == "direct" || normMode == "dns" || normMode == "hosts" {
			in.Host = ""
			in.Port = 0
			in.Username = ""
			pass = ""
		}
		if normMode == "dns" {
			normServers, sErr := dnsresolve.NormalizeServers(in.DNSServers)
			if sErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": sErr.Error()})
				return
			}
			normBoot, bErr := dnsresolve.ValidateBootstrap(in.DNSBootstrap)
			if bErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": bErr.Error()})
				return
			}
			prefV4 := true
			if in.DNSPreferIPv4 != nil {
				prefV4 = *in.DNSPreferIPv4
			}
			cfg.DNSServers = normServers
			cfg.DNSBootstrap = normBoot
			cfg.DNSPreferIPv4 = &prefV4
		} else if normMode == "hosts" {
			normIP, iErr := dnsresolve.NormalizeHostIP(in.HostIP, false)
			if iErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": iErr.Error()})
				return
			}
			parsedRules, rErr := dnsresolve.ParseHostRuleLines(in.HostRules, false)
			if rErr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": rErr.Error()})
				return
			}
			if normIP == "" && len(parsedRules) == 0 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "target host IP or at least one host rule is required"})
				return
			}
			cfg.HostIP = normIP
			cfg.HostRules = dnsresolve.FormatHostRuleLines(parsedRules)
		} else {
			if _, _, err := BuildProxyURL(normMode, in.Host, in.Port, in.Username, pass); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		}
		if err := h.store.SetSecret(r.Context(), secretKeyUpstreamProxyPass, pass); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		cfg.ProxyMode = normMode
		cfg.ProxyHost = strings.TrimSpace(in.Host)
		cfg.ProxyPort = in.Port
		cfg.ProxyUsername = strings.TrimSpace(in.Username)
		cfg.ProxyHasPassword = pass != ""
		if err := h.SaveConfig(r.Context(), cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		summary := "direct"
		if h.isoPool != nil {
			if s, aErr := h.isoPool.ApplyOutbound(OutboundConfigFromHubConfig(cfg, pass)); aErr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": aErr.Error()})
				return
			} else {
				summary = s
			}
		}
		_ = h.audit.Append(r.Context(), sess.Username, "upstream_proxy_updated", summary, clientIP, map[string]any{"mode": cfg.ProxyMode})
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                    true,
			"mode":                  cfg.ProxyMode,
			"host":                  cfg.ProxyHost,
			"port":                  cfg.ProxyPort,
			"username":              cfg.ProxyUsername,
			"has_password":          cfg.ProxyHasPassword,
			"dns_servers":           cfg.DNSServers,
			"dns_bootstrap":         cfg.DNSBootstrap,
			"dns_prefer_ipv4":       cfg.EffectiveDNSPreferIPv4(),
			"dns_presets":           dnsresolve.Presets(),
			"host_ip":               cfg.HostIP,
			"host_rules":            cfg.HostRules,
			"default_host_patterns": dnsresolve.DefaultAntigravityHostPatterns(),
			"summary":               summary,
		})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or POST required"})
	}
}

func (h *Hub) handleAdminProxyTest(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if h.isoPool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "upstream pool unavailable"})
		return
	}
	var in struct {
		Mode          string   `json:"mode"`
		Host          string   `json:"host"`
		Port          int      `json:"port"`
		Username      string   `json:"username"`
		Password      string   `json:"password"`
		ClearPassword bool     `json:"clear_password"`
		DNSServers    []string `json:"dns_servers"`
		DNSBootstrap  string   `json:"dns_bootstrap"`
		DNSPreferIPv4 *bool    `json:"dns_prefer_ipv4"`
		HostIP        string   `json:"host_ip"`
		HostRules     []string `json:"host_rules"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg := h.GetConfig()
	normMode, _ := NormalizeProxyMode(in.Mode)
	if normMode == "dns" {
		prefV4 := true
		if in.DNSPreferIPv4 != nil {
			prefV4 = *in.DNSPreferIPv4
		}
		res := h.isoPool.TestDNS(r.Context(), in.DNSServers, in.DNSBootstrap, prefV4)
		writeJSON(w, http.StatusOK, res)
		return
	}
	if normMode == "hosts" {
		res := h.isoPool.TestHosts(r.Context(), in.HostIP, in.HostRules)
		writeJSON(w, http.StatusOK, res)
		return
	}
	pass := in.Password
	if in.ClearPassword {
		pass = ""
	} else if pass == "" && cfg.ProxyHasPassword {
		// Prevent proxy password exfiltration: only reuse stored password when testing the exact saved mode/host/port/username.
		if normMode == cfg.ProxyMode &&
			strings.EqualFold(strings.TrimSpace(in.Host), strings.TrimSpace(cfg.ProxyHost)) &&
			in.Port == cfg.ProxyPort &&
			strings.TrimSpace(in.Username) == strings.TrimSpace(cfg.ProxyUsername) {
			if existing, gErr := h.store.GetSecret(r.Context(), secretKeyUpstreamProxyPass); gErr == nil {
				pass = string(existing)
				existing.Clear()
			}
		}
	}
	res := h.isoPool.TestProxy(r.Context(), in.Mode, in.Host, in.Port, in.Username, pass)
	writeJSON(w, http.StatusOK, res)
}

func (h *Hub) handleAdminProxyScan(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	ports := ScanLocalProxyPorts(r.Context())
	h.hubLog.Info("proxy", "local proxy port scan completed", map[string]any{"found": len(ports)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ports": ports})
}

func (h *Hub) handleAdminLogs(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 200
	}
	entries := h.hubLog.Query(q.Get("level"), q.Get("category"), q.Get("q"), limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"log_level": h.hubLog.GetLevel(),
		"log_file":  filepath.Base(h.hubLog.FilePath()),
		"entries":   entries,
	})
}

func (h *Hub) handleAdminLogsLevel(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Level string `json:"level"`
	}
	if err := DecodeStrictJSON(w, r, 4<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	applied := h.hubLog.SetLevel(in.Level)
	cfg := h.GetConfig()
	cfg.LogLevel = applied
	_ = h.SaveConfig(r.Context(), cfg)
	_ = h.audit.Append(r.Context(), sess.Username, "log_level_changed", applied, clientIP, nil)
	h.hubLog.Info("system", "server log level updated", map[string]any{"level": applied, "actor": sess.Username})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "log_level": applied})
}

func (h *Hub) handleAdminLogsClear(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	h.hubLog.Clear()
	h.hubLog.Info("system", "in-memory log buffer cleared by admin", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleAdminLogsDownload(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	txt := h.hubLog.ExportText(1000)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="antigravity-enterprise.log"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(txt))
}
