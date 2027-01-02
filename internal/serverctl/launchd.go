package serverctl

import (
	"encoding/xml"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

// LaunchdServiceLabel is the canonical macOS LaunchAgent label for always-on Server Mode.
const LaunchdServiceLabel = "app.antigravity.server"

func xmlEscapeText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// LaunchdLogPaths returns stdout and stderr log paths under ~/Library/Logs/Antigravity.
func LaunchdLogPaths() (stdoutPath, stderrPath string) {
	home := paths.HomeDir()
	logDir := filepath.Join(home, "Library", "Logs", "Antigravity")
	return filepath.Join(logDir, "server.log"), filepath.Join(logDir, "server.err.log")
}

// BuildLaunchdPlist renders a hardened macOS LaunchAgent plist for always-on Server Mode.
func BuildLaunchdPlist(turboExe string, routerPort int, withApp bool, appDir string) string {
	exe := strings.TrimSpace(turboExe)
	if exe == "" {
		exe = paths.DefaultTurboExecutablePath()
	}
	if routerPort <= 0 {
		routerPort = 41999
	}
	args := []string{
		exe,
		"server",
		"run",
		"--port",
		strconv.Itoa(routerPort),
		"--with-app=" + strconv.FormatBool(withApp),
	}
	if d := strings.TrimSpace(appDir); d != "" {
		args = append(args, "--app-dir", d)
	}
	var argLines strings.Builder
	for _, a := range args {
		argLines.WriteString("\t\t<string>")
		argLines.WriteString(xmlEscapeText(a))
		argLines.WriteString("</string>\n")
	}
	stdoutPath, stderrPath := LaunchdLogPaths()
	homeDir := paths.HomeDir()
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + LaunchdServiceLabel + `</string>
	<key>ProgramArguments</key>
	<array>
` + argLines.String() + `	</array>
	<key>WorkingDirectory</key>
	<string>` + xmlEscapeText(homeDir) + `</string>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>3</integer>
	<key>Umask</key>
	<integer>63</integer>
	<key>SoftResourceLimits</key>
	<dict>
		<key>NumberOfFiles</key>
		<integer>65536</integer>
	</dict>
	<key>EnvironmentVariables</key>
	<dict>
		<key>HOME</key>
		<string>` + xmlEscapeText(homeDir) + `</string>
		<key>GOMEMLIMIT</key>
		<string>256MiB</string>
		<key>GOGC</key>
		<string>50</string>
	</dict>
	<key>StandardOutPath</key>
	<string>` + xmlEscapeText(stdoutPath) + `</string>
	<key>StandardErrorPath</key>
	<string>` + xmlEscapeText(stderrPath) + `</string>
</dict>
</plist>
`
}
