package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "crashctl-bin")
	if err != nil {
		panic(err)
	}
	binPath = filepath.Join(dir, "crashctl")
	if out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type envelope struct {
	SchemaVersion string          `json:"schema_version"`
	Verdict       string          `json:"verdict"`
	Result        json.RawMessage `json:"result"`
	Error         *struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		Suggestion string `json:"suggestion"`
	} `json:"error"`
}

// run executes the binary with only the given environment (hermetic).
func run(t *testing.T, env []string, args ...string) (envelope, int, string) {
	t.Helper()
	cmd := exec.Command(binPath, args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	var e envelope
	if strings.Contains(strings.Join(args, " "), "--json") {
		if jerr := json.Unmarshal(stdout.Bytes(), &e); jerr != nil {
			t.Fatalf("stdout is not an envelope: %v\n%s\nstderr: %s", jerr, stdout.String(), stderr.String())
		}
		if e.SchemaVersion != "1" {
			t.Fatalf("schema_version = %q", e.SchemaVersion)
		}
	}
	return e, code, stdout.String() + stderr.String()
}

// fixture builds a fake token endpoint, a fake Crashlytics API, a service
// account file (fresh key) and an app registry, all under a temp HOME.
func fixture(t *testing.T, api http.HandlerFunc) []string {
	t.Helper()
	home := t.TempDir()
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
	}))
	t.Cleanup(tokenSrv.Close)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-GET %s", r.Method)
		}
		api(w, r)
	}))
	t.Cleanup(apiSrv.Close)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "sa@demo.iam.gserviceaccount.com", "token_uri": tokenSrv.URL,
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	saPath := filepath.Join(home, "sa.json")
	_ = os.WriteFile(saPath, sa, 0o600)
	reg, _ := json.Marshal(map[string]any{"apps": map[string]any{"demo": map[string]any{
		"firebase_project": "demo-proj", "android_package": "org.example.demo", "firebase_app_id_android": "1:111:android:aaa"}}})
	regPath := filepath.Join(home, "apps.json")
	_ = os.WriteFile(regPath, reg, 0o600)
	return []string{"HOME=" + home, "GOOGLE_APPLICATION_CREDENTIALS=" + saPath, "FIREBASE_APPS_FILE=" + regPath, "CRASHCTL_API_BASE=" + apiSrv.URL + "/v1alpha"}
}

func TestTopByAlias(t *testing.T) {
	env := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1alpha/projects/111/apps/1:111:android:aaa/reports/topIssues" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"groups": []any{map[string]any{
			"metrics": []any{map[string]any{"eventsCount": "7", "impactedUsersCount": "2"}},
			"issue":   map[string]any{"id": "i1", "title": "T", "errorType": "FATAL"},
		}}})
	})
	e, code, out := run(t, env, "top", "--app", "demo", "--days", "30", "--json")
	if code != 0 || e.Verdict != "pass" {
		t.Fatalf("code %d: %s", code, out)
	}
	var res struct {
		AppID   string `json:"app_id"`
		Alias   string `json:"alias"`
		Project string `json:"project"`
		Source  string `json:"source"`
		Issues  []struct {
			IssueID    string `json:"issue_id"`
			EventCount int64  `json:"event_count"`
			UserCount  int64  `json:"user_count"`
		} `json:"issues"`
	}
	_ = json.Unmarshal(e.Result, &res)
	if res.Alias != "demo" || res.Project != "demo-proj" || res.Source != "crashlytics_rest_v1alpha" || len(res.Issues) != 1 || res.Issues[0].EventCount != 7 {
		t.Fatalf("result = %+v", res)
	}
}

func TestErrorCodesAndExitCodes(t *testing.T) {
	forbidden := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": 403, "status": "PERMISSION_DENIED", "message": "The caller does not have permission"}})
	}
	env := fixture(t, forbidden)
	cleanHome := []string{"HOME=" + t.TempDir()}

	cases := []struct {
		name string
		env  []string
		args []string
		code string
		exit int
	}{
		{"missing app", env, []string{"top", "--json"}, "usage-error", 2},
		{"bad days", env, []string{"top", "--app", "demo", "--days", "120", "--json"}, "usage-error", 2},
		{"bad type", env, []string{"trend", "--app", "demo", "--type", "x", "--json"}, "usage-error", 2},
		{"missing issue", env, []string{"issue", "--app", "demo", "--json"}, "usage-error", 2},
		{"unknown alias", env, []string{"top", "--app", "nosuch", "--json"}, "UNKNOWN_APP", 3},
		{"no credentials", cleanHome, []string{"top", "--app", "1:111:android:aaa", "--json"}, "MISSING_CREDENTIALS", 1},
		{"forbidden", env, []string{"top", "--app", "demo", "--json"}, "HUMAN_ACTION_REQUIRED", 1},
		{"forbidden issue", env, []string{"issue", "--app", "demo", "--issue", "i1", "--json"}, "HUMAN_ACTION_REQUIRED", 1},
		{"forbidden trend", env, []string{"trend", "--app", "demo", "--days", "2", "--json"}, "HUMAN_ACTION_REQUIRED", 1},
		{"forbidden blame", env, []string{"blame", "--app", "demo", "--issue", "i1", "--path", ".", "--json"}, "HUMAN_ACTION_REQUIRED", 1},
		{"diag no creds", cleanHome, []string{"diag", "--json"}, "MISSING_CREDENTIALS", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, exit, out := run(t, tc.env, tc.args...)
			if e.Verdict != "fail" || e.Error == nil || e.Error.Code != tc.code || exit != tc.exit {
				t.Fatalf("exit %d, envelope %+v\n%s", exit, e.Error, out)
			}
			if e.Error.Suggestion == "" {
				t.Errorf("failure without a suggestion")
			}
			if tc.name == "forbidden" && !strings.Contains(e.Error.Suggestion, "--member=serviceAccount:sa@demo.iam.gserviceaccount.com --role=roles/firebasecrashlytics.viewer") {
				t.Errorf("suggestion lacks the exact grant: %s", e.Error.Suggestion)
			}
			if strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, "tok\"") {
				t.Errorf("output leaks secrets: %s", out)
			}
		})
	}
}

func TestDiagReadyAndApps(t *testing.T) {
	env := fixture(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("diag must not call the API") })
	e, code, out := run(t, env, "diag", "--json")
	if code != 0 || e.Verdict != "pass" {
		t.Fatalf("diag: %d %s", code, out)
	}
	if !strings.Contains(string(e.Result), `"UNSUPPORTED_FIREBASE_CLI"`) || !strings.Contains(string(e.Result), `"demo"`) {
		t.Errorf("diag result = %s", e.Result)
	}
	e, code, _ = run(t, env, "apps", "--json")
	if code != 0 || !strings.Contains(string(e.Result), "1:111:android:aaa") {
		t.Errorf("apps = %d %s", code, e.Result)
	}
}

func TestNoFirebaseCLIInvoked(t *testing.T) {
	// A fake `firebase` on PATH that records any invocation.
	dir := t.TempDir()
	marker := filepath.Join(dir, "called")
	script := "#!/bin/sh\ntouch " + marker + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "firebase"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := fixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	cmd := exec.Command(binPath, "top", "--app", "demo", "--json")
	cmd.Env = append([]string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("crashctl top invoked the firebase CLI")
	}
}
