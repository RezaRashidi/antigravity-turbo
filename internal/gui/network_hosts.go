package gui

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget/material"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func writeHostsConfigFile(hostIP string, rawRules []string) (string, error) {
	normIP, err := dnsresolve.NormalizeHostIP(strings.TrimSpace(hostIP), false)
	if err != nil {
		return "", err
	}
	parsedRules, err := dnsresolve.ParseHostRuleLines(rawRules, false)
	if err != nil {
		return "", err
	}
	if normIP == "" && len(parsedRules) == 0 {
		return "", fmt.Errorf("target host IP or at least one host rule is required")
	}
	if _, err := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{DefaultIP: normIP, Rules: parsedRules}); err != nil {
		return "", err
	}
	formattedRules := dnsresolve.FormatHostRuleLines(parsedRules)
	summary := dnsresolve.HostsSummary(normIP, parsedRules)

	p := paths.ProxyConfigPath()
	cur := map[string]any{}
	if raw, rErr := paths.ReadProxyConfigBytes(); rErr == nil {
		_ = json.Unmarshal(raw, &cur)
	}
	cur["mode"] = "hosts"
	cur["enabled"] = true
	cur["protocol"] = "hosts"
	cur["url"] = ""
	cur["host_ip"] = normIP
	cur["host_rules"] = formattedRules
	cur["hosts_summary"] = summary
	if err := writeConfigJSONFile(p, cur); err != nil {
		return "", err
	}
	_ = writeConfigJSONFile(paths.LegacyProxyConfigPath(), cur)
	netprobe.ResetCache()
	syncRouterPost("/api/turbo/proxy", map[string]any{
		"mode":       "hosts",
		"host_ip":    normIP,
		"host_rules": formattedRules,
	})
	return summary, nil
}

func applyProxyHostsPatchMap(cfg, req map[string]any) error {
	rawIP, _ := req["host_ip"].(string)
	var rawRules []string
	switch v := req["host_rules"].(type) {
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				rawRules = append(rawRules, strings.TrimSpace(s))
			}
		}
	case []string:
		rawRules = append(rawRules, v...)
	case string:
		for _, line := range strings.Split(v, "\n") {
			if s := strings.TrimSpace(line); s != "" {
				rawRules = append(rawRules, s)
			}
		}
	}
	normIP, err := dnsresolve.NormalizeHostIP(strings.TrimSpace(rawIP), false)
	if err != nil {
		return err
	}
	parsedRules, err := dnsresolve.ParseHostRuleLines(rawRules, false)
	if err != nil {
		return err
	}
	if normIP == "" && len(parsedRules) == 0 {
		return fmt.Errorf("target host IP or at least one host rule is required")
	}
	if _, err := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{DefaultIP: normIP, Rules: parsedRules}); err != nil {
		return err
	}
	formattedRules := dnsresolve.FormatHostRuleLines(parsedRules)
	cfg["mode"] = "hosts"
	cfg["enabled"] = true
	cfg["protocol"] = "hosts"
	cfg["url"] = ""
	cfg["host_ip"] = normIP
	cfg["host_rules"] = formattedRules
	cfg["hosts_summary"] = dnsresolve.HostsSummary(normIP, parsedRules)
	return nil
}

func (s *AppState) layoutHostsConfigPanel(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	defPatterns := strings.Join(dnsresolve.DefaultAntigravityHostPatterns(), ", ")
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(m3Sub(th, pal, "Custom Host / SNI IP Override — maps Google/Antigravity/GitHub traffic to 1 SNI-proxy IP (Enterprise Hub ALWAYS connects directly):").Layout),
		layout.Rigid(layout.Spacer{Height: unit.Dp(4)}.Layout),
		layout.Rigid(m3Sub(th, pal, "Default mapped domains: "+defPatterns).Layout),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(s.layoutEditor(th, pal, &s.hostIPIn, "Target SNI-Proxy IP (e.g. 203.0.113.10)")),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(s.layoutEditor(th, pal, &s.hostRulesIn, "Optional per-domain rules (/etc/hosts 'IP domain' or 'domain=IP', one per line)")),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6),
				s.actionButtonWidget(th, pal, &s.hostsSaveBtn, "Save & Apply Host IP", "hosts:save", true),
				s.actionButtonWidget(th, pal, &s.hostsTestBtn, "Test Host IP", "hosts:test", false),
			)
		}),
	)
}

