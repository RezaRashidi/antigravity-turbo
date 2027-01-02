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
	"gioui.org/widget"
	"gioui.org/widget/material"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

type dnsPresetBtn struct {
	preset dnsresolve.Preset
	btn    widget.Clickable
}

func (s *AppState) initDNSPresetBtns() {
	presets := dnsresolve.Presets()
	s.dnsPresetBtns = make([]*dnsPresetBtn, 0, len(presets))
	for _, p := range presets {
		s.dnsPresetBtns = append(s.dnsPresetBtns, &dnsPresetBtn{preset: p})
	}
}

func writeDNSConfigFile(servers []string, bootstrap string, preferIPv4 bool) (string, error) {
	normSrvs, err := dnsresolve.NormalizeServers(servers)
	if err != nil {
		return "", err
	}
	normBoot, err := dnsresolve.ValidateBootstrap(bootstrap)
	if err != nil {
		return "", err
	}
	res, err := dnsresolve.NewResolver(dnsresolve.Config{
		Servers:    normSrvs,
		Bootstrap:  normBoot,
		PreferIPv4: preferIPv4,
	})
	if err != nil {
		return "", err
	}
	_ = res.Close()

	p := paths.ProxyConfigPath()
	cur := map[string]any{}
	if raw, rErr := paths.ReadProxyConfigBytes(); rErr == nil {
		_ = json.Unmarshal(raw, &cur)
	}
	summary := dnsresolve.Summary(normSrvs)
	cur["mode"] = "dns"
	cur["enabled"] = true
	cur["protocol"] = "dns"
	cur["url"] = ""
	cur["dns_servers"] = normSrvs
	cur["dns_bootstrap"] = normBoot
	cur["dns_prefer_ipv4"] = preferIPv4
	cur["dns_summary"] = summary
	if err := writeConfigJSONFile(p, cur); err != nil {
		return "", err
	}
	_ = writeConfigJSONFile(paths.LegacyProxyConfigPath(), cur)
	netprobe.ResetCache()
	syncRouterPost("/api/turbo/proxy", map[string]any{
		"mode":            "dns",
		"dns_servers":     normSrvs,
		"dns_bootstrap":   normBoot,
		"dns_prefer_ipv4": preferIPv4,
	})
	return summary, nil
}

func applyProxyDNSPatchMap(cfg, req map[string]any) error {
	var rawSrvs []string
	switch v := req["dns_servers"].(type) {
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				rawSrvs = append(rawSrvs, strings.TrimSpace(s))
			}
		}
	case []string:
		rawSrvs = append(rawSrvs, v...)
	case string:
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				rawSrvs = append(rawSrvs, p)
			}
		}
	}
	normSrvs, err := dnsresolve.NormalizeServers(rawSrvs)
	if err != nil {
		return err
	}
	rawBoot, _ := req["dns_bootstrap"].(string)
	normBoot, err := dnsresolve.ValidateBootstrap(rawBoot)
	if err != nil {
		return err
	}
	prefV4 := true
	if b, ok := req["dns_prefer_ipv4"].(bool); ok {
		prefV4 = b
	}
	res, err := dnsresolve.NewResolver(dnsresolve.Config{
		Servers:    normSrvs,
		Bootstrap:  normBoot,
		PreferIPv4: prefV4,
	})
	if err != nil {
		return err
	}
	_ = res.Close()

	cfg["mode"] = "dns"
	cfg["enabled"] = true
	cfg["protocol"] = "dns"
	cfg["url"] = ""
	cfg["dns_servers"] = normSrvs
	cfg["dns_bootstrap"] = normBoot
	cfg["dns_prefer_ipv4"] = prefV4
	cfg["dns_summary"] = dnsresolve.Summary(normSrvs)
	return nil
}

func (s *AppState) layoutDNSConfigPanel(gtx layout.Context, th *material.Theme, pal ApplePalette) layout.Dimensions {
	var pWidgets []layout.Widget
	for _, pb := range s.dnsPresetBtns {
		item := pb
		pWidgets = append(pWidgets, appleButton(th, pal, &item.btn, item.preset.Label, false).Layout)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(m3Sub(th, pal, "Anti-Sanction & Encrypted DNS (UDP · TCP · DoH · DoH3 · DoT · DoQ · DNSCrypt) — Enterprise Hub always connects directly:").Layout),
		layout.Rigid(layout.Spacer{Height: unit.Dp(4)}.Layout),
		layout.Rigid(m3Sub(th, pal, "Guide (click Test DNS): SNI Proxy IP ✓ (Shecan/Electro/custom) = active · Direct Google ⚠ (142.250.*/172.217.*) = not rewritten · ISP Sinkhole ✕ (10.10.34.*) = blocked.").Layout),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6), pWidgets...) }),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(s.layoutEditor(th, pal, &s.dnsPrimaryIn, "Primary DNS (178.22.122.100, https://..., tls://..., quic://..., sdns://...)")),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(s.layoutEditor(th, pal, &s.dnsSecondaryIn, "Secondary / Failover DNS (optional, e.g. 185.51.200.2)")),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(s.layoutEditor(th, pal, &s.dnsBootstrapIn, "Bootstrap DNS IP (optional for DoH/DoT/DoQ hostnames, e.g. 1.1.1.1)")),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(material.Switch(th, &s.dnsPreferV4Bool, "Prefer IPv4").Layout),
				layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				layout.Flexed(1, m3Sub(th, pal, "Prefer IPv4 (A records) — recommended for anti-sanction SNI proxies").Layout),
			)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return m3WrapRow(gtx, unit.Dp(6), unit.Dp(6),
				s.actionButtonWidget(th, pal, &s.dnsSaveBtn, "Save & Apply DNS", "dns:save", true),
				s.actionButtonWidget(th, pal, &s.dnsTestBtn, "Test DNS", "dns:test", false),
			)
		}),
	)
}

