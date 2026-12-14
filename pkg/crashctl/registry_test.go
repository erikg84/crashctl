package crashctl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

func testRegistry(t *testing.T) Registry {
	t.Helper()
	dir := t.TempDir()
	p := writeFile(t, dir, "apps.json", map[string]any{"apps": map[string]any{
		"demo": map[string]any{"firebase_project": "demo-proj", "android_package": "org.example.demo", "ios_bundle_id": "org.example.Demo",
			"firebase_app_id_android": "1:111:android:aaa", "firebase_app_id_ios": "1:111:ios:bbb"},
		"iosonly": map[string]any{"firebase_app_id_ios": "1:222:ios:ccc"},
		"noids":   map[string]any{"firebase_project": "x"},
	}})
	r, err := LoadRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestResolve(t *testing.T) {
	r := testRegistry(t)
	cases := []struct {
		in        ResolveOptions
		wantApp   string
		wantProj  string
		wantAlias string
		wantPkg   string
	}{
		{ResolveOptions{App: "demo"}, "1:111:android:aaa", "demo-proj", "demo", "org.example.demo"},
		{ResolveOptions{App: "demo", Platform: "ios"}, "1:111:ios:bbb", "demo-proj", "demo", "org.example.Demo"},
		{ResolveOptions{App: "org.example.demo"}, "1:111:android:aaa", "demo-proj", "demo", "org.example.demo"},
		{ResolveOptions{App: "DEMO", Project: "override"}, "1:111:android:aaa", "override", "demo", "org.example.demo"},
		{ResolveOptions{App: "1:111:android:aaa"}, "1:111:android:aaa", "demo-proj", "demo", "org.example.demo"},
		{ResolveOptions{App: "1:999:android:zzz", EnvProj: "env-proj"}, "1:999:android:zzz", "env-proj", "", ""},
		{ResolveOptions{App: "iosonly"}, "1:222:ios:ccc", "", "iosonly", ""},
	}
	for _, tc := range cases {
		got, err := r.Resolve(tc.in)
		if err != nil {
			t.Errorf("%+v: %v", tc.in, err)
			continue
		}
		if got.AppID != tc.wantApp || got.ProjectID != tc.wantProj || got.Alias != tc.wantAlias || got.Package != tc.wantPkg {
			t.Errorf("%+v -> %+v", tc.in, got)
		}
	}
	got, _ := r.Resolve(ResolveOptions{App: "iosonly"})
	if got.QuotaProject() != "222" || got.Platform != "ios" || got.ProjectNumber != "222" {
		t.Errorf("quota project should fall back to the project number: %+v", got)
	}
}

func TestResolveErrors(t *testing.T) {
	r := testRegistry(t)
	for _, tc := range []struct {
		in   ResolveOptions
		code string
	}{
		{ResolveOptions{App: ""}, CodeUsage},
		{ResolveOptions{App: "demo", Platform: "web"}, CodeUsage},
		{ResolveOptions{App: "nosuch"}, CodeUnknownApp},
		{ResolveOptions{App: "noids"}, CodeHumanActionRequired},
		{ResolveOptions{App: "iosonly", Platform: "android"}, CodeHumanActionRequired},
	} {
		_, err := r.Resolve(tc.in)
		ce := AsCoded(err, "", "")
		if ce.Code != tc.code {
			t.Errorf("%+v: code %q, want %q", tc.in, ce.Code, tc.code)
		}
		if tc.code == CodeUnknownApp && !strings.Contains(ce.Message, "demo") {
			t.Errorf("unknown-app message should list known aliases: %q", ce.Message)
		}
	}
}

func TestLoadRegistryMissingAndInvalid(t *testing.T) {
	dir := t.TempDir()
	r, err := LoadRegistry(filepath.Join(dir, "absent.json"))
	if err != nil || len(r.Apps) != 0 {
		t.Fatalf("missing file should be empty registry: %+v %v", r, err)
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{"), 0o600)
	if _, err := LoadRegistry(bad); AsCoded(err, "", "").Code != CodeUsage {
		t.Fatalf("invalid JSON err = %v", err)
	}
}

func TestAppsFilePath(t *testing.T) {
	if p := AppsFilePath(envMap(map[string]string{AppsFileEnv: "/x/apps.json", "HOME": "/h"})); p != "/x/apps.json" {
		t.Errorf("got %s", p)
	}
	if p := AppsFilePath(envMap(map[string]string{"HOME": "/h"})); p != "/h/.config/dallaslabs/firebase-apps.json" {
		t.Errorf("got %s", p)
	}
}

func TestRunDiagNoCredentials(t *testing.T) {
	home := t.TempDir()
	old := lookupEnv
	t.Cleanup(func() { lookupEnv = old })
	lookupEnv = envMap(map[string]string{"HOME": home})
	d := RunDiag()
	if d.Ready || d.CredError == nil || d.CredError.Code != CodeMissingCredentials {
		t.Fatalf("diag = %+v", d)
	}
	var fb *ToolCheck
	for i := range d.Tools {
		if d.Tools[i].Name == "firebase" {
			fb = &d.Tools[i]
		}
	}
	if fb == nil || fb.Required || fb.Code != CodeUnsupportedFirebaseCLI {
		t.Errorf("firebase check = %+v", fb)
	}
	if d.DataSource != DataSource || d.AppsFile != filepath.Join(home, ".config", "dallaslabs", "firebase-apps.json") {
		t.Errorf("diag = %+v", d)
	}
}
