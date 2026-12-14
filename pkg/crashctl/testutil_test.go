package crashctl

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeAPI records requests and serves canned responses keyed by URL path.
type fakeAPI struct {
	t        *testing.T
	mu       sync.Mutex
	requests []*http.Request
	handler  func(w http.ResponseWriter, r *http.Request)
	srv      *httptest.Server
}

func newFakeAPI(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *fakeAPI {
	f := &fakeAPI{t: t, handler: h}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Clone(r.Context()))
		f.mu.Unlock()
		if r.Method != http.MethodGet {
			t.Errorf("non-GET request %s %s: crashctl must be read-only", r.Method, r.URL)
		}
		f.handler(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) client(kind string) *Client {
	creds := NewStaticCredentials(StaticToken("test-token"), kind)
	return &Client{Base: f.srv.URL + "/v1alpha", HTTP: f.srv.Client(), Creds: creds, QuotaProject: "proj-a"}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const testAppID = "1:111:android:abc"

// genKeyPEM returns a fresh PKCS8 RSA key in PEM (generated per test run; no
// key material is stored in the repository).
func genKeyPEM(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func writeFile(t *testing.T, dir, name string, v any) string {
	t.Helper()
	b, _ := json.Marshal(v)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func fixedNow() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }

// Report fixtures mirror the live v1alpha shape (int64 as strings,
// impactedUsersCount), with made-up IDs.
func reportGroup(issueID, errType string, events, users string) map[string]any {
	return map[string]any{
		"metrics": []map[string]any{{
			"startTime": "2026-12-07T12:00:00Z", "endTime": "2026-12-14T12:00:00Z",
			"eventsCount": events, "impactedUsersCount": users,
			"totalUsersCount": "22", "totalSessionsCount": "61", "crashFreeUsersPercentage": 95.45,
		}},
		"issue": map[string]any{
			"id": issueID, "title": "com.example.Foo.bar", "subtitle": "java.lang.IllegalStateException - boom",
			"errorType": errType, "state": "OPEN", "firstSeenVersion": "1.0", "lastSeenVersion": "1.2",
			"uri": "https://console.firebase.google.com/x", "sampleEvent": "projects/111/apps/" + testAppID + "/events/E1",
		},
	}
}

func variantGroup(events, users string) map[string]any {
	return map[string]any{
		"metrics": []map[string]any{{"eventsCount": events, "impactedUsersCount": users}},
		"variant": map[string]any{"id": "v1"},
	}
}

func sampleEvent() map[string]any {
	return map[string]any{
		"name":       "projects/111/apps/" + testAppID + "/events/E1",
		"eventTime":  "2026-12-10T02:56:12Z",
		"blameFrame": map[string]any{"symbol": "com.example.Foo.bar", "file": "Foo.kt", "line": "74", "owner": "DEVELOPER", "blamed": true},
		"exceptions": []map[string]any{{
			"type": "java.lang.IllegalStateException", "exceptionMessage": "boom", "blamed": true,
			"frames": []map[string]any{
				{"symbol": "androidx.X.y", "file": "X.kt", "line": "79", "owner": "SYSTEM"},
				{"symbol": "com.example.Foo.bar", "file": "Foo.kt", "line": "74", "owner": "DEVELOPER", "blamed": true},
			},
		}},
		"threads": []map[string]any{{"name": "main", "crashed": true, "frames": []map[string]any{{"symbol": "t"}}}},
	}
}