func (s *AppState) collectDNSEditorInputs() ([]string, string, bool) {
	var srvs []string
	if p := strings.TrimSpace(s.dnsPrimaryIn.Text()); p != "" {
		srvs = append(srvs, p)
	}
	if sec := strings.TrimSpace(s.dnsSecondaryIn.Text()); sec != "" {
		srvs = append(srvs, sec)
	}
	return srvs, strings.TrimSpace(s.dnsBootstrapIn.Text()), s.dnsPreferV4Bool.Value
}

func (s *AppState) handleDNSNetworkEvents(gtx layout.Context) {
	for _, pb := range s.dnsPresetBtns {
		if pb.btn.Clicked(gtx) {
			srvs := pb.preset.Servers
			p1, p2 := "", ""
			if len(srvs) > 0 {
				p1 = srvs[0]
			}
			if len(srvs) > 1 {
				p2 = srvs[1]
			}
			s.dnsPrimaryIn.SetText(p1)
			s.dnsSecondaryIn.SetText(p2)
			s.dnsBootstrapIn.SetText(pb.preset.Bootstrap)
			s.dnsPreferV4Bool.Value = pb.preset.PreferIPv4
			s.setToast("info", "Loaded preset "+pb.preset.Label+" — click Test DNS or Save & Apply DNS", "", false)
		}
	}
	if s.dnsSaveBtn.Clicked(gtx) {
		srvs, boot, prefV4 := s.collectDNSEditorInputs()
		if len(srvs) == 0 {
			s.setToast("warning", "Enter at least one DNS server or pick a preset first", "", false)
			return
		}
		s.runAsyncKey("dns:save", "Applying Custom DNS", func() (string, error) {
			sum, err := writeDNSConfigFile(srvs, boot, prefV4)
			if err != nil {
				return "", err
			}
			return "Custom DNS active: " + sum, nil
		})
	}
	if s.dnsTestBtn.Clicked(gtx) {
		srvs, boot, prefV4 := s.collectDNSEditorInputs()
		if len(srvs) == 0 {
			s.setToast("warning", "Enter at least one DNS server first", "", false)
			return
		}
		s.runAsyncKey("dns:test", "Testing Custom DNS", func() (string, error) {
			normSrvs, err := dnsresolve.NormalizeServers(srvs)
			if err != nil {
				return "", err
			}
			normBoot, err := dnsresolve.ValidateBootstrap(boot)
			if err != nil {
				return "", err
			}
			res, err := dnsresolve.NewResolver(dnsresolve.Config{
				Servers:    normSrvs,
				Bootstrap:  normBoot,
				PreferIPv4: prefV4,
				Timeout:    4 * time.Second,
			})
			if err != nil {
				return "", err
			}
			defer res.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			probes := res.Probe(ctx, dnsresolve.DefaultProbeDomains())
			var lines []string
			lines = append(lines, "=== Custom DNS Test: "+dnsresolve.Summary(normSrvs)+" ===")
			lines = append(lines, "Guide: SNI Proxy ✓ = anti-sanction active | Direct Google ⚠ = not rewritten | ISP Sinkhole ✕ = blocked")
			allOK := len(probes) > 0
			for _, pr := range probes {
				if pr.Error != "" || len(pr.IPs) == 0 || pr.RouteKind == dnsresolve.RouteKindSinkhole {
					allOK = false
					errMsg := pr.Error
					if errMsg == "" {
						errMsg = pr.RouteHint
					}
					lines = append(lines, fmt.Sprintf("FAIL %s -> %s [%s] (%dms): %s", pr.Host, strings.Join(pr.IPs, ", "), pr.RouteKind, pr.LatencyMs, errMsg))
				} else {
					lines = append(lines, fmt.Sprintf("OK   %s -> %s [%s · %s] (%dms · %s)", pr.Host, strings.Join(pr.IPs, ", "), pr.RouteKind, pr.RouteHint, pr.LatencyMs, pr.Protocol))
				}
			}
			tr := &http.Transport{
				Proxy:               nil,
				DialContext:         res.DialContext,
				TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
				TLSHandshakeTimeout: 8 * time.Second,
				DisableCompression:  true,
			}
			defer tr.CloseIdleConnections()
			cl := &http.Client{Transport: tr, Timeout: 10 * time.Second}
			req, _ := http.NewRequestWithContext(ctx, http.MethodHead, "https://daily-cloudcode-pa.googleapis.com/v1internal", nil)
			tHTTP := time.Now()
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
				return "", fmt.Errorf("DNS / HTTPS probe failed (see output below)")
			}
			return "DNS & HTTPS OK: " + dnsresolve.Summary(normSrvs), nil
		})
	}
}
