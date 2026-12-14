package crashctl

import (
	"path/filepath"
	"testing"
)

func TestHomeDirPerPlatform(t *testing.T) {
	cases := []struct {
		goos string
		env  map[string]string
		want string
	}{
		// Windows does not set HOME: USERPROFILE must be used (os.UserHomeDir semantics).
		{"windows", map[string]string{"USERPROFILE": `C:\Users\erikg`}, `C:\Users\erikg`},
		{"windows", map[string]string{"USERPROFILE": `C:\Users\erikg`, "HOME": "/c/Users/other"}, `C:\Users\erikg`},
		{"windows", map[string]string{"HOME": `D:\msys\home\erikg`}, `D:\msys\home\erikg`},
		{"windows", map[string]string{}, ""},
		{"darwin", map[string]string{"HOME": "/Users/erik", "USERPROFILE": `C:\x`}, "/Users/erik"},
		{"linux", map[string]string{"USERPROFILE": `C:\x`}, ""},
	}
	for _, tc := range cases {
		if got := homeDir(envMap(tc.env), tc.goos); got != tc.want {
			t.Errorf("homeDir(%s, %v) = %q, want %q", tc.goos, tc.env, got, tc.want)
		}
	}
}

func TestAppsFilePathWindows(t *testing.T) {
	win := map[string]string{"USERPROFILE": `C:\Users\erikg`}
	want := filepath.Join(`C:\Users\erikg`, ".config", "dallaslabs", "firebase-apps.json")
	if got := appsFilePathFor(envMap(win), "windows"); got != want {
		t.Errorf("windows default = %q, want %q", got, want)
	}
	// FIREBASE_APPS_FILE still wins.
	win[AppsFileEnv] = `E:\cfg\apps.json`
	if got := appsFilePathFor(envMap(win), "windows"); got != `E:\cfg\apps.json` {
		t.Errorf("override = %q", got)
	}
	// Unix keeps $HOME and ignores USERPROFILE.
	if got := appsFilePathFor(envMap(map[string]string{"HOME": "/home/e", "USERPROFILE": `C:\x`}), "linux"); got != "/home/e/.config/dallaslabs/firebase-apps.json" {
		t.Errorf("linux default = %q", got)
	}
	// No home at all: empty path (an empty registry, not a crash).
	if got := appsFilePathFor(envMap(map[string]string{}), "windows"); got != "" {
		t.Errorf("no home = %q", got)
	}
}

func TestADCPathWindows(t *testing.T) {
	cases := []struct {
		goos string
		env  map[string]string
		want string
	}{
		{"windows", map[string]string{"APPDATA": `C:\Users\erikg\AppData\Roaming`, "USERPROFILE": `C:\Users\erikg`},
			filepath.Join(`C:\Users\erikg\AppData\Roaming`, "gcloud", "application_default_credentials.json")},
		{"windows", map[string]string{"USERPROFILE": `C:\Users\erikg`},
			filepath.Join(`C:\Users\erikg`, "AppData", "Roaming", "gcloud", "application_default_credentials.json")},
		{"windows", map[string]string{"CLOUDSDK_CONFIG": `F:\gc`, "APPDATA": `C:\a`}, filepath.Join(`F:\gc`, "application_default_credentials.json")},
		{"windows", map[string]string{}, ""},
		{"darwin", map[string]string{"HOME": "/Users/e", "APPDATA": `C:\a`}, "/Users/e/.config/gcloud/application_default_credentials.json"},
	}
	for _, tc := range cases {
		if got := adcPath(envMap(tc.env), tc.goos); got != tc.want {
			t.Errorf("adcPath(%s, %v) = %q, want %q", tc.goos, tc.env, got, tc.want)
		}
	}
}

func TestRunDiagUsesWindowsHome(t *testing.T) {
	oldGOOS, oldEnv := hostGOOS, lookupEnv
	t.Cleanup(func() { hostGOOS, lookupEnv = oldGOOS, oldEnv })
	hostGOOS = "windows"
	profile := t.TempDir()
	lookupEnv = envMap(map[string]string{"USERPROFILE": profile}) // no HOME, like Windows
	d := RunDiag()
	if want := filepath.Join(profile, ".config", "dallaslabs", "firebase-apps.json"); d.AppsFile != want {
		t.Errorf("diag apps_file = %q, want %q", d.AppsFile, want)
	}
}
