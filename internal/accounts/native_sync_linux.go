//go:build linux

package accounts

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

type secretServiceSecret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

func resolveLinuxSessionBusAddr() string {
	if addr := strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")); addr != "" {
		return addr
	}
	sock := fmt.Sprintf("/run/user/%d/bus", os.Getuid())
	if st, err := os.Stat(sock); err == nil && !st.IsDir() {
		return "unix:path=" + sock
	}
	return ""
}

// discoverOSKeyringCandidates reads unlocked Antigravity/Jetski OAuth entries from Linux D-Bus Secret Service
// (GNOME Keyring / KWallet) with a strict timeout and NEVER triggers interactive unlock prompts.
func discoverOSKeyringCandidates() []nativeAccountCandidate {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || shouldSkipNativeSyncForIsolatedTest() {
		return nil
	}
	busAddr := resolveLinuxSessionBusAddr()
	if busAddr == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	type result struct {
		cands []nativeAccountCandidate
	}
	ch := make(chan result, 1)
	go func() {
		ch <- result{cands: readLinuxSecretServiceCandidates(ctx, busAddr)}
	}()
	select {
	case res := <-ch:
		return res.cands
	case <-ctx.Done():
		return nil
	}
}

func readLinuxSecretServiceCandidates(ctx context.Context, busAddr string) []nativeAccountCandidate {
	conn, err := dbus.Dial(busAddr)
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Auth(nil); err != nil {
		return nil
	}
	if err := conn.Hello(); err != nil {
		return nil
	}

	svc := conn.Object("org.freedesktop.secrets", "/org/freedesktop/secrets")
	var unlocked, locked []dbus.ObjectPath
	call := svc.CallWithContext(ctx, "org.freedesktop.Secret.Service.SearchItems", 0, map[string]string{})
	if err := call.Store(&unlocked, &locked); err != nil || len(unlocked) == 0 {
		return nil
	}

	var matched []struct {
		path   dbus.ObjectPath
		target string
		user   string
	}
	for _, p := range unlocked {
		if ctx.Err() != nil {
			break
		}
		item := conn.Object("org.freedesktop.secrets", p)
		lblVar, _ := item.GetProperty("org.freedesktop.Secret.Item.Label")
		attrVar, err := item.GetProperty("org.freedesktop.Secret.Item.Attributes")
		if err != nil {
			continue
		}
		lbl, _ := lblVar.Value().(string)
		attrs, _ := attrVar.Value().(map[string]string)
		target := strings.TrimSpace(attrs["service"])
		if target == "" {
			target = strings.TrimSpace(attrs["application"])
		}
		if target == "" {
			target = strings.TrimSpace(lbl)
		}
		combined := target + " " + lbl + " " + attrs["username"] + " " + attrs["account"]
		if !isAntigravityCredTarget(combined) {
			continue
		}
		userHint := nonEmptyOr(attrs["username"], attrs["account"])
		matched = append(matched, struct {
			path   dbus.ObjectPath
			target string
			user   string
		}{path: p, target: nonEmptyOr(target, lbl), user: userHint})
	}
	if len(matched) == 0 {
		return nil
	}

	var outVal dbus.Variant
	var sessPath dbus.ObjectPath
	openCall := svc.CallWithContext(ctx, "org.freedesktop.Secret.Service.OpenSession", 0, "plain", dbus.MakeVariant(""))
	if err := openCall.Store(&outVal, &sessPath); err != nil || sessPath == "" {
		return nil
	}
	defer func() {
		_ = conn.Object("org.freedesktop.secrets", sessPath).Call("org.freedesktop.Secret.Session.Close", 0).Err
	}()

	fallbackEmail := readNativeFallbackEmail(nativeConfigRoots())
	var out []nativeAccountCandidate
	for _, m := range matched {
		if ctx.Err() != nil {
			break
		}
		var sec secretServiceSecret
		getCall := conn.Object("org.freedesktop.secrets", m.path).CallWithContext(ctx, "org.freedesktop.Secret.Item.GetSecret", 0, sessPath)
		if err := getCall.Store(&sec); err != nil || len(sec.Value) == 0 || len(sec.Value) > 512*1024 {
			continue
		}
		if cand, ok := parseOSKeyringBlob("linux-keyring", m.target, sec.Value, m.user, fallbackEmail); ok {
			out = append(out, cand)
		}
	}
	return out
}