func (s *AppState) collectHostsEditorInputs() (string, []string) {
	ip := strings.TrimSpace(s.hostIPIn.Text())
	var rules []string
	for _, line := range strings.Split(s.hostRulesIn.Text(), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			rules = append(rules, t)
		}
	}
	return ip, rules
}

func (s *AppState) handleHostsNetworkEvents(gtx layout.Context) {
	if s.hostsSaveBtn.Clicked(gtx) {
		ip, rules := s.collectHostsEditorInputs()
		if ip == "" && len(rules) == 0 {
			s.setToast("warning", "Enter a target SNI-Proxy IP or at least one host rule first", "", false)
			return
		}
		s.runAsyncKey("hosts:save", "Applying Custom Host IP", func() (string, error) {
			sum, err := writeHostsConfigFile(ip, rules)
			if err != nil {
				return "", err
			}
			return "Custom Host IP active: " + sum, nil
		})
	}
	if s.hostsTestBtn.Clicked(gtx) {
		ip, rules := s.collectHostsEditorInputs()
		if ip == "" && len(rules) == 0 {
			s.setToast("warning", "Enter a target SNI-Proxy IP or rule first", "", false)
			return
		}
		s.runAsyncKey("hosts:test", "Testing Custom Host IP", func() (string, error) {
			normIP, err := dnsresolve.NormalizeHostIP(ip, false)
			if err != nil {
				return "", err
			}
			parsedRules, err := dnsresolve.ParseHostRuleLines(rules, false)
			if err != nil {
				return "", err
			}
			hres, err := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{
				DefaultIP:   normIP,
				Rules:       parsedRules,
				DialTimeout: 10 * time.Second,
			})
			if err != nil {
				return "", err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			probes := hres.Probe(ctx, dnsresolve.DefaultProbeDomains())
			summary := dnsresolve.HostsSummary(normIP, parsedRules)
			var lines []string
			lines = append(lines, "=== Custom Host SNI IP Test: "+summary+" ===")
			for _, pr := range probes {
				lines = append(lines, fmt.Sprintf("MAP  %s -> %s [%s · %s]", pr.Host, strings.Join(pr.IPs, ", "), pr.RouteKind, pr.RouteHint))
			}
			tr := &http.Transport{
				Proxy:               nil,
				DialContext:         hres.DialContext,
				TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
				TLSHandshakeTimeout: 8 * time.Second,
				DisableCompression:  true,
			}
			defer tr.CloseIdleConnections()
			cl := &http.Client{Transport: tr, Timeout: 10 * time.Second}
			req, _ := http.NewRequestWithContext(ctx, http.MethodHead, "https://daily-cloudcode-pa.googleapis.com/v1internal", nil)
			tHTTP := time.Now()
			allOK := true
			resp, hErr := cl.Do(req)
			if hErr != nil {
				allOK = false
				lines = append(lines, fmt.Sprintf("FAIL HTTPS CloudCode (%dms): %v", time.Since(tHTTP).Milliseconds(), hErr))
			} else {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusForbidden || resp.StatusCode >= 500 {
					allOK = false
					lines = append(lines, fmt.Sprintf("FAIL HTTPS CloudCode (%dms): HTTP %d", time.Since(tHTTP).Milliseconds(), resp.StatusCode))
				} else {
					lines = append(lines, fmt.Sprintf("OK   HTTPS CloudCode (%dms): HTTP %d", time.Since(tHTTP).Milliseconds(), resp.StatusCode))
				}
			}
			out := strings.Join(lines, "\n")
			s.mu.Lock()
			s.cliOutput = out
			s.mu.Unlock()
			if !allOK {
				return "", fmt.Errorf("Host SNI IP HTTPS probe failed (see output below)")
			}
			return "Host SNI IP OK: " + summary, nil
		})
	}
}
