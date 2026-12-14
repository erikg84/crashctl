package crashctl

import (
	"path/filepath"
	"runtime"
)

// hostGOOS is the platform used for default-path resolution (a variable so
// tests can exercise the Windows logic on any host).
var hostGOOS = runtime.GOOS

// homeDir returns the user's home directory the way os.UserHomeDir does, but
// through getenv so it is testable: %USERPROFILE% on Windows (HOME as a
// fallback for MSYS-style shells), $HOME elsewhere. Windows does not set HOME.
func homeDir(getenv func(string) string, goos string) string {
	if goos == "windows" {
		if h := getenv("USERPROFILE"); h != "" {
			return h
		}
		return getenv("HOME")
	}
	return getenv("HOME")
}

// gcloudConfigDir returns gcloud's config directory: $CLOUDSDK_CONFIG, else
// %APPDATA%\gcloud on Windows, else ~/.config/gcloud.
func gcloudConfigDir(getenv func(string) string, goos string) string {
	if d := getenv("CLOUDSDK_CONFIG"); d != "" {
		return d
	}
	if goos == "windows" {
		if a := getenv("APPDATA"); a != "" {
			return filepath.Join(a, "gcloud")
		}
		if h := homeDir(getenv, goos); h != "" {
			return filepath.Join(h, "AppData", "Roaming", "gcloud")
		}
		return ""
	}
	if h := homeDir(getenv, goos); h != "" {
		return filepath.Join(h, ".config", "gcloud")
	}
	return ""
}
