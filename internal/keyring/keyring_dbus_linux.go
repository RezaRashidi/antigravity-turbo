//go:build linux

package keyring

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/godbus/dbus/v5"
)

const (
	secretBusName    = "org.freedesktop.secrets"
	secretObjectPath = dbus.ObjectPath("/org/freedesktop/secrets")
)

func isKeyringTestBinary() bool {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || flag.Lookup("test.v") != nil {
		return true
	}
	if len(os.Args) == 0 {
		return false
	}
	low := strings.ToLower(os.Args[0])
	return strings.HasSuffix(low, ".test") || strings.HasSuffix(low, ".test.exe")
}

func resolveLinuxSessionBusAddr() (addr string, fromEnv bool) {
	if v, ok := os.LookupEnv("DBUS_SESSION_BUS_ADDRESS"); ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed, true
		}
		// Respect explicit DBUS_SESSION_BUS_ADDRESS="" during isolated tests.
		if isKeyringTestBinary() {
			return "", false
		}
	}
	sock := fmt.Sprintf("/run/user/%d/bus", os.Getuid())
	if st, err := os.Stat(sock); err == nil && !st.IsDir() {
		return "unix:path=" + sock, false
	}
	return "", false
}

func connectSecretBus() (*dbus.Conn, func(), bool) {
	addr, fromEnv := resolveLinuxSessionBusAddr()
	if addr == "" {
		return nil, func() {}, false
	}
	if fromEnv {
		conn, err := dbus.SessionBus()
		if err != nil || conn == nil {
			return nil, func() {}, false
		}
		return conn, func() {}, true
	}
	conn, err := dbus.Dial(addr)
	if err != nil || conn == nil {
		return nil, func() {}, false
	}
	if err := conn.Auth(nil); err != nil {
		_ = conn.Close()
		return nil, func() {}, false
	}
	if err := conn.Hello(); err != nil {
		_ = conn.Close()
		return nil, func() {}, false
	}
	return conn, func() { _ = conn.Close() }, true
}

// ServiceAvailable reports whether org.freedesktop.secrets is reachable on the session D-Bus.
func ServiceAvailable() bool {
	conn, closeFn, ok := connectSecretBus()
	if !ok {
		return false
	}
	defer closeFn()
	var names []string
	if err := conn.BusObject().Call("org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		return false
	}
	for _, n := range names {
		if n == secretBusName {
			return true
		}
	}
	return false
}

// ListItems lists all Antigravity credential entries in the GNOME Secret Service.
func ListItems() []Item {
	conn, closeFn, ok := connectSecretBus()
	if !ok {
		return nil
	}
	defer closeFn()
	obj := conn.Object(secretBusName, secretObjectPath)
	v, err := obj.GetProperty("org.freedesktop.Secret.Service.Collections")
	if err != nil {
		return nil
	}
	cols, ok := v.Value().([]dbus.ObjectPath)
	if !ok {
		return nil
	}
	var out []Item
	for _, colPath := range cols {
		colObj := conn.Object(secretBusName, colPath)
		iv, err := colObj.GetProperty("org.freedesktop.Secret.Collection.Items")
		if err != nil {
			continue
		}
		itemPaths, ok := iv.Value().([]dbus.ObjectPath)
		if !ok {
			continue
		}
		for _, ip := range itemPaths {
			itemObj := conn.Object(secretBusName, ip)
			lblVar, err := itemObj.GetProperty("org.freedesktop.Secret.Item.Label")
			if err != nil {
				continue
			}
			lbl, _ := lblVar.Value().(string)
			attrVar, _ := itemObj.GetProperty("org.freedesktop.Secret.Item.Attributes")
			rawAttrs, _ := attrVar.Value().(map[string]string)
			if isAntigravitySecretItem(lbl, rawAttrs) {
				out = append(out, Item{Path: string(ip), Label: lbl, Attributes: rawAttrs})
			}
		}
	}
	return out
}

func isAntigravitySecretItem(label string, attrs map[string]string) bool {
	if strings.Contains(strings.ToLower(label), "antigravity") {
		return true
	}
	if strings.EqualFold(attrs["service"], "gemini") && strings.Contains(strings.ToLower(attrs["username"]), "antigravity") {
		return true
	}
	for _, v := range attrs {
		if strings.Contains(strings.ToLower(v), "antigravity") {
			return true
		}
	}
	return false
}

// GetToken retrieves the raw Antigravity OAuth JSON payload stored in GNOME Keyring.
func GetToken() string {
	conn, closeFn, ok := connectSecretBus()
	if !ok {
		return ""
	}
	defer closeFn()
	svc := conn.Object(secretBusName, secretObjectPath)
	var outVal dbus.Variant
	var session dbus.ObjectPath
	if err := svc.Call("org.freedesktop.Secret.Service.OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&outVal, &session); err != nil || session == "" {
		return ""
	}
	defer func() {
		_ = conn.Object(secretBusName, session).Call("org.freedesktop.Secret.Session.Close", 0).Err
	}()

	var unlocked, locked []dbus.ObjectPath
	query := map[string]string{"service": "gemini", "username": "antigravity"}
	if err := svc.Call("org.freedesktop.Secret.Service.SearchItems", 0, query).Store(&unlocked, &locked); err != nil {
		return ""
	}
	if len(unlocked) == 0 {
		return ""
	}
	type secretStruct struct {
		Session     dbus.ObjectPath
		Parameters  []byte
		Value       []byte
		ContentType string
	}
	secrets := map[dbus.ObjectPath]secretStruct{}
	if err := svc.Call("org.freedesktop.Secret.Service.GetSecrets", 0, unlocked[:1], session).Store(&secrets); err != nil {
		return ""
	}
	if sec, exists := secrets[unlocked[0]]; exists && len(sec.Value) > 0 {
		return strings.TrimSpace(string(sec.Value))
	}
	return ""
}

// PurgeItems deletes all Antigravity credential items from GNOME Secret Service and returns deleted count.
func PurgeItems() int {
	conn, closeFn, ok := connectSecretBus()
	if !ok {
		return 0
	}
	defer closeFn()
	items := ListItems()
	deleted := 0
	for _, it := range items {
		var prompt dbus.ObjectPath
		if err := conn.Object(secretBusName, dbus.ObjectPath(it.Path)).Call("org.freedesktop.Secret.Item.Delete", 0).Store(&prompt); err == nil {
			deleted++
		}
	}
	return deleted
}
