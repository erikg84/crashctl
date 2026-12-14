package crashctl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// AppsFileEnv names the env var that points at the app registry file.
const AppsFileEnv = "FIREBASE_APPS_FILE"

// AppEntry is one app in the registry. firebase_project matches the per-app
// field appctl is adding to its app registry/profile (gap G2), so entries can
// be copied between the two.
type AppEntry struct {
	Name                 string `json:"name,omitempty"`
	FirebaseProject      string `json:"firebase_project,omitempty"`
	AndroidPackage       string `json:"android_package,omitempty"`
	IOSBundleID          string `json:"ios_bundle_id,omitempty"`
	FirebaseAppIDAndroid string `json:"firebase_app_id_android,omitempty"`
	FirebaseAppIDIOS     string `json:"firebase_app_id_ios,omitempty"`
}

// Registry maps an alias to an AppEntry.
type Registry struct {
	Path string              `json:"path"`
	Apps map[string]AppEntry `json:"apps"`
}

// DefaultAppsFile returns the default registry path.
func DefaultAppsFile(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "dallaslabs", "firebase-apps.json")
}

// AppsFilePath resolves the registry path from FIREBASE_APPS_FILE or the
// default under the user's home (%USERPROFILE% on Windows, $HOME elsewhere).
func AppsFilePath(getenv func(string) string) string {
	return appsFilePathFor(getenv, hostGOOS)
}

func appsFilePathFor(getenv func(string) string, goos string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if p := getenv(AppsFileEnv); p != "" {
		return p
	}
	return DefaultAppsFile(homeDir(getenv, goos))
}

// LoadRegistry reads the registry. A missing file yields an empty registry.
func LoadRegistry(path string) (Registry, error) {
	r := Registry{Path: path, Apps: map[string]AppEntry{}}
	if path == "" {
		return r, nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("read app registry %s: %w", path, err)
	}
	var doc struct {
		Apps map[string]AppEntry `json:"apps"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return r, &CodedError{Code: CodeUsage, Message: fmt.Sprintf("app registry %s is not valid JSON: %v", path, err), Suggestion: `expected {"apps":{"<alias>":{"firebase_project":"...","firebase_app_id_android":"1:...","android_package":"..."}}}`}
	}
	if doc.Apps != nil {
		r.Apps = doc.Apps
	}
	return r, nil
}

// Aliases returns the sorted aliases.
func (r Registry) Aliases() []string {
	out := make([]string, 0, len(r.Apps))
	for k := range r.Apps {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Target is a fully resolved Crashlytics app.
type Target struct {
	Alias         string `json:"alias,omitempty"`
	AppID         string `json:"app_id"`
	Platform      string `json:"platform"`
	ProjectID     string `json:"project,omitempty"`
	ProjectNumber string `json:"project_number"`
	Package       string `json:"package,omitempty"`
}

// QuotaProject is the project billed for end-user credential calls.
func (t Target) QuotaProject() string {
	if t.ProjectID != "" {
		return t.ProjectID
	}
	return t.ProjectNumber
}

// ResolveOptions are the inputs to Resolve.
type ResolveOptions struct {
	App      string // Firebase App ID, alias, or Android package / iOS bundle id
	Platform string // android | ios | "" (auto)
	Project  string // --project override
	EnvProj  string // FIREBASE_PROJECT_ID / FIREBASE_PROJECT
}

// Resolve turns --app/--project/--platform into a Target.
func (r Registry) Resolve(o ResolveOptions) (Target, error) {
	app := strings.TrimSpace(o.App)
	if app == "" {
		return Target{}, &CodedError{Code: CodeUsage, Message: "--app is required", Suggestion: "pass --app <FIREBASE_APP_ID> or --app <alias> (see `crashctl apps`)"}
	}
	plat := strings.ToLower(o.Platform)
	if plat != "" && plat != "android" && plat != "ios" {
		return Target{}, &CodedError{Code: CodeUsage, Message: "--platform must be android or ios", Suggestion: "pass --platform android|ios"}
	}
	t := Target{}
	var entry *AppEntry
	if IsFirebaseAppID(app) {
		t.AppID = app
		for alias, e := range r.Apps {
			if e.FirebaseAppIDAndroid == app || e.FirebaseAppIDIOS == app {
				ec := e
				entry, t.Alias = &ec, alias
				break
			}
		}
	} else {
		alias, e, ok := r.lookup(app)
		if !ok {
			return Target{}, unknownApp(app, r)
		}
		entry, t.Alias = &e, alias
		switch {
		case plat == "ios":
			t.AppID = e.FirebaseAppIDIOS
		case plat == "android":
			t.AppID = e.FirebaseAppIDAndroid
		case e.FirebaseAppIDAndroid != "":
			t.AppID = e.FirebaseAppIDAndroid
		default:
			t.AppID = e.FirebaseAppIDIOS
		}
		if t.AppID == "" {
			p := plat
			if p == "" {
				p = "android"
			}
			return Target{}, &CodedError{Code: CodeHumanActionRequired,
				Message:    fmt.Sprintf("app %q has no Firebase App ID for %s in %s", alias, p, r.Path),
				Suggestion: fmt.Sprintf("add \"firebase_app_id_%s\" to apps.%s in %s (mobilesdk_app_id in google-services.json, GOOGLE_APP_ID in GoogleService-Info.plist)", p, alias, r.Path)}
		}
	}
	parts := strings.Split(t.AppID, ":")
	t.ProjectNumber = parts[1]
	t.Platform = parts[2]
	if entry != nil {
		if t.Platform == "ios" {
			t.Package = entry.IOSBundleID
		} else {
			t.Package = entry.AndroidPackage
		}
	}
	switch {
	case o.Project != "":
		t.ProjectID = o.Project
	case entry != nil && entry.FirebaseProject != "":
		t.ProjectID = entry.FirebaseProject
	default:
		t.ProjectID = o.EnvProj
	}
	return t, nil
}

func (r Registry) lookup(key string) (string, AppEntry, bool) {
	if e, ok := r.Apps[key]; ok {
		return key, e, true
	}
	for alias, e := range r.Apps {
		if strings.EqualFold(alias, key) || (e.AndroidPackage != "" && e.AndroidPackage == key) || (e.IOSBundleID != "" && e.IOSBundleID == key) {
			return alias, e, true
		}
	}
	return "", AppEntry{}, false
}

func unknownApp(app string, r Registry) error {
	known := "none registered"
	if len(r.Apps) > 0 {
		known = strings.Join(r.Aliases(), ", ")
	}
	return &CodedError{
		Code:    CodeUnknownApp,
		Message: fmt.Sprintf("%q is not a Firebase App ID and not an alias in %s (known: %s)", app, r.Path, known),
		Suggestion: fmt.Sprintf(`pass the Firebase App ID (1:<project_number>:android:<id>), or add the app to %s: {"apps":{"%s":{"firebase_project":"<project-id>","android_package":"<pkg>","firebase_app_id_android":"1:..."}}} (or set %s)`,
			r.Path, app, AppsFileEnv),
	}
}
