package crashctl

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFindCredentialsMissing(t *testing.T) {
	home := t.TempDir()
	_, err := FindCredentials(envMap(map[string]string{"HOME": home}), nil)
	ce := AsCoded(err, "", "")
	if ce.Code != CodeMissingCredentials {
		t.Fatalf("code = %q, want %q (err %v)", ce.Code, CodeMissingCredentials, err)
	}
	if !strings.Contains(ce.Suggestion, "GOOGLE_APPLICATION_CREDENTIALS") {
		t.Errorf("suggestion lacks the env var: %q", ce.Suggestion)
	}
}

func TestFindCredentialsBadFileReportsProblemWithoutContents(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "bad.json", map[string]string{"type": "service_account", "private_key": "not-a-pem-SECRETVALUE", "client_email": "a@b"})
	_, err := FindCredentials(envMap(map[string]string{"HOME": dir, "GOOGLE_APPLICATION_CREDENTIALS": p}), nil)
	ce := AsCoded(err, "", "")
	if ce.Code != CodeMissingCredentials {
		t.Fatalf("code = %q", ce.Code)
	}
	if strings.Contains(ce.Message, "SECRETVALUE") {
		t.Fatalf("error leaks key material: %q", ce.Message)
	}
	if !strings.Contains(ce.Message, "GOOGLE_APPLICATION_CREDENTIALS") {
		t.Errorf("message should name the env var: %q", ce.Message)
	}
}

func TestServiceAccountJWTFlow(t *testing.T) {
	key, keyPEM := genKeyPEM(t)
	var calls int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_ = r.ParseForm()
		if g := r.Form.Get("grant_type"); g != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			t.Errorf("grant_type = %q", g)
		}
		parts := strings.Split(r.Form.Get("assertion"), ".")
		if len(parts) != 3 {
			t.Fatalf("assertion is not a JWT")
		}
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
			t.Errorf("bad JWT signature: %v", err)
		}
		claimsRaw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims map[string]any
		_ = json.Unmarshal(claimsRaw, &claims)
		if claims["iss"] != "sa@proj.iam.gserviceaccount.com" || claims["scope"] != CloudPlatformScope {
			t.Errorf("claims = %v", claims)
		}
		writeJSON(w, 200, map[string]any{"access_token": "tok-1", "expires_in": 3600})
	}))
	defer tokenSrv.Close()

	dir := t.TempDir()
	p := writeFile(t, dir, "sa.json", map[string]string{
		"type": "service_account", "project_id": "proj", "private_key": keyPEM,
		"client_email": "sa@proj.iam.gserviceaccount.com", "token_uri": tokenSrv.URL,
	})
	creds, err := FindCredentials(envMap(map[string]string{"PLAY_KEY_FILE": p, "HOME": dir}), tokenSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if creds.Source != "PLAY_KEY_FILE" || creds.Kind != "service_account" || creds.Principal != "sa@proj.iam.gserviceaccount.com" || creds.IsUser() {
		t.Fatalf("creds = %+v", creds)
	}
	for i := 0; i < 3; i++ {
		tok, err := creds.Token(context.Background())
		if err != nil || tok != "tok-1" {
			t.Fatalf("token = %q, %v", tok, err)
		}
	}
	if calls != 1 {
		t.Errorf("token endpoint called %d times, want 1 (cached)", calls)
	}
	// The JSON form of Credentials must never carry key material.
	b, _ := json.Marshal(creds)
	if strings.Contains(string(b), "PRIVATE KEY") || strings.Contains(string(b), "tok-1") {
		t.Fatalf("credentials JSON leaks secrets: %s", b)
	}
}

func TestGACPreferredOverPlayKeyFile(t *testing.T) {
	_, keyPEM := genKeyPEM(t)
	dir := t.TempDir()
	a := writeFile(t, dir, "a.json", map[string]string{"type": "service_account", "private_key": keyPEM, "client_email": "a@x"})
	b := writeFile(t, dir, "b.json", map[string]string{"type": "service_account", "private_key": keyPEM, "client_email": "b@x"})
	c, err := FindCredentials(envMap(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": a, "PLAY_KEY_FILE": b}), nil)
	if err != nil || c.Principal != "a@x" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestADCAuthorizedUserAndTokenRejection(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "application_default_credentials.json", map[string]string{
		"type": "authorized_user", "client_id": "cid", "client_secret": "cs", "refresh_token": "rt",
	})
	c, err := FindCredentials(envMap(map[string]string{"CLOUDSDK_CONFIG": dir}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != "adc" || !c.IsUser() {
		t.Fatalf("creds = %+v", c)
	}
	// Point the refresh flow at a fake endpoint that rejects the grant.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "rt" {
			t.Errorf("form = %v", r.Form)
		}
		writeJSON(w, 400, map[string]string{"error": "invalid_grant", "error_description": "Token has been expired or revoked."})
	}))
	defer srv.Close()
	rs := &refreshSource{clientID: "cid", clientSecret: "cs", refresh: "rt", tokenURI: srv.URL, http: srv.Client()}
	_, _, err = rs.fetch(context.Background())
	ce := AsCoded(err, "", "")
	if ce.Code != CodeAuthFailed || !strings.Contains(ce.Message, "invalid_grant") {
		t.Fatalf("got %+v", ce)
	}
}
