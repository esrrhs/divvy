package backends

import (
	"os"
	"strings"
)

// launchEnvKeep lists the variables an app is allowed to inherit from divvy.
//
// divvy is frequently launched from an IDE terminal or from another Electron
// app whose shell exports ELECTRON_RUN_AS_NODE=1, NODE_OPTIONS, a language
// shim, extra CA bundles, a sandbox PATH... Passing that soup on to the app it
// starts makes Chromium fail in ways that look unrelated (the app exits with
// access denied or "bad option" before it paints a window), so only the
// variables a desktop app actually needs are forwarded.
var launchEnvKeep = map[string]bool{
	// Windows shell basics.
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "PATH": true,
	"PATHEXT": true, "COMSPEC": true,
	// Per-user locations.
	"TEMP": true, "TMP": true, "USERPROFILE": true, "APPDATA": true,
	"LOCALAPPDATA": true, "PROGRAMDATA": true, "PUBLIC": true,
	"HOMEDRIVE": true, "HOMEPATH": true, "USERNAME": true, "USERDOMAIN": true,
	// Program files (installer and updater lookups).
	"PROGRAMFILES": true, "PROGRAMFILES(X86)": true, "PROGRAMW6432": true,
	"COMMONPROGRAMFILES": true, "COMMONPROGRAMFILES(X86)": true, "COMMONPROGRAMW6432": true,
	// Machine facts some Electron apps read at startup.
	"COMPUTERNAME": true, "NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true,
	"PROCESSOR_IDENTIFIER": true, "PROCESSOR_LEVEL": true, "PROCESSOR_REVISION": true,
	"OS": true, "DRIVERDATA": true,
	// Locale and proxy: apps read these for their UI and network stack.
	"LANG": true, "LC_ALL": true, "TZ": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "all_proxy": true, "no_proxy": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
}

// launchEnvDeny is dropped even if a future allowlist entry would match.
var launchEnvDeny = map[string]bool{
	// These turn a fresh Electron app into a Node process: it exits at once
	// and Chromium switches fail with "bad option".
	"ELECTRON_RUN_AS_NODE": true,
	"NODE_OPTIONS":         true,
	"NODE_PATH":            true,
}

// LaunchEnv is the environment used for app processes divvy starts.
//
// It is an allowlist rather than os.Environ(): divvy is often started from an
// IDE terminal or from another Electron app, and handing the app it launches a
// shell full of that app's own NODE_*/ELECTRON_* variables makes it exit
// before it ever shows a window.
func LaunchEnv() []string {
	out := make([]string, 0, len(launchEnvKeep))
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		upper := strings.ToUpper(name)
		if launchEnvDeny[upper] || !launchEnvKeep[upper] {
			continue
		}
		out = append(out, kv)
	}
	return out
}
